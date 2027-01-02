package engine

import (
	"context"
	"errors"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// This file chooses among the snapshots of the folder while a segment below some of them is
// missing (ADR 0015, sections 2 and 3): one that is complete or can be completed comes before
// an older open one, and if all are open, they must not contradict each other. Only a start
// uses it. A rebuild, where the device has data to lose, does not yet (section 4, #998).

// openSearch keeps what a search for a base passed over.
type openSearch struct {
	e     *Engine
	chain []*acl.Version
	scope db.Scope
	segs  map[string]map[uint64]string
	// reach are the highest positions of the snapshots passed over. They may hold changes
	// whose segments are gone, so another one is used only if it gets there as well.
	reach map[string]target
	// missing are segments without a file that the check of a snapshot stopped at.
	missing []segmentRef
}

func (e *Engine) newOpenSearch(ctx context.Context, chain []*acl.Version, s db.Scope) (*openSearch, error) {
	segs, err := e.scopeSegments(ctx, s)
	return &openSearch{e: e, chain: chain, scope: s, segs: segs, reach: map[string]target{}}, err
}

// pass notes that the snapshot b was passed over.
func (o *openSearch) pass(b *base) {
	var waits []snapWait
	if b.completion != nil {
		waits = b.completion.found.waits
	}
	for d, fr := range b.hdr.Streams {
		// Only the author of the snapshot vouches for such a position, and not the device of
		// the stream. Nobody can or has to get there.
		foreign := slices.ContainsFunc(waits, func(w snapWait) bool {
			return w.ref.device == d && (w.kind == waitSignature || w.kind == waitCutoff)
		})
		if fr.Seq > o.reach[d].seq && !foreign {
			o.reach[d] = target{seq: fr.Seq, hash: frontierHash(fr)}
		}
	}
}

// lacksNothing reports whether b is complete or can be completed now (complete).
func (o *openSearch) lacksNothing(ctx context.Context, b *base) (bool, error) {
	if open, err := o.surelyOpen(ctx, b.hdr); err != nil || open {
		return false, err
	}
	done, err := o.e.complete(ctx, o.chain, o.scope, b)
	if err != nil {
		return false, err
	}
	for _, w := range done.found.waits {
		if _, there := o.segs[w.ref.device][w.ref.seq]; w.kind == waitFile && !w.unread && !there && w.ref.device != o.e.self() {
			o.missing = append(o.missing, w.ref)
		}
	}
	return done.gone == nil && done.found.final(), nil
}

// surelyOpen reports whether a snapshot with the header h is open for a segment that is known
// to be missing, without reading all others below it. With many old snapshots over one missing
// segment that would take long. It never says so if a snapshot of the scope is remembered as
// complete, as h may be that one or follow from it.
func (o *openSearch) surelyOpen(ctx context.Context, h *segment.SnapshotHeader) (bool, error) {
	if !slices.ContainsFunc(o.missing, func(r segmentRef) bool { return h.Streams[r.device].Seq >= r.seq }) {
		return false, nil
	}
	known, err := o.e.completeSnapshots(ctx, o.chain, o.scope)
	return err == nil && len(known) == 0, err
}

// reaches reports whether a base with the header h gets to all positions of the snapshots
// passed over, by its own and by the segments in the folder (bridge). Otherwise a change only
// one of them still holds could be lost, and nothing would say so if it was the last one of
// its stream.
func (o *openSearch) reaches(ctx context.Context, h *segment.SnapshotHeader) (bool, error) {
	_, v, err := o.e.bridge(ctx, o.chain, o.scope, h.Streams, o.segs, o.reach)
	return err == nil && v == gapClosed, err
}

// startCandidate reads the snapshot c and returns it if it passes every check of §15.1, or
// nil.
func (e *Engine) startCandidate(ctx context.Context, chain []*acl.Version, c snapshotFile) (*base, error) {
	raw, err := e.get(ctx, c.path)
	if errors.Is(err, transport.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	b, err := e.verifySnapshot(ctx, chain, c.en, raw)
	if b != nil {
		b.path = c.path
	}
	return b, err
}

// findSnapshot returns the verified snapshot to start a scope from, or nil,
// for a scope without a pinned checkpoint entry (§15.1; ADR 0005 section 6,
// "Scopes gained later"; also every scope of a device that joined before
// the checkpoint): among the snapshots that pass every check of §15.1, the
// oldest one that is complete or can be completed (normally the initial snapshot
// of §15.4, whose empty frontiers mean every later change is replayed and verified
// segment by segment). One that comes after an open one also has to get to the
// positions of that one, and to hold what every older one it covers holds (compareOpen).
// If there is none, an open one may be used (findOpen). If the scope does not start
// although there are valid snapshots, the start says why.
// Scopes named by the pinned checkpoint start, and are rebuilt, in
// startPinned; every other scope is rebuilt from rebuildSnapshot.
func (e *Engine) findSnapshot(ctx context.Context, chain []*acl.Version, s db.Scope) (*base, *ScopeStart, error) {
	cands, err := e.snapshotFiles(ctx, s)
	if err != nil {
		return nil, nil, err
	}
	search, err := e.newOpenSearch(ctx, chain, s)
	if err != nil {
		return nil, nil, err
	}
	var passed []snapshotFile
	for _, c := range cands {
		b, err := e.startCandidate(ctx, chain, c)
		if err != nil {
			return nil, nil, err
		}
		if b == nil {
			continue
		}
		if ok, err := search.lacksNothing(ctx, b); err != nil {
			return nil, nil, err
		} else if !ok {
			passed = append(passed, c)
			search.pass(b)
			continue
		}
		if len(passed) == 0 {
			return b, nil, nil
		}
		if ok, err := search.reaches(ctx, b.hdr); err != nil {
			return nil, nil, err
		} else if !ok {
			continue
		}
		others, err := e.compareOpen(ctx, chain, s, b, false, nil)
		if err != nil {
			return nil, nil, err
		}
		if others.contradicts != nil {
			return nil, contradicted(s, b, others), nil
		}
		return b, nil, nil
	}
	if len(passed) == 0 {
		return nil, nil, nil
	}
	return e.findOpen(ctx, chain, s, cands, passed)
}

// findOpen is findSnapshot if none of cands can be used that lacks nothing. passed are the
// others among them, oldest first. Those whose author wrote a newer one that covers them are
// no start. The oldest of the rest is used if no valid snapshot contradicts it (compareOpen).
// If one does, nobody can tell which of the two is wrong, and the scope does not start. The
// one that is used has to cover those left out before it, as otherwise nobody compared it with
// them, and to get to the positions of all before it.
func (e *Engine) findOpen(ctx context.Context, chain []*acl.Version, s db.Scope, cands, passed []snapshotFile) (*base, *ScopeStart, error) {
	search, err := e.newOpenSearch(ctx, chain, s)
	if err != nil {
		return nil, nil, err
	}
	var left []map[string]segment.Frontier
	for _, c := range passed {
		b, err := e.startCandidate(ctx, chain, c)
		if err != nil {
			return nil, nil, err
		}
		if b == nil {
			continue
		}
		if over, err := e.replaced(ctx, chain, s, b, cands, nil); err != nil {
			return nil, nil, err
		} else if over {
			left = append(left, b.hdr.Streams)
			search.pass(b)
			continue
		}
		if ok, err := search.reaches(ctx, b.hdr); err != nil {
			return nil, nil, err
		} else if !ok || slices.ContainsFunc(left, func(at map[string]segment.Frontier) bool { return !covers(b.hdr.Streams, at) }) {
			search.pass(b)
			continue
		}
		done, err := e.complete(ctx, chain, s, b)
		if err != nil {
			return nil, nil, err
		}
		if done.gone != nil {
			search.pass(b)
			continue
		}
		others, err := e.compareOpen(ctx, chain, s, b, true, nil)
		if err != nil {
			return nil, nil, err
		}
		if others.contradicts != nil {
			return nil, contradicted(s, b, others), nil
		}
		if others.unread {
			search.pass(b)
			continue
		}
		return b, nil, nil
	}
	return nil, &ScopeStart{Scope: s, Reason: StartReplayUnverified}, nil
}

// contradicted is the start of a scope that does not start from b, as others says.
func contradicted(s db.Scope, b *base, others openComparison) *ScopeStart {
	st := &ScopeStart{Scope: s}
	c := Contradiction{Path: b.path, Author: b.hdr.DeviceID, BasePath: others.contradicts.path, BaseAuthor: others.contradicts.hdr.DeviceID}
	c.Open, c.OpenMore = openSegments(slices.Concat(b.completion.found.waits, others.waits)...)
	st.noteContradiction(false, c)
	return st
}

// finalAfter returns the first of cands that searchBase takes on joining instead of the open
// snapshot b it found: one that lacks nothing or can be completed, meets the same rules,
// contradicts none it covers and gets to the positions of b. cands are those after b, over the
// ones passed over for a contradiction, and replacement and minHLC those of searchBase. It
// returns nil if there is none: then b is used, as nothing speaks against it. So nothing is
// reported about the others. With the snapshot it returns the older ones that contradict a
// floor.
func (e *Engine) finalAfter(ctx context.Context, chain []*acl.Version, cp *checkpoint.Checkpoint, s db.Scope, sc checkpoint.Scope, b *base, cands []snapshotFile, over []passedOver, replacement bool, minHLC string) (*base, []FloorConflict, error) {
	search, err := e.newOpenSearch(ctx, chain, s)
	if err != nil {
		return nil, nil, err
	}
	search.pass(b)
	if _, err := search.lacksNothing(ctx, b); err != nil { // notes what is missing
		return nil, nil, err
	}
	for _, c := range cands {
		if (sc.Snapshot != nil && c.path == sc.Snapshot.Path) || (replacement && c.en.HLC < minHLC) {
			continue
		}
		n, err := e.startCandidate(ctx, chain, c)
		if err != nil {
			return nil, nil, err
		}
		if n == nil || !usable(n.hdr.Streams, search.segs) || floorConflict(n.hdr.Streams, sc.Frontiers) ||
			(replacement && (n.hdr.ACLVersion < cp.ACL.Version || !reachesFloors(n.hdr.Streams, sc.Frontiers))) ||
			slices.ContainsFunc(over, func(o passedOver) bool { return !covers(n.hdr.Streams, o.streams) }) {
			continue
		}
		ok, err := search.lacksNothing(ctx, n)
		if ok {
			ok, err = search.reaches(ctx, n.hdr)
		}
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			continue
		}
		st := &ScopeStart{Scope: s}
		n, _, _, err = e.replayAccepts(ctx, chain, s, sc, n, baseUse{candidate: true, passed: true}, nil, st)
		if err != nil {
			return nil, nil, err
		}
		if n != nil {
			return n, st.FloorConflicts, nil
		}
	}
	return nil, nil, nil
}
