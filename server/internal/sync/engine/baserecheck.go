package engine

import (
	"context"
	"database/sql"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
)

// An app version without the rule for snapshots that lack changes (mayOmit) may
// have started a scope from one of a lost branch. Migration 65 sets
// sync_scopes.base_due on a device that knows such a branch, whether it followed it
// or not: revalidate then looks at the base of each scope once and rebuilds the
// scope if the base does not pass. The mark goes in the transaction that finds
// nothing to rebuild or that rebuilds everything found, so an interruption repeats
// the check. The check after a branch was left covers it (recheckScope).
//
// While the mark is set, the device does not vouch for what it proved or wrote
// itself (ownBase, wroteSettled): that was without the rule as well.
//
// Unlike data from a branch this device left, a base that lacks changes holds
// nothing back: own changes are sent while the scope waits (rebuildCause.unchecked
// is not set).

// recheckBases checks the bases that are due and returns their scopes, without
// those that wait for a rebuild for another reason, which takes a new base
// anyway. stored are the pending rebuilds: what an earlier run of this check
// left there is found anew.
func (e *Engine) recheckBases(ctx context.Context, chain []*acl.Version, from uint64, stored map[db.Scope]rebuildCause) ([]db.Scope, error) {
	due := map[db.Scope]bool{}
	rows, err := e.DB.QueryContext(ctx, `SELECT scope FROM sync_scopes WHERE base_due = 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s db.Scope
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		due[s] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []db.Scope
	for _, s := range readable(chain[len(chain)-1], e.self()) {
		c, waits := stored[s]
		if !due[s] || (waits && (!c.branch || c.unchecked)) {
			continue
		}
		cause, err := e.recheckBase(ctx, chain, from, s)
		if err != nil {
			return nil, err
		}
		delete(stored, s)
		if cause != nil {
			stored[s] = *cause
		}
		out = append(out, s)
	}
	return out, nil
}

// recheckBase returns nil if the base of scope s lacks no change that counts
// under chain, and otherwise why the scope has to be rebuilt, also if the base
// cannot be checked now. from is lostBranches.from. Only a base that covers an
// invalid segment or may lack changes has to pass the other checks of a snapshot:
// its author, for example, may have lost the right to write it since.
func (e *Engine) recheckBase(ctx context.Context, chain []*acl.Version, from uint64, s db.Scope) (*rebuildCause, error) {
	if from == 0 {
		return nil, nil
	}
	b, cause, err := e.baseFile(ctx, s)
	if err != nil || b == nil {
		return cause, err
	}
	if b.hdr.ACLVersion < from {
		return nil, nil // from before the fork
	}
	cv, err := e.coveredVoids(ctx, chain, b.hdr, true)
	if err != nil {
		return nil, err
	}
	if !cv.invalid {
		omits, err := e.mayOmit(ctx, chain, b.hdr, cv)
		if err != nil || len(omits) == 0 {
			return nil, err
		}
	}
	_, issue, err := e.checkSnapshot(ctx, chain, b.en, b.raw)
	if err != nil || issue == snapOK {
		return nil, err
	}
	return cause, nil
}

// forgetDueSnapshots drops in tx, before scopes are rebuilt, the record of the
// snapshots this device wrote of those whose base is still due: the state they
// were written from may lack the same changes.
func forgetDueSnapshots(ctx context.Context, tx *sql.Tx, scopes []db.Scope) error {
	for _, s := range scopes {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM sync_own_snapshots WHERE scope = ?1 AND EXISTS (SELECT 1 FROM sync_scopes WHERE scope = ?1 AND base_due = 1)`, s); err != nil {
			return err
		}
	}
	return nil
}

// settleBases records in tx that the bases of scopes were checked and, where
// needed, replaced.
func settleBases(ctx context.Context, tx *sql.Tx, scopes []db.Scope) error {
	for _, s := range scopes {
		for _, q := range []string{
			`UPDATE sync_scopes SET base_due = 0 WHERE scope = ? AND base_due = 1`,
			`DELETE FROM sync_rebuild_pending WHERE scope = ? AND acl_branch = 1 AND unchecked = 0`,
		} {
			if _, err := tx.ExecContext(ctx, q, s); err != nil {
				return err
			}
		}
	}
	return nil
}
