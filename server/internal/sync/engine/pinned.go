package engine

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"maps"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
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
	// device. The key of a skipped epoch is not needed (§9).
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
	// header frontier is beyond its floor, or the checkpoint names a floor
	// beyond a cutoff its own ACL version set, or the pinned stream of a
	// device revoked later forks from its cutoff below it (from the pinned
	// snapshot's frontier, or from the signed floor when no pinned snapshot
	// header is checked: kind "streams", or the pinned snapshot missing or
	// refused without a warning). A deviation that already warns keeps its
	// reason and author (StartPinnedSwapped, StartFloorHash, StartRebuildBehind
	// at a fork), and a valid pinned base is kept with Reason empty; both
	// report the fork in ScopeStart.Fork. Security warning.
	StartPinnedInvalid = "pinned_snapshot_invalid"
	// StartPinnedCutoff: the pinned snapshot fails §15.1 only because its
	// header frontier of a device lies beyond the cutoff an ACL version after
	// the checkpoint's revoked that device at (another admin had seen less of
	// its stream). No security warning; a replacement may follow as for a
	// missing snapshot, against the floors lowered to the cutoffs
	// (effectiveFloors).
	StartPinnedCutoff = "pinned_snapshot_beyond_cutoff"
	// StartBaseWaiting: the pinned snapshot names an ACL version this device
	// does not have yet, needs a newer app, holds purges while their
	// application is gated, or on a rebuild covers a segment that cannot be
	// checked after an ACL fork (snapUnchecked). No security warning; no
	// fallback.
	StartBaseWaiting = "base_waiting"
	// StartFloorHash: a base header names the seq of a floor with another
	// hash than the checkpoint. Security warning naming Author.
	StartFloorHash = "base_floor_hash"
	// StartReplayDifferent: the replay of the segments a base covers yields
	// another state than the base, also after the changes either snapshot lacks
	// were added to it. Security warning naming Author, the author of the base, and
	// in Contradiction both snapshots, as either may be wrong; no fallback to the
	// replayed state or to an older snapshot.
	StartReplayDifferent = "replay_different"
	// StartReplayUnverified: a segment the base covers is in the folder but
	// does not verify (yet), so the replay comparison cannot be made, or the
	// base covers a void segment without the replay that has to prove its
	// state (§15.1), or it or the older snapshot it is compared with is known to
	// lack the changes of a segment that cannot be read now (ADR 0015, section
	// 1). No security warning (a folder writer must not be able to blame a
	// snapshot author); retried with the next sync.
	StartReplayUnverified = "replay_unverified"
	// StartNoBase: no snapshot meets the rules (kind "streams" without a
	// usable valid snapshot, or no replacement for the pinned one). The
	// scope waits for a snapshot by an admin, or for a new invitation.
	StartNoBase = "no_base"
	// StartRebuildBehind: when rebuilding after a revocation (§17.4), a base
	// would not reach, with the segments in the folder that verify and chain
	// from its frontier, every floor and every stream position this device
	// already verified (for a revoked device, up to its cutoff). Loading it
	// would roll the scope back, so it is not used; for the pinned snapshot,
	// a replacement may follow as for a missing one. Nothing is reset while
	// no base reaches them. No security warning when a segment is missing or
	// does not verify: honest compaction or a folder still syncing look the
	// same. Security warning when the base or its segments end at a verified
	// position with another hash, or a revoked device's signed segments end
	// at its cutoff with another hash than the cutoff's (a fork).
	StartRebuildBehind = "rebuild_behind"
	// StartRebuildFailed: the transaction of a rebuild failed, for example
	// because the disk is full. Only stored as the reason of a pending
	// rebuild; the sync reports the error itself.
	StartRebuildFailed = "rebuild_failed"
)

// ScopeStart reports how a scope named by the pinned enrollment checkpoint
// was started when it was not simply started from its pinned base: why it
// stays incomplete (Replacement empty), or from which replacement snapshot
// it started (ADR 0005, section 7: the sync status names the replacement).
// It is also reported for a scope that started from its pinned base (Reason
// and Replacement empty) when FloorConflicts or Fork warns. When rebuilding after a
// revocation it also reports StartRebuildBehind for a scope the checkpoint
// does not name (rebuildSnapshot), and on joining StartReplayDifferent or
// StartReplayUnverified for such a scope that did not start (findSnapshot). If a rebuild did
// not happen, it also reports the scopes that had a base but a security warning, without Replacement (skippedStarts).
type ScopeStart struct {
	Scope db.Scope
	// Reason is one of the Start* values: the first deviation found, at the
	// pinned snapshot (kind "snapshot") or at the oldest candidate base
	// (kind "streams"). It is never overwritten by a later candidate.
	Reason string
	// SecurityWarning belongs to Reason: it is set when that deviation is
	// one an honest folder and honest devices never produce. On a rebuild
	// it is also set when a later candidate was skipped as a fork
	// (StartRebuildBehind in ReplacementIssues), so that a warning is never
	// hidden behind a first deviation without one. So it is when the scope did
	// not start and a candidate passed over in the search contradicts another
	// snapshot (searchBase). It is also set, with
	// Reason empty, when the scope started from its valid pinned base and
	// Fork names a fork below a cutoff.
	SecurityWarning bool
	// Author is the snapshot author the warning of Reason names
	// (StartFloorHash, StartReplayDifferent), the revoked device whose
	// signed stream runs from the pinned snapshot's frontier or its signed
	// floor to another hash at its cutoff (StartPinnedInvalid, or Reason
	// empty when the valid pinned base is kept; then Author equals Fork), or
	// "".
	Author string
	// Contradiction is set for StartReplayDifferent and names both snapshots.
	Contradiction *Contradiction
	// ReplacementIssues lists, in the order found, the replacement
	// candidates (ADR 0005, section 7) that were refused after Reason, each
	// with its own reason, warning and author.
	ReplacementIssues []ReplacementIssue
	// FloorConflicts lists, in the order found, the older snapshots that
	// were not taken as replay base S0 of a base because they name a floor's
	// seq with another hash (replayBase), and that no other entry of this
	// ScopeStart already names. Each is a security warning naming its
	// author: a key holder signed a fork of the state the admin verified.
	// The base itself is not refused for them.
	FloorConflicts []FloorConflict
	// Fork is the device revoked after the checkpoint whose signed stream
	// runs from its signed floor down to its cutoff and ends there with
	// another hash than the cutoff's (floorFork), or "". It is a security
	// warning naming that device: it signed two branches below the cutoff,
	// and lowering the floor drops state the pinning admin verified. It is
	// set whenever floorFork finds such a fork, also beside a Reason that
	// names another deviation (that deviation keeps its Reason and Author,
	// such as StartPinnedSwapped or StartFloorHash) and for a scope that
	// started from its pinned base (Reason and Replacement empty,
	// SecurityWarning set and Author equal to Fork; the base is kept, ADR 0005
	// section 7).
	Fork string
	// Replacement is the path of the snapshot the scope started from
	// instead of the pinned base; "" while the scope is incomplete or when
	// it started from its pinned base.
	Replacement string
}

// ReplacementIssue is a replacement candidate that was refused for a
// reason worth reporting.
type ReplacementIssue struct {
	// Path is the candidate snapshot's path.
	Path string
	// Reason is StartFloorHash, StartReplayDifferent,
	// StartReplayUnverified, or StartRebuildBehind for a candidate that
	// forks from the streams this device verified (with a warning).
	Reason string
	// SecurityWarning is set as for ScopeStart.Reason.
	SecurityWarning bool
	// Author is the candidate's author when the warning names one, or "".
	Author string
	// Contradiction is set as for ScopeStart.
	Contradiction *Contradiction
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

// noteContradiction records StartReplayDifferent with the two snapshots that differ.
func (st *ScopeStart) noteContradiction(replacement bool, c Contradiction) {
	first := st.Reason == ""
	st.note(replacement, c.Path, StartReplayDifferent, true, c.Author)
	if replacement {
		st.ReplacementIssues[len(st.ReplacementIssues)-1].Contradiction = &c
	} else if first {
		st.Contradiction = &c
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
// only as section 7 allows. need is nil on joining; when rebuilding after a
// revocation it maps streams to the position a base must reach (bridge), so
// that the rebuild never rolls the scope back; the base then carries the
// verified segments that close its gap. It returns the base, or nil with the
// reason; with a replacement it returns both, and with an error what it found
// until then. It reads the folder and the local database and writes neither, but for
// what the checks of a snapshot record (chooseBase).
func (e *Engine) startPinned(ctx context.Context, chain []*acl.Version, cp *checkpoint.Checkpoint, s db.Scope, sc checkpoint.Scope, need map[string]target) (*base, *ScopeStart, error) {
	st := &ScopeStart{Scope: s}
	// Scope keys first: without them no snapshot can be checked, and a
	// missing key must not look like a forged snapshot. Only the key of an
	// epoch the accepted chain skipped may be missing (§9): every segment and
	// snapshot naming it is refused before its key is looked up. This is asked
	// anew on every attempt, since another branch may use the epoch.
	head := chain[len(chain)-1]
	for ep := uint64(1); ep <= head.Epochs[s]; ep++ {
		k, err := e.key(ctx, s, ep)
		if err != nil {
			return nil, nil, err
		}
		if k == nil && !club.SkippedEpoch(chain, s, ep) {
			st.Reason, st.SecurityWarning = StartScopeKey, true
			return nil, st, nil
		}
	}
	if v := versionAt(chain, cp.ACL.Version); v == nil || v.Sum != cp.ACL.Hash {
		st.Reason = StartChainLeft
		return nil, st, nil
	}
	// From here on every check uses the floors as lowered to the cutoffs of
	// the latest ACL (effectiveFloors); pinned keeps the signed ones, which
	// bound the pinned snapshot's header (ADR 0005, section 2).
	pinned := sc.Frontiers
	var contradicts bool
	sc.Frontiers, contradicts = effectiveFloors(head, s, pinned, cp.ACL.Version)
	if contradicts {
		// A floor beyond a cutoff the checkpoint's own ACL version already
		// set: no base can reach it without a stream §13.2 refuses, and no
		// replacement may lower it (ADR 0005, section 6).
		st.Reason, st.SecurityWarning = StartPinnedInvalid, true
		return nil, st, nil
	}
	var b *base
	var behind gapVerdict
	var err error
	if sc.Kind == checkpoint.KindSnapshot && sc.Snapshot != nil {
		b, err = e.pinnedSnapshot(ctx, chain, cp.ACL.Version, s, sc, pinned, need, st)
		if err != nil {
			return nil, st, err
		}
		if b != nil {
			// The header may lie at or below a cutoff that lowered a signed
			// floor above it; the stream from that floor down to the cutoff
			// is then not checked by the header (cutoffFork). The base is
			// kept, as it holds nothing of the stream beyond the cutoff's seq
			// and any replacement would follow the same cutoff branch; a fork
			// is reported as a security warning naming the revoked device,
			// with Reason empty (ADR 0005, section 7).
			fork, err := e.floorFork(ctx, head, s, pinned, sc.Frontiers)
			if err != nil {
				return nil, st, err
			}
			if fork != "" {
				st.Fork, st.SecurityWarning, st.Author = fork, true, fork
			}
			if len(st.FloorConflicts) > 0 || fork != "" {
				return b, st, nil
			}
			return b, nil, nil
		}
		if !fallbackAllowed(st.Reason) {
			return nil, st, nil
		}
		// A replacement follows the lowered floors; a fork below a cutoff
		// is always reported in Fork. A deviation that already warns (a
		// swapped pinned snapshot, a floor hash naming its author, a fork
		// found at the pinned header, a rebuild falling behind at a fork)
		// keeps its reason and author; the fork is reported beside it.
		var fork string
		fork, err = e.floorFork(ctx, head, s, pinned, sc.Frontiers)
		if err != nil {
			return nil, st, err
		}
		st.Fork = fork
		if fork != "" && st.Author == "" && (!st.SecurityWarning || st.Reason == StartPinnedInvalid) {
			st.Reason, st.SecurityWarning, st.Author = StartPinnedInvalid, true, fork
		}
		en, _ := layout.Parse(sc.Snapshot.Path)
		b, behind, err = e.searchBase(ctx, chain, cp, s, sc, en.HLC, true, need, st)
	} else {
		var fork string
		fork, err = e.floorFork(ctx, head, s, pinned, sc.Frontiers)
		if err != nil {
			return nil, nil, err
		}
		replacement := false
		if fork != "" {
			// As for a pinned snapshot: from here on only a replacement on
			// the cutoff's branch may follow (ADR 0005, section 7).
			st.Reason, st.SecurityWarning, st.Author = StartPinnedInvalid, true, fork
			st.Fork = fork
			replacement = true
		}
		b, behind, err = e.searchBase(ctx, chain, cp, s, sc, "", replacement, need, st)
	}
	if err != nil {
		return nil, st, err
	}
	// A candidate skipped as a fork warns even when an earlier deviation
	// without a warning (the pinned snapshot falling behind) set Reason.
	st.SecurityWarning = st.SecurityWarning || behind == gapFork
	if b != nil {
		if st.Reason == "" {
			if len(st.FloorConflicts) > 0 {
				return b, st, nil
			}
			return b, nil, nil
		}
		st.Replacement = b.path
		return b, st, nil
	}
	if st.Reason == "" {
		st.Reason = StartNoBase
		if behind != gapClosed {
			st.Reason, st.SecurityWarning = StartRebuildBehind, behind == gapFork
		}
	}
	return nil, st, nil
}

// fallbackAllowed reports whether a scope whose pinned snapshot was not
// used for reason may start from a replacement (ADR 0005, section 7).
func fallbackAllowed(reason string) bool {
	switch reason {
	case StartPinnedMissing, StartPinnedSwapped, StartPinnedInvalid, StartPinnedCutoff, StartFloorHash, StartRebuildBehind:
		return true
	}
	return false
}

// scopeSegments returns the segment files of scope s in the folder, by
// device and seq; streams without a segment of s are left out.
func (e *Engine) scopeSegments(ctx context.Context, s db.Scope) (map[string]map[uint64]string, error) {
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
	return segs, nil
}

// target is a stream position a rebuild must reach (rebuildNeed): seq, and
// the hash this device verified at seq, or "" where it is not known.
type target struct {
	seq  uint64
	hash string
}

// gapVerdict is the result of bridge, ordered by severity.
type gapVerdict int

const (
	// gapClosed: the base reaches every target.
	gapClosed gapVerdict = iota
	// gapOpen: a segment between the base and a target is missing or does
	// not verify (yet); no security warning, a folder writer can cause it.
	gapOpen
	// gapFork: the base, or the verified segments after it, end at a target
	// with another hash than this device verified there. Only a device that
	// signs two different segments at one seq, or an admin snapshot naming
	// one, produces that; security warning.
	gapFork
)

// bridge checks whether a base with header frontiers hdr reaches every
// target of need, and loads the segments that close the gap: for each
// stream, its frontier is at or beyond the target, or the segments after it
// up to the target (segs) verify like on a pull (§13.2, chaining from the
// frontier hash) and end at the target's hash. A frontier at a target's
// seq must carry the target's hash; a frontier beyond it must not chain
// back to another hash there (behindFrontier). For a device revoked in the
// head of chain with a cutoff for s, the segments from the frontier (or the
// target, if higher) up to the cutoff must also be present, validly signed
// and chain to the cutoff hash (§13.2 rule 6, as checkCutoffPrefix does on a
// pull), even where the target's hash is not known (revokedUpTo); only the
// segments up to the target are applied. It returns the verified segments
// by device in seq order; the rebuild applies exactly these, in the same
// transaction as the reset, so nothing verified is lost if a file changes
// or disappears afterwards. The verdict is the most severe of all streams.
func (e *Engine) bridge(ctx context.Context, chain []*acl.Version, s db.Scope, hdr map[string]segment.Frontier, segs map[string]map[uint64]string, need map[string]target) (map[string][]*checked, gapVerdict, error) {
	out := map[string][]*checked{}
	worst := gapClosed
	for _, d := range slices.Sorted(maps.Keys(need)) {
		gap, v, err := e.bridgeStream(ctx, chain, s, d, hdr[d], segs[d], need[d])
		if err != nil {
			return nil, gapClosed, err
		}
		worst = max(worst, v)
		if worst == gapFork {
			// Nothing in the other streams changes that, also not a read error.
			break
		}
		if len(gap) > 0 {
			out[d] = gap
		}
	}
	if worst != gapClosed {
		return nil, worst, nil
	}
	return out, gapClosed, nil
}

// bridgeStream is bridge for the stream of device d, from frontier fr to
// target q, with the segment files seqs of the stream.
func (e *Engine) bridgeStream(ctx context.Context, chain []*acl.Version, s db.Scope, d string, fr segment.Frontier, seqs map[uint64]string, q target) ([]*checked, gapVerdict, error) {
	prev := frontierHash(fr)
	if fr.Seq == q.seq && q.seq > 0 && q.hash != "" && prev != q.hash {
		return nil, gapFork, nil
	}
	if fr.Seq > q.seq {
		if v, err := e.behindFrontier(ctx, fr, seqs, q); err != nil || v != gapClosed {
			return nil, v, err
		}
	}
	var gap []*checked
	for seq := fr.Seq + 1; seq <= q.seq; seq++ {
		raw, v, err := e.segmentAt(ctx, seqs, seq)
		if err != nil || v != gapClosed {
			return nil, v, err
		}
		c, err := e.verify(ctx, chain, d, s, seq, prev, raw)
		if err != nil {
			return nil, gapClosed, err
		}
		if c.verdict != accept && c.verdict != void {
			if c.verdict == reject || c.verdict == fatal {
				e.noteFind(d, s, seq, findInvalid)
			}
			return nil, gapOpen, nil
		}
		gap = append(gap, c)
		prev = c.hash
	}
	if q.seq > fr.Seq && q.hash != "" && prev != q.hash {
		return nil, gapFork, nil
	}
	// A revoked device: the stream counts only as a prefix of the one the
	// cutoff names. Without this check a target below the cutoff (whose
	// hash this device does not know when its own stream forked at the
	// cutoff) would let a fork that branches before the cutoff through.
	head := chain[len(chain)-1]
	dev := head.Device(d)
	if dev == nil || dev.Active() {
		return gap, gapClosed, nil
	}
	c, ok := dev.Cutoff[s]
	at := max(fr.Seq, q.seq)
	if !ok || c.Seq == 0 || at == 0 {
		// rebuildNeed caps a target at 0 without a cutoff, and the base
		// frontier is 0 too (§15.1): nothing of the stream is used.
		return gap, gapClosed, nil
	}
	if c.Hash == nil {
		return nil, gapOpen, nil
	}
	for seq := at + 1; seq <= c.Seq; seq++ {
		raw, v, err := e.segmentAt(ctx, seqs, seq)
		if err != nil || v != gapClosed {
			return nil, v, err
		}
		hash, ok := e.signedLink(head, d, s, seq, prev, raw)
		if !ok {
			return nil, gapOpen, nil
		}
		prev = hash
	}
	if prev != *c.Hash {
		// Every segment up to the cutoff is signed by d and chains from the
		// base, yet the stream ends at another hash than the cutoff's: d
		// signed two different segments at one seq, or the base names one.
		return nil, gapFork, nil
	}
	return gap, gapClosed, nil
}

// segmentAt reads the segment file at seq of a stream with files seqs; it
// returns gapOpen when there is none.
func (e *Engine) segmentAt(ctx context.Context, seqs map[uint64]string, seq uint64) ([]byte, gapVerdict, error) {
	path, ok := seqs[seq]
	if !ok {
		return nil, gapOpen, nil
	}
	raw, err := e.get(ctx, path)
	if errors.Is(err, transport.ErrNotExist) {
		return nil, gapOpen, nil
	}
	if err != nil {
		return nil, gapClosed, err
	}
	return raw, gapClosed, nil
}

// signedLink checks the segment raw at seq of device d's stream of scope s
// as far as the chain to a cutoff needs (§13.2 rules 1–4): its header names
// it, it is signed with d's key in head, and it chains to prev. It returns
// the segment's hash. Its ops are not checked: it is not applied.
func (e *Engine) signedLink(head *acl.Version, d string, s db.Scope, seq uint64, prev string, raw []byte) (string, bool) {
	f, err := segment.Parse(raw)
	if err != nil {
		return "", false
	}
	h, err := f.SegmentHeader()
	if err != nil || h.DeviceID != d || h.Scope != s || h.Seq != seq || h.ClubID != e.Club.Genesis().ClubID {
		return "", false
	}
	pub, err := wire.ParsePublicKey(head.Device(d).SignPub)
	if err != nil || f.Verify(pub) != nil {
		return "", false
	}
	if (h.Prev == nil) != (prev == "") || (h.Prev != nil && *h.Prev != prev) {
		return "", false
	}
	return f.Hash(), true
}

// behindFrontier checks a frontier fr beyond the target q: when the
// segment files from q.seq+1 up to fr.Seq are all in the folder and chain
// back from the frontier hash (each file has the hash its successor names,
// so the chain is the one the base's signature covers), the hash they name
// at q.seq must be q.hash, or the base forks from this device's verified
// stream (gapFork). When a file is missing or is not the one the chain
// names (compacted, still syncing, or replaced), the hash at q.seq is not
// known and the frontier is accepted as covering q, as on joining.
func (e *Engine) behindFrontier(ctx context.Context, fr segment.Frontier, seqs map[uint64]string, q target) (gapVerdict, error) {
	if q.seq == 0 || q.hash == "" {
		return gapClosed, nil
	}
	want := frontierHash(fr)
	for seq := fr.Seq; seq > q.seq; seq-- {
		raw, v, err := e.segmentAt(ctx, seqs, seq)
		if err != nil {
			return gapClosed, err
		}
		if v != gapClosed || wire.Hash(raw) != want {
			return gapClosed, nil
		}
		f, err := segment.Parse(raw)
		if err != nil {
			return gapClosed, nil
		}
		h, err := f.SegmentHeader()
		if err != nil || h.Prev == nil {
			return gapClosed, nil
		}
		want = *h.Prev
	}
	if want != q.hash {
		return gapFork, nil
	}
	return gapClosed, nil
}

// cutoffFork checks the header frontiers hdr of scope s beyond the cutoff
// of a device revoked in head: when the segment files from the cutoff's
// seq+1 up to the frontier are all in the folder, chain back from the
// frontier hash (each file has the hash its successor names) and are signed
// by that device, the hash they name at the cutoff's seq must be the
// cutoff's. It returns the device whose stream ends there with another
// hash (it signed two segments at one seq), or "". A missing file, or one
// that is not the one the chain names, leaves the hash at the cutoff
// unknown, as in behindFrontier: a folder writer can cause that.
func (e *Engine) cutoffFork(ctx context.Context, head *acl.Version, s db.Scope, hdr map[string]segment.Frontier) (string, error) {
	for _, d := range slices.Sorted(maps.Keys(hdr)) {
		fr := hdr[d]
		dev := head.Device(d)
		if dev == nil || dev.Active() {
			continue
		}
		c, ok := dev.Cutoff[s]
		if !ok || c.Seq == 0 || c.Hash == nil || fr.Seq <= c.Seq || fr.Hash == nil {
			continue
		}
		pub, err := wire.ParsePublicKey(dev.SignPub)
		if err != nil {
			continue
		}
		want, known := *fr.Hash, true
		for seq := fr.Seq; seq > c.Seq; seq-- {
			raw, err := e.get(ctx, layout.SegmentPath(d, s, seq))
			if errors.Is(err, transport.ErrNotExist) {
				known = false
				break
			}
			if err != nil {
				return "", err
			}
			prev, ok := e.linkBack(pub, d, s, seq, raw)
			if !ok || wire.Hash(raw) != want {
				known = false
				break
			}
			want = prev
		}
		if known && want != *c.Hash {
			return d, nil
		}
	}
	return "", nil
}

// floorFork is cutoffFork for the signed floors pinned of scope s where
// effectiveFloors lowered them to a cutoff (eff): when the revoked device's
// segments from its signed floor down to the cutoff are in the folder, chain
// back from the floor's hash and are signed by it, yet end at the cutoff's
// seq with another hash, it signed two branches below the cutoff, and
// lowering the floor would silently drop the state the pinning admin
// verified. It returns that device, or "". It covers the cases where no
// pinned snapshot header is checked (kind "streams", or the pinned snapshot
// missing, swapped or refused), and a pinned snapshot used as the base whose
// header lies at or below the cutoff (ScopeStart.Fork).
func (e *Engine) floorFork(ctx context.Context, head *acl.Version, s db.Scope, pinned, eff map[string]checkpoint.Floor) (string, error) {
	hdr := map[string]segment.Frontier{}
	for d, f := range pinned {
		if f.Hash == nil || eff[d].Seq >= f.Seq {
			continue
		}
		h := wire.FormatHash(*f.Hash)
		hdr[d] = segment.Frontier{Seq: f.Seq, Hash: &h}
	}
	if len(hdr) == 0 {
		return "", nil
	}
	return e.cutoffFork(ctx, head, s, hdr)
}

// linkBack checks the segment raw at seq of device d's stream of scope s:
// its header names it and has a predecessor, and it is signed with pub. It
// returns the predecessor's hash. Its ops are not checked.
func (e *Engine) linkBack(pub ed25519.PublicKey, d string, s db.Scope, seq uint64, raw []byte) (string, bool) {
	f, err := segment.Parse(raw)
	if err != nil {
		return "", false
	}
	h, err := f.SegmentHeader()
	if err != nil || h.DeviceID != d || h.Scope != s || h.Seq != seq || h.ClubID != e.Club.Genesis().ClubID || h.Prev == nil {
		return "", false
	}
	if f.Verify(pub) != nil {
		return "", false
	}
	return *h.Prev, true
}

// pinnedSnapshot loads and checks the pinned snapshot of kind "snapshot":
// complete-file hash, every check of §15.1, header frontiers not beyond the
// floors and with the pinned hash at a floor's seq, on a rebuild reaching
// need with verified segments (bridge), and the replay comparison. sc holds
// the floors lowered to the cutoffs (effectiveFloors), pinned the signed
// ones, aclVersion is the checkpoint's ACL version. It returns the base, or
// nil with st.Reason set.
func (e *Engine) pinnedSnapshot(ctx context.Context, chain []*acl.Version, aclVersion uint64, s db.Scope, sc checkpoint.Scope, pinned map[string]checkpoint.Floor, need map[string]target, st *ScopeStart) (*base, error) {
	path := sc.Snapshot.Path
	raw, err := e.get(ctx, path)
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
	// If it is this device's own base, no other one is left: none may replace a
	// pinned snapshot that is only not checkable (fallbackAllowed).
	b, issue, err := e.examineSnapshot(ctx, chain, en, raw, snapUse{rebuild: need != nil})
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
	case snapUnchecked:
		// On joining the approving admin vouches for its pinned snapshot: its
		// device compared it with what it verified (scopeStart). A joining
		// device has no positions of its own to do so.
		if need != nil {
			st.Reason = StartBaseWaiting
			return nil, nil
		}
		b.accepted = baseUnproven
	case snapInvalid:
		st.Reason, st.SecurityWarning = StartPinnedInvalid, true
		return nil, nil
	case snapCutoff:
		// Beyond a cutoff set after the checkpoint, and within the signed
		// floors: the admin pinned what it had verified, another admin then
		// revoked the device at a lower position. Anything else (a cutoff the
		// pinning admin already knew, another hash at a cutoff, a header
		// beyond the signed floors) stays an invalid snapshot.
		if !laterCutoffOnly(chain[len(chain)-1], s, b.hdr.Streams, aclVersion) || beyondFloors(b.hdr.Streams, pinned) {
			st.Reason, st.SecurityWarning = StartPinnedInvalid, true
			return nil, nil
		}
		if floorConflict(b.hdr.Streams, sc.Frontiers) {
			st.Reason, st.SecurityWarning, st.Author = StartFloorHash, true, b.hdr.DeviceID
			return nil, nil
		}
		// The pinned stream must run through the cutoff: if the segments
		// between them are in the folder and end at the cutoff's seq with
		// another hash, the revoked device signed two branches below the
		// cutoff, and a replacement on the cutoff's branch would silently
		// drop the state the pinning admin verified.
		fork, err := e.cutoffFork(ctx, chain[len(chain)-1], s, b.hdr.Streams)
		if err != nil {
			return nil, err
		}
		if fork != "" {
			st.Reason, st.SecurityWarning, st.Author = StartPinnedInvalid, true, fork
			return nil, nil
		}
		st.Reason = StartPinnedCutoff
		return nil, nil
	}
	b.path = path
	// The pinned snapshot's header frontier never exceeds the floor
	// (ADR 0005, section 2); if it does, the checkpoint contradicts itself.
	if beyondFloors(b.hdr.Streams, pinned) {
		st.Reason, st.SecurityWarning = StartPinnedInvalid, true
		return nil, nil
	}
	if floorConflict(b.hdr.Streams, sc.Frontiers) {
		st.Reason, st.SecurityWarning, st.Author = StartFloorHash, true, b.hdr.DeviceID
		return nil, nil
	}
	if need != nil {
		segs, err := e.scopeSegments(ctx, s)
		if err != nil {
			return nil, err
		}
		gap, v, err := e.bridge(ctx, chain, s, b.hdr.Streams, segs, need)
		if err != nil {
			return nil, err
		}
		if v != gapClosed {
			st.Reason, st.SecurityWarning = StartRebuildBehind, v == gapFork
			return nil, nil
		}
		b.gap = gap
	}
	b, _, _, err = e.replayAccepts(ctx, chain, s, sc, b, baseUse{rebuild: need != nil, vouched: need == nil}, nil, st)
	return b, err
}

// searchBase returns the oldest snapshot of scope s that passes every check
// of §15.1, is usable (ADR 0004 section 7), names no floor's seq with
// another hash and passes the replay comparison. It is the base of kind
// "streams" (ADR 0005, section 6). With replacement set, or once a
// candidate contradicted a floor or (on a rebuild) forked from the streams
// this device verified, it is a replacement as section 7 allows:
// not older than minHLC (the pinned snapshot's HLC), not the pinned file,
// with an ACL version at or after the pinned one and every frontier at or
// beyond its floor. Every valid snapshot names a version of the accepted
// chain, which holds the pinned version (startPinned), so its ACL version
// lies on the pinned chain. A candidate refused for a reason worth
// reporting is recorded with st.note: as the first deviation, or as a
// ReplacementIssue once it is a replacement. On a rebuild (need set) a
// candidate must also reach need (bridge); behind reports the most severe
// gap of a candidate that was skipped because it did not. The floors of sc
// are the ones lowered to the cutoffs (effectiveFloors). A candidate that cannot
// be used and contradicts no other snapshot does not end the search (ADR 0015,
// section 2); on a rebuild only one that is known to lack nothing may follow it. Nor does an
// open one that contradicts another, if its author replaced it (section 3). The base found then
// has to cover each of these, and so was compared with it. Without one, the first of these
// contradictions is recorded with its warning, also with an error. Any other
// contradiction ends the search. On joining, a later candidate that lacks nothing is preferred
// to an open one (finalAfter). On a rebuild the scope's own base is tried once more at the
// end (withOwnBase), as a replacement if a candidate contradicted the verified state.
func (e *Engine) searchBase(ctx context.Context, chain []*acl.Version, cp *checkpoint.Checkpoint, s db.Scope, sc checkpoint.Scope, minHLC string, replacement bool, need map[string]target, st *ScopeStart) (b *base, behind gapVerdict, err error) {
	segs, err := e.scopeSegments(ctx, s)
	if err != nil {
		return nil, gapClosed, err
	}
	cands, err := e.snapshotFiles(ctx, s)
	if err != nil {
		return nil, gapClosed, err
	}
	if need != nil {
		if cands, err = e.withOwnBase(ctx, s, cands); err != nil {
			return nil, gapClosed, err
		}
	}
	// Candidates already reported as a floor conflict or a fork, so that replayAccepts
	// does not report them again as a skipped S0.
	refused := map[string]bool{}
	// passed: a candidate could not be used although it contradicts no other one, or one
	// was passed over, which are in over.
	passed := false
	var over []passedOver
	defer func() {
		// Nothing holds what they hold, so what the first one contradicts is as open as it was
		// without the newer one of its author. An error is no reason to forget it.
		if b == nil && len(over) > 0 {
			st.noteContradiction(replacement || st.Reason != "", over[0].Contradiction)
			st.SecurityWarning = true
		}
	}()
	for i, c := range cands {
		if sc.Snapshot != nil && c.path == sc.Snapshot.Path {
			continue
		}
		if refused[c.path] || (replacement && c.en.HLC < minHLC) {
			continue
		}
		raw, err := e.get(ctx, c.path)
		if errors.Is(err, transport.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, gapClosed, err
		}
		// b is set for a valid snapshot and for one that fails §15.1 only at
		// the cutoff of a revoked device (snapCutoff): the latter is never a
		// base, but when it names a floor lowered to that cutoff with another
		// hash, its author signed a fork, which is reported below.
		b, issue, err := e.examineSnapshot(ctx, chain, c.en, raw, snapUse{rebuild: c.lastResort})
		if err != nil {
			return nil, gapClosed, err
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
			st.note(replacement || st.Reason != "", b.path, StartFloorHash, true, b.hdr.DeviceID)
			refused[b.path] = true
			replacement = true
			continue
		}
		if issue != snapOK {
			continue
		}
		if need != nil {
			gap, v, err := e.bridge(ctx, chain, s, b.hdr.Streams, segs, need)
			if err != nil {
				return nil, gapClosed, err
			}
			if v != gapClosed {
				// A rebuild from it would lose verified state whose segments
				// are gone or do not verify (compacted, still syncing, or
				// replaced by a folder writer), or it forks from it; a newer
				// candidate may still reach it. A fork is recorded with its
				// warning; a gap is not, since a folder writer can cause it.
				behind = max(behind, v)
				if v == gapFork {
					// As for a floor conflict: the candidate contradicts the
					// verified state, so from here on only a replacement may
					// follow (ADR 0005, section 7).
					st.note(replacement || st.Reason != "", b.path, StartRebuildBehind, true, "")
					refused[b.path] = true
					replacement = true
				}
				continue
			}
			b.gap = gap
		}
		b, skipped, contradicts, err := e.replayAccepts(ctx, chain, s, sc, b, baseUse{noted: replacement || st.Reason != "", rebuild: need != nil, passed: passed, candidate: true}, refused, st)
		if skipped != nil {
			over = append(over, *skipped)
		}
		if err != nil || contradicts {
			return nil, behind, err
		}
		if b == nil {
			// Nothing speaks against the others. They have to pass the same checks.
			passed = true
			continue
		}
		if slices.ContainsFunc(over, func(o passedOver) bool { return !covers(b.hdr.Streams, o.streams) }) {
			// Nobody compared it with the one passed over (compareOpen), nor with what that one
			// contradicts. A later one may cover both.
			continue
		}
		if passed && need != nil && b.completion != nil && !b.completion.found.final() {
			// A rebuild takes away what the device has. Nobody can say what this one lacks, so
			// the data stays as it is, as it did while the search ended at the first one.
			continue
		}
		if need == nil && b.completion != nil && !b.completion.found.final() {
			better, conflicts, err := e.finalAfter(ctx, chain, cp, s, sc, b, cands[i+1:], over, replacement, minHLC)
			if err != nil {
				return nil, behind, err
			}
			for _, fc := range conflicts {
				if !refused[fc.Path] && !slices.Contains(st.FloorConflicts, fc) {
					st.FloorConflicts = append(st.FloorConflicts, fc)
				}
			}
			b = cmp.Or(better, b)
		}
		return b, behind, nil
	}
	return nil, behind, nil
}

// baseUse says what replayAccepts checks a base for.
type baseUse struct {
	// noted: another deviation was recorded before, so that one of this base is recorded as a
	// ReplacementIssue.
	noted bool
	// rebuild: this device has a state of the scope already.
	rebuild bool
	// vouched: on joining the approving admin vouches for its pinned snapshot.
	vouched bool
	// candidate: another one may be taken instead (searchBase), and passed: one was passed
	// over before.
	candidate, passed bool
}

// passedOver is a candidate for a base that contradicts another snapshot and was passed over
// as its author replaced it, with the positions it names.
type passedOver struct {
	Contradiction
	streams map[string]segment.Frontier
}

// replayAccepts runs the replay comparison of ADR 0005 section 6 for base b
// and returns b if it may be used: the replay equals it, or the covered
// segments are not retained back to an older usable snapshot (the trust
// assumption of §15.1 and ADR 0004 section 10). If b lacks changes of the
// segments it covers, it is used with them (base.completion; ADR 0015, section
// 2). A difference sets StartReplayDifferent with a security warning naming both
// snapshots and their authors; a covered segment that does not verify, or one b is
// known to lack that is gone, sets StartReplayUnverified. For a
// replacement candidate both are recorded as a ReplacementIssue. S0 is never
// a snapshot that contradicts the floors of the checkpoint entry sc
// (replayBase); each one skipped for that is recorded in st.FloorConflicts
// with a security warning naming its author, unless reported names it
// already or st lists it, and does not refuse b. A base that covers void
// segments needs the replay (StartReplayUnverified), unless vouched is set (on
// joining the approving admin vouches for its pinned snapshot), this device
// wrote it itself, or it is the last resort of a rebuild (base.lastResort) and
// no replay yielded another state, not even one that proves nothing.
//
// An open b, and one for which an S0 or another candidate was passed over, is then compared
// with the other snapshots (compareOpen). In a rebuild, an open b for which an S0 was passed
// over is refused. An open one the scope rests on already is not compared with those that
// cover it, and with those it covers only after another candidate was passed over: what it
// holds is in the state, and it is the last resort (ADR 0015, section 4).
//
// contradicts says that b was refused as it differs from another snapshot. Then nobody can
// tell which one is wrong, and no other base may take its place. If b is a candidate that its
// author replaced, it is returned in skipped instead, and the caller has to see to it that the
// contradiction is not forgotten (searchBase). An S0 that differs from b and was passed over
// counts as a contradiction if b cannot be used or there is an error before compareOpen could
// settle it.
func (e *Engine) replayAccepts(ctx context.Context, chain []*acl.Version, s db.Scope, sc checkpoint.Scope, b *base, use baseUse, reported map[string]bool, st *ScopeStart) (_ *base, skipped *passedOver, contradicts bool, err error) {
	noteConflicts := func(conflicts []FloorConflict) {
		for _, fc := range conflicts {
			if !reported[fc.Path] && !slices.Contains(st.FloorConflicts, fc) {
				st.FloorConflicts = append(st.FloorConflicts, fc)
			}
		}
	}
	unverified := func() { st.note(use.noted, b.path, StartReplayUnverified, false, "") }
	contradiction := func(c Contradiction) (*base, *passedOver, bool, error) {
		c.Path, c.Author = b.path, b.hdr.DeviceID
		if use.candidate && !use.rebuild && b.completion != nil && !b.completion.found.final() {
			// An open one is no start if its author replaced it (ADR 0015, section 3). The
			// next one has to hold what it holds (searchBase).
			files, err := e.snapshotFiles(ctx, s)
			over := false
			if err == nil {
				over, err = e.replaced(ctx, chain, s, b, files, sc.Frontiers)
			}
			if err != nil {
				st.noteContradiction(use.noted, c)
				return nil, nil, true, err
			}
			if over {
				return nil, &passedOver{c, b.hdr.Streams}, false, nil
			}
		}
		st.noteContradiction(use.noted, c)
		return nil, nil, true, nil
	}
	res, err := e.compareReplayFrom(ctx, chain, s, b, true, sc.Frontiers)
	noteConflicts(res.FloorConflicts)
	// failed is for an error before b was compared with an S0 that was passed over.
	failed := func(err error) (*base, *passedOver, bool, error) {
		if res.passed != nil {
			c := *res.passed
			c.Path, c.Author = b.path, b.hdr.DeviceID
			st.noteContradiction(use.noted, c)
		}
		return nil, nil, res.passed != nil, err
	}
	// unusable is for a b that cannot be checked before that.
	unusable := func(differs bool) (*base, *passedOver, bool, error) {
		if res.passed != nil {
			return contradiction(*res.passed)
		}
		unverified()
		return nil, nil, differs, nil
	}
	if err != nil {
		return failed(err)
	}
	switch res.Verdict {
	case ReplayDifferent:
		return contradiction(Contradiction{BasePath: res.Base, BaseAuthor: res.BaseAuthor, Open: res.Open, OpenMore: res.OpenMore})
	case ReplaySegmentInvalid:
		return unusable(false)
	case ReplayVoidUnproven:
		lowest := map[string]uint64{}
		for _, v := range res.voids {
			if low, ok := lowest[v.hdr.DeviceID]; !ok || v.hdr.Seq < low {
				lowest[v.hdr.DeviceID] = v.hdr.Seq
			}
		}
		switch {
		case b.accepted == baseOwn && b.assumed.vouches(lowest): // needs no replay
		case b.lastResort && !res.differs:
		case !use.vouched:
			return unusable(res.differs)
		default:
			b.accepted = baseUnproven
		}
	case ReplayEqual:
		if len(res.voids) > 0 {
			b.accepted, b.assumed, b.rests = baseProven, res.assumed, res.rests
		}
	}
	// ReplayEqual, or ReplayNotApplicable / ReplaySegmentMissing: the
	// covered segments are not retained back to a usable S0. Unless b follows from a
	// complete S0, the segments there are may still hold changes it lacks.
	if over := res.passed != nil || use.passed; !res.complete || over {
		done, err := e.complete(ctx, chain, s, b)
		if err != nil {
			return failed(err)
		}
		if done.gone != nil {
			return unusable(false)
		}
		open := !done.found.final()
		if open && use.rebuild && res.passed != nil {
			// This device may hold what neither of them does, and a rebuild would take it away.
			return contradiction(*res.passed)
		}
		if open && use.rebuild {
			own, err := e.ownBase(ctx, s)
			if err != nil {
				return failed(err)
			}
			open = own == nil || own.hash != b.hash
		}
		if open || over {
			others, err := e.compareOpen(ctx, chain, s, b, open, sc.Frontiers)
			noteConflicts(others.floorConflicts)
			if err != nil {
				return failed(err)
			}
			if o := others.contradicts; o != nil {
				c := Contradiction{BasePath: o.path, BaseAuthor: o.hdr.DeviceID}
				c.Open, c.OpenMore = openSegments(slices.Concat(done.found.waits, others.waits)...)
				return contradiction(c)
			}
			if others.unread {
				// b holds what the S0 that was passed over holds.
				unverified()
				return nil, nil, false, nil
			}
		}
	}
	b.voids = res.voids
	return b, nil, false, nil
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

// effectiveFloors returns the floors of scope s as every check uses them
// (ADR 0005, section 6): for a device revoked in head, the latest accepted
// ACL version, in a version after aclVersion, the checkpoint's, the lower
// of the pinned seq and its cutoff, with the cutoff's hash when the cutoff
// is lower (another admin may have revoked it at a lower position than the
// pinning admin had verified), and 0 without a cutoff for s (nothing of its
// stream counts, §13.2 rule 6). Every other floor is kept. floors is not
// changed. contradicts reports a floor beyond the cutoff of a device revoked
// at or before aclVersion, or at it with another hash: the pinning admin
// knew that cutoff, so the checkpoint contradicts itself.
func effectiveFloors(head *acl.Version, s db.Scope, floors map[string]checkpoint.Floor, aclVersion uint64) (out map[string]checkpoint.Floor, contradicts bool) {
	out = make(map[string]checkpoint.Floor, len(floors))
	for d, f := range floors {
		out[d] = f
		dev := head.Device(d)
		if dev == nil || dev.Active() {
			continue
		}
		c, ok := dev.Cutoff[s]
		if dev.RevokedIn <= aclVersion {
			if f.Seq > 0 && (!ok || f.Seq > c.Seq || (f.Seq == c.Seq && (c.Hash == nil || f.Hash == nil || *c.Hash != wire.FormatHash(*f.Hash)))) {
				contradicts = true
			}
			continue
		}
		switch {
		case !ok || c.Seq == 0:
			out[d] = checkpoint.Floor{}
		case c.Seq < f.Seq:
			low := checkpoint.Floor{Seq: c.Seq}
			if c.Hash != nil {
				// An unparsable hash leaves Hash nil, which floorConflict
				// treats as a conflict at that seq.
				if sum, err := wire.ParseHash(*c.Hash); err == nil {
					low.Hash = &sum
				}
			}
			out[d] = low
		}
	}
	return out, contradicts
}

// laterCutoffOnly reports whether every header frontier hdr of scope s that
// a cutoff in head rules out lies beyond that cutoff (never at it with
// another hash), or names a stream without a cutoff for s, for a device
// revoked after aclVersion, the checkpoint's ACL version: the pinning admin
// could not know the cutoff then.
func laterCutoffOnly(head *acl.Version, s db.Scope, hdr map[string]segment.Frontier, aclVersion uint64) bool {
	for d, fr := range hdr {
		dev := head.Device(d)
		if fr.Seq == 0 || dev == nil || dev.Active() {
			continue
		}
		c, ok := dev.Cutoff[s]
		switch {
		case !ok:
			// No cutoff for s: nothing of the stream counts (floor 0).
			if dev.RevokedIn <= aclVersion {
				return false
			}
		case fr.Seq > c.Seq:
			if dev.RevokedIn <= aclVersion {
				return false
			}
		case fr.Seq == c.Seq && (c.Hash == nil || fr.Hash == nil || *c.Hash != *fr.Hash):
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
