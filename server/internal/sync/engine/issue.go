package engine

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// This file derives the content of the enrollment checkpoint on the
// approving admin device (ADR 0005, section 2): per scope the newest valid
// snapshot and one floor per stream, both from state this device verified.
// Package club writes the checkpoint and calls back for it.

// Why an approval fails before anything is written, wrapped in a
// ScopeNotReadyError that names the scope.
var (
	// ErrScopeNotStarted: this device has no starting state of the scope.
	ErrScopeNotStarted = errors.New("this device has not received the area yet")
	// ErrScopeUnchecked: this device left a branch of the ACL and has not
	// checked or rebuilt the scope under the selected chain yet (§8.3), so its
	// positions must not become floors. It is an ErrScopeNotStarted: the next
	// sync, or a base snapshot, resolves it. The same goes for a scope without
	// any valid snapshot whose base is due to be checked (baserecheck.go), and for one
	// whose state could not be looked at for missing changes yet (fillbelow.go).
	ErrScopeUnchecked = fmt.Errorf("%w: its data has to be checked again after the access list changed", ErrScopeNotStarted)
	// ErrFloorsOpen: this device has not reached every floor of its own
	// enrollment checkpoint in the scope, so it does not hand the scope on. It
	// is an ErrScopeNotStarted: the missing files have to arrive.
	ErrFloorsOpen = fmt.Errorf("%w: changes named at its own admission are still missing", ErrScopeNotStarted)
	// ErrScopeUnverified: the state of the scope on this device is marked as not
	// verified (scopemarks.go), so it hands nothing on, whatever snapshot is in the
	// folder. It is an ErrScopeNotStarted: no verified state is here.
	ErrScopeUnverified = fmt.Errorf("%w: its data on this device was never verified, so another admin device has to approve", ErrScopeNotStarted)
	// ErrSnapshotGap: from the newest snapshot (without one, from the first
	// segment) a new device would not reach every floor, since a change file in
	// between is not in the folder, and this device cannot write a snapshot that
	// closes the gap now. The message names the first such file. The file has to
	// come back, or another admin device approve.
	ErrSnapshotGap = errors.New("a change file that a new device needs is missing in the folder")
	// ErrSnapshotConflict: the newest signed snapshot contradicts a stream
	// position this device verified. Security warning naming the author.
	ErrSnapshotConflict = errors.New("the newest snapshot contradicts the verified state of this device")
	// ErrSnapshotPurges: the newest snapshot carries purges this app version
	// does not apply yet (section 2: never skipped for an older one).
	ErrSnapshotPurges = errors.New("the newest snapshot contains erasures this app version cannot apply yet; update the app")
	// ErrSnapshotNewer: the newest snapshot was written by a newer app.
	ErrSnapshotNewer = errors.New("the newest snapshot needs a newer app version; update the app")
	// ErrSnapshotACLPending: the newest snapshot names an ACL version that
	// has not arrived here yet.
	ErrSnapshotACLPending = errors.New("the newest snapshot names an access list this device has not received yet")
	// ErrSnapshotSegment: a segment file in the folder does not match the
	// newest signed snapshot, which this device cannot tell from its own
	// state. Either the file was replaced or the stream forked; nobody is
	// blamed, since any folder writer can cause it.
	ErrSnapshotSegment = errors.New("a change file in the folder does not match the newest snapshot")
	// ErrSnapshotUnchecked: the newest snapshot may hold changes that do not
	// count, and that cannot be ruled out: it may stem from a branch of the
	// ACL the root key decided against (§8.3) while a change file it covers
	// is missing, or it covers a void segment without a replay that proves
	// its state (§15.1), and this device has no usable snapshot of its own to
	// pin instead and cannot write one now. It is an ErrSnapshotSegment: the
	// file has to come back, or another admin device approve.
	ErrSnapshotUnchecked = fmt.Errorf("%w: it may hold changes without authority, and a file needed to rule that out is missing; it has to come back, or another admin device that has read it has to approve", ErrSnapshotSegment)
)

// ScopeNotReadyError says why the checkpoint of an approval cannot name a
// scope.
type ScopeNotReadyError struct {
	Scope db.Scope
	// Author is the snapshot author ErrSnapshotConflict warns about, or "".
	Author string
	Err    error
}

func (e *ScopeNotReadyError) Error() string {
	if e.Author != "" {
		return fmt.Sprintf("engine: scope %s, snapshot by device %s: %v", e.Scope, e.Author, e.Err)
	}
	return fmt.Sprintf("engine: scope %s: %v", e.Scope, e.Err)
}

func (e *ScopeNotReadyError) Unwrap() error { return e.Err }

// Approve admits the device of a pinned join request and writes its
// enrollment checkpoint (club.ApproveWithCheckpoint). The Approval may be
// returned together with an error: the device is then in the ACL, and a
// further call or ResumeApprovals finishes what is left.
func (e *Engine) Approve(ctx context.Context, deviceID, code string) (*club.Approval, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	defer e.withKeys()()
	return e.Club.ApproveWithCheckpoint(ctx, deviceID, code, e.scopeStarts)
}

// ResumeApprovals finishes approvals interrupted after their ACL version was
// published (club.ResumeCheckpoints).
func (e *Engine) ResumeApprovals(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	defer e.withKeys()()
	return e.Club.ResumeCheckpoints(ctx, e.scopeStarts)
}

// scopeStarts is the club.ScopeStarts of this engine. It runs with e.mu and
// the club's lock held, so scope keys come from the view.
func (e *Engine) scopeStarts(ctx context.Context, v club.CheckpointView) (map[db.Scope]checkpoint.Scope, error) {
	e.scopeKey = v.ScopeKey
	defer func() { e.scopeKey = nil }()
	out := map[db.Scope]checkpoint.Scope{}
	// An approval that fails for one scope writes no snapshot of another one: every
	// scope is looked at before the first snapshot is written.
	var write []db.Scope
	ready := map[db.Scope]start{}
	for _, s := range db.Scopes {
		if !v.ACL.Perm(v.DeviceID, s).CanRead() {
			continue
		}
		st, err := e.planStart(ctx, v.Chain, s, true)
		if err != nil {
			return nil, err
		}
		if st.writes {
			write = append(write, s)
			continue
		}
		ready[s] = st
	}
	for _, s := range write {
		sc, err := e.scopeStart(ctx, v.Chain, s)
		if err != nil {
			return nil, err
		}
		out[s] = sc
	}
	for s, st := range ready {
		if err := e.recordFloors(ctx, s, st.floors); err != nil {
			return nil, err
		}
		out[s] = st.entry
	}
	return out, nil
}

// start is what planStart found for one scope.
type start struct {
	entry  checkpoint.Scope
	floors startFloors // the floors entry names
	// writes is set by a dry run: a snapshot has to be written first, so entry is not
	// known yet.
	writes bool
}

// scopeStart returns the checkpoint entry of scope s: the newest valid
// snapshot with its floors, or kind "streams" with the own positions when
// the folder holds no valid snapshot and this device cannot write one. While
// newer snapshots are not checkable, it takes one of this device's own. It
// writes one first if need be (pinNewest, writeToPin), also if a new device
// would not reach every floor from the newest one. It records the floors for
// later approvals (startfloors.go).
func (e *Engine) scopeStart(ctx context.Context, chain []*acl.Version, s db.Scope) (checkpoint.Scope, error) {
	st, err := e.planStart(ctx, chain, s, false)
	if err != nil {
		return checkpoint.Scope{}, err
	}
	return st.entry, e.recordFloors(ctx, s, st.floors)
}

// planStart is scopeStart without recording the floors of the entry. With dry set it
// writes no snapshot, but reports that scopeStart would write one and find a start
// then, as far as that can be told before.
func (e *Engine) planStart(ctx context.Context, chain []*acl.Version, s db.Scope, dry bool) (start, error) {
	none := start{}
	refuse := func(why error) (start, error) {
		return none, &ScopeNotReadyError{Scope: s, Err: why}
	}
	ok, err := e.hasBase(ctx, s)
	if err != nil {
		return none, err
	}
	if !ok {
		return refuse(ErrScopeNotStarted)
	}
	// First of all, as it is no matter which snapshot is in the folder: nothing this
	// device verified speaks for one of them, nor for its own positions.
	marks, err := e.scopeMarks(ctx)
	if err != nil {
		return none, err
	}
	if marks[s] != "" {
		return refuse(ErrScopeUnverified)
	}
	lost, err := e.lostBranches(ctx, chain)
	if err != nil {
		return none, err
	}
	pending, err := e.pendingRebuilds(ctx)
	if err != nil {
		return none, err
	}
	if len(lost.due) > 0 || pending[s].unchecked {
		return refuse(ErrScopeUnchecked)
	}
	// This device lacks changes an admin had verified when it joined, whoever wrote
	// the newest snapshot (ADR 0014, "The issues that follow").
	open, err := UnreachedFloorScopes(ctx, e.DB)
	if err != nil {
		return none, err
	}
	if slices.Contains(open, s) {
		return refuse(ErrFloorsOpen)
	}
	missing, err := MissingOwnScopes(ctx, e.DB)
	if err != nil {
		return none, err
	}
	if slices.Contains(missing, s) {
		return refuse(ErrOwnChangesMissing)
	}
	// This device may lack changes below its positions, and then so do the snapshots it
	// wrote. If it does, it owes one from here on (ADR 0015, section 6).
	if done, err := e.fillForStart(ctx, chain, s); err != nil {
		return none, err
	} else if !done {
		return refuse(ErrScopeUnchecked)
	}
	// A snapshot of this device that is written but not in the folder may be the
	// one that replaces an incomplete one there: the debt is cleared when it is
	// queued (writePeriodic), and pinNewest reads only the folder. So it is
	// uploaded first, and while it waits the scope has no start.
	if waiting, err := e.queuedSnapshot(ctx, s); err != nil {
		return none, err
	} else if waiting {
		// Why it failed does not matter here: the next sync reports it.
		_, _ = replica.Upload(ctx, e.DB, e.Tr)
		if waiting, err = e.queuedSnapshot(ctx, s); err != nil {
			return none, err
		} else if waiting {
			return refuse(ErrSnapshotOwed)
		}
	}
	// The newest snapshot may be one of this device that lacks changes it read
	// back since (owedSnapshot): the new device would start without them. Only
	// a device that may author snapshots of the scope can have a valid one.
	head := chain[len(chain)-1]
	planned := "" // the HLC of the owed snapshot a dry run does not write
	if self := e.self(); head.IsAdmin(self) && head.Perm(self, s).CanWrite() {
		owed, err := e.owedSnapshot(ctx, s)
		if err != nil {
			return none, err
		}
		if owed {
			if wrote, err := e.writeToPin(ctx, chain, s, "", dry); err != nil {
				return none, err
			} else if !wrote {
				return refuse(ErrSnapshotOwed)
			} else if dry {
				if planned, err = e.nextSnapshotHLC(ctx, s); err != nil {
					return none, err
				}
			}
		}
	}
	st, lacks, err := e.pinNewest(ctx, chain, s, planned)
	if err != nil {
		return none, err
	}
	if lacks == nil && st.entry.Kind == checkpoint.KindSnapshot {
		st.writes = planned != ""
		return st, nil
	}
	// Also instead of kind "streams": with that the new device waits until
	// somebody writes a snapshot, and nobody vouches for the one it then takes.
	var l noStart
	if lacks != nil {
		l = *lacks
		if !dry {
			// Before the snapshot the floors come from is replaced: otherwise they
			// would be lost if the app stops right after that.
			if err := e.recordFloors(ctx, s, l.floors); err != nil {
				return none, err
			}
		}
	}
	wrote, err := e.writeToPin(ctx, chain, s, l.after, dry)
	if err != nil {
		return none, err
	}
	if wrote && dry {
		return start{writes: true}, nil
	}
	if wrote {
		if st, lacks, err = e.pinNewest(ctx, chain, s, ""); err != nil {
			return none, err
		}
	}
	if lacks != nil {
		return refuse(lacks.why)
	}
	return st, nil
}

// pinNewest is scopeStart for a scope this device may vouch for. If
// snapshots are not checkable (snapUnchecked), it pins this device's own
// newest usable one instead, whatever other ones are newer, while it is
// younger than maxOwnPinAge (ADR 0010, section 4).
//
// It passes over this device's own snapshots from before its floor (snapshotFloor),
// whatever became of the corrected one. With a floor it never returns kind "streams"
// either: the first data of the club is in snapshots only (§15.4).
//
// The new device has to reach every floor from what is pinned, so no segment file it
// needs for that may be missing (firstMissing). Nor is kind "streams" a start while
// the base of the scope is due to be checked: the device has no snapshot then, and
// this one would never write one.
//
// If a new snapshot has to be written first, lacks names the reason and the floors that
// stay: at least those of the one it replaces, which another device may have written
// ahead of this one. The caller records them, and every call keeps the recorded ones
// (raiseToEarlier). If they could not be reached from this device's own positions
// either, err says so, and nothing is written in vain.
//
// planned is "", or the HLC of a snapshot this device is about to write, which then
// counts as if it were in the folder. If that is the one to pin, the entry names no file.
func (e *Engine) pinNewest(ctx context.Context, chain []*acl.Version, s db.Scope, planned string) (st start, lacks *noStart, err error) {
	none := start{}
	head := chain[len(chain)-1]
	unchecked := false
	pos, err := e.ownPositions(ctx, head, s) // where a new snapshot would lie
	if err != nil {
		return none, nil, err
	}
	floors, err := e.verifiedFloors(ctx, s, pos)
	if err != nil {
		return none, nil, err
	}
	if err := e.raiseToEarlier(ctx, head, s, floors); err != nil {
		return none, nil, err
	}
	instead := func(l noStart) (start, *noStart, error) {
		if path, err := e.firstMissing(ctx, head, s, pos, floors.pos); err != nil {
			return none, nil, err
		} else if path != "" {
			return none, nil, &ScopeNotReadyError{Scope: s, Err: l.why}
		}
		l.floors = floors
		return none, &l, nil
	}
	pinPlanned := func() (start, *noStart, error) {
		path, err := e.firstMissing(ctx, head, s, pos, floors.pos)
		if err == nil && path != "" {
			err = &ScopeNotReadyError{Scope: s, Err: floors.gapAt(path, e.self())}
		}
		return start{entry: checkpoint.Scope{Kind: checkpoint.KindSnapshot}, floors: floors}, nil, err
	}
	floor := ""
	if self := e.self(); head.IsAdmin(self) && head.Perm(self, s).CanWrite() {
		// Otherwise none of its own is valid, and it cannot write another one.
		if floor, err = e.snapshotFloor(ctx, e.DB, s); err != nil {
			return none, nil, err
		}
	}
	cands, err := e.snapshotFiles(ctx, s)
	if err != nil {
		return none, nil, err
	}
	for _, c := range slices.Backward(cands) {
		if c.en.HLC < planned {
			return pinPlanned()
		}
		if e.superseded(c.en, floor) {
			continue
		}
		raw, err := e.get(ctx, c.path)
		if errors.Is(err, transport.ErrNotExist) {
			continue
		}
		if err != nil {
			return none, nil, err
		}
		b, issue, err := e.checkSnapshot(ctx, chain, c.en, raw)
		if err != nil {
			return none, nil, err
		}
		var hdr *segment.SnapshotHeader
		switch issue {
		case snapOK, snapUnchecked:
			// For snapUnchecked every other check passed, so an admin device
			// signed it: it may contradict what this device verified.
			hdr = b.hdr
		case snapNoKey:
			return none, nil, &ScopeNotReadyError{Scope: s, Err: club.ErrMissingKey}
		case snapWaiting:
			// Only a snapshot an admin device really signed may stop the
			// approval; any other file is not a valid snapshot.
			h := e.signedSnapshot(chain, c.en, raw)
			switch {
			case h == nil:
				continue
			case versionAt(chain, h.ACLVersion) == nil:
				return none, nil, &ScopeNotReadyError{Scope: s, Err: ErrSnapshotACLPending}
			case h.Schema > segment.SchemaVersion:
				return none, nil, &ScopeNotReadyError{Scope: s, Err: ErrSnapshotNewer}
			}
			return none, nil, &ScopeNotReadyError{Scope: s, Err: ErrSnapshotPurges}
		case snapInvalid:
			// A signed snapshot also fails §15.1 when its frontier names
			// another hash than the segment in the folder. If this device
			// verified that segment, the author forked: a warning, not a
			// file to skip.
			if hdr = e.signedSnapshot(chain, c.en, raw); hdr == nil || versionAt(chain, hdr.ACLVersion) == nil {
				continue
			}
		default:
			continue
		}
		conflict, err := e.contradicts(ctx, head, s, pos, hdr.Streams)
		if err == nil && !conflict {
			conflict, err = e.contradicts(ctx, head, s, floors.known(hdr.DeviceID, e.self()), hdr.Streams)
		}
		if err != nil {
			return none, nil, err
		}
		if conflict {
			return none, nil, &ScopeNotReadyError{Scope: s, Author: hdr.DeviceID, Err: ErrSnapshotConflict}
		}
		if issue == snapInvalid {
			replaced, err := e.segmentMismatch(ctx, chain, hdr)
			if err != nil {
				return none, nil, err
			}
			if replaced {
				// Not skipped for an older snapshot, which a compaction may
				// delete before the device has joined (section 2).
				return none, nil, &ScopeNotReadyError{Scope: s, Err: ErrSnapshotSegment}
			}
			continue
		}
		if unchecked = unchecked || issue == snapUnchecked; unchecked {
			// Not skipped for just any older one, for the same reason.
			ts, err := hlc.Parse(hdr.HLC)
			if err != nil {
				return none, nil, err
			}
			// Nor an own one from the future, whose age is not known.
			if issue != snapOK || hdr.DeviceID != e.self() || ts.Time().After(e.Now().Add(hlc.MaxDrift)) {
				continue
			}
			if e.Now().Sub(ts.Time()) >= maxOwnPinAge {
				// What is older still does not matter: a new one is written.
				return instead(noStart{why: ErrSnapshotUnchecked})
			}
		}
		// Per stream the higher of the own position and the header's.
		floors.raiseTo(hdr, e.self(), pos)
		path, err := e.firstMissing(ctx, head, s, hdr.Streams, floors.pos)
		if err != nil {
			return none, nil, err
		}
		switch {
		case path == "":
		case unchecked:
			// It is one of its own: an older one does not reach further.
			return instead(noStart{why: ErrSnapshotUnchecked})
		default:
			return instead(noStart{why: floors.gapAt(path, e.self()), after: c.en.HLC})
		}
		fl, err := floorsOf(floors.pos)
		return start{floors: floors, entry: checkpoint.Scope{Kind: checkpoint.KindSnapshot,
			Snapshot: &checkpoint.SnapshotRef{Path: c.path, Hash: sha256.Sum256(raw)}, Frontiers: fl}}, nil, err
	}
	if planned != "" {
		return pinPlanned()
	}
	if unchecked {
		return instead(noStart{why: ErrSnapshotUnchecked})
	}
	if floor != "" {
		return instead(noStart{why: ErrSnapshotOwed})
	}
	due, err := DueBaseScopes(ctx, e.DB)
	if err != nil {
		return none, nil, err
	}
	if slices.Contains(due, s) {
		return instead(noStart{why: ErrScopeUnchecked})
	}
	if path, err := e.firstMissing(ctx, head, s, nil, floors.pos); err != nil {
		return none, nil, err
	} else if path != "" {
		return instead(noStart{why: floors.gapAt(path, e.self())})
	}
	fl, err := floorsOf(floors.pos)
	return start{floors: floors, entry: checkpoint.Scope{Kind: checkpoint.KindStreams, Frontiers: fl}}, nil, err
}

// signedSnapshot returns the header of the snapshot raw at en if it is
// signed by a device that may author it in the head, and also in the version
// it names if that is known; nil otherwise. It checks nothing else.
func (e *Engine) signedSnapshot(chain []*acl.Version, en layout.Entry, raw []byte) *segment.SnapshotHeader {
	head := chain[len(chain)-1]
	f, err := segment.Parse(raw)
	if err != nil {
		return nil
	}
	h, err := f.SnapshotHeader()
	if err != nil || h.Scope != en.Scope || h.Epoch != en.Epoch || h.HLC != en.HLC || h.DeviceID != en.DeviceID ||
		h.ClubID != e.Club.Genesis().ClubID {
		return nil
	}
	for _, v := range []*acl.Version{head, versionAt(chain, h.ACLVersion)} {
		if v != nil && (!v.IsAdmin(h.DeviceID) || !v.Perm(h.DeviceID, h.Scope).CanWrite()) {
			return nil
		}
	}
	pub, err := wire.ParsePublicKey(head.Device(h.DeviceID).SignPub)
	if err != nil || f.Verify(pub) != nil {
		return nil
	}
	return h
}

// segmentMismatch reports whether the signed snapshot header h, whose ACL
// version is known, fails §15.1 because a segment file at one of its
// frontiers has another hash, and not already because its epoch, a stream
// or a frontier beyond a cutoff is invalid.
func (e *Engine) segmentMismatch(ctx context.Context, chain []*acl.Version, h *segment.SnapshotHeader) (bool, error) {
	if h.Epoch != versionAt(chain, h.ACLVersion).Epochs[h.Scope] {
		return false, nil
	}
	head := chain[len(chain)-1]
	mismatch := false
	for d, fr := range h.Streams {
		dev := head.Device(d)
		if dev == nil {
			return false, nil
		}
		if fr.Seq == 0 {
			continue
		}
		if !dev.Active() {
			c, ok := dev.Cutoff[h.Scope]
			if !ok || fr.Seq > c.Seq || (fr.Seq == c.Seq && (c.Hash == nil || *c.Hash != frontierHash(fr))) {
				return false, nil
			}
		}
		raw, err := e.get(ctx, layout.SegmentPath(d, h.Scope, fr.Seq))
		if errors.Is(err, transport.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		mismatch = mismatch || wire.Hash(raw) != frontierHash(fr)
	}
	return mismatch, nil
}

// contradicts reports whether snapshot frontiers hdr contradict the own
// positions of scope s (section 2, "Same seq, different hash"): the same seq
// with another hash, or, with the own position beyond the frontier, a
// segment right after it, signed by the stream's device, that names another
// predecessor. Without that segment, or with one that does not verify,
// nothing is contradicted: a folder writer must not be able to blame a
// snapshot author.
func (e *Engine) contradicts(ctx context.Context, head *acl.Version, s db.Scope, own, hdr map[string]segment.Frontier) (bool, error) {
	for d, fr := range hdr {
		o := own[d]
		if fr.Seq == 0 || o.Seq < fr.Seq {
			continue
		}
		if o.Seq == fr.Seq {
			if frontierHash(o) != frontierHash(fr) {
				return true, nil
			}
			continue
		}
		raw, err := e.get(ctx, layout.SegmentPath(d, s, fr.Seq+1))
		if errors.Is(err, transport.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		if o.Seq == fr.Seq+1 && wire.Hash(raw) != frontierHash(o) {
			// Not the segment this device verified at that seq.
			continue
		}
		pub, err := wire.ParsePublicKey(head.Device(d).SignPub)
		if err != nil {
			return false, err
		}
		if prev, ok := e.linkBack(pub, d, s, fr.Seq+1, raw); ok && prev != frontierHash(fr) {
			return true, nil
		}
	}
	return false, nil
}

// ownPositions returns this device's verified position in every stream of
// scope s of a device in head: the last applied segment, for its own stream
// the last one uploaded that counts, and for a revoked device at most its
// cutoff (0 without one for the scope).
func (e *Engine) ownPositions(ctx context.Context, head *acl.Version, s db.Scope) (map[string]segment.Frontier, error) {
	rows, err := e.DB.QueryContext(ctx, `SELECT device_id, seq, COALESCE(hash, '') FROM sync_streams WHERE scope = ?`, s)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]segment.Frontier{}
	for rows.Next() {
		var d, hash string
		var seq uint64
		if err := rows.Scan(&d, &seq, &hash); err != nil {
			return nil, err
		}
		dev := head.Device(d)
		if dev == nil {
			continue
		}
		fr := segment.Frontier{}
		if seq > 0 {
			fr = segment.Frontier{Seq: seq, Hash: &hash}
		}
		if !dev.Active() {
			if c, ok := dev.Cutoff[s]; !ok {
				fr = segment.Frontier{}
			} else if seq >= c.Seq {
				// At the cutoff the signed ACL sets the hash.
				fr = segment.Frontier{Seq: c.Seq, Hash: c.Hash}
			}
		}
		out[d] = fr
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err := e.capAtUploaded(ctx, s, out); err != nil {
		return nil, err
	}
	// The own stream's row is the last segment written: no floor names a void
	// segment of it.
	self := e.self()
	if fr, ok := out[self]; ok {
		if out[self], err = e.lastCounting(ctx, e.DB, s, fr); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// capAtUploaded lowers this device's own position in pos to the last
// segment before the first one still waiting for upload.
func (e *Engine) capAtUploaded(ctx context.Context, s db.Scope, pos map[string]segment.Frontier) error {
	self := e.self()
	rows, err := e.DB.QueryContext(ctx, `SELECT path, data FROM sync_uploads`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var path string
		var data []byte
		if err := rows.Scan(&path, &data); err != nil {
			return err
		}
		en, ok := layout.Parse(path)
		if !ok || en.Kind != layout.KindSegment || en.DeviceID != self || en.Scope != s || en.Seq > pos[self].Seq {
			continue
		}
		f, err := segment.Parse(data)
		if err != nil {
			return err
		}
		h, err := f.SegmentHeader()
		if err != nil {
			return err
		}
		pos[self] = segment.Frontier{Seq: en.Seq - 1, Hash: h.Prev}
	}
	return rows.Err()
}

// floorsOf converts positions to the floors of a checkpoint.
func floorsOf(pos map[string]segment.Frontier) (map[string]checkpoint.Floor, error) {
	out := make(map[string]checkpoint.Floor, len(pos))
	for d, fr := range pos {
		f := checkpoint.Floor{Seq: fr.Seq}
		if fr.Seq > 0 {
			sum, err := wire.ParseHash(frontierHash(fr))
			if err != nil {
				return nil, fmt.Errorf("engine: position of device %s: %w", d, err)
			}
			f.Hash = &sum
		}
		out[d] = f
	}
	return out, nil
}
