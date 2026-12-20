package engine

import (
	"context"
	"crypto/sha256"
	"errors"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// Reasons of a ScopeStart (ADR 0005, sections 6 and 7). The texts for the
// person are the UI's (#381); these values only tell the cases apart.
const (
	// StartScopeKey: a scope key cannot be unwrapped after pinning (the
	// wrapped key is missing, does not decrypt with this device's key, or
	// was replaced). Security warning; the person should inform the admin
	// device.
	StartScopeKey = "scope_key"
	// StartChainLeft: the accepted ACL chain no longer holds the pinned ACL
	// version with its hash (only a root-signed fork resolution can do
	// that, §8.3). No base is on the pinned chain; the scope waits.
	StartChainLeft = "pinned_chain_left"
	// StartPinnedMissing: no file at the pinned snapshot path (it may still
	// be syncing, or compaction deleted it). No security warning.
	StartPinnedMissing = "pinned_snapshot_missing"
	// StartPinnedSwapped: the file at the pinned path has another hash.
	// Security warning.
	StartPinnedSwapped = "pinned_snapshot_swapped"
	// StartPinnedInvalid: the pinned snapshot fails a check of §15.1, or a
	// header frontier is beyond its floor. Security warning.
	StartPinnedInvalid = "pinned_snapshot_invalid"
	// StartBaseWaiting: the pinned snapshot names an ACL version this device
	// does not have yet, needs a newer app, or holds purges while their
	// application is gated. No security warning; no fallback.
	StartBaseWaiting = "base_waiting"
	// StartFloorHash: a base header names the seq of a floor with another
	// hash than the checkpoint. Security warning naming Author.
	StartFloorHash = "base_floor_hash"
	// StartReplayDifferent: the replay of the segments a base covers yields
	// another state than the base. Security warning naming Author; no
	// fallback to the replayed state or to an older snapshot.
	StartReplayDifferent = "replay_different"
	// StartReplayUnverified: a segment the base covers is in the folder but
	// does not verify (yet), so the replay comparison cannot be made. No
	// security warning (a folder writer must not be able to blame a snapshot
	// author); retried with the next sync.
	StartReplayUnverified = "replay_unverified"
	// StartNoBase: no snapshot meets the rules (kind "streams" without a
	// usable valid snapshot, or no replacement for the pinned one). The
	// scope waits for a snapshot by an admin, or for a new invitation.
	StartNoBase = "no_base"
)

// ScopeStart reports how a scope named by the pinned enrollment checkpoint
// was started when it was not simply started from its pinned base: why it
// stays incomplete (Replacement empty), or from which replacement snapshot
// it started (ADR 0005, section 7: the sync status names the replacement).
type ScopeStart struct {
	Scope db.Scope
	// Reason is one of the Start* values: the first deviation found, at the
	// pinned snapshot (kind "snapshot") or at the oldest candidate base
	// (kind "streams"). It is never overwritten by a later candidate.
	Reason string
	// SecurityWarning belongs to Reason: it is set when that deviation is
	// one an honest folder and honest devices never produce.
	SecurityWarning bool
	// Author is the snapshot author the warning of Reason names
	// (StartFloorHash, StartReplayDifferent), or "".
	Author string
	// ReplacementIssues lists, in the order found, the replacement
	// candidates (ADR 0005, section 7) that were refused after Reason, each
	// with its own reason, warning and author.
	ReplacementIssues []ReplacementIssue
	// Replacement is the path of the snapshot the scope started from
	// instead of the pinned base; "" while the scope is incomplete.
	Replacement string
}

// ReplacementIssue is a replacement candidate that was refused for a
// reason worth reporting.
type ReplacementIssue struct {
	// Path is the candidate snapshot's path.
	Path string
	// Reason is StartFloorHash, StartReplayDifferent or
	// StartReplayUnverified.
	Reason string
	// SecurityWarning is set as for ScopeStart.Reason.
	SecurityWarning bool
	// Author is the candidate's author when the warning names one, or "".
	Author string
}

// note records a deviation of the snapshot at path. A deviation of a
// replacement candidate goes to ReplacementIssues; any other sets Reason,
// SecurityWarning and Author unless a first deviation is already recorded.
func (st *ScopeStart) note(replacement bool, path, reason string, warning bool, author string) {
	if replacement {
		st.ReplacementIssues = append(st.ReplacementIssues, ReplacementIssue{Path: path, Reason: reason, SecurityWarning: warning, Author: author})
		return
	}
	if st.Reason == "" {
		st.Reason, st.SecurityWarning, st.Author = reason, warning, author
	}
}

// pinnedScope returns the entry of scope s in the pinned checkpoint cp.
func pinnedScope(cp *checkpoint.Checkpoint, s db.Scope) (checkpoint.Scope, bool) {
	if cp == nil {
		return checkpoint.Scope{}, false
	}
	sc, ok := cp.Scopes[s]
	return sc, ok
}

// startPinned chooses the base of scope s, which the pinned checkpoint cp
// names with entry sc (ADR 0005, section 6): the pinned snapshot for kind
// "snapshot", the oldest valid usable snapshot on the pinned ACL chain for
// kind "streams", each under the same acceptance rules, and a replacement
// only as section 7 allows. It returns the base, or nil with the reason;
// with a replacement it returns both. It reads the folder and the local
// database and writes neither.
func (e *Engine) startPinned(ctx context.Context, chain []*acl.Version, cp *checkpoint.Checkpoint, s db.Scope, sc checkpoint.Scope) (*base, *ScopeStart, error) {
	st := &ScopeStart{Scope: s}
	// Scope keys first: without them no snapshot can be checked, and a
	// missing key must not look like a forged snapshot.
	head := chain[len(chain)-1]
	for ep := uint64(1); ep <= head.Epochs[s]; ep++ {
		k, err := e.key(ctx, s, ep)
		if err != nil {
			return nil, nil, err
		}
		if k == nil {
			st.Reason, st.SecurityWarning = StartScopeKey, true
			return nil, st, nil
		}
	}
	if v := versionAt(chain, cp.ACL.Version); v == nil || v.Sum != cp.ACL.Hash {
		st.Reason = StartChainLeft
		return nil, st, nil
	}
	var b *base
	var err error
	if sc.Kind == checkpoint.KindSnapshot && sc.Snapshot != nil {
		b, err = e.pinnedSnapshot(ctx, chain, s, sc, st)
		if err != nil || b != nil {
			return b, nil, err
		}
		if !fallbackAllowed(st.Reason) {
			return nil, st, nil
		}
		pinned, _ := layout.Parse(sc.Snapshot.Path)
		b, err = e.searchBase(ctx, chain, cp, s, sc, pinned.HLC, true, st)
	} else {
		b, err = e.searchBase(ctx, chain, cp, s, sc, "", false, st)
	}
	if err != nil {
		return nil, nil, err
	}
	if b != nil {
		if st.Reason == "" {
			return b, nil, nil
		}
		st.Replacement = b.path
		return b, st, nil
	}
	if st.Reason == "" {
		st.Reason = StartNoBase
	}
	return nil, st, nil
}

// fallbackAllowed reports whether a scope whose pinned snapshot was not
// used for reason may start from a replacement (ADR 0005, section 7).
func fallbackAllowed(reason string) bool {
	switch reason {
	case StartPinnedMissing, StartPinnedSwapped, StartPinnedInvalid, StartFloorHash:
		return true
	}
	return false
}

// pinnedSnapshot loads and checks the pinned snapshot of kind "snapshot":
// complete-file hash, every check of §15.1, header frontiers not beyond the
// floors and with the pinned hash at a floor's seq, and the replay
// comparison. It returns the base, or nil with st.Reason set.
func (e *Engine) pinnedSnapshot(ctx context.Context, chain []*acl.Version, s db.Scope, sc checkpoint.Scope, st *ScopeStart) (*base, error) {
	path := sc.Snapshot.Path
	raw, err := e.Tr.Get(ctx, path)
	if errors.Is(err, transport.ErrNotExist) {
		st.Reason = StartPinnedMissing
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if sha256.Sum256(raw) != sc.Snapshot.Hash {
		st.Reason, st.SecurityWarning = StartPinnedSwapped, true
		return nil, nil
	}
	en, ok := layout.Parse(path)
	if !ok || en.Kind != layout.KindSnapshot || en.Scope != s {
		// The strict decoder of the checkpoint already refuses this.
		st.Reason, st.SecurityWarning = StartPinnedInvalid, true
		return nil, nil
	}
	b, issue, err := e.checkSnapshot(ctx, chain, en, raw)
	if err != nil {
		return nil, err
	}
	switch issue {
	case snapNoKey:
		st.Reason, st.SecurityWarning = StartScopeKey, true
		return nil, nil
	case snapWaiting:
		st.Reason = StartBaseWaiting
		return nil, nil
	case snapInvalid:
		st.Reason, st.SecurityWarning = StartPinnedInvalid, true
		return nil, nil
	}
	b.path = path
	// The pinned snapshot's header frontier never exceeds the floor
	// (ADR 0005, section 2); if it does, the checkpoint contradicts itself.
	if beyondFloors(b.hdr.Streams, sc.Frontiers) {
		st.Reason, st.SecurityWarning = StartPinnedInvalid, true
		return nil, nil
	}
	if floorConflict(b.hdr.Streams, sc.Frontiers) {
		st.Reason, st.SecurityWarning, st.Author = StartFloorHash, true, b.hdr.DeviceID
		return nil, nil
	}
	return e.replayAccepts(ctx, chain, s, b, false, st)
}

// searchBase returns the oldest snapshot of scope s that passes every check
// of §15.1, is usable (ADR 0004 section 7), names no floor's seq with
// another hash and passes the replay comparison. It is the base of kind
// "streams" (ADR 0005, section 6). With replacement set, or once a
// candidate contradicted a floor, it is a replacement as section 7 allows:
// not older than minHLC (the pinned snapshot's HLC), not the pinned file,
// with an ACL version at or after the pinned one and every frontier at or
// beyond its floor. Every valid snapshot names a version of the accepted
// chain, which holds the pinned version (startPinned), so its ACL version
// lies on the pinned chain. A candidate refused for a reason worth
// reporting is recorded with st.note: as the first deviation, or as a
// ReplacementIssue once it is a replacement.
func (e *Engine) searchBase(ctx context.Context, chain []*acl.Version, cp *checkpoint.Checkpoint, s db.Scope, sc checkpoint.Scope, minHLC string, replacement bool, st *ScopeStart) (*base, error) {
	files, err := e.listSegments(ctx)
	if err != nil {
		return nil, err
	}
	segs := map[string]map[uint64]string{}
	for d, byScope := range files {
		if len(byScope[s]) > 0 {
			segs[d] = byScope[s]
		}
	}
	cands, err := e.snapshotFiles(ctx, s)
	if err != nil {
		return nil, err
	}
	for _, c := range cands {
		if sc.Snapshot != nil && c.path == sc.Snapshot.Path {
			continue
		}
		if replacement && c.en.HLC < minHLC {
			continue
		}
		raw, err := e.Tr.Get(ctx, c.path)
		if errors.Is(err, transport.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		b, err := e.verifySnapshot(ctx, chain, c.en, raw)
		if err != nil {
			return nil, err
		}
		if b == nil || !usable(b.hdr.Streams, segs) {
			continue
		}
		b.path = c.path
		if replacement && (b.hdr.ACLVersion < cp.ACL.Version || !reachesFloors(b.hdr.Streams, sc.Frontiers)) {
			continue
		}
		if floorConflict(b.hdr.Streams, sc.Frontiers) {
			// The base contradicts the admin's verified state: not used, and
			// from here on only a replacement may follow.
			st.note(replacement, b.path, StartFloorHash, true, b.hdr.DeviceID)
			replacement = true
			continue
		}
		return e.replayAccepts(ctx, chain, s, b, replacement, st)
	}
	return nil, nil
}

// replayAccepts runs the replay comparison of ADR 0005 section 6 for base b
// and returns b if it may be used: the replay equals it, or the covered
// segments are not retained back to an older usable snapshot (the trust
// assumption of §15.1 and ADR 0004 section 10). A difference sets
// StartReplayDifferent with a security warning naming the author; a covered
// segment that does not verify sets StartReplayUnverified. For a
// replacement candidate both are recorded as a ReplacementIssue.
func (e *Engine) replayAccepts(ctx context.Context, chain []*acl.Version, s db.Scope, b *base, replacement bool, st *ScopeStart) (*base, error) {
	res, err := e.compareReplayFrom(ctx, chain, s, b, true)
	if err != nil {
		return nil, err
	}
	switch res.Verdict {
	case ReplayDifferent:
		st.note(replacement, b.path, StartReplayDifferent, true, b.hdr.DeviceID)
		return nil, nil
	case ReplaySegmentInvalid:
		st.note(replacement, b.path, StartReplayUnverified, false, "")
		return nil, nil
	}
	// ReplayEqual, or ReplayNotApplicable / ReplaySegmentMissing: the
	// covered segments are not retained back to a usable S0.
	return b, nil
}

// beyondFloors reports whether a header frontier exceeds its floor; a
// stream without a floor has floor 0.
func beyondFloors(hdr map[string]segment.Frontier, floors map[string]checkpoint.Floor) bool {
	for d, fr := range hdr {
		if fr.Seq > floors[d].Seq {
			return true
		}
	}
	return false
}

// reachesFloors reports whether every floor is at or below the header's
// frontier for its stream.
func reachesFloors(hdr map[string]segment.Frontier, floors map[string]checkpoint.Floor) bool {
	for d, f := range floors {
		if hdr[d].Seq < f.Seq {
			return false
		}
	}
	return true
}

// floorConflict reports whether the header names the seq of a floor with
// another hash than the floor.
func floorConflict(hdr map[string]segment.Frontier, floors map[string]checkpoint.Floor) bool {
	for d, f := range floors {
		fr := hdr[d]
		if f.Seq == 0 || fr.Seq != f.Seq {
			continue
		}
		if fr.Hash == nil || f.Hash == nil || *fr.Hash != wire.FormatHash(*f.Hash) {
			return true
		}
	}
	return false
}
