package engine

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// base is a verified snapshot, ready to be loaded.
type base struct {
	path, hash string
	hdr        *segment.SnapshotHeader
	state      *replica.Snapshot
	// need and gap are set for a rebuild of a scope of the pinned checkpoint
	// (rebuildNeed, bridge): the positions the rebuild must reach, and the
	// verified segments after the frontiers that reach them, by device in
	// seq order.
	need map[string]target
	gap  map[string][]*checked
	// voids are the void segments it covers, as far as its replay met them.
	voids []*checked
	// own holds, on a rebuild that may bring erased values back, this device's
	// ops as its segments hold them (ownOps).
	own ownSent
	// accepted is what sync_scopes.accepted says once it is loaded, and head
	// the hash of the ACL version it was checked under.
	accepted, head string
	// assumed belongs to accepted: what the state still rests on.
	assumed assumed
	// rests is the ACL version named by the snapshot that state rests on, or 0 if it
	// is not known (ownBase.rests).
	rests uint64
	// settled is set for a snapshot this device is about to write from a
	// settled state (settledState).
	settled *ownBase
	// authorGone: its author may not write it any more (snapUse.own).
	authorGone bool
	// lastResort: it needs a proof (branchSnapshot), has none and passed only
	// because this device started from it (snapUse.rebuild).
	lastResort bool
	// stillDue: it is this device's own base, which was due to be checked and could
	// not be. It stays so (onlyDueBaseVouches, staysDue).
	stillDue bool
	// branches is the branchState it was judged with. If that has changed when it is
	// loaded, it is due to be checked.
	branches string
	// completion is set once it was checked against its own segments (complete).
	completion *completion
	// taken is set for a rebuild if it mayLack something (noteTaken), by device.
	taken map[string]*takenAway
}

// snapUse says what examineSnapshot checks a snapshot for. The zero value is
// a base, or a snapshot to pin.
type snapUse struct {
	// s0: the base of a replay that has to prove another snapshot. It must
	// provably cover no void segment: the device read all it covers. Nor may it
	// need a proof itself (mayOmit, mayHoldForged).
	s0 bool
	// own: the snapshot this device itself started from, as such a base
	// (replayFromOwnBase), or nil. Its author may have lost the right to write
	// it since. Without s0 it was accepted under the rules for void segments.
	own *ownBase
	// rebuild: the scope, which this device already has a state of, is rebuilt
	// from it. The device's own base then needs no proof for void segments that
	// became known after it was accepted: their effects are in the state already,
	// and without that base the scope could not be rebuilt at all. An effect may
	// be unauthorised, so it is set only once no other base is left (withOwnBase).
	rebuild bool
}

// hasBase reports whether the scope's starting state is present.
func (e *Engine) hasBase(ctx context.Context, s db.Scope) (bool, error) {
	var n int
	err := e.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sync_scopes WHERE scope = ?`, s).Scan(&n)
	return n > 0, err
}

// ensureBase loads the starting snapshot of a scope this device has no
// state for yet (§13.1, §15.1, §17.2 step 6), from the snapshot chooseBase
// chooses with the pinned enrollment checkpoint cp. It returns false while
// no base is available; the scope is then incomplete and its segments are
// not applied, because they build on the snapshot's state.
func (e *Engine) ensureBase(ctx context.Context, chain []*acl.Version, cp *checkpoint.Checkpoint, s db.Scope, rep *Report) (bool, error) {
	ok, err := e.hasBase(ctx, s)
	if err != nil || ok {
		return ok, err
	}
	b, st, err := e.chooseBase(ctx, chain, cp, s, nil)
	if st != nil {
		rep.Starts = append(rep.Starts, *st)
	}
	if err != nil || b == nil {
		return false, err
	}
	err = e.inTx(ctx, func(tx *sql.Tx) error {
		if err := e.loadBase(ctx, tx, s, b); err != nil {
			return err
		}
		// This device held no data of the scope, so it never sees the purge
		// ops behind the snapshot's purge marks: every mark, and every purge
		// of its pending part (loadBase applied it through RetryPending), is
		// listed, and admin devices warn as for purge ops (ADR 0004 section
		// 2.1). The members are resolved after the load; scopes load in
		// registry order, so members.core is already in place for the others.
		return replica.RecordSnapshotMarks(ctx, tx, s, b.hdr.DeviceID, b.state)
	})
	if errors.As(err, new(errGapLost)) {
		return false, nil // the next sync starts over
	}
	if err != nil {
		return false, err
	}
	rep.Loaded = append(rep.Loaded, s)
	return true, nil
}

// chooseBase returns the snapshot scope s starts from, on joining and when
// rebuilding after a revocation (§17.4), or nil while there is none, and
// how it started for Report.Starts where that is worth reporting. A scope
// named by the pinned enrollment checkpoint cp starts as ADR 0005 sections 6
// and 7 say (startPinned). Every other scope, and every scope of a device
// without a pinned checkpoint, starts from the snapshot findSnapshot
// chooses on joining, and from the one rebuildSnapshot chooses when
// rebuilding. rebuild is set when rebuilding: then no scope is ever rolled
// back behind its floors or the streams this device verified (rebuildNeed,
// bridge). It reads the folder and the local database and writes neither, but
// for the void and invalid segments it finds below the own base
// (rememberBaseFinds), the type of a pinned snapshot it reads (notePinnedType) and what it
// finds out about the snapshots it checks against their own segments (checkComplete). If a
// file cannot be read now (unreadable), it returns the start with the error if that
// carries a security warning found until then.
func (e *Engine) chooseBase(ctx context.Context, chain []*acl.Version, cp *checkpoint.Checkpoint, s db.Scope, rebuild *acl.Version) (*base, *ScopeStart, error) {
	sc, pinned := pinnedScope(cp, s)
	if !pinned && rebuild == nil {
		return e.findSnapshot(ctx, chain, s)
	}
	var need map[string]target
	if rebuild != nil {
		// Without a checkpoint entry sc has no floors: need is the
		// position this device verified.
		var err error
		if need, err = e.rebuildNeed(ctx, rebuild, s, sc); err != nil {
			return nil, nil, err
		}
		if err := e.capNeed(ctx, chain, s, need); err != nil {
			return nil, nil, err
		}
	}
	start := func() (*base, *ScopeStart, error) {
		if pinned {
			return e.startPinned(ctx, chain, cp, s, sc, need)
		}
		return e.rebuildSnapshot(ctx, chain, s, need)
	}
	b, st, err := start()
	if err == nil && b == nil && rebuild != nil && (st == nil || !st.warns()) {
		// An older app version may have accepted a segment with an invalid
		// value: no base reaches it through the segments. Looked for only
		// now, since it reads the streams back to their start.
		lowered, lerr := e.lowerNeed(ctx, chain, s, need, true)
		if lerr != nil {
			return nil, nil, lerr
		}
		if lowered {
			b, st, err = start()
		}
	}
	if b != nil {
		b.need = need
	}
	if err == nil && b != nil && rebuild != nil && !b.stillDue {
		b.stillDue, err = e.staysDue(ctx, chain, s, b)
	}
	if err == nil && b != nil && rebuild != nil && b.mayLack() {
		err = e.noteTaken(ctx, rebuild, s, b)
	}
	if err != nil {
		if !unreadable(ctx, err) || st == nil || !st.warns() {
			return nil, nil, err
		}
		if st.Reason == "" {
			st.Reason = StartNoBase
		}
		return nil, st, err
	}
	return b, st, nil
}

// rebuildSnapshot chooses the base for a rebuild after a revocation (§17.4)
// of a scope without a pinned checkpoint entry. It
// returns the oldest snapshot that passes every check of §15.1, reaches
// need (bridge) and is complete or can be completed (complete), with the verified segments
// that close its gap. An older valid snapshot that falls
// short of need, because segments after its frontier are missing (deleted
// by a folder writer, compacted, still syncing) or do not verify, is
// skipped: loading it would roll back data this device already verified.
// If there is none, an open one is used, the oldest first (openRebuild). One that would lose a
// change this device has (refusesBase) is skipped as well.
// Without such a base it returns nil and a start with StartRebuildBehind
// when a candidate was skipped for that (with a security warning when one
// forks from the verified streams), or nil without a start when no snapshot
// is valid (StartNoBase). A base found after a skipped fork is returned
// with a start naming it as the replacement, so the warning is reported.
// Without any base the scope's own one is tried once more (withOwnBase). With an
// error it returns the start as found until then.
func (e *Engine) rebuildSnapshot(ctx context.Context, chain []*acl.Version, s db.Scope, need map[string]target) (*base, *ScopeStart, error) {
	search, err := e.newOpenSearch(ctx, chain, s)
	if err != nil {
		return nil, nil, err
	}
	cands, err := e.snapshotFiles(ctx, s)
	if err != nil {
		return nil, nil, err
	}
	if cands, err = e.withOwnBase(ctx, s, cands); err != nil {
		return nil, nil, err
	}
	var st *ScopeStart // once a candidate was skipped
	skip := func(fork bool) {
		st = &ScopeStart{Scope: s, Reason: StartRebuildBehind, SecurityWarning: fork || (st != nil && st.SecurityWarning)}
	}
	// reaching returns the snapshot c if it may be used and reaches need, or nil.
	reaching := func(c snapshotFile) (*base, error) {
		raw, err := e.get(ctx, c.path)
		if errors.Is(err, transport.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		b, issue, err := e.examineSnapshot(ctx, chain, c.en, raw, snapUse{rebuild: c.lastResort})
		if err != nil || issue != snapOK {
			return nil, err
		}
		b.path = c.path
		if refused, err := e.refusesBase(ctx, chain[len(chain)-1], s, b.hash, need); err != nil {
			return nil, err
		} else if refused {
			skip(false)
			return nil, nil
		}
		gap, v, err := e.bridge(ctx, chain, s, b.hdr.Streams, search.segs, need)
		if err != nil {
			return nil, err
		}
		if v != gapClosed {
			skip(v == gapFork)
			return nil, nil
		}
		b.gap = gap
		return b, nil
	}
	use := func(b *base, st *ScopeStart) (*base, *ScopeStart, error) {
		if st == nil || !st.SecurityWarning {
			return b, nil, nil
		}
		used := *st
		used.Replacement = b.path
		return b, &used, nil
	}
	open := &openRebuild{openSearch: search, files: cands}
	var left []snapshotFile
	var starts []*ScopeStart // what was found before each of left
	for _, c := range cands {
		if !c.lastResort {
			b, err := reaching(c)
			if err != nil {
				return nil, st, err
			}
			if b == nil {
				continue
			}
			if ok, err := search.lacksNothing(ctx, b); err != nil {
				return nil, st, err
			} else if ok {
				return use(b, st)
			}
		}
		left, starts = append(left, c), append(starts, st)
	}
	for i, c := range left {
		b, err := reaching(c)
		if err != nil {
			return nil, st, err
		}
		if b == nil {
			continue
		}
		if ok, err := open.accepts(ctx, b); err != nil {
			return nil, cmp.Or(open.contradiction, st), err
		} else if !ok {
			skip(false)
			continue
		}
		if c.lastResort {
			return use(b, st)
		}
		return use(b, starts[i])
	}
	return nil, cmp.Or(open.contradiction, st), nil
}

// rebuildNeed returns, for scope s with checkpoint entry sc (the zero entry,
// without floors, for a scope the pinned checkpoint does not name), the
// position of each stream of another device that a base for a rebuild under
// head must reach (ADR 0005 section 6, §17.4), with the hash this device
// verified there: the higher of its floor and of the position this device
// verified (on a tie the verified hash), and for a device revoked in head
// not more than revokedUpTo allows (so at most the cutoff, with the cutoff
// hash). A base that stops short with the segments after it gone, or that
// forks from the verified hash, would roll back data this device already
// verified. A floor at a recorded void segment is lowered to the position,
// the last segment that counts. While the data is checked after a branch was
// left (e.proven), recorded void segments have to be reached as well: they
// may count now.
func (e *Engine) rebuildNeed(ctx context.Context, head *acl.Version, s db.Scope, sc checkpoint.Scope) (map[string]target, error) {
	self := e.self()
	need := map[string]target{}
	for d, f := range sc.Frontiers {
		if d == self {
			continue
		}
		t := target{seq: f.Seq}
		if f.Seq > 0 && f.Hash != nil {
			t.hash = wire.FormatHash(*f.Hash)
		}
		need[d] = t
	}
	ends, err := streamEnds(ctx, e.DB, head, self, s)
	if err != nil {
		return nil, err
	}
	for d, end := range ends {
		verified := end.counts
		if e.proven {
			verified = end.read
		}
		if t := need[d]; verified.seq > t.seq || (verified.seq == t.seq && verified.hash != "") || (t.seq > verified.seq && end.passed(t)) {
			need[d] = verified
		}
	}
	upTo, err := revokedUpTo(ctx, e.DB, head, s)
	if err != nil {
		return nil, err
	}
	// The cap applies only to the revoked devices that are in need: every
	// other revoked device has no floor and no verified position, so a base
	// needs nothing of its stream (target 0).
	for d, q := range upTo {
		t, ok := need[d]
		if !ok || t.seq <= q {
			continue
		}
		// Below the cutoff, when this device's stream stands at the cutoff
		// with another segment, the hash at q is not known here; bridge then
		// requires the segments up to the cutoff to chain to the cutoff hash,
		// which fixes the hash at q.
		t = target{seq: q}
		if c, ok := head.Device(d).Cutoff[s]; ok && c.Seq == q && c.Hash != nil {
			t.hash = *c.Hash
		}
		need[d] = t
	}
	return need, nil
}

// errGapLost is returned inside the rebuild transaction when a stream does
// not reach its target after the verified segments of the gap were applied, or
// when values of this device would be lost (rebuildScopes, completeOutbox);
// the transaction is rolled back and nothing is reset. So it is, also on joining, if
// the ACL changed before the changes the base lacks were added (addMissing).
type errGapLost struct{ scope db.Scope }

func (e errGapLost) Error() string {
	return fmt.Sprintf("rebuild of %s does not reach the verified streams", e.scope)
}

// closeGap applies, in the rebuild transaction tx and after the base and
// this device's own changes, the verified segments that bring scope s from
// the base frontiers to b.need (bridge), and then checks that every stream
// of b.need was read up to or beyond its target, with the target's hash at
// it. Void segments of the gap are recorded instead of applied.
func (e *Engine) closeGap(ctx context.Context, tx *sql.Tx, head *acl.Version, s db.Scope, b *base) error {
	for _, d := range slices.Sorted(maps.Keys(b.gap)) {
		for _, c := range b.gap[d] {
			put := e.applyIn
			if c.verdict == void {
				put = recordVoid
			}
			if err := put(ctx, tx, s, c); err != nil {
				return err
			}
		}
	}
	ends, err := streamEnds(ctx, tx, head, e.self(), s)
	if err != nil {
		return err
	}
	for d, q := range b.need {
		if q.seq == 0 {
			continue
		}
		if end := ends[d]; end == nil || !end.passed(q) {
			return errGapLost{s}
		}
	}
	return nil
}

// loadBase applies a verified snapshot in tx, with the changes it was found to
// lack (addMissing, rememberLacking), and records the stream positions it covers.
// This device's own stream is skipped: its position is the next seq to write, and
// its own ops are re-applied from history.
func (e *Engine) loadBase(ctx context.Context, tx *sql.Tx, s db.Scope, b *base) error {
	a := replica.NewApplier(ctx, tx)
	if err := a.Load(s, b.state); err != nil {
		return err
	}
	for d, fr := range b.hdr.Streams {
		if d == e.self() || fr.Seq == 0 {
			continue
		}
		if err := setPosition(ctx, tx, d, s, fr.Seq, *fr.Hash, StatusOK, ""); err != nil {
			return err
		}
	}
	if err := floorsFromBase(ctx, tx, s, b.hdr.Streams); err != nil {
		return err
	}
	// Remembered for later snapshots that cover them (§15.1), also if their
	// files are gone by then.
	for _, c := range b.voids {
		if c.hdr.DeviceID == e.self() {
			continue
		}
		if err := recordVoid(ctx, tx, s, c); err != nil {
			return err
		}
	}
	accepted := b.accepted
	if ok, err := onHead(ctx, tx, b.head); err != nil {
		return err
	} else if !ok && accepted != baseUnproven {
		accepted = ""
	}
	covered, rests := b.assumed, b.rests
	if accepted != baseProven && accepted != baseOwn {
		covered = assumedOf(b.hdr.Streams)
		// What a proof of the own base rested on is still known (storeRests). For any
		// other one rests may come from a proof that failed.
		if !b.lastResort || rests == 0 {
			rests = b.hdr.ACLVersion
		}
	}
	if err := replica.SetBase(ctx, tx, s, b.path, b.hash, accepted, covered, rests); err != nil {
		return err
	}
	now, err := branchState(ctx, tx)
	if err != nil {
		return err
	}
	// Until pull went through its streams: the positions of the base may lie
	// behind the folder (club.Club.Revoke).
	if _, err := tx.ExecContext(ctx, `UPDATE sync_scopes SET unread = 1, base_due = ? WHERE scope = ?`, b.stillDue || b.branches != now, s); err != nil {
		return err
	}
	if _, err := a.RetryPending([]db.Scope{s}); err != nil {
		return err
	}
	if err := a.Finish(); err != nil {
		return err
	}
	if err := e.addMissing(ctx, tx, s, b); err != nil {
		return err
	}
	return e.rememberLacking(ctx, tx, s, b)
}

// snapshotFile is a snapshot file of the folder whose name matches §6.
type snapshotFile struct {
	path string
	en   layout.Entry
	info transport.FileInfo
	// lastResort is set by withOwnBase.
	lastResort bool
}

// withOwnBase appends the snapshot scope s started from once more to cands, the
// candidates for a rebuild of s, to be checked with snapUse.rebuild. So it is
// used without a proof only after every candidate was refused: it may hold an
// effect of a void segment for good, which a rebuild from another base removes.
func (e *Engine) withOwnBase(ctx context.Context, s db.Scope, cands []snapshotFile) ([]snapshotFile, error) {
	own, err := e.ownBase(ctx, s)
	if err != nil || own == nil {
		return cands, err
	}
	for _, c := range cands {
		if c.path == own.path {
			c.lastResort = true
			return append(cands, c), nil
		}
	}
	return cands, nil
}

// snapshotFiles lists the snapshot files of scope s, oldest first (by HLC,
// then path).
func (e *Engine) snapshotFiles(ctx context.Context, s db.Scope) ([]snapshotFile, error) {
	files, err := e.list(ctx, "snapshots/"+string(s)+"/")
	if err != nil {
		return nil, err
	}
	var cands []snapshotFile
	for _, f := range files {
		en, ok := layout.Parse(f.Path)
		if ok && en.Kind == layout.KindSnapshot && en.Scope == s {
			cands = append(cands, snapshotFile{path: f.Path, en: en, info: f})
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].en.HLC != cands[j].en.HLC {
			return cands[i].en.HLC < cands[j].en.HLC
		}
		return cands[i].path < cands[j].path
	})
	return cands, nil
}

// verifySnapshot checks a snapshot as §15.1 requires and returns nil if it
// cannot be used (invalid, or waiting for a key, an ACL version or an app
// update, or holding purges while their application is gated).
func (e *Engine) verifySnapshot(ctx context.Context, chain []*acl.Version, en layout.Entry, raw []byte) (*base, error) {
	b, issue, err := e.checkSnapshot(ctx, chain, en, raw)
	if issue != snapOK {
		return nil, err
	}
	return b, err
}

// snapIssue says why checkSnapshot returned no base (or, for snapCutoff,
// a base that must not be used).
type snapIssue int

const (
	snapOK snapIssue = iota
	// snapInvalid: the snapshot fails a check of §15.1.
	snapInvalid
	// snapNoKey: this device does not hold the scope key of its epoch.
	snapNoKey
	// snapWaiting: the snapshot names an ACL version this device does not
	// have yet, needs a newer app, or holds purges while their application
	// is gated. None of these is a sign of an attack.
	snapWaiting
	// snapUnchecked: the snapshot passes every check of §15.1, but may stem
	// from a branch of the ACL the root key decided against, and a segment it
	// covers cannot be checked now, or it covers a void segment, or may lack one
	// that counts or hold made-up values, and no replay proves its state
	// (branchSnapshot). checkSnapshot
	// then returns the base anyway; only pinnedSnapshot uses it, on joining.
	snapUnchecked
	// snapCutoff: the snapshot passes every check of §15.1 except that the
	// header frontier of a revoked device lies beyond its cutoff (or names a
	// stream the device has no cutoff for), or at it with another hash.
	// checkSnapshot then returns the base anyway, for its header only; it
	// is never used as a base.
	snapCutoff
)

// checkSnapshot is verifySnapshot that also says why a snapshot is not used.
func (e *Engine) checkSnapshot(ctx context.Context, chain []*acl.Version, en layout.Entry, raw []byte) (*base, snapIssue, error) {
	return e.examineSnapshot(ctx, chain, en, raw, snapUse{})
}

// examineSnapshot is checkSnapshot for the given use (branchSnapshot).
func (e *Engine) examineSnapshot(ctx context.Context, chain []*acl.Version, en layout.Entry, raw []byte, use snapUse) (*base, snapIssue, error) {
	if err := e.notePinnedType(ctx, en.Scope, raw); err != nil {
		return nil, snapInvalid, err
	}
	head := chain[len(chain)-1]
	f, err := segment.Parse(raw)
	if err != nil {
		return nil, snapInvalid, nil
	}
	h, err := f.SnapshotHeader()
	if err != nil {
		return nil, snapInvalid, nil
	}
	if h.Scope != en.Scope || h.Epoch != en.Epoch || h.HLC != en.HLC || h.DeviceID != en.DeviceID ||
		h.ClubID != e.Club.Genesis().ClubID {
		return nil, snapInvalid, nil
	}
	v := versionAt(chain, h.ACLVersion)
	if v == nil {
		return nil, snapWaiting, nil
	}
	// The author is an active device with rw on admin and rw on the
	// snapshot's scope, both in the named version and in the latest one
	// (ADR 0004 section 6): after compaction a snapshot is the only source of
	// the state it asserts, so a device that may only read the scope must not
	// provide it.
	author := head.Device(h.DeviceID)
	if author == nil || !mayAuthor(v, h) || (use.own == nil && !mayAuthor(head, h)) {
		return nil, snapInvalid, nil
	}
	pub, err := wire.ParsePublicKey(author.SignPub)
	if err != nil || f.Verify(pub) != nil {
		return nil, snapInvalid, nil
	}
	if h.Schema > segment.SchemaVersion {
		return nil, snapWaiting, nil
	}
	if h.Epoch != v.Epochs[h.Scope] {
		return nil, snapInvalid, nil
	}
	// Frontiers: known devices, revoked ones not beyond their cutoff, and
	// matching the segment files that are still there. A frontier beyond a
	// cutoff (or of a revoked device without a cutoff for the scope), or at
	// a cutoff with another hash, fails §15.1 too, but is reported
	// as snapCutoff once every other check passed (pinnedSnapshot and
	// searchBase tell a later cutoff and a fork at a lowered floor apart).
	// At a fork the segment file is not compared: the snapshot is refused
	// either way, and the file holds the cutoff's segment.
	beyond := false
	for d, fr := range h.Streams {
		dev := head.Device(d)
		if dev == nil {
			return nil, snapInvalid, nil
		}
		if !dev.Active() && fr.Seq > 0 {
			c, ok := dev.Cutoff[h.Scope]
			switch {
			case !ok, fr.Seq > c.Seq:
				// Without a cutoff for the scope nothing of the stream
				// counts: beyond a cutoff at 0.
				beyond = true
			case fr.Seq == c.Seq && (c.Hash == nil || fr.Hash == nil || *c.Hash != *fr.Hash):
				beyond = true
				continue
			}
		}
		if other, err := e.otherSegment(ctx, d, h.Scope, fr); err != nil || other {
			return nil, snapInvalid, err
		}
	}
	key, err := e.key(ctx, h.Scope, h.Epoch)
	if err != nil {
		return nil, snapInvalid, err
	}
	if key == nil {
		return nil, snapNoKey, nil
	}
	plain, err := f.Open(key, h.Nonce)
	if err != nil {
		return nil, snapInvalid, nil
	}
	state, err := replica.DecodeSnapshot(ctx, e.DB, h.Schema, h.Scope, plain)
	if errors.Is(err, replica.ErrInvalidOp) {
		return nil, snapInvalid, nil
	}
	if err != nil {
		// Of the database or the context: it says nothing about the snapshot.
		return nil, snapInvalid, err
	}
	// While application of purges is gated (applyPurges, #371–#374), a
	// snapshot with purge marks or pending purges is not used: loading it
	// would apply them silently. An older snapshot without them is taken
	// instead, and the purges then wait in their segments.
	if !applyPurges && state.HasPurges() {
		return nil, snapWaiting, nil
	}
	b := &base{hash: f.Hash(), hdr: h, state: state, head: head.Hash(), authorGone: !mayAuthor(head, h)}
	// A snapshot derived on a branch of the ACL the root key decided against
	// may hold changes that do not count (§8.3), and so may one that covers
	// void segments (ADR 0010).
	issue, err := e.branchSnapshot(ctx, chain, b, use)
	if err != nil || issue == snapInvalid {
		return nil, snapInvalid, err
	}
	if beyond {
		return b, snapCutoff, nil
	}
	return b, issue, nil
}

// otherSegment reports whether the folder holds another segment of device d's stream
// of scope s at the frontier fr than the one fr names. A missing one is none.
func (e *Engine) otherSegment(ctx context.Context, d string, s db.Scope, fr segment.Frontier) (bool, error) {
	if fr.Seq == 0 {
		return false, nil
	}
	raw, err := e.get(ctx, layout.SegmentPath(d, s, fr.Seq))
	if errors.Is(err, transport.ErrNotExist) {
		return false, nil
	}
	return err == nil && wire.Hash(raw) != frontierHash(fr), err
}

// mayAuthor reports whether ACL version v lets the author of the snapshot
// header h write it: active, with rw on admin and on the scope.
func mayAuthor(v *acl.Version, h *segment.SnapshotHeader) bool {
	return writesSnapshots(v.ACL, h.DeviceID, h.Scope)
}

// revalidate re-evaluates the streams of revoked devices against their final
// cutoffs (§17.4): if this device has applied a segment beyond a cutoff, or a
// different segment at the cutoff, the affected scopes are rebuilt from
// their snapshot, the remaining accepted prefixes and this device's own
// changes. members.core is referenced by every other scope, so rebuilding it
// rebuilds all of them. Each scope's snapshot is chosen as on joining
// (chooseBase with the pinned checkpoint cp, or nil); for every scope it
// must also reach, by its frontiers or by segments in the folder that
// verify and chain from them, the positions this device verified and, for
// a scope of the checkpoint, its floors, with the hashes verified there
// (rebuildNeed, bridge).
// Those segments are applied in the rebuild transaction (closeGap). If one
// scope has no such base, nothing is rebuilt, only that scope's start and
// the security warnings of others are reported, and every scope of the
// rebuild is kept as pending (sync_rebuild_pending) with the reason: pull
// then applies none of their segments, and the next sync tries again, also
// when no stream shows the invalid segments anymore. The rebuild that
// succeeds removes the state in its transaction.
//
// A scope is also rebuilt when this device left a branch of the ACL (§8.3)
// and something the scope was built from does not count under the selected
// chain (recheckScope). The positions a base must reach are then lowered to
// the segments that count (capNeed). While that check is due it runs on every
// sync, and its pending state is found anew each time.
//
// So is one whose base an older app version took although it lacks changes or holds
// some that do not count (recheckBases).
//
// If a base would lose a change this device has (errClocksFellBack), the next one is tried.
// Nothing was reset and nothing reported then. Without another base the scopes are kept
// pending as above.
func (e *Engine) revalidate(ctx context.Context, chain []*acl.Version, cp *checkpoint.Checkpoint, rep *Report) error {
	return e.untilKept(func() error { return e.revalidateOnce(ctx, chain, cp, rep) })
}

// revalidateOnce is one attempt of revalidate.
func (e *Engine) revalidateOnce(ctx context.Context, chain []*acl.Version, cp *checkpoint.Checkpoint, rep *Report) error {
	head := chain[len(chain)-1]
	self := e.self()
	found := map[db.Scope]rebuildCause{}
	var affected []db.Scope
	for _, d := range head.Devices {
		if d.Active() {
			continue
		}
		rows, err := e.DB.QueryContext(ctx, `SELECT scope, seq, COALESCE(hash, '') FROM sync_streams WHERE device_id = ?`, d.DeviceID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var s db.Scope
			var seq uint64
			var hash string
			if err := rows.Scan(&s, &seq, &hash); err != nil {
				rows.Close()
				return err
			}
			c, ok := d.Cutoff[s]
			if seq > 0 && (!ok || seq > c.Seq || (seq == c.Seq && *c.Hash != hash)) {
				affected = addScope(affected, s)
				if _, seen := found[s]; !seen {
					cause := rebuildCause{device: d.DeviceID, scope: s}
					if ok {
						cause.cutoff = &c
					}
					found[s] = cause
				}
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	stored, err := e.pendingRebuilds(ctx)
	if err != nil {
		return err
	}
	lost, err := e.lostBranches(ctx, chain)
	if err != nil {
		return err
	}
	due := len(lost.due) > 0
	// The scopes the check covers, while it is due.
	var rechecked []db.Scope
	if due {
		rechecked = readable(head, self)
	}
	if err := e.fillRests(ctx, chain); err != nil {
		return err
	}
	// It covers the bases. Without it they may be due on their own.
	if !due {
		if err := e.recheckBases(ctx, chain, lost, stored); err != nil {
			return err
		}
	}
	e.proven = due
	defer func() { e.proven = false }()
	var fine, differ []db.Scope
	for _, s := range rechecked {
		c, waits := stored[s]
		if c.branch {
			delete(stored, s)
			waits = false
		}
		cause, err := e.recheckScope(ctx, chain, lost.from, s)
		if err != nil {
			return err
		}
		if cause == nil {
			fine = append(fine, s)
			if waits {
				c.unchecked = false
				stored[s] = c
			}
			continue
		}
		differ = append(differ, s)
		affected = addScope(affected, s)
		if !waits {
			c = *cause
		}
		c.unchecked = true
		stored[s] = c
	}
	if due {
		if err := e.dropUncheckedRuns(ctx, head, lost.from, fine, differ); err != nil {
			return err
		}
	}
	// A pending scope this device can no longer read is left as it is: it
	// has no key to rebuild with, and pull does not touch it.
	for _, s := range readable(head, self) {
		if _, ok := stored[s]; ok {
			affected = addScope(affected, s)
		}
	}
	scopes := affected
	if slices.Contains(affected, db.ScopeMembersCore) {
		scopes = readable(head, self)
	}
	scopes = sortedScopes(scopes)
	for _, s := range scopes {
		e.proven = e.proven || stored[s].unchecked
	}
	e.branches = branchCheck{known: true, due: lost.due, open: differ, rebuild: scopes}
	if slices.Contains(differ, db.ScopeMembersCore) {
		e.branches.open = rechecked // all scopes are rebuilt with it
	}
	if len(affected) == 0 {
		if !due {
			return nil
		}
		judged, err := e.judgeRuns(ctx, chain, lost.from, rechecked)
		if err != nil {
			return err
		}
		return e.inTx(ctx, func(tx *sql.Tx) error {
			if err := saveJudged(ctx, tx, judged); err != nil {
				return err
			}
			if err := settleBases(ctx, tx, rechecked, lost.state); err != nil {
				return err
			}
			return settleBranches(ctx, tx, rechecked, lost.due)
		})
	}
	// If the search for a base meets a file that cannot be read now, the scopes wait as
	// without a base: with the warning found until then in any of them, or else with
	// what an earlier search found (keepUnread). If only recheckBases asks for the rebuild, the
	// sync goes on. For any other reason it ends with the error.
	onlyBases := !due && !slices.ContainsFunc(affected, func(s db.Scope) bool {
		_, revoked := found[s]
		return revoked || !stored[s].branch || stored[s].unchecked
	})
	bases := map[db.Scope]*base{}
	// How each scope starts is reported only once the rebuild happened; if
	// it does not, the scope that failed is, and of the others those with a
	// security warning (fail).
	var starts []ScopeStart
	fail := func(f failedRebuild) error {
		skipped := skippedStarts(starts)
		rep.Starts = append(rep.Starts, skipped...)
		return e.keepPending(ctx, scopes, rechecked, found, stored, f.beside(skipped), rep)
	}
	for i, s := range scopes {
		// The same base as on joining: for a scope of the pinned checkpoint
		// never an older snapshot than the rules of ADR 0005 sections 6 and 7
		// allow, which a folder writer could otherwise bring back once the
		// segments after it are compacted; and for every scope never one
		// that falls behind its floors or the streams this device verified.
		b, st, err := e.chooseBase(ctx, chain, cp, s, head)
		if err != nil {
			if !unreadable(ctx, err) {
				return err
			}
			var kept error
			switch {
			case st != nil:
				rep.Starts = append(rep.Starts, *st)
				kept = fail(failedRebuild{reason: st.Reason, warning: st.warns()})
			case len(skippedStarts(starts)) > 0:
				kept = fail(failedRebuild{reason: StartNoBase})
			default:
				kept = e.keepUnread(ctx, scopes, found, stored, rep)
			}
			if onlyBases {
				return kept
			}
			return errors.Join(err, kept)
		}
		if b == nil {
			// Without a starting state the scope cannot be rebuilt. Nothing is
			// reset (data, history and outbox stay); every scope of the
			// rebuild is kept pending and incomplete, and retried with the
			// next sync.
			f := failedRebuild{reason: StartNoBase}
			if st != nil {
				rep.Starts = append(rep.Starts, *st)
				f.reason, f.warning = st.Reason, st.warns()
			}
			if !f.warning && len(skippedStarts(starts)) == 0 {
				var later []ScopeStart
				if later, f.partial, err = e.searchLater(ctx, chain, cp, scopes, i+1); err != nil {
					return err
				}
				starts = append(starts, later...)
			}
			return fail(f)
		}
		if st != nil {
			starts = append(starts, *st)
		}
		bases[s] = b
	}
	reduced, err := e.reducedChanges(ctx)
	if err != nil {
		return err
	}
	for _, s := range scopes {
		read := lost.from > 0 || reduced
		if !read {
			// The purge of a device revoked since may lie behind its cutoff.
			if read, err = e.ownErasedMissing(ctx, s, ownSent{}); err != nil {
				return err
			}
		}
		if !read {
			continue
		}
		if bases[s].own, err = e.ownOps(ctx, chain, s); err != nil {
			return err
		}
		if !e.proven {
			continue // rebuildScopes decides once it is known which purges count
		}
		missing, err := e.ownErasedMissing(ctx, s, bases[s].own)
		if err != nil {
			return err
		}
		if missing {
			rep.Starts = append(rep.Starts, ScopeStart{Scope: s, Reason: StartRebuildBehind})
			return fail(failedRebuild{reason: StartRebuildBehind, partial: bases[s].own.unread})
		}
	}
	// What a base covers is not read again below: the verdicts recorded for it
	// may still be those of the branch left.
	var judged []judgedRun
	if e.proven && lost.from > 0 {
		all := slices.Clone(scopes)
		for _, s := range rechecked {
			all = addScope(all, s)
		}
		if judged, err = e.judgeRuns(ctx, chain, lost.from, all); err != nil {
			return err
		}
	}
	// The reset, the bases, own changes and the verified segments that
	// close each base's gap to the positions this device verified form one
	// transaction: if a stream would end short of them, nothing is reset.
	purges := 0
	err = e.inTx(ctx, func(tx *sql.Tx) (err error) {
		// First, as the bases and gaps record what they pass over.
		if err := saveJudged(ctx, tx, judged); err != nil {
			return err
		}
		if purges, err = e.rebuildFromBases(ctx, tx, head, scopes, bases); err != nil {
			return err
		}
		passed := slices.DeleteFunc(slices.Clone(rechecked), func(s db.Scope) bool { return bases[s] != nil && bases[s].stillDue })
		if err := settleBases(ctx, tx, passed, lost.state); err != nil {
			return err
		}
		return settleBranches(ctx, tx, rechecked, lost.due)
	})
	if errors.As(err, new(errClocksFellBack)) {
		return err
	}
	var short errGapLost
	if errors.As(err, &short) {
		// No security warning for this: chooseBase already checked that every
		// base chains from its frontier to the verified streams without a
		// fork (one it skipped is in starts). Falling short now means the
		// folder lacks segments (not yet synced or compacted), a state honest
		// devices and folders produce; the next sync tries again.
		rep.Starts = append(rep.Starts, ScopeStart{Scope: short.scope, Reason: StartRebuildBehind})
		return fail(failedRebuild{reason: StartRebuildBehind, partial: bases[short.scope].own.unread})
	}
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		// Nothing was reset, but the data is known to be wrong: the scopes stay
		// incomplete, also after a restart. One already pending keeps its state,
		// unless a fork was skipped.
		have, perr := e.pendingRebuilds(ctx)
		if perr != nil {
			return errors.Join(err, perr)
		}
		f := failedRebuild{reason: StartRebuildFailed}.beside(skippedStarts(starts))
		open := slices.DeleteFunc(slices.Clone(scopes), func(s db.Scope) bool { _, ok := have[s]; return ok && !f.warning })
		return errors.Join(err, e.markPending(ctx, open, nil, found, stored, f))
	}
	e.branches.rebuild = nil
	rep.ReadBack += purges
	rep.Rebuilt = append(rep.Rebuilt, scopes...)
	rep.Starts = append(rep.Starts, starts...)
	return nil
}

// searchLater looks through scopes from index from on, which a rebuild that failed
// without a warning has not reached, if one of scopes is pending with a security warning.
// The warning is stored for all of them alike, so only this tells whether it still holds:
// whoever takes the base of an earlier scope away must not take it back. It returns the
// starts with a warning. unread: a file it needed cannot be read now, so the stored
// warning stays. That is no error, as the rebuild had failed before.
func (e *Engine) searchLater(ctx context.Context, chain []*acl.Version, cp *checkpoint.Checkpoint, scopes []db.Scope, from int) (found []ScopeStart, unread bool, err error) {
	if warned, err := e.warnedPending(ctx, scopes); err != nil || !warned {
		return nil, false, err
	}
	for _, s := range scopes[from:] {
		_, st, err := e.chooseBase(ctx, chain, cp, s, chain[len(chain)-1])
		if err != nil {
			if !unreadable(ctx, err) {
				return nil, false, err
			}
			unread = true
		}
		if st != nil && st.warns() {
			found = append(found, *st)
		}
	}
	return found, unread, nil
}

// keepPending stores that the rebuild of scopes is pending after it failed
// as f says, and reports them incomplete. rechecked are the scopes checked
// after a branch of the ACL was left; those not in scopes are fine.
func (e *Engine) keepPending(ctx context.Context, scopes, rechecked []db.Scope, found, stored map[db.Scope]rebuildCause, f failedRebuild, rep *Report) error {
	settled := slices.DeleteFunc(slices.Clone(rechecked), func(s db.Scope) bool { return slices.Contains(scopes, s) })
	if err := e.markPending(ctx, scopes, settled, found, stored, f); err != nil {
		return err
	}
	for _, s := range scopes {
		rep.Incomplete = addScope(rep.Incomplete, s)
	}
	return nil
}

// keepUnread is keepPending after a search that a file which cannot be read now
// stopped without a result. So a scope already pending keeps its reason and its
// security warning; only a search that reads everything replaces them.
func (e *Engine) keepUnread(ctx context.Context, scopes []db.Scope, found, stored map[db.Scope]rebuildCause, rep *Report) error {
	have, err := e.pendingRebuilds(ctx)
	if err != nil {
		return err
	}
	open := slices.DeleteFunc(slices.Clone(scopes), func(s db.Scope) bool { _, ok := have[s]; return ok })
	if err := e.markPending(ctx, open, nil, found, stored, failedRebuild{reason: StartNoBase}); err != nil {
		return err
	}
	for _, s := range scopes {
		rep.Incomplete = addScope(rep.Incomplete, s)
	}
	return nil
}

// rowQuerier is a *sql.DB or a *sql.Tx.
type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// revokedUpTo maps every device revoked in head to the highest seq of its
// stream of scope that still counts as verified for the last verified state
// of a rebuild: its cutoff, one less when this device's stream stands at the
// cutoff with another segment than the cutoff's, and 0 without a cutoff for
// the scope. Ops beyond it are not taken as verified (§17.4).
func revokedUpTo(ctx context.Context, tx rowQuerier, head *acl.Version, s db.Scope) (map[string]uint64, error) {
	out := map[string]uint64{}
	for _, d := range head.Devices {
		if d.Active() {
			continue
		}
		c, ok := d.Cutoff[s]
		if !ok || c.Seq == 0 {
			out[d.DeviceID] = 0
			continue
		}
		out[d.DeviceID] = c.Seq
		var seq uint64
		var hash string
		err := tx.QueryRowContext(ctx, `SELECT seq, COALESCE(hash, '') FROM sync_streams WHERE device_id = ? AND scope = ?`,
			d.DeviceID, s).Scan(&seq, &hash)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err == nil && seq == c.Seq && (c.Hash == nil || *c.Hash != hash) {
			out[d.DeviceID] = c.Seq - 1
		}
	}
	return out, nil
}

// rebuildScopes rebuilds scopes from bases in tx (rebuild), closes the gaps to
// the positions this device verified, and ends the wait for a rebuild. It
// returns errGapLost if a stream would end short of them, or if a purge that erased
// values from the own history is gone and they cannot be read back now: they would
// be empty here, and takeBack could send them like that later. It does not see whether an open
// base lacks a change: the caller has to call readHeld before it changes anything in tx, and
// checkHeld after this.
func (e *Engine) rebuildScopes(ctx context.Context, tx *sql.Tx, head *acl.Version, scopes []db.Scope, bases map[db.Scope]*base) error {
	lacking := map[db.Scope]map[ownRef]bool{}
	for _, s := range scopes {
		var err error
		if lacking[s], err = ownErased(ctx, tx, e.self(), s, bases[s].own); err != nil {
			return err
		}
	}
	if err := forgetDueSnapshots(ctx, tx, scopes); err != nil {
		return err
	}
	restored, err := e.rebuild(ctx, tx, head, scopes, bases)
	if err != nil {
		return err
	}
	for _, s := range scopes {
		if err := e.closeGap(ctx, tx, head, s, bases[s]); err != nil {
			return err
		}
	}
	// An own change, such as a deletion, may have waited for a row that only
	// closeGap brought. The sync may end before pull tries it again.
	a := replica.NewApplier(ctx, tx)
	if _, err := a.RetryPending(scopes); err != nil {
		return err
	}
	if err := a.Finish(); err != nil {
		return err
	}
	for _, s := range scopes {
		if len(lacking[s]) == 0 {
			continue
		}
		still, err := ownErased(ctx, tx, e.self(), s, bases[s].own)
		if err != nil {
			return err
		}
		for r := range lacking[s] {
			if !still[r] {
				return errGapLost{s}
			}
		}
	}
	if err := saveRestored(ctx, tx, restored); err != nil {
		return err
	}
	if err := completeOutbox(ctx, tx, e.self(), scopes, bases); err != nil {
		return err
	}
	// Rows of scopes that are not rebuilt may refer to rows that are gone.
	if err := replica.DetachOrphans(ctx, tx); err != nil {
		return err
	}
	return clearPending(ctx, tx, scopes)
}

// restoredOp is the entry id of sync_history with the values its segment holds.
type restoredOp struct {
	id int64
	op op.Op
}

// saveRestored puts the values of ops back into the history: once the purge that
// erased them is gone, nothing tells the next rebuild that they are missing. It
// runs after every purge that counts was applied, whose values stay erased. While
// such a purge waits for its row, the entry stays as it is.
func saveRestored(ctx context.Context, tx *sql.Tx, ops []restoredOp) error {
	for _, r := range ops {
		if err := replica.ScrubOp(ctx, tx, &r.op); err != nil {
			return err
		}
		raw, err := json.Marshal(r.op)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sync_history AS h SET op = ? WHERE id = ? AND NOT `+purgeWaits, string(raw), r.id); err != nil {
			return err
		}
	}
	return nil
}

// reducedChanges reports whether a change that was taken back from a void segment
// lost columns to a purge.
func (e *Engine) reducedChanges(ctx context.Context) (bool, error) {
	var found bool
	err := e.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sync_outbox WHERE taken_back >= ?)`, replica.OutboxReduced).Scan(&found)
	return found, err
}

// completeOutbox gives the changes in the outbox that were taken back from a void
// segment all their columns again, also those with none left, apart from what a
// purge that counts after the rebuild in tx erases, also while that waits for its
// row, or was read back from an own segment just before (readBackBasePurges). If no
// such purge is left and one cannot be completed because its segment
// cannot be read now, it returns errGapLost: the row is back without the change,
// and no later rebuild would bring it. If no key will open the segment
// (ownContent.final), waiting does not help: what is left of the change then
// counts as one that was never sent.
func completeOutbox(ctx context.Context, tx *sql.Tx, self string, scopes []db.Scope, bases map[db.Scope]*base) error {
	entries, err := readOutbox(ctx, tx)
	if err != nil {
		return err
	}
	for _, en := range entries {
		if en.taken == replica.OutboxOwn || !slices.Contains(scopes, en.scope) {
			continue
		}
		var waits bool
		if err := tx.QueryRowContext(ctx, `SELECT `+purgeWaits+` FROM (SELECT ? AS scope, ? AS tbl, ? AS pk) h`,
			en.scope, en.op.T, op.EncodePK(en.op.PK)).Scan(&waits); err != nil {
			return err
		}
		whole, readable := takenBackOp(en, bases[en.scope].own)
		dropped, err := replica.DropPurged(ctx, tx, &whole, waits)
		if err != nil {
			return err
		}
		if !readable {
			marks, err := store.PurgeMarks(ctx, tx, en.op.T, op.EncodePK(en.op.PK))
			if err != nil {
				return err
			}
			if en.taken >= replica.OutboxReduced && len(marks) == 0 && !waits {
				if !bases[en.scope].own.read[en.from] {
					return errGapLost{en.scope}
				}
				if len(whole.Set) == 0 {
					_, err = tx.ExecContext(ctx, `DELETE FROM sync_outbox WHERE seq = ?`, en.id)
				} else {
					err = replica.UpdateOutbox(ctx, tx, en.id, whole, replica.OutboxOwn)
				}
				if err != nil {
					return err
				}
				continue
			}
			dropped = dropped || en.taken >= replica.OutboxReduced
		}
		if err := replica.UpdateOutbox(ctx, tx, en.id, whole, replica.TakenBackState(true, dropped, &whole)); err != nil {
			return err
		}
		if waits {
			if err := replica.ReducePending(ctx, tx, en.scope, self, whole); err != nil {
				return err
			}
		}
	}
	return nil
}

// takenBackOp returns the change en of the outbox with all its columns, as the
// void segment it was taken back from holds it, or as it is and false if own lacks
// that one. A later segment may hold only the rest a purge had left.
func takenBackOp(en outboxEntry, own ownSent) (op.Op, bool) {
	o := en.op
	w, ok := own.at[ownRef{en.from, o.HLC}]
	ok = ok && sameRow(o, w) && o.Purge == nil && w.Purge == nil
	if ok {
		o = w
	}
	o.Set = maps.Clone(o.Set)
	return o, ok
}

// rebuild resets the derived state of scopes and rebuilds it from their
// snapshots and this device's own changes; the streams of other devices are
// then replayed from the snapshot frontiers by closeGap and the following pull.
// It returns the own changes whose values the history lacks (saveRestored).
func (e *Engine) rebuild(ctx context.Context, tx *sql.Tx, head *acl.Version, scopes []db.Scope, bases map[db.Scope]*base) ([]restoredOp, error) {
	self := e.self()
	// Read in tx: a change made just before it would otherwise be missing in
	// the rebuilt data.
	outbox, err := readOutbox(ctx, tx)
	if err != nil {
		return nil, err
	}
	// Before anything is reset: the copy of this device's purge marks and its
	// last verified state of each scope, which the snapshot's marks are
	// compared with below (ADR 0004 section 2.1, "Rebuild and return"). If it
	// cannot be written, the transaction fails and nothing is reset.
	for _, s := range scopes {
		upTo, err := revokedUpTo(ctx, tx, head, s)
		if err != nil {
			return nil, err
		}
		// Neither do ops beyond what counts under the selected chain (capNeed).
		for d, t := range bases[s].need {
			if q, ok := upTo[d]; !ok || t.seq < q {
				upTo[d] = t.seq
			}
		}
		if err := replica.SaveRebuildCopy(ctx, tx, s, self, upTo); err != nil {
			return nil, err
		}
	}
	var tables []string
	for _, t := range db.SyncedTables {
		for _, s := range scopes {
			if t.Scope == s {
				tables = append(tables, t.Name)
			}
		}
	}
	for i := len(tables) - 1; i >= 0; i-- {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+tables[i]); err != nil {
			return nil, err
		}
	}
	for _, t := range tables {
		for _, q := range []string{`DELETE FROM sync_field_clock WHERE tbl = ?`, `DELETE FROM sync_conflicts WHERE tbl = ?`} {
			if _, err := tx.ExecContext(ctx, q, t); err != nil {
				return nil, err
			}
		}
	}
	for _, s := range scopes {
		for _, q := range []string{
			`DELETE FROM sync_pending WHERE scope = ?`,
			`DELETE FROM sync_history WHERE scope = ? AND device_id != ?`,
			`DELETE FROM sync_streams WHERE scope = ? AND device_id != ?`,
		} {
			if _, err := tx.ExecContext(ctx, q, s, self); err != nil {
				return nil, err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sync_scopes WHERE scope = ?`, s); err != nil {
			return nil, err
		}
	}
	for _, s := range scopes {
		if err := e.loadBase(ctx, tx, s, bases[s]); err != nil {
			return nil, err
		}
	}
	if e.proven {
		// Under another branch of the ACL other segments may be void: the
		// streams are read again behind the bases. What a base covers stays
		// recorded for the check of snapshots.
		for _, s := range scopes {
			runs, err := voidRuns(ctx, tx, s)
			if err != nil {
				return nil, err
			}
			for _, r := range runs {
				if r.device == self || r.last <= bases[s].hdr.Streams[r.device].Seq {
					continue
				}
				if err := dropRunsAt(ctx, tx, r.device, s, r.first, r.last); err != nil {
					return nil, err
				}
			}
		}
	}
	// Every purge of the snapshots is listed and compared with the copy, not
	// with the state just loaded; admin devices warn about each one this
	// device did not hold. members.core is loaded by now, so the members of
	// the other scopes resolve against the snapshot's state, as on joining.
	for _, s := range scopes {
		if err := replica.CompareRebuildMarks(ctx, tx, s, bases[s].hdr.DeviceID, bases[s].state); err != nil {
			return nil, err
		}
	}
	// This device's own changes: those already written to segments (from
	// history, in order) and those still in the outbox.
	a := replica.NewApplier(ctx, tx)
	apply := func(s db.Scope, ch replica.Change) error {
		res, err := a.Apply(ch)
		if err != nil {
			return err
		}
		if res.Pending != "" {
			return replica.AddPending(ctx, tx, s, ch, res.Pending)
		}
		return nil
	}
	var restored []restoredOp
	// restore puts the values its segment seq holds into o, stored as raw.
	restore := func(s db.Scope, id int64, seq uint64, o *op.Op, raw string) error {
		written, ok := bases[s].own.at[ownRef{seq, o.HLC}]
		if !ok {
			return nil
		}
		restoreValues(o, written)
		if err := replica.ScrubOp(ctx, tx, o); err != nil {
			return err
		}
		now, err := json.Marshal(o)
		if err != nil {
			return err
		}
		if string(now) != raw {
			restored = append(restored, restoredOp{id, *o})
		}
		return nil
	}
	for _, s := range scopes {
		rows, err := tx.QueryContext(ctx,
			`SELECT id, seq, clock_epoch, op FROM sync_history WHERE scope = ? AND device_id = ? ORDER BY id`, s, self)
		if err != nil {
			return nil, err
		}
		type own struct {
			id    int64
			seq   uint64
			epoch uint64
			raw   string
		}
		var owns []own
		for rows.Next() {
			var o own
			if err := rows.Scan(&o.id, &o.seq, &o.epoch, &o.raw); err != nil {
				rows.Close()
				return nil, err
			}
			owns = append(owns, o)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		for _, o := range owns {
			parsed, err := decodeOp(o.raw)
			if err != nil {
				return nil, fmt.Errorf("own history: %w", err)
			}
			if err := restore(s, o.id, o.seq, &parsed, o.raw); err != nil {
				return nil, err
			}
			if err := apply(s, replica.FromOp(parsed, o.epoch, self)); err != nil {
				return nil, err
			}
		}
		for _, en := range outbox {
			if en.scope != s {
				continue
			}
			o := en.op
			if en.taken != replica.OutboxOwn {
				// What a purge took from it comes back, unless one that counts
				// erases it again below (completeOutbox).
				o, _ = takenBackOp(en, bases[s].own)
			}
			if len(o.Set) == 0 && o.Purge == nil {
				continue
			}
			if err := apply(s, replica.FromOp(o, en.clockEpoch, self)); err != nil {
				return nil, err
			}
		}
	}
	if _, err := a.RetryPending(scopes); err != nil {
		return nil, err
	}
	return restored, a.Finish()
}
