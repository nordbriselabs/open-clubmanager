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
	// HLC and Time are the clock of the purge.
	HLC  string
	Time time.Time
	// RowKnown is false when this device did not hold the row.
	RowKnown bool
	Members  []PurgeMember
	// Suspicious is true when the row was unknown or none of Members had
	// left the club (exit date on or before the purge's date, or a
	// tombstone) just before the purge. Admin devices warn about it.
	Suspicious bool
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
// (the segment applied twice) keeps the first entry.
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
	// The purge's date on this device's calendar, as exit dates are entered.
	date := ts.Time().In(time.Local).Format(time.DateOnly)
	members := []PurgeMember{}
	left := false
	for _, id := range ids {
		var exit, deleted sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT exit_date, deleted_at FROM members WHERE id = ?`, id).Scan(&exit, &deleted)
		known := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		members = append(members, PurgeMember{ID: id, Known: known})
		if known && (deleted.String != "" || (len(exit.String) >= len(time.DateOnly) && exit.String[:len(time.DateOnly)] <= date)) {
			left = true
		}
	}
	data, err := json.Marshal(members)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO sync_purge_list (source, tbl, pk, scope, author, hlc, row_known, members, suspicious)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (source, tbl, pk, author, hlc) DO NOTHING`,
		PurgeSourceOp, ch.T, op.EncodePK(ch.PK), scope, ch.Clock.Device, ch.Clock.HLC, rowKnown, string(data), !rowKnown || !left)
	if err != nil {
		return fmt.Errorf("replica: purge list: %w", err)
	}
	return nil
}

// ReadPurgeList returns the purge list, newest purge first.
func ReadPurgeList(ctx context.Context, q Queryer) ([]PurgeEntry, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT source, tbl, pk, scope, author, hlc, row_known, members, suspicious
		 FROM sync_purge_list ORDER BY hlc DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PurgeEntry{}
	for rows.Next() {
		var e PurgeEntry
		var members string
		if err := rows.Scan(&e.Source, &e.Table, &e.PK, &e.Scope, &e.Author, &e.HLC, &e.RowKnown, &members, &e.Suspicious); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(members), &e.Members); err != nil {
			// Fail closed: an entry whose members cannot be read warns.
			e.Members, e.Suspicious = nil, true
		}
		if ts, err := hlc.Parse(e.HLC); err == nil {
			e.Time = ts.Time().UTC()
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
