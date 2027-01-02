package engine

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
)

// This file remembers the scopes whose state is too large for a snapshot (§11.2). Finding
// that out takes reading and compressing the whole state. So it is not repeated on every
// sync, also not after a restart: the scope stays due, and only the try waits. What is
// stored says nothing but when this device tried: no snapshot was written, an owed one
// stays owed (snapshot_owed), and nothing else may read it as if there were one.

// oversizeRetry is how long a state that was too large is not tried again while it hardly
// changes (stillOversize).
const oversizeRetry = 7 * 24 * time.Hour

// oversizeState is what tells whether the state of a scope changed since: the segments
// accepted, summed over its streams, and the rows erased for good. An erasure always makes
// the state smaller, while a deleted row stays as a tombstone. A single other change can
// do so too, like one that empties a very long field. That is not told apart: the periodic
// snapshot is then tried after further segments or oversizeRetry, an approval at once.
// Changes below the positions show in neither number, so fillIn and readBackIn forget
// what was noted.
type oversizeState struct{ segments, purges uint64 }

func (e *Engine) oversizeState(ctx context.Context, s db.Scope) (st oversizeState, err error) {
	if err := e.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(seq), 0) FROM sync_streams WHERE scope = ?`, s).Scan(&st.segments); err != nil {
		return st, err
	}
	for _, t := range db.SyncedTables {
		if t.Scope != s {
			continue
		}
		var n uint64
		if err := e.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sync_field_clock WHERE tbl = ? AND col = ? AND purged = 1`, t.Name, replica.PurgeAll).Scan(&n); err != nil {
			return st, err
		}
		st.purges += n
	}
	return st, nil
}

// stillOversize reports whether scope s was too large for a snapshot and need not be tried
// again yet: up to now, its oversizeState, at most segments were accepted since, no row was
// erased for good and oversizeRetry did not pass. A clock that was set back does not make
// it wait longer.
func (e *Engine) stillOversize(ctx context.Context, s db.Scope, now oversizeState, segments uint64) (bool, error) {
	var at sql.NullString
	var then oversizeState
	err := e.DB.QueryRowContext(ctx, `SELECT oversize_at, oversize_segments, oversize_purges FROM sync_scopes WHERE scope = ?`, s).
		Scan(&at, &then.segments, &then.purges)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !at.Valid) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	tried, err := time.Parse(time.RFC3339, at.String)
	if err != nil {
		return false, nil
	}
	if age := e.Now().Sub(tried); age < 0 || age >= oversizeRetry {
		return false, nil
	}
	return now.purges == then.purges && now.segments >= then.segments && now.segments-then.segments <= segments, nil
}

// rememberOversize records that the state of scope s is too large. st is its oversizeState
// from before the try: what changed meanwhile, like a row erased for good on this device,
// then counts as a change since.
func (e *Engine) rememberOversize(ctx context.Context, s db.Scope, st oversizeState) error {
	_, err := e.DB.ExecContext(ctx, `UPDATE sync_scopes SET oversize_at = ?, oversize_segments = ?, oversize_purges = ? WHERE scope = ?`,
		e.Now().UTC().Truncate(time.Second).Format(time.RFC3339), st.segments, st.purges, s)
	return err
}

// startAwaited reports whether a device that may read scope s was admitted under head, and
// this device still has to write its enrollment checkpoint (ResumeApprovals). That may
// need a snapshot of the scope although none is due.
func (e *Engine) startAwaited(ctx context.Context, head *acl.Version, s db.Scope) (bool, error) {
	rows, err := e.DB.QueryContext(ctx, `SELECT device_id FROM sync_issued_checkpoints WHERE ciphertext IS NULL`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return false, err
		}
		if d := head.Device(id); d != nil && d.Active() && head.Perm(id, s).CanRead() {
			return true, nil
		}
	}
	return false, rows.Err()
}

// forgetOversize is called once scope s got a snapshot or needs none, and when its state
// changed in a way oversizeState does not show.
func forgetOversize(ctx context.Context, tx interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}, s db.Scope) error {
	_, err := tx.ExecContext(ctx, `UPDATE sync_scopes SET oversize_at = NULL, oversize_segments = 0, oversize_purges = 0
		WHERE scope = ? AND oversize_at IS NOT NULL`, s)
	return err
}

// SkippedSnapshot names a scope that needs a snapshot this device cannot write.
type SkippedSnapshot struct {
	Scope db.Scope
	// Reason is one of the Skipped* values.
	Reason string
}

// SkippedTooLarge: the state of the scope is too large for a snapshot.
const SkippedTooLarge = "too_large"

// SkippedSnapshots returns the scopes whose due snapshot this device passed over, as of
// the last try, by name. It lists only those device self may write snapshots of in head.
func SkippedSnapshots(ctx context.Context, conn *sql.DB, head *acl.Version, self string) ([]SkippedSnapshot, error) {
	rows, err := conn.QueryContext(ctx, `SELECT scope FROM sync_scopes WHERE oversize_at IS NOT NULL ORDER BY scope`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SkippedSnapshot{}
	for rows.Next() {
		k := SkippedSnapshot{Reason: SkippedTooLarge}
		if err := rows.Scan(&k.Scope); err != nil {
			return nil, err
		}
		if head.IsAdmin(self) && head.Perm(self, k.Scope).CanWrite() {
			out = append(out, k)
		}
	}
	return out, rows.Err()
}
