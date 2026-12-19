package replica

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

// How the clock of a snapshot mark this device did not receive compares with
// its last verified state of the scope (PurgeEntry.ClockVsVerified). The
// comparison judges neither way: an older clock does not prove a forgery, a
// newer one does not prove honesty (ADR 0004 section 2.1).
const (
	ClockNewer   = "newer"
	ClockOlder   = "older"
	ClockUnknown = "unknown"
)

// rebuildMark is one ["*"] purge mark in the copy a device writes before a
// rebuild: table, primary key (as in sync_field_clock) and the mark's clock.
type rebuildMark struct {
	T  string `json:"t"`
	PK string `json:"pk"`
	Clock
}

func (m rebuildMark) key() string {
	return fmt.Sprintf("%s\x00%s\x00%d\x00%s\x00%s", m.T, m.PK, m.Epoch, m.HLC, m.Device)
}

// rebuildCopy is a copy read back for the comparison. verified is nil when
// the device had no last verified state of the scope.
type rebuildCopy struct {
	marks    map[string]bool
	verified *Clock
}

// SaveRebuildCopy records, before a rebuild of scope resets anything, this
// device's own ["*"] purge marks of the scope and its last verified state:
// the clock (epoch and HLC) of the newest op of the scope in sync_history
// among the ops of segments of other devices it verified and applied (ADR
// 0004 section 2.1, "Rebuild and return"). Not counted are the ops of this
// device (self), which it wrote and never verified, and the ops of revoked
// devices beyond their cutoff: revokedUpTo maps every revoked device to the
// highest seq of the scope still taken as verified (0 for none). A revoked,
// possibly compromised device cannot move the state with a clock in the
// future. The copy holds tables, keys and clocks only. It must run in the
// transaction that starts the rebuild, before the reset; an error fails that
// transaction, so nothing is reset without the copy.
//
// A copy that is already there is kept: its rebuild has not compared yet, so
// it was written before that rebuild reset anything, and the state now may
// already be a rebuilt one.
func SaveRebuildCopy(ctx context.Context, tx *sql.Tx, scope db.Scope, self string, revokedUpTo map[string]uint64) error {
	marks := []rebuildMark{}
	for _, t := range db.SyncedTables {
		if t.Scope != scope {
			continue
		}
		rows, err := tx.QueryContext(ctx,
			`SELECT pk, clock_epoch, hlc, COALESCE(device_id, (SELECT device_id FROM sync_device WHERE id = 1), '')
			 FROM sync_field_clock WHERE tbl = ? AND col = ? AND purged = 1 ORDER BY pk`, t.Name, PurgeAll)
		if err != nil {
			return err
		}
		for rows.Next() {
			m := rebuildMark{T: t.Name}
			if err := rows.Scan(&m.PK, &m.Epoch, &m.HLC, &m.Device); err != nil {
				rows.Close()
				return err
			}
			marks = append(marks, m)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	data, err := json.Marshal(marks)
	if err != nil {
		return err
	}
	epoch, newest, err := lastVerified(ctx, tx, scope, self, revokedUpTo)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO sync_rebuild_marks (scope, verified_epoch, verified_hlc, marks) VALUES (?, ?, ?, ?)
		 ON CONFLICT (scope) DO NOTHING`, scope, epoch, newest, string(data))
	if err != nil {
		return fmt.Errorf("replica: rebuild copy: %w", err)
	}
	return nil
}

// lastVerified returns the clock of the newest op of scope in sync_history
// that counts as verified (see SaveRebuildCopy), or two invalid values when
// there is none.
func lastVerified(ctx context.Context, tx *sql.Tx, scope db.Scope, self string, revokedUpTo map[string]uint64) (sql.NullInt64, sql.NullString, error) {
	var epoch sql.NullInt64
	var newest sql.NullString
	rows, err := tx.QueryContext(ctx,
		`SELECT device_id, seq, clock_epoch, hlc FROM sync_history WHERE scope = ? AND device_id != ?
		 ORDER BY clock_epoch DESC, hlc DESC`, scope, self)
	if err != nil {
		return epoch, newest, err
	}
	defer rows.Close()
	for rows.Next() {
		var dev string
		var seq uint64
		var e int64
		var h string
		if err := rows.Scan(&dev, &seq, &e, &h); err != nil {
			return epoch, newest, err
		}
		if limit, revoked := revokedUpTo[dev]; revoked && seq > limit {
			continue
		}
		epoch = sql.NullInt64{Int64: e, Valid: true}
		newest = sql.NullString{String: h, Valid: true}
		break
	}
	return epoch, newest, rows.Err()
}

// readRebuildCopy returns the copy of scope, or nil when it is missing or
// unreadable (the comparison then fails closed).
func readRebuildCopy(ctx context.Context, tx *sql.Tx, scope db.Scope) (*rebuildCopy, error) {
	var epoch sql.NullInt64
	var newest sql.NullString
	var data string
	err := tx.QueryRowContext(ctx,
		`SELECT verified_epoch, verified_hlc, marks FROM sync_rebuild_marks WHERE scope = ?`, scope).
		Scan(&epoch, &newest, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var marks []rebuildMark
	if json.Unmarshal([]byte(data), &marks) != nil || marks == nil {
		return nil, nil
	}
	c := &rebuildCopy{marks: map[string]bool{}}
	for _, m := range marks {
		if _, err := hlc.Parse(m.HLC); err != nil || m.T == "" || m.PK == "" {
			return nil, nil
		}
		c.marks[m.key()] = true
	}
	switch {
	case epoch.Valid && newest.Valid:
		if _, err := hlc.Parse(newest.String); err != nil || epoch.Int64 < 1 {
			return nil, nil
		}
		c.verified = &Clock{Epoch: uint64(epoch.Int64), HLC: newest.String}
	case epoch.Valid || newest.Valid:
		return nil, nil
	}
	return c, nil
}

// rebuildVerdict is the result of comparing one purge of the snapshot with
// the copy.
type rebuildVerdict struct {
	notReceived bool
	clock       string
}

// verdict compares the purge of table/pk with clock clk with the copy c; a
// nil copy makes every purge count as not received (fail closed). Without a
// last verified state a held mark gets ClockUnknown, which warns as well:
// the device cannot place it against a state it verified (fail closed).
func (c *rebuildCopy) verdict(table string, pk map[string]any, clk Clock) rebuildVerdict {
	if c == nil {
		return rebuildVerdict{notReceived: true, clock: ClockUnknown}
	}
	if c.marks[rebuildMark{T: table, PK: op.EncodePK(pk), Clock: clk}.key()] {
		if c.verified == nil {
			return rebuildVerdict{clock: ClockUnknown}
		}
		return rebuildVerdict{}
	}
	v := rebuildVerdict{notReceived: true, clock: ClockUnknown}
	if c.verified != nil {
		v.clock = ClockOlder
		if c.verified.Epoch < clk.Epoch || (c.verified.Epoch == clk.Epoch && c.verified.HLC < clk.HLC) {
			v.clock = ClockNewer
		}
	}
	return v
}

// CompareRebuildMarks lists every purge of a snapshot a rebuild of scope has
// taken over (its purge marks and the purges of its pending part) in the
// purge list, with source snapshot and author, the device that wrote the
// snapshot, as RecordSnapshotMarks does on joining (ADR 0004 section 2.1,
// "Rebuild and return"). It compares them with the copy SaveRebuildCopy
// wrote before the rebuild, never with the rebuilt state: a purge that is
// not among this device's marks in the copy, whatever its clock, counts as
// not received and is suspicious, with whether its clock is newer or older
// than the last verified state; a mark the device held is not, unless the
// device had no last verified state of the scope (fail closed). As on every
// takeover of a snapshot, a purge of the pending part and a purge whose row
// or member is unknown are suspicious too. If the copy is missing or
// unreadable, every purge counts as not received (fail closed).
//
// It runs in the rebuild's transaction after the snapshot was loaded, and
// removes the copy afterwards. The entries never change what is loaded; an
// error fails the transaction, so the rebuild is not kept without them.
func CompareRebuildMarks(ctx context.Context, tx *sql.Tx, scope db.Scope, author string, s *Snapshot) error {
	c, err := readRebuildCopy(ctx, tx, scope)
	if err != nil {
		return err
	}
	for i := range s.Rows {
		r := &s.Rows[i]
		clk, ok := r.PurgeMark()
		if !ok {
			continue
		}
		vals := make(map[string]any, len(r.Cells))
		for col, cell := range r.Cells {
			vals[col] = cell.V
		}
		v := c.verdict(r.T, r.PK, clk)
		if err := recordSnapshotPurge(ctx, tx, scope, author, r.T, r.PK, vals, clk, false, &v); err != nil {
			return err
		}
	}
	for i := range s.Pending {
		ch := &s.Pending[i]
		if ch.Purge == nil {
			continue
		}
		v := c.verdict(ch.T, ch.PK, ch.Clock)
		if err := recordSnapshotPurge(ctx, tx, scope, author, ch.T, ch.PK, ch.Set, ch.Clock, true, &v); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM sync_rebuild_marks WHERE scope = ?`, scope)
	return err
}
