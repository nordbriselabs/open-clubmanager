package engine

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
)

// An app version without the rules for snapshots that lack changes (mayOmit) or may
// hold made-up values (mayHoldForged) may have started a scope from one of a lost
// branch. Migrations 65 and 67 set sync_scopes.base_due on a device that knows such a
// branch, whether it followed it or not, and so does a restore. The next sync looks at
// the base of each scope:
//
//   - It lacks nothing and holds nothing that does not count: the mark goes.
//   - It is shown to lack changes, or to hold such effects: revalidate rebuilds the
//     scope, or keeps it pending while there is no other base (recheckBases).
//   - Neither can be shown, for example because a file is gone or cannot be read now:
//     that is no sign of a fault, and anybody with access to the folder can cause it.
//     The scope goes on receiving, is reported incomplete and keeps the mark. It is
//     rebuilt only if another base is there (replaceBases).
//
// The mark goes only with the verdict or in the transaction of the rebuild, so an
// interruption repeats the check. While it is set, the device does not vouch for
// what it proved or wrote itself (ownBase, wroteSettled): that was without the rule
// as well. Nor does it write a snapshot for an approval (settledState, writeToPin).
// Own changes are sent in every case (rebuildCause.unchecked is not set).

// baseVerdict is what recheckBase found.
type baseVerdict int

const (
	baseUnknown baseVerdict = iota
	baseFine
	baseLacks
)

// DueBaseScopes returns the scopes whose base still has to be checked, as stored
// in conn: they may lack changes, or hold effects that do not count.
func DueBaseScopes(ctx context.Context, conn *sql.DB) ([]db.Scope, error) {
	rows, err := conn.QueryContext(ctx, `SELECT scope FROM sync_scopes WHERE base_due = 1 ORDER BY scope`)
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

// recheckBases checks the bases that are due and adds to stored, the pending
// rebuilds, those shown to lack changes. It leaves out scopes that wait for a rebuild
// for another reason, which takes a new base anyway. What this check left there
// before is found anew, but a lack once shown stays until the base is fine or
// replaced. A scope that waited only for members.core waits no longer once that does
// not.
func (e *Engine) recheckBases(ctx context.Context, chain []*acl.Version, lost lostBranches, stored map[db.Scope]rebuildCause) error {
	due, err := DueBaseScopes(ctx, e.DB)
	if err != nil {
		return err
	}
	may := readable(chain[len(chain)-1], e.self())
	// mine reports whether only this check left s pending.
	mine := func(s db.Scope) bool { c := stored[s]; return c.branch && !c.unchecked }
	var settled []db.Scope
	for _, s := range may {
		_, waits := stored[s]
		if !slices.Contains(due, s) || (waits && !mine(s)) {
			continue
		}
		verdict, cause, err := e.recheckBase(ctx, chain, lost, s)
		if err != nil {
			return err
		}
		switch {
		case verdict == baseFine:
			settled = append(settled, s)
			delete(stored, s)
		case verdict == baseLacks:
			stored[s] = *cause
		}
	}
	if err := e.inTx(ctx, func(tx *sql.Tx) error { return settleBases(ctx, tx, settled, lost.state) }); err != nil {
		return err
	}
	if _, core := stored[db.ScopeMembersCore]; core {
		return nil
	}
	var free []db.Scope
	for _, s := range may {
		if mine(s) && stored[s].scope == db.ScopeMembersCore {
			delete(stored, s)
		}
		if _, waits := stored[s]; !waits {
			free = append(free, s)
		}
	}
	return e.inTx(ctx, func(tx *sql.Tx) error { return clearBranchPending(ctx, tx, free) })
}

// recheckBase checks the base of scope s. cause is set for baseLacks. The author
// of the base may have lost the right to write it since: that says nothing about
// its content. If a file cannot be read now, be it that of the base or another one the
// check needs, the base cannot be checked. Errors of the database and the end of ctx
// are returned.
func (e *Engine) recheckBase(ctx context.Context, chain []*acl.Version, lost lostBranches, s db.Scope) (baseVerdict, *rebuildCause, error) {
	if lost.from == 0 {
		return baseFine, nil, nil
	}
	verdict, cause, err := e.examineBase(ctx, chain, lost, s)
	if err != nil {
		if unreadable(ctx, err) {
			err = nil
		}
		return baseUnknown, nil, err
	}
	return verdict, cause, nil
}

// examineBase does the work of recheckBase. It also returns the errors of the folder.
func (e *Engine) examineBase(ctx context.Context, chain []*acl.Version, lost lostBranches, s db.Scope) (baseVerdict, *rebuildCause, error) {
	own, err := e.ownBase(ctx, s)
	if err != nil {
		return baseUnknown, nil, err
	}
	if own == nil {
		return baseFine, nil, nil
	}
	f, cause, err := e.baseFile(ctx, s)
	if err != nil {
		return baseUnknown, nil, err // also if it cannot be read now: it may be later
	}
	if f == nil {
		// Only without the file what is stored about it decides; its header says more.
		if !own.coversNothing() {
			return baseUnknown, nil, nil
		}
		// It lacks nothing and covers no void segment, but may hold made-up values.
		if forged, err := e.emptyMayBeForged(ctx, chain, lost, own); err != nil || forged {
			return baseUnknown, nil, err
		}
		return baseFine, nil, nil
	}
	if f.hdr.ACLVersion < lost.from {
		return baseFine, nil, nil // from before the fork
	}
	cv, err := e.coveredVoids(ctx, chain, f.hdr, true)
	if err != nil {
		return baseUnknown, nil, err
	}
	if cv.invalid {
		return baseLacks, cause, nil
	}
	forged, err := e.mayHoldForged(ctx, chain, lost.from, f.hdr)
	if err != nil {
		return baseUnknown, nil, err
	}
	if restsBefore(own.rests, forged) {
		if suspect, err := e.suspectBase(ctx, chain, lost, f.hdr, own.hash, cv); err != nil {
			return baseUnknown, nil, err
		} else if !suspect {
			return baseFine, nil, nil
		}
	}
	b, _, err := e.examineSnapshot(ctx, chain, f.en, f.raw, snapUse{own: own})
	if err != nil || b == nil {
		// Also if it is invalid by another rule than the two of this check, for example
		// because it holds a clock epoch above the one of its version
		// (beyondClockEpoch). Called a lack, that would stop a scope without another
		// base.
		return baseUnknown, nil, err
	}
	b.path = own.path
	p, err := e.proveSnapshot(ctx, chain, b)
	switch {
	case err != nil:
		return baseUnknown, nil, err
	case p.issue == snapOK:
		// What the proof rests on stays true when its files are gone.
		return baseFine, nil, e.storeRests(ctx, s, own, p.rests)
	case p.issue == snapInvalid:
		return baseLacks, cause, nil
	}
	return baseUnknown, nil, nil
}

// emptyMayBeForged reports whether own, a base that covers no segment, may hold values
// made up on a lost branch (mayHoldForged). It does not need its file, which may be gone
// for long: where it is not known which ACL version the base names, it may be any.
func (e *Engine) emptyMayBeForged(ctx context.Context, chain []*acl.Version, lost lostBranches, own *ownBase) (bool, error) {
	en, _ := layout.Parse(own.path)
	named := own.rests
	if named == 0 {
		named = chain[len(chain)-1].ACL.Version
	}
	forged, err := e.mayHoldForged(ctx, chain, lost.from, &segment.SnapshotHeader{Scope: en.Scope, Epoch: en.Epoch, ACLVersion: named})
	return forged != 0, err
}

// suspectBase reports whether the base with header h and the given complete-file
// hash needs a proof by replay to pass. It may lack changes that count (mayOmit), or
// hold effects of a covered segment that does not count: one known to be void (cv,
// the result of coveredVoids) or recorded as invalid, or one that cannot be read and
// may be either (mayHoldVoid). A missing file alone is no reason, and neither is one
// of the own stream once that was settled, as its void segments are recorded then, or
// if this device is not known to have left a branch (verifiedPosition). A stream with
// a missing file is never settled, so asking for that always would keep such a device
// incomplete for good.
func (e *Engine) suspectBase(ctx context.Context, chain []*acl.Version, lost lostBranches, h *segment.SnapshotHeader, hash string, cv voidCover) (bool, error) {
	if len(cv.lowest) > 0 {
		return true, nil
	}
	if invalid, err := e.coversInvalid(ctx, h, hash, cv); err != nil || invalid {
		return invalid, err
	}
	if omits, err := e.mayOmit(ctx, chain, h, cv); err != nil || len(omits) > 0 {
		return len(omits) > 0, err
	}
	doubted, err := e.mayHoldVoid(ctx, chain, lost.from, h, cv.unread)
	if err != nil {
		return false, err
	}
	for _, d := range doubted {
		if d != e.self() {
			return true, nil // its position comes from the base itself
		}
		if ok, err := e.verifiedPosition(ctx, chain, lost, h.Scope, d, h.Streams[d]); err != nil || !ok {
			return true, err
		}
	}
	return false, nil
}

// staysDue reports whether scope s still has to be checked once it is rebuilt from
// b: that is the base it started from already, which is due and does not pass.
func (e *Engine) staysDue(ctx context.Context, chain []*acl.Version, s db.Scope, b *base) (bool, error) {
	own, err := e.ownBase(ctx, s)
	if err != nil || own == nil || !own.due || own.hash != b.hash {
		return false, err
	}
	lost, err := e.lostBranches(ctx, chain)
	if err != nil {
		return false, err
	}
	verdict, _, err := e.recheckBase(ctx, chain, lost, s)
	return verdict != baseFine, err
}

// coversNothing reports whether the base is known to cover no segment, like the
// first snapshot of a club, as far as that is stored. An app version may have stored it
// wrongly, so it counts only without the file (examineBase). For one this device proved
// or wrote itself, assumed says something else.
func (b *ownBase) coversNothing() bool {
	if b.assumed == nil || b.accepted == baseProven || b.accepted == baseOwn {
		return false
	}
	for _, seq := range b.assumed {
		if seq > 0 {
			return false
		}
	}
	return true
}

// replaceBases rebuilds the scopes whose base could not be checked from another one
// if there is one, and reports the others incomplete. Nothing is kept pending: they
// go on receiving. It does nothing while the check after a branch was left is due.
//
// It leaves a marked scope alone (scopemarks.go): another base would verify it as little,
// so it would be rebuilt on every sync. The report names it as not verified, and as
// incomplete only for another reason. If members.core is replaced, a marked scope is
// rebuilt with it like every other one.
//
// Another snapshot counts only if something else than the base speaks for the
// segments it covers (onlyDueBaseVouches), and the base does not replace itself. If a
// file the choice meets cannot be read now, it is left to the next sync, so that it
// never depends on which files can be read for the moment. A fork it met before that is
// reported all the same.
//
// An attempt without a result is repeated on every sync. What may let it succeed is
// more than the files, keys and records of proofState: also the positions, the history
// and the outbox of each scope that would be rebuilt, and which purges count. A memory
// that misses one of them would keep the scope incomplete for nothing. The costly part,
// the replay, is not repeated (proveSnapshot).
func (e *Engine) replaceBases(ctx context.Context, chain []*acl.Version, cp *checkpoint.Checkpoint, rep *Report) error {
	due, err := DueBaseScopes(ctx, e.DB)
	if err != nil || len(due) == 0 {
		return err
	}
	lost, err := e.lostBranches(ctx, chain)
	if err != nil || len(lost.due) > 0 {
		return err
	}
	pending, err := e.pendingRebuilds(ctx)
	if err != nil {
		return err
	}
	marks, err := e.scopeMarks(ctx)
	if err != nil {
		return err
	}
	may := readable(chain[len(chain)-1], e.self())
	due = slices.DeleteFunc(sortedScopes(due), func(s db.Scope) bool {
		_, waits := pending[s]
		return waits || marks[s] != "" || !slices.Contains(may, s)
	})
	// All scopes are rebuilt with members.core, which comes first.
	for _, s := range due {
		if slices.Contains(rep.Rebuilt, s) {
			// With members.core, or for another reason, and maybe from the same base.
			still, err := DueBaseScopes(ctx, e.DB)
			if err != nil {
				return err
			}
			if slices.Contains(still, s) {
				rep.Incomplete = addScope(rep.Incomplete, s)
			}
			continue
		}
		scopes := []db.Scope{s}
		if s == db.ScopeMembersCore {
			scopes = may
		}
		if slices.ContainsFunc(scopes, func(s db.Scope) bool { _, waits := pending[s]; return waits }) {
			rep.Incomplete = addScope(rep.Incomplete, s)
			continue
		}
		ok, err := e.replaceBase(ctx, chain, cp, scopes, rep)
		if err != nil && !unreadable(ctx, err) {
			return err
		}
		if !ok {
			rep.Incomplete = addScope(rep.Incomplete, s)
		}
	}
	return nil
}

// replaceBase rebuilds scopes in one transaction and reports whether it did.
// Otherwise nothing has changed, and the security warnings found are reported, also if
// the search ended at a file that cannot be read now. If a base would lose a change this
// device has, the next one is tried, as in revalidate.
func (e *Engine) replaceBase(ctx context.Context, chain []*acl.Version, cp *checkpoint.Checkpoint, scopes []db.Scope, rep *Report) (done bool, err error) {
	err = e.untilKept(func() error {
		done, err = e.replaceBaseOnce(ctx, chain, cp, scopes, rep)
		return err
	})
	return done, err
}

// replaceBaseOnce is one attempt of replaceBase.
func (e *Engine) replaceBaseOnce(ctx context.Context, chain []*acl.Version, cp *checkpoint.Checkpoint, scopes []db.Scope, rep *Report) (done bool, err error) {
	head := chain[len(chain)-1]
	bases := map[db.Scope]*base{}
	var starts []ScopeStart
	defer func() {
		if !done {
			rep.Starts = addStarts(rep.Starts, skippedStarts(starts))
		}
	}()
	for _, s := range scopes {
		b, st, err := e.chooseBase(ctx, chain, cp, s, head)
		if st != nil {
			starts = append(starts, *st)
		}
		if b == nil {
			return false, err
		}
		if b.stillDue && s == scopes[0] {
			return false, nil
		}
		if b.own, err = e.ownOps(ctx, chain, s); err != nil {
			return false, err
		}
		bases[s] = b
	}
	purges := 0
	err = e.inTx(ctx, func(tx *sql.Tx) (err error) {
		if ok, err := onHead(ctx, tx, head.Hash()); err != nil {
			return err
		} else if !ok {
			return errGapLost{scopes[0]}
		}
		purges, err = e.rebuildFromBases(ctx, tx, head, scopes, bases)
		return err
	})
	var short errGapLost
	if errors.As(err, &short) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	rep.ReadBack += purges
	rep.Rebuilt = append(rep.Rebuilt, scopes...)
	rep.Starts = addStarts(rep.Starts, starts)
	return true, nil
}

// addStarts adds more to starts. What an earlier search of the same sync found in a scope
// is not there twice: with members.core all scopes are looked through, and one that is due
// itself once more after that. If only one of the two names a replacement, that stays.
func addStarts(starts, more []ScopeStart) []ScopeStart {
	for _, st := range more {
		i := slices.IndexFunc(starts, func(old ScopeStart) bool {
			if old.Replacement == "" || st.Replacement == "" {
				old.Replacement = st.Replacement
			}
			return reflect.DeepEqual(old, st)
		})
		switch {
		case i < 0:
			starts = append(starts, st)
		case st.Replacement != "":
			starts[i] = st
		}
	}
	return starts
}

// rebuildFromBases rebuilds scopes in tx and notes the final erasures that do not
// count any more. It returns the number of own segments with one read back, or
// errClocksFellBack if an open base lacks a change this device has (ADR 0015, section 4).
func (e *Engine) rebuildFromBases(ctx context.Context, tx *sql.Tx, head *acl.Version, scopes []db.Scope, bases map[db.Scope]*base) (int, error) {
	held, err := e.readHeld(ctx, tx, scopes, bases)
	if err != nil {
		return 0, err
	}
	purges, err := readBackBasePurges(ctx, tx, scopes, bases)
	if err != nil {
		return 0, err
	}
	erased, err := erasedRows(ctx, tx, scopes)
	if err != nil {
		return 0, err
	}
	if err := e.rebuildScopes(ctx, tx, head, scopes, bases); err != nil {
		return 0, err
	}
	for _, h := range held {
		if err := h.check(ctx, tx); err != nil {
			return 0, err
		}
	}
	return purges, e.noteUndone(ctx, tx, head, erased, scopes)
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

// settleBases records in tx that the bases of scopes passed. Own snapshots from
// before may stem from an earlier base, so how far they vouch stays unknown. It does
// nothing if a lost version was stored since the check began (branches is the
// branchState from then): the bases stay due, and the next sync checks them with it.
func settleBases(ctx context.Context, tx *sql.Tx, scopes []db.Scope, branches string) error {
	if now, err := branchState(ctx, tx); err != nil || now != branches {
		return err
	}
	for _, s := range scopes {
		for _, q := range []string{
			`UPDATE sync_own_snapshots SET assumed = NULL WHERE scope = ?1 AND EXISTS (SELECT 1 FROM sync_scopes WHERE scope = ?1 AND base_due = 1)`,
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
