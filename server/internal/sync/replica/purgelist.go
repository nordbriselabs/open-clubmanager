package replica

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

// Sources of purge list entries (ADR 0004 section 2.1): a purge op of a
// segment, or a purge mark taken over from a snapshot.
const (
	PurgeSourceOp       = "op"
	PurgeSourceSnapshot = "snapshot"
)

// PurgeMember is a member a purged row belonged to. Known is false when the
// member was not in the local members table at the time of the entry.
type PurgeMember struct {
	ID    string `json:"id"`
	Known bool   `json:"known"`
}

// PurgeEntry is one entry of the purge list (sync_purge_list). It holds
// only ids and clocks, never an erased value.
type PurgeEntry struct {
	Source string
	Table  string
	PK     string
	Scope  db.Scope
	// Author is the device that wrote the purge op (or the snapshot).
	Author string
	// HLC, PurgeDevice and Time are the clock of the purge. PurgeDevice is
	// the device id in that clock: the author for a purge op, the device the
	// snapshot names as writer of the purge for a snapshot mark. Time is nil
	// if it is no date the API can express.
	HLC         string
	PurgeDevice string
	Time        *time.Time
	// RowKnown is false when this device did not hold the row.
	RowKnown bool
	Members  []PurgeMember
	// Suspicious is true when the row was unknown or none of Members had
	// left the club (exit date on or before the purge's date, or a
	// tombstone): for a purge op just before the purge, for a snapshot mark
	// after the snapshot was taken over. For a snapshot taken over by a
	// rebuild it is true when the purge was not received (NotReceived), the
	// device had no last verified state of the scope, the purge came from
	// the snapshot's pending part, or the row or a member is unknown (or no
	// member is named): ADR 0004 section 2.1 asks this of every takeover of a
	// snapshot; only the exit-date criterion is left to joining. Admin
	// devices warn about it.
	Suspicious bool
	// NotReceived is true when a rebuild took over the snapshot mark and it
	// was not among the marks this device held before the rebuild (or that
	// copy was missing or unreadable). ClockVsVerified then says whether the
	// mark's clock is newer or older than the device's last verified state of
	// the scope (ClockNewer, ClockOlder, ClockUnknown). It is ClockUnknown
	// also for a held mark when that state is not known, empty otherwise.
	NotReceived     bool
	ClockVsVerified string
}

// PurgeMemberColumns returns the columns that name the member of a row of
// table (ADR 0004 section 2.1): the id for members, member_id and
// guardian_member_id for member_guardians, member_id for the other tables
// of the allowlist.
func PurgeMemberColumns(table string) []string {
	switch table {
	case "members":
		return []string{"id"}
	case "member_guardians":
		return []string{"member_id", "guardian_member_id"}
	default:
		return []string{"member_id"}
	}
}

// RecordPurgeOp adds a purge op of a segment to the purge list. It runs in
// the transaction that applies the op and before Apply, so that the members
// are resolved from the row as this device holds it just before the purge.
// The entry never changes what is applied; an error fails the transaction,
// so no purge is applied without its entry. Recording the same op again
// (the segment applied twice) keeps the first entry. Like a snapshot mark,
// the op is compared against exit dates no later than this device's present
// (purgeDate).
func RecordPurgeOp(ctx context.Context, tx *sql.Tx, scope db.Scope, ch Change) error {
	m, err := meta(ctx, tx, ch.T)
	if err != nil {
		return err
	}
	ts, err := hlc.Parse(ch.Clock.HLC)
	if err != nil {
		return err
	}
	cols := PurgeMemberColumns(ch.T)
	for _, c := range cols {
		if _, ok := m.columns[c]; !ok {
			return fmt.Errorf("replica: purge list: %s has no member column %s", ch.T, c)
		}
	}
	where, args := pkWhere(m.Table, ch.PK)
	vals := make([]sql.NullString, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	err = tx.QueryRowContext(ctx, `SELECT `+strings.Join(cols, ", ")+` FROM `+ch.T+` WHERE `+where, args...).Scan(ptrs...)
	rowKnown := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var ids []string
	for i, c := range cols {
		id := vals[i].String
		if !rowKnown {
			// A key column still names the member of an unknown row.
			id, _ = ch.PK[c].(string)
		}
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	members, left, err := purgeMembers(ctx, tx, ids, purgeDate(ts))
	if err != nil {
		return err
	}
	return insertPurgeEntry(ctx, tx, PurgeEntry{
		Source: PurgeSourceOp, Table: ch.T, PK: op.EncodePK(ch.PK), Scope: scope,
		Author: ch.Clock.Device, HLC: ch.Clock.HLC, PurgeDevice: ch.Clock.Device,
		RowKnown: rowKnown, Members: members, Suspicious: !rowKnown || !left,
	})
}

// RecordSnapshotMarks adds every purge of a snapshot this device takes over
// without replaying the history it covers (joining a scope it held no data
// of) to the purge list (ADR 0004 section 2.1, "Purge marks taken over from
// a snapshot"): the purge marks of its rows and the purges in its pending
// part, which the load puts into sync_pending and the retry right after it
// may apply. author is the device that wrote the snapshot. It runs in the
// transaction that loads the snapshot, after the load and its retry, so that
// members are resolved against the local members state after the takeover:
// a purge on members names the row itself, a purge on another table the
// member in the row's member columns, read from the row in its table, or,
// when the row is not there, taken from the key and values of the marked
// row or of the pending purge.
//
// An entry is suspicious when none of its members is known locally with an
// exit date on or before the purge's date or a tombstone (also when the row
// names no member), or when the row is not in its table after the load (it
// waits for a missing reference). A purge's date is never later than this
// device's present, so a clock in the future cannot make a planned exit
// count. A purge in the pending part is always suspicious: an honest
// snapshot carries an applied purge as the mark of its row. The entry never
// changes what is loaded; an error fails the transaction, so the snapshot is
// not taken over without its entries.
func RecordSnapshotMarks(ctx context.Context, tx *sql.Tx, scope db.Scope, author string, s *Snapshot) error {
	for i := range s.Rows {
		r := &s.Rows[i]
		clk, ok := r.PurgeMark()
		if !ok {
			continue
		}
		vals := make(map[string]any, len(r.Cells))
		for c, cell := range r.Cells {
			vals[c] = cell.V
		}
		if err := recordSnapshotPurge(ctx, tx, scope, author, r.T, r.PK, vals, clk, false, nil); err != nil {
			return err
		}
	}
	for i := range s.Pending {
		ch := &s.Pending[i]
		if ch.Purge == nil {
			continue
		}
		if err := recordSnapshotPurge(ctx, tx, scope, author, ch.T, ch.PK, ch.Set, ch.Clock, true, nil); err != nil {
			return err
		}
	}
	return nil
}

// recordSnapshotPurge lists one purge of a snapshot: the row table/pk with
// the values vals, purged with clock clk. pending marks a purge of the
// snapshot's pending part. rebuild is nil on joining; for a rebuild it is the
// comparison with the copy, which adds to the warning. An unknown row or
// member warns on every takeover of a snapshot, a rebuild too; only the
// exit-date criterion is left to joining (ADR 0004 section 2.1).
func recordSnapshotPurge(ctx context.Context, tx *sql.Tx, scope db.Scope, author, table string,
	pk, vals map[string]any, clk Clock, pending bool, rebuild *rebuildVerdict) error {
	m, err := meta(ctx, tx, table)
	if err != nil {
		return err
	}
	ts, err := hlc.Parse(clk.HLC)
	if err != nil {
		return err
	}
	cols := PurgeMemberColumns(table)
	for _, c := range cols {
		if _, ok := m.columns[c]; !ok {
			return fmt.Errorf("replica: purge list: %s has no member column %s", table, c)
		}
	}
	// The row is known when the load placed it in its table; a row whose
	// references are missing waits in sync_pending instead. A row in its
	// table names its members in its member columns, also when only the key
	// and the tombstone of its pending purge came with the snapshot.
	where, args := pkWhere(m.Table, pk)
	stored := make([]sql.NullString, len(cols))
	ptrs := make([]any, len(cols))
	for i := range stored {
		ptrs[i] = &stored[i]
	}
	err = tx.QueryRowContext(ctx, `SELECT `+strings.Join(cols, ", ")+` FROM `+table+` WHERE `+where, args...).Scan(ptrs...)
	rowKnown := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var ids []string
	for i, c := range cols {
		id := stored[i].String
		if !rowKnown {
			var ok bool
			if id, ok = pk[c].(string); !ok {
				id, _ = vals[c].(string)
			}
		}
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	members, left, err := purgeMembers(ctx, tx, ids, purgeDate(ts))
	if err != nil {
		return err
	}
	if rowKnown && pending {
		// A pending purge reached its row only if the retry applied it.
		waiting, err := purgeWaits(ctx, tx, scope, table, pk, clk)
		if err != nil {
			return err
		}
		rowKnown = !waiting
	}
	e := PurgeEntry{
		Source: PurgeSourceSnapshot, Table: table, PK: op.EncodePK(pk), Scope: scope,
		Author: author, HLC: clk.HLC, PurgeDevice: clk.Device,
		RowKnown: rowKnown, Members: members, Suspicious: pending || !rowKnown || !left,
	}
	if rebuild == nil {
		return insertPurgeEntry(ctx, tx, e)
	}
	e.Suspicious = pending || rebuild.notReceived || rebuild.clock == ClockUnknown || !rowKnown || !allKnown(members)
	e.NotReceived, e.ClockVsVerified = rebuild.notReceived, rebuild.clock
	return raisePurgeEntry(ctx, tx, e)
}

// allKnown reports whether members names at least one member and every one
// of them is in the local members table.
func allKnown(members []PurgeMember) bool {
	for _, m := range members {
		if !m.Known {
			return false
		}
	}
	return len(members) > 0
}

// purgeWaits reports whether a purge of table/pk with clock clk still waits
// in sync_pending.
func purgeWaits(ctx context.Context, tx *sql.Tx, scope db.Scope, table string, pk map[string]any, clk Clock) (bool, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT op FROM sync_pending WHERE scope = ? AND device_id = ? AND clock_epoch = ? AND hlc = ?`,
		scope, clk.Device, clk.Epoch, clk.HLC)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	key := op.EncodePK(pk)
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return false, err
		}
		var ch Change
		if err := decodeChange(data, &ch); err != nil {
			return false, err
		}
		if ch.Purge != nil && ch.T == table && op.EncodePK(ch.PK) == key {
			return true, nil
		}
	}
	return false, rows.Err()
}

// purgeDate returns the time a purge with clock ts is compared at against
// exit dates. The clock is only its author's claim and has no upper bound:
// compared no later than this device's present, an exit date still ahead
// never counts as left. The listed time stays the author's clock.
func purgeDate(ts hlc.Timestamp) time.Time {
	at := ts.Time()
	if now := time.Now(); at.After(now) {
		return now
	}
	return at
}

// purgeMembers resolves the member ids of a purged row against the local
// members table and reports whether one of them had left the club: an exit
// date on or before the purge's date (at), or a tombstone. An exit date the
// app cannot read counts as none (store.HasLeftBy).
func purgeMembers(ctx context.Context, tx *sql.Tx, ids []string, at time.Time) ([]PurgeMember, bool, error) {
	// The purge's date on this device's calendar, as exit dates are entered.
	day := at.In(time.Local)
	members := []PurgeMember{}
	left := false
	for _, id := range ids {
		var exit, deleted sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT exit_date, deleted_at FROM members WHERE id = ?`, id).Scan(&exit, &deleted)
		known := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, false, err
		}
		members = append(members, PurgeMember{ID: id, Known: known})
		if known && (deleted.String != "" || store.HasLeftBy(exit.String, day)) {
			left = true
		}
	}
	return members, left, nil
}

// insertPurgeEntry stores e; an entry that is already there (the same purge
// recorded again) is kept as it is.
func insertPurgeEntry(ctx context.Context, tx *sql.Tx, e PurgeEntry) error {
	data, err := json.Marshal(e.Members)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO sync_purge_list (source, tbl, pk, scope, author, hlc, purge_device, row_known, members, suspicious)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (source, tbl, pk, author, hlc) DO NOTHING`,
		e.Source, e.Table, e.PK, e.Scope, e.Author, e.HLC, e.PurgeDevice, e.RowKnown, string(data), e.Suspicious)
	if err != nil {
		return fmt.Errorf("replica: purge list: %w", err)
	}
	return nil
}

// raisePurgeEntry stores e, an entry of a snapshot taken over by a rebuild.
// An entry that is already there (the same snapshot taken over before, or a
// mark with the same HLC by another device) keeps its values but takes the
// warning and the comparison of e; a warning is never taken away. When e
// raises the entry to not received, it also takes e's purge device, so the
// device shown with that warning is the one of the mark not received.
func raisePurgeEntry(ctx context.Context, tx *sql.Tx, e PurgeEntry) error {
	data, err := json.Marshal(e.Members)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO sync_purge_list (source, tbl, pk, scope, author, hlc, purge_device, row_known, members, suspicious,
		   not_received, clock_vs_verified)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (source, tbl, pk, author, hlc) DO UPDATE SET
		   suspicious = MAX(suspicious, excluded.suspicious),
		   not_received = MAX(not_received, excluded.not_received),
		   purge_device = CASE WHEN not_received = 0 AND excluded.not_received = 1
		     THEN excluded.purge_device ELSE purge_device END,
		   clock_vs_verified = CASE
		     WHEN not_received = 1 THEN clock_vs_verified
		     WHEN excluded.not_received = 1 THEN excluded.clock_vs_verified
		     ELSE COALESCE(NULLIF(excluded.clock_vs_verified, ''), clock_vs_verified) END`,
		e.Source, e.Table, e.PK, e.Scope, e.Author, e.HLC, e.PurgeDevice, e.RowKnown, string(data), e.Suspicious,
		e.NotReceived, e.ClockVsVerified)
	if err != nil {
		return fmt.Errorf("replica: purge list: %w", err)
	}
	return nil
}

// ReadPurgeList returns the purge list, newest purge first.
func ReadPurgeList(ctx context.Context, q Queryer) ([]PurgeEntry, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT source, tbl, pk, scope, author, hlc, purge_device, row_known, members, suspicious, not_received, clock_vs_verified
		 FROM sync_purge_list ORDER BY hlc DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PurgeEntry{}
	for rows.Next() {
		var e PurgeEntry
		var members string
		if err := rows.Scan(&e.Source, &e.Table, &e.PK, &e.Scope, &e.Author, &e.HLC, &e.PurgeDevice, &e.RowKnown, &members, &e.Suspicious,
			&e.NotReceived, &e.ClockVsVerified); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(members), &e.Members); err != nil {
			// Fail closed: an entry whose members cannot be read warns.
			e.Members, e.Suspicious = nil, true
		}
		e.Time = hlc.ClaimedTime(e.HLC)
		out = append(out, e)
	}
	return out, rows.Err()
}
