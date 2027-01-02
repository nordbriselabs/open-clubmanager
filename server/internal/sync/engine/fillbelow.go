package engine

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
)

// A device that started from a snapshot that lacks changes (completeness.go) lacks them
// too, although its positions say that it has them, and so do its own snapshots. This
// file finds these changes and applies them (ADR 0015, section 6): the device follows
// every stream of another device from its own position down and reads the segments it did
// not apply itself. What counts and changes something is applied as if it had just
// arrived, with its own clocks, but for the position, which stays.
//
// Which segments a device applied itself follows from sync_history, as for own segments
// (readback.go). Of those read here only the ones that changed something are recorded
// there: the state held the others already, and their erasures were listed with the base.
//
// That a scope was looked at is stored in sync_scopes (migration 71). Until then the
// device writes no snapshot of it and names none.

// filled says whether the changes below the positions of a scope were looked for.
type filled struct {
	// done: under a version of the accepted chain, since the scope was loaded, rebuilt or
	// restored. Later versions change nothing about that: a removal can only make
	// segments stop counting. What could not be judged then is a gap.
	done bool
	// gap: a file, a key or an ACL version was missing.
	gap bool
}

func (e *Engine) filledState(ctx context.Context, chain []*acl.Version, s db.Scope) (filled, error) {
	var out filled
	var at string
	err := e.DB.QueryRowContext(ctx, `SELECT filled_acl, fill_gap FROM sync_scopes WHERE scope = ?`, s).Scan(&at, &out.gap)
	if errors.Is(err, sql.ErrNoRows) {
		return filled{}, nil
	}
	out.done = slices.ContainsFunc(chain, func(v *acl.Version) bool { return v.Hash() == at })
	return out, err
}

// fillable returns the readable scopes that have a state and wait for no rebuild, which
// takes another one anyway.
func (e *Engine) fillable(ctx context.Context, chain []*acl.Version) ([]db.Scope, error) {
	pending, err := e.pendingRebuilds(ctx)
	if err != nil {
		return nil, err
	}
	var out []db.Scope
	for _, s := range readable(chain[len(chain)-1], e.self()) {
		if _, ok := pending[s]; ok {
			continue
		}
		base, err := e.hasBase(ctx, s)
		if err != nil {
			return nil, err
		}
		if base {
			out = append(out, s)
		}
	}
	return out, nil
}

// fillScopes looks for missing changes in every scope where that is due.
func (e *Engine) fillScopes(ctx context.Context, chain []*acl.Version, rep *Report) error {
	scopes, err := e.fillable(ctx, chain)
	if err != nil {
		return err
	}
	for _, s := range scopes {
		n, err := e.fillBelow(ctx, chain, s, scopes)
		rep.Filled += n
		if err != nil {
			return err
		}
	}
	return nil
}

// fillForStart does the same for scope s before an approval names a snapshot of it, and
// reports whether the scope was looked at.
func (e *Engine) fillForStart(ctx context.Context, chain []*acl.Version, s db.Scope) (bool, error) {
	scopes, err := e.fillable(ctx, chain)
	if err != nil {
		return false, err
	}
	if slices.Contains(scopes, s) {
		n, err := e.fillBelow(ctx, chain, s, scopes)
		if n > 0 || err != nil {
			e.startFilled.Store(true)
		}
		if err != nil {
			return false, err
		}
	}
	st, err := e.filledState(ctx, chain, s)
	return st.done, err
}

// TakeFilled reports whether Approve or ResumeApprovals may have applied missing changes
// since the last call, also in a run that failed later on. An erasure may be among them, so
// the caller then has to checkpoint the WAL (ADR 0004 section 2.2). Sync reports its own in
// Report.Filled.
func (e *Engine) TakeFilled() bool { return e.startFilled.Swap(false) }

// fillBelow applies the changes of other devices that scope s lacks below its positions,
// and returns the number of segments they come from. It reads the folder if the scope was
// not looked at yet, or if something it waited for is there now. What it waits for is
// kept in memory only, so after a restart it looks once more. A file that is missing or
// cannot be read, or a segment that cannot be judged, stops nothing else: what the hashes
// lead to is applied, and the scope counts as looked at. An error is one of the database
// or the end of ctx, and the scope is then looked at again.
//
// The void and the invalid segments found on the way are recorded with the changes. They
// need not lie below a base that can be read, unlike for rememberBaseFinds: the hashes lead
// to them from the position of the device itself, and what it did not apply came with the
// base.
//
// Before that the file of the base is checked as well, and what it lacks is stored at the
// latest in the transaction that completes the state (checkOwnBase).
//
// The changes are applied in one transaction. If they are too large to be kept in memory
// (maxKeptBytes), it takes several, each with whole segments, and the scope counts as
// looked at only with the last one. Waiting changes of scopes, those of fillable, are
// tried again with each.
func (e *Engine) fillBelow(ctx context.Context, chain []*acl.Version, s db.Scope, scopes []db.Scope) (int, error) {
	head := chain[len(chain)-1]
	st, err := e.filledState(ctx, chain, s)
	if err != nil {
		return 0, err
	}
	if st.done {
		if !st.gap {
			return 0, nil
		}
		if waits, ok := e.fillWaits[s]; ok {
			if over, err := e.waitOver(ctx, head, s, waits); err != nil || !over {
				return 0, err
			}
			// waitOver tells of an arrived file only once: if this fails, the next call
			// looks without it.
			delete(e.fillWaits, s)
		}
	}
	// First, so that what the base lacks is stored before the state holds it.
	own, err := e.checkOwnBase(ctx, chain, s)
	if err != nil {
		return 0, err
	}
	found, run, err := e.belowPositions(ctx, chain, s)
	if err != nil {
		return 0, err
	}
	lacks := own.lacks(found.changed)
	finds := e.keepFinds(s, head.Hash(), own.hash, run)
	// By their clocks, so that a row is there before a change or an erasure of it.
	refs := slices.Clone(found.changed)
	slices.SortFunc(refs, func(a, b segmentRef) int {
		return cmp.Or(cmp.Compare(run.clocks[a], run.clocks[b]), cmp.Compare(a.device, b.device), cmp.Compare(a.seq, b.seq))
	})
	n := 0
	for {
		var part []*checked
		size := 0
		for len(refs) > 0 && (len(part) == 0 || size < run.limit) {
			c, _, err := e.countingSegment(ctx, chain, s, refs[0])
			if err != nil {
				return n, err
			}
			if c == nil {
				return n, nil // it went meanwhile: the next sync counts it as missing
			}
			part, refs, size = append(part, c), refs[1:], size+c.plainSize
		}
		last, ok := len(refs) == 0, false
		if err := e.inTx(ctx, func(tx *sql.Tx) error {
			// Not if a refresh changed the ACL meanwhile: they may not count any more.
			if ok, err = onHead(ctx, tx, head.Hash()); err != nil || !ok {
				return err
			}
			for _, d := range slices.Sorted(maps.Keys(finds.voids)) {
				if err := addRuns(ctx, tx, d, s, finds.voids[d]); err != nil {
					return err
				}
			}
			if err := recordInvalid(ctx, tx, head.Hash(), s, own.hash, finds.invalid); err != nil {
				return err
			}
			if lacks != nil || len(finds.invalid) > 0 {
				e.proofs = nil // the base may have been S0 of one (replayFromOwnBase)
			}
			if lacks != nil {
				if err := putVerdict(ctx, tx, head.Hash(), s, own.path, own.hash, lacks); err != nil {
					return err
				}
			}
			if len(part) > 0 {
				if err := e.fillIn(ctx, tx, s, part, scopes); err != nil {
					return err
				}
			}
			at := ""
			if last {
				at = head.Hash()
			}
			_, err := tx.ExecContext(ctx, `UPDATE sync_scopes SET filled_acl = ?, fill_gap = ? WHERE scope = ?`, at, len(found.waits) > 0, s)
			return err
		}); err != nil {
			return n, err
		}
		if !ok {
			return n, nil
		}
		delete(e.fillFinds, s)
		n += len(part)
		if last {
			break
		}
	}
	if e.fillWaits == nil {
		e.fillWaits = map[db.Scope][]snapWait{}
	}
	e.fillWaits[s] = found.waits
	if len(finds.voids) > 0 {
		return n, e.explainVoids(ctx, chain)
	}
	return n, nil
}

// unstoredFinds are the void and the invalid segments found under the ACL head, by device.
// The invalid ones are stored for the snapshot with the hash base, so they hold for it only.
type unstoredFinds struct {
	head    string
	base    string
	voids   map[string][]voidSegment
	invalid map[string][]uint64
}

// keepFinds adds to those of run what is not stored yet of an earlier search of scope s
// under the same head, and keeps all of it until it is stored: if that fails, the files may
// be gone the next time. Invalid ones found below another base than the present one go.
func (e *Engine) keepFinds(s db.Scope, head, base string, run *snapReplay) unstoredFinds {
	out := unstoredFinds{head: head, base: base, voids: run.voids, invalid: run.invalid}
	if earlier, ok := e.fillFinds[s]; ok && earlier.head == head {
		for d, voids := range earlier.voids {
			out.voids[d] = append(out.voids[d], voids...)
		}
		if earlier.base == base {
			for d, seqs := range earlier.invalid {
				out.invalid[d] = append(out.invalid[d], seqs...)
			}
		}
	}
	if e.fillFinds == nil {
		e.fillFinds = map[db.Scope]unstoredFinds{}
	}
	e.fillFinds[s] = out
	return out
}

// belowPositions makes the check of checkComplete for the state of scope s itself: with
// the positions of the other devices, and without the segments this device applied or
// passed over as void.
func (e *Engine) belowPositions(ctx context.Context, chain []*acl.Version, s db.Scope) (*completeness, *snapReplay, error) {
	run := e.newReplay()
	walks, err := e.unappliedStreams(ctx, chain, s)
	if err != nil {
		return nil, nil, err
	}
	if len(walks) == 0 {
		return &completeness{verdict: snapComplete}, run, nil
	}
	var state *replica.Snapshot
	if err := e.inTx(ctx, func(tx *sql.Tx) (err error) {
		state, err = replica.ReadState(ctx, tx, s)
		return err
	}); err != nil {
		return nil, nil, err
	}
	found, err := e.replayWalks(ctx, chain, s, state, walks, run)
	return found, run, err
}

// unappliedStreams returns, by device, a walk down each stream of another device that
// has segments below its position that this device did not apply, void ones included.
func (e *Engine) unappliedStreams(ctx context.Context, chain []*acl.Version, s db.Scope) (map[string]*streamWalk, error) {
	walks := map[string]*streamWalk{}
	rows, err := e.DB.QueryContext(ctx, `SELECT device_id, seq, COALESCE(hash, '') FROM sync_streams WHERE scope = ? AND device_id != ? AND seq > 0`, s, e.self())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		r := segmentRef{scope: s}
		if err := rows.Scan(&r.device, &r.seq, &r.hash); err != nil {
			return nil, err
		}
		walks[r.device] = &streamWalk{frontier: r, next: r, applied: map[uint64]bool{}}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if rows, err = e.DB.QueryContext(ctx, `SELECT DISTINCT device_id, seq FROM sync_history WHERE scope = ?`, s); err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		var seq uint64
		if err := rows.Scan(&d, &seq); err != nil {
			return nil, err
		}
		if w := walks[d]; w != nil {
			w.applied[seq] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	runs, err := voidRuns(ctx, e.DB, s)
	if err != nil {
		return nil, err
	}
	for _, r := range runs {
		// Passed by their hashes only: after a restore they may belong to another branch
		// of the stream.
		if w := walks[r.device]; w != nil {
			w.voids = append(w.voids, r)
		}
	}
	if err := e.rememberedInvalid(ctx, chain, s, walks); err != nil {
		return nil, err
	}
	for d, w := range walks {
		for w.applied[w.stop+1] {
			w.stop++
		}
		if w.stop >= w.frontier.seq {
			delete(walks, d)
		}
	}
	return walks, nil
}

// rememberedInvalid adds to walks the segments of scope s that were found invalid below any
// base (sync_base_invalid). The record does not say of which branch of the stream it is. That
// matters only while a file is missing, and then it is better to wait for it than to take
// changes that may not count. One found under a version outside chain does not count: the
// segment may be valid now, and if its file never comes back, what lies above it would be
// left out for good. It is missing then like any other file.
func (e *Engine) rememberedInvalid(ctx context.Context, chain []*acl.Version, s db.Scope, walks map[string]*streamWalk) error {
	invalid, err := e.invalidUnder(ctx, chain, s)
	if err != nil {
		return err
	}
	for d, w := range walks {
		w.invalid = invalid[d]
	}
	return nil
}

// fillIn applies the segments segs, in the order of their clocks, in tx. The device owes
// a snapshot then: the ones it wrote at these positions lack the changes (owedSnapshot).
func (e *Engine) fillIn(ctx context.Context, tx *sql.Tx, s db.Scope, segs []*checked, scopes []db.Scope) error {
	a := replica.NewApplier(ctx, tx)
	for _, c := range segs {
		for _, o := range c.ops {
			ch := replica.FromOp(o, c.clockEpoch, c.hdr.DeviceID)
			if o.Purge != nil {
				// One the state holds already was listed with it.
				known, err := holdsPurge(ctx, tx, ch)
				if err != nil {
					return err
				}
				if !known {
					if err := replica.RecordPurgeOp(ctx, tx, s, ch); err != nil {
						return err
					}
				}
			}
			res, err := a.Apply(ch)
			if err != nil {
				return err
			}
			if res.Pending != "" {
				if err := addWaiting(ctx, tx, s, ch, res.Pending); err != nil {
					return err
				}
			}
			if err := addHistory(ctx, tx, s, c.hdr.DeviceID, c.hdr.Seq, c.clockEpoch, o); err != nil {
				return err
			}
		}
		// Local changes made from now on have to come after these (§12).
		if err := e.observe(ctx, tx, c.hdr.DeviceID, c.hdr.HLCMax); err != nil {
			return err
		}
	}
	if _, err := a.RetryPending(scopes); err != nil {
		return err
	}
	if err := a.Finish(); err != nil {
		return err
	}
	// The positions do not show these changes.
	if err := forgetOversize(ctx, tx, s); err != nil {
		return err
	}
	// Without own segments the stream has no row yet.
	_, err := tx.ExecContext(ctx, `INSERT INTO sync_streams (device_id, scope, seq, snapshot_owed) VALUES (?, ?, 0, 1)
		ON CONFLICT (device_id, scope) DO UPDATE SET snapshot_owed = 1`, e.self(), s)
	return err
}

// holdsPurge reports whether the row of the purge ch was purged by it or a later one.
func holdsPurge(ctx context.Context, tx *sql.Tx, ch replica.Change) (bool, error) {
	var held bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sync_field_clock WHERE tbl = ? AND pk = ? AND col = ? AND purged = 1
		AND (clock_epoch, hlc, COALESCE(device_id, '')) >= (?, ?, ?))`,
		ch.T, op.EncodePK(ch.PK), replica.PurgeAll, ch.Clock.Epoch, ch.Clock.HLC, ch.Clock.Device).Scan(&held)
	return held, err
}

// addWaiting stores the change ch that waits for a row, unless it waits already.
func addWaiting(ctx context.Context, tx *sql.Tx, s db.Scope, ch replica.Change, reason string) error {
	raw, err := json.Marshal(ch)
	if err != nil {
		return err
	}
	var held bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sync_pending WHERE scope = ? AND device_id = ? AND hlc = ? AND op = ?)`,
		s, ch.Clock.Device, ch.Clock.HLC, string(raw)).Scan(&held); err != nil || held {
		return err
	}
	return replica.AddPending(ctx, tx, s, ch, reason)
}
