package engine

import (
	"context"
	"database/sql"
	"errors"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
)

// A scope whose rebuild after a revocation, or after the device left a branch
// of the ACL (branch.go), could not be done is kept in sync_rebuild_pending
// (§17.4, migration 36) until a rebuild succeeds: it is incomplete and never
// reported as converged, pull applies none of its segments (they would build
// on effects of invalidated segments), and every sync tries the rebuild
// again. The state survives a restart and a restore (§8.4,
// club.CarryOverSyncState).

// rebuildCause is the stream of a revoked device that invalidated a scope:
// its device, the scope of the stream, and the device's cutoff there (nil
// when the ACL sets none for that scope).
type rebuildCause struct {
	device string
	scope  db.Scope
	cutoff *acl.Cutoff
	// branch is set when nothing but the check after a branch of the ACL was
	// left concerns the scope (branch.go): device is then the author of the
	// stream or base snapshot that does not count under the selected chain.
	branch bool
	// unchecked is set while the data of the scope was not checked under the
	// selected chain after a branch of the ACL was left, or did not pass that
	// check, whatever else the rebuild waits for. Nothing is written there
	// (Engine.unchecked).
	unchecked bool
}

// pendingRebuilds returns the stored cause of every scope whose rebuild is
// pending.
func (e *Engine) pendingRebuilds(ctx context.Context) (map[db.Scope]rebuildCause, error) {
	rows, err := e.DB.QueryContext(ctx, `SELECT scope, device_id, cause_scope, cutoff_seq, cutoff_hash, acl_branch, unchecked FROM sync_rebuild_pending`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[db.Scope]rebuildCause{}
	for rows.Next() {
		var s db.Scope
		var c rebuildCause
		var seq sql.NullInt64
		var hash sql.NullString
		if err := rows.Scan(&s, &c.device, &c.scope, &seq, &hash, &c.branch, &c.unchecked); err != nil {
			return nil, err
		}
		if seq.Valid {
			c.cutoff = &acl.Cutoff{Seq: uint64(seq.Int64)}
			if hash.Valid {
				c.cutoff.Hash = &hash.String
			}
		}
		out[s] = c
	}
	return out, rows.Err()
}

// warnedPending reports whether the rebuild of one of scopes is pending with a security
// warning.
func (e *Engine) warnedPending(ctx context.Context, scopes []db.Scope) (bool, error) {
	for _, s := range scopes {
		var warned bool
		err := e.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sync_rebuild_pending WHERE scope = ? AND security_warning = 1)`, s).Scan(&warned)
		if err != nil || warned {
			return warned, err
		}
	}
	return false, nil
}

// PendingRebuildScopes returns the scopes whose rebuild is pending, as
// stored in conn (they are incomplete until a rebuild succeeds, also after a
// restart or a failed sync).
func PendingRebuildScopes(ctx context.Context, conn *sql.DB) ([]db.Scope, error) {
	rows, err := conn.QueryContext(ctx, `SELECT scope FROM sync_rebuild_pending ORDER BY scope`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []db.Scope
	for rows.Next() {
		var s db.Scope
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// causeOf returns the cause to record for scope s of a rebuild: the stream
// found in s by this run, else the one found in members.core (whose rebuild
// rebuilds every scope), else the cause stored for s or for members.core.
func causeOf(s db.Scope, found, stored map[db.Scope]rebuildCause) (rebuildCause, bool) {
	for _, m := range []map[db.Scope]rebuildCause{found, stored} {
		for _, k := range []db.Scope{s, db.ScopeMembersCore} {
			if c, ok := m[k]; ok {
				return c, true
			}
		}
	}
	return rebuildCause{}, false
}

// errNoCause is returned when a scope is to be marked pending without any
// known cause; revalidate never does that.
var errNoCause = errors.New("engine: pending rebuild without a cause")

// failedRebuild says how an attempt to rebuild scopes failed: for reason (a Start*
// value), with a security warning or not.
type failedRebuild struct {
	reason  string
	warning bool
	// partial: a file the attempt needed, also for searchLater, cannot be read now, so
	// it does not replace what an earlier one found. Unless it has a warning itself, a
	// scope already pending with one keeps that and its reason.
	partial bool
}

// beside returns f with the warnings skipped (skippedStarts) of the scopes that had a
// base: if f has none itself, the first of them counts, with its reason.
func (f failedRebuild) beside(skipped []ScopeStart) failedRebuild {
	if f.warning || len(skipped) == 0 {
		return f
	}
	f.warning = true
	if r := skipped[0].Reason; r != "" {
		f.reason = r
	}
	return f
}

// skippedStarts returns those of starts that carry a security warning, for a rebuild
// that did not happen: a fork must not get lost because a base was found behind it and
// another scope failed then. Nothing started from the replacement they name, so that is
// left out.
func skippedStarts(starts []ScopeStart) []ScopeStart {
	var out []ScopeStart
	for _, st := range starts {
		if st.warns() {
			st.Replacement = ""
			out = append(out, st)
		}
	}
	return out
}

// markPending records, in one transaction, that the rebuild of scopes is
// pending after the failed attempt f. A scope already pending keeps the time it
// became pending. The state of scopes in settled that stemmed only from an earlier
// check after a branch was left is removed first. Whether the data of a scope
// is unchecked is recorded apart from the cause, which a revocation replaces.
func (e *Engine) markPending(ctx context.Context, scopes, settled []db.Scope, found, stored map[db.Scope]rebuildCause, f failedRebuild) error {
	return e.inTx(ctx, func(tx *sql.Tx) error {
		if err := clearBranchPending(ctx, tx, settled); err != nil {
			return err
		}
		for _, s := range scopes {
			c, ok := causeOf(s, found, stored)
			if !ok {
				return errNoCause
			}
			var seq, hash any
			if c.cutoff != nil {
				seq = c.cutoff.Seq
				if c.cutoff.Hash != nil {
					hash = *c.cutoff.Hash
				}
			}
			// All scopes are rebuilt with members.core.
			unchecked := stored[s].unchecked || stored[db.ScopeMembersCore].unchecked
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, cutoff_seq, cutoff_hash, reason, security_warning, acl_branch, unchecked)
				 VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9)
				 ON CONFLICT (scope) DO UPDATE SET device_id = excluded.device_id, cause_scope = excluded.cause_scope,
				   cutoff_seq = excluded.cutoff_seq, cutoff_hash = excluded.cutoff_hash,
				   reason = CASE WHEN ?10 AND security_warning > excluded.security_warning THEN reason ELSE excluded.reason END,
				   security_warning = CASE WHEN ?10 THEN MAX(security_warning, excluded.security_warning) ELSE excluded.security_warning END,
				   acl_branch = excluded.acl_branch, unchecked = excluded.unchecked,
				   updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')`,
				s, c.device, c.scope, seq, hash, f.reason, f.warning, c.branch, unchecked, f.partial); err != nil {
				return err
			}
		}
		return nil
	})
}

// clearPending removes the pending state of scopes in tx, the transaction
// of their rebuild.
func clearPending(ctx context.Context, tx *sql.Tx, scopes []db.Scope) error {
	for _, s := range scopes {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sync_rebuild_pending WHERE scope = ?`, s); err != nil {
			return err
		}
	}
	return nil
}

// warns reports whether st carries a security warning, for its reason, for
// a refused replacement candidate, for a snapshot skipped as replay base
// for a floor conflict, or for a fork below a cutoff (Fork).
func (st *ScopeStart) warns() bool {
	if st.SecurityWarning || len(st.FloorConflicts) > 0 || st.Fork != "" {
		return true
	}
	for _, ri := range st.ReplacementIssues {
		if ri.SecurityWarning {
			return true
		}
	}
	return false
}
