package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
)

// Own segments written on a branch of the ACL the root key decided against may
// be void for every other device (§8.3, ADR 0010 section 2). This file settles
// each own stream: it records which segments are void and puts their changes
// back into the outbox with their original HLC, so that flush sends them again
// under the selected chain. Files and sequence numbers stay as they are.
//
// A stream is settled while sync_streams.own_checked is 1. Leaving a branch, a
// restore and migration 53 reset it, so the check also runs for a branch left
// long ago, whether that was recorded or not.
//
// Changes with a clock epoch the selected chain does not give them, in the
// history or still waiting in the outbox, get the right one in the transaction
// that rebuilds their scope (settleEpochs). So does a scope with a final erasure
// in a void segment, if this device was no admin at some time since it was confirmed,
// its history lacks the erasure or it was noted before: it is undone and never sent
// (undonepurge.go). The same goes for one that waits in the outbox, if it was noted
// before or its confirmation is spent in the same way (unsentpurge.go), and for a
// change with values such an erasure took.
//
// Not settled yet, and left exactly as they were (their changes stay in the
// local data and the history, new changes are sent once the data of the scope
// was checked (unchecked), no snapshot is written of a state with void changes):
// a stream with a segment that cannot be read or names a version above the head,
// or with a void one whose changes the history lacks and that does not open,
// also not with a key of a lost branch (ownsegment.go, Report.MissingKeys).

// unsettledOwn returns the readable scopes whose own stream has segments and is
// not settled.
func (e *Engine) unsettledOwn(ctx context.Context, head *acl.Version) ([]db.Scope, error) {
	rows, err := e.DB.QueryContext(ctx, `SELECT scope FROM sync_streams WHERE device_id = ? AND seq > 0 AND own_checked = 0`, e.self())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	may := readable(head, e.self())
	var out []db.Scope
	for rows.Next() {
		var s db.Scope
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		if slices.Contains(may, s) {
			out = append(out, s)
		}
	}
	return sortedScopes(out), rows.Err()
}

// branchCheck is what revalidate found about the data applied on branches of
// the ACL this device left.
type branchCheck struct {
	// known is set once the check is done, also if the rebuild then fails.
	known bool
	// due are the hashes of the versions left that it covered.
	due []string
	// open are the scopes that have to be rebuilt for it. The others are fine.
	open []db.Scope
	// rebuild are all scopes to rebuild, also after a revocation, until that
	// succeeded.
	rebuild []db.Scope
}

// unchecked returns the readable scopes that may still hold data from a branch
// of the ACL this device left that does not count: those revalidate could not
// rebuild, and all of them while it has not covered every version left. Nothing
// is written there. It does not matter whether this device has an own segment
// in the scope: its new changes may build on such data too. A rebuild that
// waits because of a revocation alone holds nothing back.
func (e *Engine) unchecked(ctx context.Context, chain []*acl.Version) ([]db.Scope, error) {
	may := readable(chain[len(chain)-1], e.self())
	lost, err := e.lostBranches(ctx, chain)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(lost.due, func(h string) bool { return !slices.Contains(e.branches.due, h) }) {
		return may, nil
	}
	pending, err := e.pendingRebuilds(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(may, func(s db.Scope) bool {
		return !pending[s].unchecked && (len(lost.due) == 0 || !slices.Contains(e.branches.open, s))
	}), nil
}

// settleOwn settles the own streams that are not, except in scopes that wait
// for a rebuild. held is the result of unchecked, and settled reports whether
// it settled any. epochs are the scopes that settleEpochs has to look at.
func (e *Engine) settleOwn(ctx context.Context, chain []*acl.Version) (held, epochs []db.Scope, settled bool, err error) {
	if held, err = e.unchecked(ctx, chain); err != nil {
		return nil, nil, false, err
	}
	head := chain[len(chain)-1]
	open, err := e.unsettledOwn(ctx, head)
	if err != nil {
		return nil, nil, false, err
	}
	waits, err := e.waitingScopes(ctx, held)
	if err != nil {
		return nil, nil, false, err
	}
	outbox, err := readMarkedOutbox(ctx, e.DB, chain, e.self())
	if err != nil {
		return nil, nil, false, err
	}
	for _, s := range readable(head, e.self()) {
		// A purge that does not count after a revocation may still have erased
		// values, which would then go into the outbox without them.
		if slices.Contains(waits, s) {
			continue
		}
		other := false
		if slices.Contains(open, s) {
			var done bool
			if done, other, err = e.settleScope(ctx, chain, s); err != nil {
				return nil, nil, false, err
			}
			settled = settled || done
			if !done && !other {
				// The changes in the outbox wait too: with a lower clock epoch
				// they would lose here to older ones that cannot be settled.
				continue
			}
		}
		if other || slices.ContainsFunc(outbox, func(en outboxEntry) bool {
			return en.scope == s && en.taken != replica.OutboxEmpty && (en.spent || en.erased || outboxEpoch(chain, e.self(), en) != en.clockEpoch)
		}) {
			epochs = append(epochs, s)
		}
	}
	return held, epochs, settled, nil
}

// waitingScopes returns the scopes that wait for a rebuild, and those held.
func (e *Engine) waitingScopes(ctx context.Context, held []db.Scope) ([]db.Scope, error) {
	pending, err := e.pendingRebuilds(ctx)
	if err != nil {
		return nil, err
	}
	return slices.AppendSeq(slices.Concat(held, e.branches.rebuild), maps.Keys(pending)), nil
}

// errNothingSettled rolls the transaction of settleTogether back when it could
// settle none of its scopes: then nothing has to be rebuilt.
var errNothingSettled = errors.New("engine: nothing settled")

// settleEpochs gives this device's own changes in scopes the clock epoch of the
// selected chain (ADR 0010, section 2): those in the history, those of void
// segments on their way back into the outbox, and those that wait there. The
// field clocks still hold the one of the lost branch, with which an old change
// may have beaten a later one of somebody else. It also undoes this device's
// final erasures that do not count and that it may not send again, and those it
// never sent and must not send any more (unsentpurge.go): the values
// they erased are back only after a rebuild. The scopes are therefore
// rebuilt in the same transaction, all readable ones together if members.core
// is among them, and each one on its own otherwise. It reports whether it
// rebuilt any. Without a base, or after an error, nothing changes for the scopes
// of that transaction. Those that still need the rebuild are reported
// incomplete, so that no snapshot is written of their state, and the next sync
// tries again.
func (e *Engine) settleEpochs(ctx context.Context, chain []*acl.Version, cp *checkpoint.Checkpoint, scopes []db.Scope, rep *Report) (rebuilt bool, err error) {
	size := 1
	if slices.Contains(scopes, db.ScopeMembersCore) {
		size = len(scopes)
	}
	for group := range slices.Chunk(scopes, size) {
		done, failed := e.settleTogether(ctx, chain, cp, group, rep)
		err = errors.Join(err, failed)
		rebuilt = rebuilt || len(done) > 0
		for _, s := range group {
			if !slices.Contains(done, s) {
				rep.Incomplete = addScope(rep.Incomplete, s)
			}
		}
		if ctx.Err() != nil {
			break
		}
	}
	return rebuilt, err
}

// settleTogether does the work of settleEpochs for scopes in one transaction. It
// returns those whose changes have the right clock epochs now; if there are
// none, nothing has changed.
//
// It takes the values the person erased out of waiting changes that must not be sent with
// them (dropErased).
//
// It also undoes the erasures that must not be sent any more (undoSpent), in the
// scopes where the values they took from the history can be read back. In the
// others everything else is done, the erasure stays applied as before, and the
// scope is reported incomplete.
//
// Like any other rebuild it must not lose a change of another device (rebuildloss.go). If a base
// would, the next one is tried, and without one nothing changes: those changes of this device
// wait for a file or a better snapshot. What it has itself is not checked that way, as settling
// takes some of that back on purpose.
func (e *Engine) settleTogether(ctx context.Context, chain []*acl.Version, cp *checkpoint.Checkpoint, scopes []db.Scope, rep *Report) (done []db.Scope, err error) {
	err = e.untilKept(func() error {
		done, err = e.settleTogetherOnce(ctx, chain, cp, scopes, rep)
		return err
	})
	return done, err
}

// settleTogetherOnce is one attempt of settleTogether.
func (e *Engine) settleTogetherOnce(ctx context.Context, chain []*acl.Version, cp *checkpoint.Checkpoint, scopes []db.Scope, rep *Report) ([]db.Scope, error) {
	head := chain[len(chain)-1]
	all := scopes
	if slices.Contains(scopes, db.ScopeMembersCore) {
		all = readable(head, e.self())
	}
	waits, err := e.waitingScopes(ctx, nil)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(all, func(s db.Scope) bool { return slices.Contains(waits, s) }) {
		return nil, nil
	}
	bases := map[db.Scope]*base{}
	var starts []ScopeStart
	for _, s := range all {
		b, st, err := e.chooseBase(ctx, chain, cp, s, head)
		if err != nil {
			return nil, err
		}
		if b == nil {
			if st != nil {
				rep.Starts = append(rep.Starts, *st)
			}
			return nil, nil
		}
		if st != nil {
			starts = append(starts, *st)
		}
		if b.own, err = e.ownOps(ctx, chain, s); err != nil {
			return nil, err
		}
		bases[s] = b
	}
	open, err := e.unsettledOwn(ctx, head)
	if err != nil {
		return nil, err
	}
	own := map[db.Scope]*ownStream{}
	for _, s := range scopes {
		if !slices.Contains(open, s) {
			continue
		}
		if own[s], err = e.checkOwn(ctx, chain, s); err != nil {
			return nil, err
		}
		if own[s] == nil || !own[s].undoesPurge() {
			continue
		}
		// Without the values the erasure took from the history, they would be
		// lost: here in the rebuild, and for the others in what is sent again.
		missing, err := e.ownErasedMissing(ctx, s, bases[s].own)
		if err != nil {
			return nil, err
		}
		if missing {
			own[s] = nil
		}
	}
	outbox, err := readMarkedOutbox(ctx, e.DB, chain, e.self())
	if err != nil {
		return nil, err
	}
	undoable := map[db.Scope]bool{}
	for _, s := range scopes {
		if !hasSpent(outbox, s) {
			continue
		}
		missing, err := e.ownErasedMissing(ctx, s, bases[s].own)
		if err != nil {
			return nil, err
		}
		if !missing {
			// Whether the values come back depends on whether it was sent.
			if missing, err = e.unreadOwn(ctx, s, bases[s].own); err != nil {
				return nil, err
			}
		}
		undoable[s] = !missing
	}
	var done, left []db.Scope
	purges := 0
	err = e.inTx(ctx, func(tx *sql.Tx) (err error) {
		if ok, err := onHead(ctx, tx, head.Hash()); err != nil {
			return err
		} else if !ok {
			return errNothingSettled
		}
		held, err := e.readHeld(ctx, tx, all, bases, true)
		if err != nil {
			return err
		}
		if purges, err = readBackBasePurges(ctx, tx, all, bases); err != nil {
			return err
		}
		changed := false
		for _, s := range scopes {
			if slices.Contains(open, s) {
				if own[s] == nil {
					continue
				}
				if ok, err := e.settleIn(ctx, tx, chain, s, own[s], true); err != nil {
					return err
				} else if !ok {
					continue
				}
				changed = true
			}
			moved, err := e.moveOutbox(ctx, tx, chain, s)
			if err != nil {
				return err
			}
			changed = changed || moved
			outbox, err := readMarkedOutbox(ctx, tx, chain, e.self())
			if err != nil {
				return err
			}
			dropped, err := dropErased(ctx, tx, outbox, s, e.self())
			if err != nil {
				return err
			}
			changed = changed || dropped
			switch {
			case !hasSpent(outbox, s):
			case undoable[s]:
				if err := undoSpent(ctx, tx, outbox, s, bases[s].own); err != nil {
					return err
				}
				changed = true
			default:
				left = append(left, s)
			}
			done = append(done, s)
		}
		if !changed {
			return errNothingSettled
		}
		if err := e.rebuildScopes(ctx, tx, head, all, bases); err != nil {
			return err
		}
		return checkHeld(ctx, tx, held)
	})
	var short errGapLost
	switch {
	case errors.Is(err, errNothingSettled):
		return nil, nil
	case errors.As(err, &short):
		rep.Starts = append(rep.Starts, ScopeStart{Scope: short.scope, Reason: StartRebuildBehind})
		return nil, nil
	case err != nil:
		return nil, err
	}
	for _, s := range all {
		rep.Rebuilt = addScope(rep.Rebuilt, s)
	}
	for _, s := range left {
		rep.Incomplete = addScope(rep.Incomplete, s)
	}
	rep.Starts = append(rep.Starts, starts...)
	for _, o := range own {
		if o != nil {
			purges += o.read
		}
	}
	rep.ReadBack += purges
	return done, nil
}

// moveOutbox gives the changes of scope s in the outbox the clock epoch
// outboxEpoch says, and reports whether one of them had another.
func (e *Engine) moveOutbox(ctx context.Context, tx *sql.Tx, chain []*acl.Version, s db.Scope) (bool, error) {
	entries, err := readMarkedOutbox(ctx, tx, chain, e.self())
	if err != nil {
		return false, err
	}
	moved := false
	for _, en := range entries {
		epoch := outboxEpoch(chain, e.self(), en)
		if en.scope != s || epoch == en.clockEpoch {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sync_outbox SET clock_epoch = ? WHERE seq = ?`, epoch, en.id); err != nil {
			return false, err
		}
		moved = true
	}
	return moved, nil
}

// ownFiles is what settleScope read from the files of an own stream.
type ownFiles struct {
	// written are the ops of void segments, by HLC, as far as this device has a
	// key for them (openOwn). The history may lack values a purge erased
	// that does not count any more. Of a change in several segments it is the
	// copy with the most columns, and of equal ones the first.
	written map[string]writtenOp
	// lacking are the void segments of which the history holds nothing, by seq,
	// also those that do not open.
	lacking map[uint64]ownContent
	// waiting are the void segments whose changes the history holds and that do
	// not open now, but maybe later: the key of an epoch the chain uses is
	// missing.
	waiting map[uint64]bool
	// sent are the ops in segments that count and that the history lacks after
	// a restore.
	sent sentColumns
	// purges are those of these segments that hold a final erasure (countingPurge).
	// They are read back before takeBack, in the same transaction.
	purges []*checked
	// whole is the last segment up to which the history lacks none that counts, once
	// purges are read back.
	whole uint64
	// named is what the headers of the void segments name, by seq.
	named map[uint64]segmentNames
	// confirmed are the confirmations of the final erasures in void segments, by HLC.
	// checkOwn sets it.
	confirmed map[string]confirmation
}

// sentColumns are the columns of changes, by HLC. A segment may hold only the
// rest a final erasure had left of a change, so its HLC alone does not tell that
// the others have all of it.
type sentColumns map[string]map[string]bool

func (c sentColumns) add(o op.Op) {
	if c[o.HLC] == nil {
		c[o.HLC] = map[string]bool{}
	}
	for col := range o.Set {
		c[o.HLC][col] = true
	}
}

// holds reports whether c has all columns of o. One without columns is there if
// its HLC is.
func (c sentColumns) holds(o op.Op) bool {
	cols, ok := c[o.HLC]
	for col := range o.Set {
		ok = ok && cols[col]
	}
	return ok
}

// writtenOp is an op as the own segment seq holds it.
type writtenOp struct {
	op.Op
	seq uint64
}

// ownStream is an own stream that is not settled yet, as far as its files show
// it: all segments up to pos could be checked, and none is refused.
type ownStream struct {
	pos    position
	epochs map[uint64]uint64 // ownEpochs
	purges map[uint64]bool   // ownEpochs
	check  streamCheck
	files  ownFiles
	// readable: files holds all that takeBack needs.
	readable bool
	// erased: fileOnlyApplied, or notedInHistory.
	erased bool
	// loses: takeBack returned errLosesColumns.
	loses bool
	// read is the number of segments settleIn read back (ownFiles.purges).
	read int
}

// checkOwn checks the own stream of scope s, and returns nil if that is not
// possible now or one of its segments is refused.
func (e *Engine) checkOwn(ctx context.Context, chain []*acl.Version, s db.Scope) (*ownStream, error) {
	pos, err := e.position(ctx, e.self(), s)
	if err != nil {
		return nil, err
	}
	o := &ownStream{pos: pos}
	if o.epochs, o.purges, err = e.ownEpochs(ctx, s); err != nil {
		return nil, err
	}
	o.check, err = e.checkStream(ctx, chain, s, e.self(), pos.seq, pos.hash, 0, o.epochs)
	if err != nil || !o.check.known || o.check.invalid > 0 {
		return nil, err
	}
	o.files, o.readable, err = e.ownFiles(ctx, chain, s, pos, o.epochs, len(o.check.voids) > 0)
	if err != nil {
		return nil, err
	}
	if len(o.files.lacking) > 0 || len(o.files.purges) > 0 {
		// Changes are only applied to a scope with a starting state (readBack).
		base, err := e.hasBase(ctx, s)
		if err != nil {
			return nil, err
		}
		if !base {
			o.readable, o.files.purges = false, nil
		}
	}
	if o.readable && slices.ContainsFunc(o.check.voids, func(v voidSegment) bool { return o.purges[v.seq] }) {
		if o.files.confirmed, err = e.confirmations(ctx, chain, s, o.check.voids, o.files); err != nil {
			return nil, err
		}
	}
	if o.readable && len(o.files.lacking) > 0 {
		if o.erased, err = e.fileOnlyApplied(ctx, s, o.files); err != nil {
			return nil, err
		}
	}
	if !o.erased {
		o.erased, err = e.notedInHistory(ctx, s, o.check.voids)
	}
	return o, err
}

// notedInHistory reports whether the history holds a final erasure of a void segment
// that was noted before: a backup brought it back. takeBack does not send it again,
// also on an admin device, so it has to be undone here.
func (e *Engine) notedInHistory(ctx context.Context, s db.Scope, voids []voidSegment) (bool, error) {
	for _, v := range voids {
		var found bool
		err := e.DB.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM sync_history h JOIN sync_undone_purges u ON u.tbl = h.tbl AND u.pk = h.pk AND u.own = 1 AND u.hlc IN ('', h.hlc)
			 WHERE h.device_id = ? AND h.scope = ? AND h.seq = ? AND CASE WHEN json_valid(h.op) THEN json_extract(h.op, '$.purge') IS NOT NULL END)`,
			e.self(), s, v.seq).Scan(&found)
		if err != nil || found {
			return found, err
		}
	}
	return false, nil
}

// fileOnlyApplied reports whether the local data still has a final erasure
// applied, or waiting for its row, that only a void segment holds. takeBack does
// not send it again, so it has to be undone here too. The history can lack it
// while the data has it: settling removed it there for a copy in a segment that
// counted then, and that one was not read back before the next change of branch.
// Or a backup from before it was sent has it in the outbox. That changes nothing
// if it was noted since, as it must not go out from there either.
func (e *Engine) fileOnlyApplied(ctx context.Context, s db.Scope, files ownFiles) (bool, error) {
	for seq, c := range files.lacking {
		for _, o := range c.ops {
			if o.Purge == nil || files.sent.holds(o) {
				continue
			}
			var found bool
			err := e.DB.QueryRowContext(ctx,
				`SELECT (EXISTS (SELECT 1 FROM sync_field_clock WHERE tbl = ?1 AND pk = ?2 AND purged = 1 AND hlc = ?3 AND device_id = ?4)
				     OR EXISTS (SELECT 1 FROM sync_pending WHERE scope = ?5 AND hlc = ?3 AND device_id = ?4))
				   AND NOT EXISTS (SELECT 1 FROM sync_history WHERE scope = ?5 AND hlc = ?3 AND device_id = ?4)
				   AND (NOT EXISTS (SELECT 1 FROM sync_outbox WHERE scope = ?5 AND hlc = ?3)
				     OR EXISTS (SELECT 1 FROM sync_undone_purges WHERE tbl = ?1 AND pk = ?2 AND hlc = ?3 AND own = 1))
				   AND EXISTS (SELECT 1 FROM sync_streams WHERE device_id = ?4 AND scope = ?5 AND settled_seq < ?6)`,
				o.T, op.EncodePK(o.PK), o.HLC, e.self(), s, seq).Scan(&found)
			if err != nil || found {
				return found, err
			}
		}
	}
	return false, nil
}

// needsEpochs reports whether a change of the stream has another clock epoch in
// the history than the selected chain gives it.
func (o *ownStream) needsEpochs(chain []*acl.Version, self string, s db.Scope) bool {
	return len(o.check.stale) > 0 || slices.ContainsFunc(o.check.voids, func(v voidSegment) bool {
		c, ok := o.epochs[v.seq]
		return ok && (sendEpoch(chain, self, s, c, false) != c || (o.purges[v.seq] && sendEpoch(chain, self, s, c, true) != c))
	})
}

// undoesPurge reports whether a void segment of the stream holds a final erasure
// that this device had applied and does not send again (takeBack).
func (o *ownStream) undoesPurge() bool {
	for _, c := range o.files.confirmed {
		if c.spent {
			return true
		}
	}
	return o.erased
}

// needsRebuild reports whether the stream can be settled only together with a
// rebuild of its scope.
func (o *ownStream) needsRebuild(chain []*acl.Version, self string, s db.Scope) bool {
	return o.loses || o.needsEpochs(chain, self, s) || o.undoesPurge()
}

// errLosesColumns: takeBack leaves out columns of a change the local data may
// still have, so the scope has to be rebuilt with it.
var errLosesColumns = errors.New("engine: a change loses columns")

// settleScope settles the own stream of scope s, if all of it can be checked
// and every change of its void segments can be sent as it is. It reports
// whether it did, or else whether only the missing rebuild of the scope is
// in the way (settleEpochs). All of it happens in one transaction, so an
// interruption repeats it from the same files.
func (e *Engine) settleScope(ctx context.Context, chain []*acl.Version, s db.Scope) (done, epochs bool, err error) {
	o, err := e.checkOwn(ctx, chain, s)
	if err != nil || o == nil {
		return false, false, err
	}
	err = e.inTx(ctx, func(tx *sql.Tx) error {
		done, err = e.settleIn(ctx, tx, chain, s, o, false)
		return err
	})
	if err != nil {
		return false, false, err
	}
	e.settleRead += o.read
	return done, !done && o.readable && o.needsRebuild(chain, e.self(), s), nil
}

// settleIn settles the own stream o of scope s in tx and reports whether it
// did. A stream that needs a rebuild (needsRebuild) is settled only with rebuild
// set: the caller then rebuilds the scope in tx too.
func (e *Engine) settleIn(ctx context.Context, tx *sql.Tx, chain []*acl.Version, s db.Scope, o *ownStream, rebuild bool) (bool, error) {
	self := e.self()
	covered, err := json.Marshal(append([]string{}, e.branches.due...))
	if err != nil {
		return false, err
	}
	// Not if a refresh changed the ACL meanwhile, or made the device leave
	// another branch than revalidate covered.
	if ok, err := onHead(ctx, tx, chain[len(chain)-1].Hash()); err != nil || !ok {
		return false, err
	}
	var before uint64
	err = tx.QueryRowContext(ctx,
		`SELECT settled_seq FROM sync_streams WHERE device_id = ? AND scope = ? AND seq = ? AND hash = ? AND own_checked = 0
		   AND NOT EXISTS (SELECT 1 FROM sync_acl_branches WHERE recheck = 'due' AND hash NOT IN (SELECT hash FROM sync_acl)
		     AND hash NOT IN (SELECT value FROM json_each(?)))`, self, s, o.pos.seq, o.pos.hash, string(covered)).Scan(&before)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Also if the stream cannot be settled yet: the outbox of a backup may hold changes
	// the erasure takes values from.
	if o.read, err = readBackPurges(ctx, tx, s, o.files.purges); err != nil {
		return false, err
	}
	settled := o.readable && (rebuild || !o.needsRebuild(chain, self, s))
	if settled && len(o.check.voids) > 0 {
		settled, err = e.takeBack(ctx, tx, chain, s, o.check.voids, o.files, before, rebuild)
		if o.loses = errors.Is(err, errLosesColumns); err != nil && !o.loses {
			return false, err
		}
	}
	// Which ones are void is recorded in any case: the last one that counts
	// goes into floors, and the status lists them.
	if err := e.saveOwnVoids(ctx, tx, s, o.check.voids); err != nil || !settled {
		return false, err
	}
	for seq, epoch := range o.check.stale {
		if _, err := tx.ExecContext(ctx, `UPDATE sync_history SET clock_epoch = ? WHERE device_id = ? AND scope = ? AND seq = ?`,
			epoch, self, s, seq); err != nil {
			return false, err
		}
	}
	// Lowered too: a segment that was void when it was settled may count now, and
	// the history then lacks it and the void copy sent since. Should both be void
	// after the next change of branch, their changes have to be read again. Once
	// the first is read back, raiseSettled raises it.
	if _, err := tx.ExecContext(ctx, `UPDATE sync_streams SET own_checked = 1, settled_seq = ? WHERE device_id = ? AND scope = ?`,
		o.files.whole, self, s); err != nil {
		return false, err
	}
	// Decided now (takeBack).
	if _, err := tx.ExecContext(ctx, `UPDATE sync_history SET read_early = 0 WHERE device_id = ? AND scope = ? AND read_early = 1`, self, s); err != nil {
		return false, err
	}
	return true, nil
}

// ownEpochs returns the clock epochs of this device's changes in the history of
// scope s, by the seq of their segment, and the seqs that hold a final erasure.
func (e *Engine) ownEpochs(ctx context.Context, s db.Scope) (map[uint64]uint64, map[uint64]bool, error) {
	rows, err := e.DB.QueryContext(ctx,
		`SELECT seq, clock_epoch, MAX(CASE WHEN json_valid(op) THEN json_extract(op, '$.purge') IS NOT NULL ELSE 0 END)
		 FROM sync_history WHERE device_id = ? AND scope = ? GROUP BY seq, clock_epoch`, e.self(), s)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	epochs, purges := map[uint64]uint64{}, map[uint64]bool{}
	for rows.Next() {
		var seq, epoch uint64
		var purge bool
		if err := rows.Scan(&seq, &epoch, &purge); err != nil {
			return nil, nil, err
		}
		epochs[seq] = epoch
		if purge {
			purges[seq] = true
		}
	}
	return epochs, purges, rows.Err()
}

// ownFiles reads the own segments of scope s that takeBack needs, after
// checkStream found all of them up to pos readable. held are the seqs the
// history holds. Without voids there is nothing to take back, and it only looks for
// purges. It returns false if a file it needs has gone meanwhile.
func (e *Engine) ownFiles(ctx context.Context, chain []*acl.Version, s db.Scope, pos position, held map[uint64]uint64, voids bool) (ownFiles, bool, error) {
	out := ownFiles{written: map[string]writtenOp{}, lacking: map[uint64]ownContent{}, waiting: map[uint64]bool{},
		sent: sentColumns{}, whole: pos.seq, named: map[uint64]segmentNames{}}
	hash := pos.hash
	for seq := pos.seq; seq > 0; seq-- {
		ref := segmentRef{e.self(), s, seq, hash}
		c, ok, err := e.checkSegment(ctx, chain, ref)
		if err != nil || !ok {
			return out, false, err
		}
		hash = c.prev
		_, have := held[seq]
		if c.valid && have {
			continue
		}
		whole := out.whole
		if c.valid {
			out.whole = seq - 1
		}
		if !voids && !c.named.purge {
			continue
		}
		// The verdict may be an earlier one (checkSegment), and the file gone.
		raw, err := e.ownSegment(ctx, ref)
		if err != nil || raw == nil {
			return out, false, err
		}
		own, err := e.openOwn(ctx, chain, s, raw)
		if err != nil || (c.valid && !own.opened) {
			return out, false, err
		}
		if c.valid {
			p, err := e.countingPurge(ctx, chain, s, seq, c.prev, raw, own.ops)
			if err != nil {
				return out, false, err
			}
			if p != nil {
				out.purges, out.whole = append(out.purges, p), whole
			}
		} else {
			out.named[seq] = own.segmentNames
		}
		// Whether a void one that does not open stops the stream depends on what
		// the history lacks (takeBack).
		switch {
		case c.valid:
		case !have:
			out.lacking[seq] = own
		case !own.final:
			out.waiting[seq] = true
		}
		for _, o := range own.ops {
			if c.valid {
				out.sent.add(o)
			} else {
				// From the last segment to the first.
				if w, ok := out.written[o.HLC]; !ok || len(o.Set) >= len(w.Set) {
					out.written[o.HLC] = writtenOp{o, seq}
				}
			}
		}
	}
	return out, true, nil
}

// takeBack moves the changes of the void segments voids of the own stream of
// scope s from the history back into the outbox in tx, with their original HLC
// and the clock epoch of sendEpoch: every other device then gives them the same
// place in the order as this one. If that is another one than before, the
// caller rebuilds the scope. A change that is in a segment that counts, or waits
// in the outbox already, is only removed from the history. That takes all of its
// columns, as such a copy may hold only the rest a purge had left. Otherwise the
// whole change goes back, in place of an entry that waits with less of it. An entry
// with nothing left (replica.OutboxEmpty) does not wait. Of a change in several
// void segments the copy with the most columns goes back. before is settled_seq.
//
// A change goes back as its segment holds it, without the columns of a purge that
// is applied here (replica.DropPurged), also of an own one the history lacked until
// now (ownFiles.purges): with erased values it would overwrite what the others have
// if they never get that purge, or if it stops counting. The entry stays also with no
// column left, so that a rebuild without the purge can complete it (completeOutbox).
//
// If the history lacks the changes of a void segment (after a restore), they are
// taken from the segment and applied here as well. If that one does not open,
// nothing changes, and a key it needs goes into Report.MissingKeys. If the
// history holds the changes, a segment that does not open stops nothing. While
// its key may still come, the entry names it: only it has all of a change that a
// purge reduces later.
//
// A final erasure whose confirmation is spent (confirmations) is removed as well, and
// recorded (recordOwnUndone). One that is sent again takes its confirmation along into
// the outbox. Never sent again is also one the history lacks, on an admin device too:
// it may have been only noted before, and settled_seq is lower again while a
// segment that counts is not read back (settleIn). Whoever can write to the
// folder can prolong that, so it is never sent without a new confirmation. Nor is
// one that is noted and that a backup brought back, in the history or in the outbox.
// Nothing of it is applied here. If it had been (undoesPurge), the rebuild the
// caller does brings the erased values back and completes the changes of the row.
// Those of a change that was not sent before the erasure are lost.
//
// Of a change with values the person erased before it was sent (sync_erased_changes)
// only the rest goes back, whatever holds more of it, and as one that was never sent.
// If more than the rest was there, the values are lost here too, which takes a rebuild:
// without rebuild set it changes nothing and returns errLosesColumns. The same holds
// after a restore for each change of which only the rest is known to be sent, if all
// that is noted of an own erasure of its row is from before migration 61.
//
// It returns false and changes nothing if one of the changes is missing or
// cannot be sent like that.
func (e *Engine) takeBack(ctx context.Context, tx *sql.Tx, chain []*acl.Version, s db.Scope, voids []voidSegment, files ownFiles, before uint64, rebuild bool) (bool, error) {
	self := e.self()
	seqs := make([]uint64, 0, len(voids))
	missing := map[uint64]bool{}
	for _, v := range voids {
		seqs = append(seqs, v.seq)
		missing[v.seq] = v.seq > before
	}
	list, err := json.Marshal(seqs)
	if err != nil {
		return false, err
	}
	const inVoids = ` FROM sync_history AS h WHERE device_id = ? AND scope = ? AND seq IN (SELECT value FROM json_each(?))`
	rows, err := tx.QueryContext(ctx, `SELECT seq, clock_epoch, op, `+purgeWaits+inVoids+` ORDER BY id`, self, s, string(list))
	if err != nil {
		return false, err
	}
	type change struct {
		epoch  uint64
		op     op.Op
		erased bool // by a purge that still waits
		state  int  // replica.OutboxTakenBack and so on
		seq    uint64
		from   uint64
		// fileOnly: the history lacks it, only the void segment holds it.
		fileOnly bool
		// reduced: it lost columns to a purge that is applied or waits here.
		reduced bool
	}
	var back []change
	for rows.Next() {
		var ch change
		var raw string
		if err := rows.Scan(&ch.seq, &ch.epoch, &raw, &ch.erased); err != nil {
			rows.Close()
			return false, err
		}
		if ch.op, err = decodeOp(raw); err != nil {
			rows.Close()
			return false, err
		}
		delete(missing, ch.seq)
		back = append(back, ch)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	complete := true
	for _, seq := range slices.Sorted(maps.Keys(missing)) {
		if !missing[seq] {
			continue
		}
		c := files.lacking[seq]
		if !c.opened {
			if k := (club.KeyRef{Scope: s, Epoch: c.epoch}); c.noKey && !slices.Contains(e.missingKeys, k) {
				e.missingKeys = append(e.missingKeys, k)
			}
			complete = false
			continue
		}
		for _, o := range c.ops {
			ch := change{seq: seq, epoch: c.clockEpoch, op: o, fileOnly: true}
			if err := tx.QueryRowContext(ctx, `SELECT `+purgeWaits+` FROM (SELECT ? AS scope, ? AS tbl, ? AS pk) h`,
				s, o.T, op.EncodePK(o.PK)).Scan(&ch.erased); err != nil {
				return false, err
			}
			back = append(back, ch)
		}
	}
	if !complete {
		return false, nil
	}

	// One copy of each change: the first of those with the most columns.
	at := map[string]int{}
	most := back[:0]
	for _, ch := range back {
		if i, ok := at[ch.op.HLC]; !ok {
			at[ch.op.HLC] = len(most)
			most = append(most, ch)
		} else if len(ch.op.Set) > len(most[i].op.Set) {
			most[i] = ch
		}
	}
	back = most

	// An entry with nothing left holds nothing that waits: what a purge left of
	// the change was sent, and goes back into it if that segment is void too.
	entries, err := readOutbox(ctx, tx)
	if err != nil {
		return false, err
	}
	notes, err := readOwnNotes(ctx, tx)
	if err != nil {
		return false, err
	}
	waits := map[string]outboxEntry{}
	known := sentColumns{}
	for _, en := range entries {
		if en.scope != s {
			continue
		}
		waits[en.op.HLC] = en
		// An erasure noted before is not sent from the outbox either.
		if en.taken != replica.OutboxEmpty && (en.op.Purge == nil || !notes.names(en.op)) {
			known.add(en.op)
		}
	}
	hlcs, err := json.Marshal(slices.Collect(maps.Keys(at)))
	if err != nil {
		return false, err
	}
	rows, err = tx.QueryContext(ctx,
		`SELECT read_early, op FROM sync_history WHERE device_id = ?2 AND scope = ?1 AND seq NOT IN (SELECT value FROM json_each(?3))
		   AND hlc IN (SELECT value FROM json_each(?4))`, s, self, string(list), string(hlcs))
	if err != nil {
		return false, err
	}
	// By HLC, the changes in a segment that counts: the history had that one all the
	// time, or it was read back since a restore (readBackPurges).
	inHistory, readEarly := map[string]bool{}, map[string]bool{}
	for rows.Next() {
		var early bool
		var raw string
		if err := rows.Scan(&early, &raw); err != nil {
			rows.Close()
			return false, err
		}
		o, err := decodeOp(raw)
		if err != nil {
			rows.Close()
			return false, err
		}
		known.add(o)
		if early {
			readEarly[o.HLC] = true
		} else {
			inHistory[o.HLC] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	for hlc, cols := range files.sent {
		if known[hlc] == nil {
			known[hlc] = map[string]bool{}
		}
		maps.Copy(known[hlc], cols)
	}

	erased, err := readErasedChanges(ctx, tx)
	if err != nil {
		return false, err
	}

	var undone []op.Op // final erasures this device does not send
	send := back[:0]
	for _, ch := range back {
		if known.holds(ch.op) {
			continue
		}
		only := erased.names(ch.op) // only the rest is sent
		if only {
			lost, err := replica.DropErased(ctx, tx, &ch.op)
			if err != nil {
				return false, err
			}
			if lost && !rebuild {
				return false, errLosesColumns
			}
			if len(ch.op.Set) == 0 || known.holds(ch.op) {
				continue
			}
		}
		// The history lacks the change, or lacked the segment with its rest: after a
		// restore it may be from before undoSpent let only the rest out.
		_, rest := known[ch.op.HLC]
		_, sent := files.sent[ch.op.HLC]
		if !only && ((rest && ch.fileOnly) || ((sent || readEarly[ch.op.HLC]) && !inHistory[ch.op.HLC])) {
			own, err := undoneOwn(ctx, tx, ch.op)
			if err != nil {
				return false, err
			}
			if own && !rebuild {
				return false, errLosesColumns
			}
			if own {
				continue
			}
		}
		if ch.op.Purge != nil {
			confirmed, ok := files.confirmed[ch.op.HLC]
			if !ok && !ch.fileOnly {
				return false, nil // the history changed since checkOwn
			}
			if ch.fileOnly || confirmed.spent || notes.covers(ch.op) {
				undone = append(undone, ch.op)
				continue
			}
		}
		// If no key will open its segment, only the history held it: then it is
		// like a change that was never sent.
		waiting := files.waiting[ch.seq] && !only
		o, taken := files.written[ch.op.HLC]
		if taken = taken && !only && sameRow(ch.op, o.Op) && (!waiting || len(o.Set) >= len(ch.op.Set)); taken {
			ch.op.Set, ch.from = maps.Clone(o.Set), o.seq
		} else if waiting {
			taken, ch.from = true, ch.seq
		}
		ch.epoch = sendEpoch(chain, self, s, ch.epoch, ch.op.Purge != nil)
		dropped, err := replica.DropPurged(ctx, tx, &ch.op, ch.erased)
		if err != nil {
			return false, err
		}
		ch.reduced = dropped
		if old, ok := waits[ch.op.HLC]; ok && old.taken >= replica.OutboxReduced && !only {
			// Only the segment the entry names is known to hold all of the
			// change. From another one it is the rest, and a rebuild decides
			// (completeOutbox). An OutboxTakenBack entry has all its segment
			// holds and still lacks columns: the one of this copy holds more.
			dropped = dropped || !taken || ch.from != old.from
			taken, ch.from = true, old.from
		}
		ch.state = replica.TakenBackState(taken, dropped, &ch.op)
		if dropped && len(ch.op.Set) == 0 {
			send = append(send, ch)
			continue
		}
		// Every other device would stop the stream at an invalid one.
		if err := replica.Validate(ctx, tx, segment.SchemaVersion, s, &ch.op); err != nil {
			if errors.Is(err, replica.ErrInvalidOp) {
				err = nil
			}
			return false, err
		}
		send = append(send, ch)
	}
	for _, ch := range send {
		if ch.erased {
			// The rebuild before may have put it there with the erased values.
			if err := replica.ReducePending(ctx, tx, s, self, ch.op); err != nil {
				return false, err
			}
		}
		// An own erasure that waits may turn out as never sent. undoSpent does not find
		// the change then if nothing of it is left and no segment has all of it.
		for _, en := range entries {
			if ch.reduced && en.scope == s && en.op.Purge != nil && en.taken == replica.OutboxOwn && sameRow(en.op, ch.op) && ch.op.HLC < en.op.HLC {
				if err := replica.NoteErased(ctx, tx, ch.op, en.op.HLC); err != nil {
					return false, err
				}
			}
		}
		if len(ch.op.Set) == 0 && ch.state == replica.OutboxOwn {
			continue // nothing left, and no segment to complete it from
		}
		raw, err := json.Marshal(ch.op)
		if err != nil {
			return false, err
		}
		var confirmed confirmation // not the head: a later loss of the right counts too
		if ch.op.Purge != nil {
			confirmed = files.confirmed[ch.op.HLC]
		}
		if old, ok := waits[ch.op.HLC]; ok {
			if _, err := tx.ExecContext(ctx, `DELETE FROM sync_outbox WHERE seq = ?`, old.id); err != nil {
				return false, err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO sync_outbox (scope, hlc, op, clock_epoch, taken_back, taken_from, purge_acl, purge_left)
			VALUES (?, ?, ?, ?, ?, NULLIF(?, 0), NULLIF(?, ''), ?)`,
			s, ch.op.HLC, string(raw), ch.epoch, ch.state, ch.from, confirmed.acl, confirmed.left); err != nil {
			return false, err
		}
	}
	// The local data lacks them too. No final erasure is among them.
	a := replica.NewApplier(ctx, tx)
	for _, ch := range send {
		if !ch.fileOnly || len(ch.op.Set) == 0 {
			continue
		}
		if err := applyOwn(ctx, tx, a, s, replica.FromOp(ch.op, ch.epoch, self)); err != nil {
			return false, err
		}
	}
	if err := a.Finish(); err != nil {
		return false, err
	}
	if err := markTakenBack(ctx, tx, s, files.written); err != nil {
		return false, err
	}
	for _, u := range undone {
		if old, ok := waits[u.HLC]; ok {
			if _, err := tx.ExecContext(ctx, `DELETE FROM sync_outbox WHERE seq = ?`, old.id); err != nil {
				return false, err
			}
		}
		if err := recordOwnUndone(ctx, tx, s, u, true); err != nil {
			return false, err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE`+inVoids, self, s, string(list)); err != nil {
		return false, err
	}
	return true, nil
}

// applyOwn applies the change ch of this device, which the local data lacks and
// which is no purge.
func applyOwn(ctx context.Context, tx *sql.Tx, a *replica.Applier, s db.Scope, ch replica.Change) error {
	res, err := a.Apply(ch)
	if err != nil || res.Pending == "" {
		return err
	}
	return replica.AddPending(ctx, tx, s, ch, res.Pending)
}

// markTakenBack marks the changes that waited in the outbox of scope s already
// and are in a void segment too: an app version before the mark took them back.
func markTakenBack(ctx context.Context, tx *sql.Tx, s db.Scope, written map[string]writtenOp) error {
	entries, err := readOutbox(ctx, tx)
	if err != nil {
		return err
	}
	for _, en := range entries {
		o, ok := written[en.op.HLC]
		if !ok || en.scope != s || en.taken != replica.OutboxOwn || en.op.Purge != nil || !sameRow(en.op, o.Op) || !holds(en.op.Set, o.Set) {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sync_outbox SET taken_back = ?, taken_from = ? WHERE seq = ?`, replica.OutboxTakenBack, o.seq, en.id); err != nil {
			return err
		}
	}
	return nil
}

// sendEpoch returns the clock epoch a change with the clock epoch c gets when
// it is sent again (ADR 0010, section 2): that of the newest version of the
// chain in which self has rw on scope s, whose clock epoch is not above c and
// whose key epoch is the current one, and without one that of the head. For a
// final erasure (purge) self must be an admin in that version too, or it could
// not be sent under it (maySend).
func sendEpoch(chain []*acl.Version, self string, s db.Scope, c uint64, purge bool) uint64 {
	head := chain[len(chain)-1]
	for _, v := range slices.Backward(chain) {
		if maySend(v, self, s, purge) && v.ClockEpochs[s] <= c && v.Epochs[s] == head.Epochs[s] {
			return v.ClockEpochs[s]
		}
	}
	return head.ClockEpochs[s]
}

// outboxEpoch returns the clock epoch the change en in the outbox has to be
// sent with. It keeps its own if the chain has a version with it in which self
// may write it (maySend), as every change made offline does. A change from
// before this device left a branch keeps it only as far as sendEpoch says, so
// that it is not encrypted with an old key. Without the right to write only a
// clock epoch above that of the head is replaced: the change is not sent now. A
// final erasure this device may not send, or not any more, stays as it is.
func outboxEpoch(chain []*acl.Version, self string, en outboxEntry) uint64 {
	head, s, purge := chain[len(chain)-1], en.scope, en.op.Purge != nil
	switch {
	case purge && (en.spent || !head.IsAdmin(self)):
		return en.clockEpoch
	case !head.Perm(self, s).CanWrite():
		if en.clockEpoch <= head.ClockEpochs[s] {
			return en.clockEpoch
		}
	case !en.beforeLeft && writableVersion(chain, self, s, en.clockEpoch, purge) != nil:
		return en.clockEpoch
	}
	return sendEpoch(chain, self, s, en.clockEpoch, purge)
}

// UnsentArea is a scope with changes made on this device that it may not send.
type UnsentArea struct {
	Scope   db.Scope
	Changes int
}

// UnsentAreas returns the scopes in which device self has no rw under head
// while changes made on it wait in the outbox. They stay there, and in the
// local data, until it gets that right.
func UnsentAreas(ctx context.Context, conn *sql.DB, head *acl.Version, self string) ([]UnsentArea, error) {
	rows, err := conn.QueryContext(ctx, `SELECT scope, COUNT(*) FROM sync_outbox WHERE taken_back != ? GROUP BY scope ORDER BY scope`, replica.OutboxEmpty)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UnsentArea{}
	for rows.Next() {
		var a UnsentArea
		if err := rows.Scan(&a.Scope, &a.Changes); err != nil {
			return nil, err
		}
		if !head.Perm(self, a.Scope).CanWrite() {
			out = append(out, a)
		}
	}
	return out, rows.Err()
}
