package engine

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// ReplayVerdict is the outcome of the replay check of a snapshot (ADR 0004
// section 8, condition 2; ADR 0005 section 6). Only ReplayEqual says that the
// snapshot matches its history; its zero value is not ReplayEqual.
type ReplayVerdict int

const (
	// ReplayNotApplicable: there is no usable valid snapshot S0 other than
	// C that C covers, so there is nothing to replay from.
	ReplayNotApplicable ReplayVerdict = iota
	// ReplaySegmentMissing: a segment between S0's and C's frontiers is not
	// in the folder.
	ReplaySegmentMissing
	// ReplaySegmentInvalid: a segment between S0's and C's frontiers fails
	// or cannot yet pass verification (§13.2), or the stream does not end at
	// the hash C names for it (also when S0 and C name the same position of
	// a stream with different hashes). So it is if C is known to lack the
	// changes of a segment that is gone (complete), or S0 those of one that
	// cannot be read now.
	ReplaySegmentInvalid
	// ReplayDifferent: the replay yields another state than C.
	ReplayDifferent
	// ReplayEqual: the replay yields the state of C.
	ReplayEqual
	// ReplayVoidUnproven: C covers a void segment, whose effects its state
	// could hold, and there is no replay from a snapshot that provably covers
	// none (ADR 0010, section 4).
	ReplayVoidUnproven
)

// ReplayResult is the outcome of compareReplay. It names files, streams and,
// for a difference, table, primary key and column; never a value.
type ReplayResult struct {
	Verdict ReplayVerdict
	// Base is the path of S0, if one was found, and BaseAuthor its author.
	Base       string
	BaseAuthor string
	// Device and Seq name the segment for ReplaySegmentMissing and
	// ReplaySegmentInvalid.
	Device string
	Seq    uint64
	// Diff is set for ReplayDifferent.
	Diff *replica.Difference
	// Open lists, for ReplayDifferent and completed states, the covered segments of S0
	// and C that could not be checked, and OpenMore how many it leaves out.
	Open     []OpenSegment
	OpenMore int
	// FloorConflicts lists, oldest first, the snapshots replayBase skipped
	// as S0 because they name a floor's seq with another hash; nil without
	// floors.
	FloorConflicts []FloorConflict
	// complete, with ReplayEqual: S0 is complete and C follows from it, so C lacks nothing
	// either (ADR 0015, section 1, "Shorter way").
	complete bool
	// passed names the first S0 that differs and was passed over, as its author replaced it
	// (replayFrom), or is nil. It is also set with an error, also if only that kept S0 from
	// being passed over.
	passed *Contradiction
	// voids are the verified void segments the replay passed over.
	voids []*checked
	// differs, with ReplayVoidUnproven: a replay yielded another state than C,
	// from an S0 that may hold effects of void segments itself or that nobody
	// vouches for any more.
	differs bool
	// ownBase: S0 is the snapshot this device itself started from, taken by
	// the rules of replayFromOwnBase.
	ownBase bool
	// assumed is what a proof by this replay rests on: nothing with an S0 that
	// provably covers no void segment, else what S0 rests on.
	assumed assumed
	// rests is the ACL version named by the snapshot a proof by this replay rests on
	// (ownBase.rests).
	rests uint64
}

// FloorConflict names a validly signed snapshot that names the seq of a
// floor of the pinned enrollment checkpoint with another hash than the
// floor: a fork or equivocation by a key holder.
type FloorConflict struct {
	// Path is the snapshot's path.
	Path string
	// Author is the snapshot's author.
	Author string
}

// compareReplay checks the verified snapshot c of scope s against the replay
// of its history (ADR 0004 section 8, condition 2; ADR 0005 section 6). As
// replay base S0 it takes the oldest valid usable snapshot other than c that
// c covers (S0.frontier[d] ≤ c.frontier[d] for every stream d). It verifies
// every segment after S0's frontiers up to c's frontiers (§13.2) and
// compares the normalized states in memory (replica.CompareReplay). Without
// S0, or with a covered segment missing or failing verification, the result
// is never ReplayEqual. It reads the folder and the local database but
// writes neither, but for void and invalid segments found below the own base
// (rememberBaseFinds). It runs within a sync run (scope keys of the run).
func (e *Engine) compareReplay(ctx context.Context, chain []*acl.Version, s db.Scope, c *base) (ReplayResult, error) {
	return e.compareReplayFrom(ctx, chain, s, c, false, nil)
}

// compareReplayFrom is compareReplay; with older set, S0 must also be older
// than c by its HLC, as on joining (ADR 0005 section 6: "an older usable
// snapshot S0 that it covers"). floors are the floors of the scope's entry
// in the pinned enrollment checkpoint, or nil without one (replayBase).
// With older, both sides are also the completed states (complete; ADR 0015,
// section 3), so that a snapshot that only lacks changes contradicts no other
// one, and what the checks found is stored (checkComplete). Only replayAccepts
// does that, as such a base has to be loaded with these changes (loadBase).
// Elsewhere a base is loaded as it is, so it must not pass for its completed
// state (proveSnapshot).
//
// If the replay meets a void segment, S0 has to provably cover none: a second
// replay from such a base decides, or the result is ReplayVoidUnproven.
func (e *Engine) compareReplayFrom(ctx context.Context, chain []*acl.Version, s db.Scope, c *base, older bool, floors map[string]checkpoint.Floor) (ReplayResult, error) {
	res, err := e.replayFrom(ctx, chain, s, c, older, floors, false)
	if err != nil || len(res.voids) == 0 || res.Verdict == ReplaySegmentInvalid {
		return res, err
	}
	proof, err := e.replayFrom(ctx, chain, s, c, older, floors, true)
	if err != nil {
		return ReplayResult{FloorConflicts: res.FloorConflicts, passed: cmp.Or(res.passed, proof.passed)}, err
	}
	proof.FloorConflicts = res.FloorConflicts
	proof.passed = cmp.Or(res.passed, proof.passed)
	switch proof.Verdict {
	case ReplayEqual, ReplayDifferent, ReplaySegmentInvalid:
		return proof, nil
	}
	return ReplayResult{Verdict: ReplayVoidUnproven, FloorConflicts: res.FloorConflicts, voids: res.voids,
		differs: res.Verdict == ReplayDifferent || proof.differs, passed: proof.passed}, nil
}

// replayFrom makes one replay for compareReplayFrom. With proof set, only a
// snapshot that provably covers no void segment is taken as S0, or without one
// the snapshot this device itself started from (replayFromOwnBase).
//
// With older, an S0 that is open, differs and was replaced by its author (replaced) is passed
// over, and the next one is taken. The result then says so (passed), and c has to hold
// everything S0 holds (compareOpen).
func (e *Engine) replayFrom(ctx context.Context, chain []*acl.Version, s db.Scope, c *base, older bool, floors map[string]checkpoint.Floor, proof bool) (ReplayResult, error) {
	over := map[string]bool{}
	var first *Contradiction
	for {
		res, err := e.replayOnce(ctx, chain, s, c, older, floors, proof, over)
		ended := err != nil || res.passed == nil
		first = cmp.Or(first, res.passed)
		if ended {
			res.passed = first
			return res, err
		}
		over[res.Base] = true
	}
}

// replayOnce makes the replay of replayFrom with the oldest S0 that is not in over. It sets
// passed if that one has to be added to over and the replay repeated.
func (e *Engine) replayOnce(ctx context.Context, chain []*acl.Version, s db.Scope, c *base, older bool, floors map[string]checkpoint.Floor, proof bool, over map[string]bool) (ReplayResult, error) {
	segs, err := e.scopeSegments(ctx, s)
	if err != nil {
		return ReplayResult{}, err
	}
	s0, conflicts, err := e.replayBase(ctx, chain, s, c, segs, older, floors, proof, over)
	failed := ReplayResult{FloorConflicts: conflicts} // with an error
	if err != nil {
		return failed, err
	}
	own := false
	if s0 == nil && proof {
		if s0, err = e.replayFromOwnBase(ctx, chain, s); err != nil {
			return failed, err
		}
		if s0 != nil && (s0.path == c.path || s0.hash == c.hash || (older && s0.hdr.HLC >= c.hdr.HLC) ||
			!covers(c.hdr.Streams, s0.hdr.Streams) || floorConflict(s0.hdr.Streams, floors)) {
			s0 = nil
		}
		if s0 != nil && older {
			if done, err := e.complete(ctx, chain, s, s0); err != nil {
				return failed, err
			} else if done.gone != nil && !done.gone.unread {
				s0 = nil
			}
		} else if s0 != nil {
			if lacks, err := e.knownLacking(ctx, chain, s0.hash); err != nil {
				return failed, err
			} else if lacks {
				s0 = nil
			}
		}
		own = s0 != nil
	}
	if s0 == nil {
		return ReplayResult{Verdict: ReplayNotApplicable, FloorConflicts: conflicts}, nil
	}
	res := ReplayResult{Base: s0.path, BaseAuthor: s0.hdr.DeviceID, FloorConflicts: conflicts, ownBase: own, assumed: assumed{}, rests: s0.rests}
	if own {
		res.assumed = s0.assumed
	}
	var start *completion
	if older {
		// Checked when it was chosen. A file that cannot be read now is no reason to go on
		// with another S0, or without one: c may be made up.
		if start, err = e.complete(ctx, chain, s, s0); err != nil {
			return failed, err
		}
		if start.gone != nil {
			res.Device, res.Seq = start.gone.ref.device, start.gone.ref.seq
			res.Verdict = ReplaySegmentInvalid
			return res, nil
		}
	}
	between, err := e.segmentsBetween(ctx, chain, s, segs, s0.hdr.Streams, c.hdr.Streams)
	if err != nil {
		return failed, err
	}
	res.voids = between.voids
	if between.stop != ReplayEqual {
		res.Verdict, res.Device, res.Seq = between.stop, between.device, between.seq
		return res, nil
	}
	changes := between.changes
	base, follows := s0.state, true
	if older {
		// If S0 is complete and c is what follows from it, c is complete as well. Otherwise
		// it is checked too.
		base, follows = start.state, start.found.verdict == snapComplete
	}
	var diff *replica.Difference
	if follows {
		if diff, err = replica.CompareReplay(ctx, s, c.state, base, changes); err != nil {
			return failed, err
		}
	}
	if older && (!follows || diff != nil) {
		to, err := e.complete(ctx, chain, s, c)
		if err != nil {
			return failed, err
		}
		if to.gone != nil {
			res.Device, res.Seq = to.gone.ref.device, to.gone.ref.seq
			res.Verdict = ReplaySegmentInvalid
			return res, nil
		}
		if !follows || len(to.added) > 0 {
			if diff, err = replica.CompareReplay(ctx, s, to.state, base, changes); err != nil {
				return failed, err
			}
		}
	}
	if diff != nil && s0.authorGone {
		// Not enough to call c invalid: nobody vouches for S0 any more.
		res.Verdict, res.differs = ReplayVoidUnproven, true
		return res, nil
	}
	if diff != nil {
		res.Verdict, res.Diff = ReplayDifferent, diff
		if older {
			res.Open, res.OpenMore = openSegments(slices.Concat(start.found.waits, c.completion.found.waits)...)
		}
		if older && !own && !start.found.final() {
			// S0 may lack something itself. If its author replaced it, the next one is taken,
			// and c is compared with S0 in another way (compareOpen).
			differs := &Contradiction{BasePath: res.Base, BaseAuthor: res.BaseAuthor, Open: res.Open, OpenMore: res.OpenMore}
			// The difference is there also if nobody can read now who replaced S0.
			failed.passed = differs
			files, err := e.snapshotFiles(ctx, s)
			if err != nil {
				return failed, err
			}
			if over, err := e.replaced(ctx, chain, s, s0, files, floors); err != nil {
				return failed, err
			} else if over {
				res.passed = differs
			}
		}
		return res, nil
	}
	res.Verdict = ReplayEqual
	if older && follows && c.completion == nil {
		if res.complete, err = e.allLeadToCutoff(ctx, chain[len(chain)-1], s, c.hdr.Streams); err != nil {
			return failed, err
		}
	}
	return res, nil
}

// betweenSegments is the result of segmentsBetween.
type betweenSegments struct {
	// stop is ReplayEqual if every segment was read and judged. Otherwise it is
	// ReplaySegmentMissing or ReplaySegmentInvalid, for the segment seq of device.
	stop   ReplayVerdict
	device string
	seq    uint64
	// changes are those of the segments that count, and voids the void ones passed over.
	changes []replica.Change
	voids   []*checked
}

// segmentsBetween reads and verifies the segments after the frontiers from up to the
// frontiers to, which cover them. segs are the segment files of scope s.
func (e *Engine) segmentsBetween(ctx context.Context, chain []*acl.Version, s db.Scope, segs map[string]map[uint64]string, from, to map[string]segment.Frontier) (betweenSegments, error) {
	out := betweenSegments{stop: ReplayEqual}
	stop := func(why ReplayVerdict, device string, seq uint64) (betweenSegments, error) {
		out.stop, out.device, out.seq = why, device, seq
		return out, nil
	}
	for _, d := range slices.Sorted(maps.Keys(to)) {
		last := to[d]
		prev := frontierHash(from[d])
		for seq := from[d].Seq + 1; seq <= last.Seq; seq++ {
			path, ok := segs[d][seq]
			if !ok {
				return stop(ReplaySegmentMissing, d, seq)
			}
			raw, err := e.get(ctx, path)
			if errors.Is(err, transport.ErrNotExist) {
				return stop(ReplaySegmentMissing, d, seq)
			}
			if err != nil {
				return out, err
			}
			chk, err := e.verify(ctx, chain, d, s, seq, prev, raw)
			if err != nil {
				return out, err
			}
			// A void segment is passed over; it has no ops. No honest frontier
			// names one.
			if chk.verdict != accept && (chk.verdict != void || seq == last.Seq) {
				if chk.verdict == reject || chk.verdict == fatal {
					e.noteFind(d, s, seq, findInvalid)
				}
				return stop(ReplaySegmentInvalid, d, seq)
			}
			if chk.verdict == void {
				out.voids = append(out.voids, chk)
			}
			for _, o := range chk.ops {
				out.changes = append(out.changes, replica.FromOp(o, chk.clockEpoch, d))
			}
			prev = chk.hash
		}
		// Also with no segment between them: two snapshots at the same position of a
		// stream must name the same segment there.
		if last.Seq > 0 && prev != frontierHash(last) {
			return stop(ReplaySegmentInvalid, d, last.Seq)
		}
	}
	return out, nil
}

// allLeadToCutoff reports whether the position of every removed device in hdr is known to
// lead to its cutoff (leadsToCutoff). Otherwise a snapshot is not complete, also if it
// follows from one that is: the real stream may hold what it lacks (ADR 0015, section 1).
func (e *Engine) allLeadToCutoff(ctx context.Context, head *acl.Version, s db.Scope, hdr map[string]segment.Frontier) (bool, error) {
	for _, d := range slices.Sorted(maps.Keys(hdr)) {
		if hdr[d].Seq == 0 {
			continue
		}
		if leads, _, err := e.leadsToCutoff(ctx, head, s, segmentRef{d, s, hdr[d].Seq, frontierHash(hdr[d])}); err != nil || !leads {
			return false, err
		}
	}
	return true, nil
}

// replayBase returns S0 for c: the oldest snapshot of s other than c that
// passes every check of §15.1, is covered by c and is usable with the
// segments segs of the scope; with older, also older than c by its HLC; nil
// if there is none. With floors (a scope of the pinned enrollment
// checkpoint, on joining and on a rebuild), a snapshot that names a floor's
// seq with another hash (floorConflict) is never S0: it contradicts the
// state the admin verified, and as S0 it would make every honest base fail
// the comparison at that seq (ADR 0005 sections 6 and 7). Skipping it is
// the same as its file being gone, which any folder writer can cause; a
// base it was refused as is never used either (searchBase, pinnedSnapshot).
// A skipped snapshot is still a signed contradiction of the verified state:
// replayBase returns those it skipped before S0, oldest first, also with an error,
// and the caller reports them with a security warning (replayAccepts). With proof
// set, S0 must provably cover no void segment. Nor is S0 one that is known to lack the
// changes of a segment that is gone since (complete); that, too, is as if its file were gone.
// If that segment is there and only cannot be read now, S0 is returned all the same, and its
// completion says so: replayFrom then has no result. Without older, where S0 is compared as
// its file is, none that is known to lack changes is taken (knownLacking).
// The base of a marked scope is never S0: a replay from it says nothing for or against c
// (ADR 0014, section 5). Nor is one in over.
func (e *Engine) replayBase(ctx context.Context, chain []*acl.Version, s db.Scope, c *base, segs map[string]map[uint64]string, older bool, floors map[string]checkpoint.Floor, proof bool, over map[string]bool) (*base, []FloorConflict, error) {
	cands, err := e.snapshotFiles(ctx, s)
	if err != nil {
		return nil, nil, err
	}
	marked, err := e.markedBase(ctx, s)
	if err != nil {
		return nil, nil, err
	}
	var conflicts []FloorConflict
	for _, cand := range cands {
		if cand.path == c.path || over[cand.path] || (older && cand.en.HLC >= c.hdr.HLC) {
			continue
		}
		raw, err := e.get(ctx, cand.path)
		if errors.Is(err, transport.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, conflicts, err
		}
		// b is also set for a snapshot that fails §15.1 only at the cutoff of
		// a revoked device (snapCutoff): never S0, but reported like a valid
		// one when it names a floor lowered to that cutoff with another hash.
		b, issue, err := e.examineSnapshot(ctx, chain, cand.en, raw, snapUse{s0: proof})
		if err != nil {
			return nil, conflicts, err
		}
		if b == nil || !covers(c.hdr.Streams, b.hdr.Streams) || !usable(b.hdr.Streams, segs) {
			continue
		}
		if floorConflict(b.hdr.Streams, floors) {
			conflicts = append(conflicts, FloorConflict{Path: cand.path, Author: b.hdr.DeviceID})
			continue
		}
		if issue != snapOK || b.hash == marked {
			continue
		}
		b.path = cand.path
		if older {
			done, err := e.complete(ctx, chain, s, b)
			if err != nil {
				return nil, conflicts, err
			}
			if done.gone != nil && !done.gone.unread {
				continue
			}
		} else if lacks, err := e.knownLacking(ctx, chain, b.hash); err != nil {
			return nil, conflicts, err
		} else if lacks {
			continue
		}
		return b, conflicts, nil
	}
	return nil, conflicts, nil
}

// covers reports whether frontiers c are at or beyond frontiers s for every
// stream; a missing frontier counts as 0.
func covers(c, s map[string]segment.Frontier) bool {
	for d, fr := range s {
		if fr.Seq > c[d].Seq {
			return false
		}
	}
	return true
}

// usable reports whether, for every stream of the scope, the segments after
// frontiers are present without gap up to the newest one (ADR 0004 section
// 7).
func usable(frontiers map[string]segment.Frontier, segs map[string]map[uint64]string) bool {
	for d, seqs := range segs {
		newest := slices.Max(slices.Collect(maps.Keys(seqs)))
		for q := frontiers[d].Seq + 1; q <= newest; q++ {
			if _, ok := seqs[q]; !ok {
				return false
			}
		}
	}
	return true
}

// frontierHash returns the hash of the segment at a frontier, "" at 0.
func frontierHash(fr segment.Frontier) string {
	if fr.Seq == 0 || fr.Hash == nil {
		return ""
	}
	return *fr.Hash
}
