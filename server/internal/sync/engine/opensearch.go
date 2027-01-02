package engine

import (
	"cmp"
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
// an older open one, and if all are open, they must not contradict each other. In a rebuild the
// device has data to lose, which rebuildloss.go sees to (section 4).

// openSearch keeps what a search for a base passed over.
type openSearch struct {
	e     *Engine
	chain []*acl.Version
	scope db.Scope
	segs  map[string]map[uint64]string
	// over are the snapshots passed over. They may hold changes whose segments are gone, so
	// another one is used only if it gets to their positions as well.
	over []*overSnapshot
	// missing are segments without a file that the check of a snapshot stopped at.
	missing []segmentRef
}

// overSnapshot is a snapshot an openSearch passed over.
type overSnapshot struct {
	file    snapshotFile
	streams map[string]segment.Frontier
	// checked: it was checked against its own segments, and waits is what that found.
	checked bool
	waits   []snapWait
}

func (e *Engine) newOpenSearch(ctx context.Context, chain []*acl.Version, s db.Scope) (*openSearch, error) {
	segs, err := e.scopeSegments(ctx, s)
	return &openSearch{e: e, chain: chain, scope: s, segs: segs}, err
}

// pass notes that the snapshot b in the file c was passed over.
func (o *openSearch) pass(c snapshotFile, b *base) {
	p := &overSnapshot{file: c, streams: b.hdr.Streams}
	if b.completion != nil {
		p.checked, p.waits = true, b.completion.found.waits
	}
	o.over = append(o.over, p)
}

// reach returns the highest positions of the snapshots passed over, as far as they are known
// to count. Only the author of a snapshot vouches for a file the device of the stream did not
// sign, and for a position that does not lead to the cutoff of a removed device. Nobody can or
// has to get there.
func (o *openSearch) reach() map[string]target {
	out := map[string]target{}
	for _, p := range o.over {
		for d, fr := range p.streams {
			foreign := slices.ContainsFunc(p.waits, func(w snapWait) bool {
				return w.ref.device == d && (w.kind == waitSignature || w.kind == waitCutoff)
			})
			if fr.Seq > out[d].seq && !foreign {
				out[d] = target{seq: fr.Seq, hash: frontierHash(fr)}
			}
		}
	}
	return out
}

// checkOver checks the snapshots passed over that were not checked yet, and reports whether
// there were any.
func (o *openSearch) checkOver(ctx context.Context) (bool, error) {
	any := false
	for _, p := range o.over {
		if p.checked {
			continue
		}
		b, err := o.e.startCandidate(ctx, o.chain, p.file)
		if err != nil {
			return false, err
		}
		if b != nil {
			found, err := o.e.checkComplete(ctx, o.chain, o.scope, b)
			if err != nil {
				return false, err
			}
			p.waits = found.waits
		}
		p.checked, any = true, true
	}
	return any, nil
}

// lacksNothing reports whether b is complete or can be completed now (complete).
func (o *openSearch) lacksNothing(ctx context.Context, b *base) (bool, error) {
	if open, err := o.surelyOpen(ctx, b); err != nil || open {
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

// surelyOpen reports whether the snapshot b is open for a segment that is known to be missing,
// without reading all others below it. With many old snapshots over one missing segment that
// would take long. It never says so if something final is remembered about b, or if a snapshot
// of the scope is remembered as complete, as b may follow from that one.
func (o *openSearch) surelyOpen(ctx context.Context, b *base) (bool, error) {
	if !slices.ContainsFunc(o.missing, func(r segmentRef) bool { return b.hdr.Streams[r.device].Seq >= r.seq }) {
		return false, nil
	}
	if own, err := o.e.recallVerdict(ctx, o.chain, b.hash); err != nil || (own != nil && own.final()) {
		return false, err
	}
	known, err := o.e.completeSnapshots(ctx, o.chain, o.scope)
	return err == nil && len(known) == 0, err
}

// reaches reports whether a base with the header h gets to all positions of the snapshots
// passed over, by its own and by the segments in the folder (bridge). Otherwise a change only
// one of them still holds could be lost, and nothing would say so if it was the last one of
// its stream. Those passed over without a check are checked only if it does not get there
// otherwise, as some of their positions may not count.
func (o *openSearch) reaches(ctx context.Context, h *segment.SnapshotHeader) (bool, error) {
	for {
		_, v, err := o.e.bridge(ctx, o.chain, o.scope, h.Streams, o.segs, o.reach())
		if err != nil || v == gapClosed {
			return err == nil, err
		}
		if more, err := o.checkOver(ctx); err != nil || !more {
			return false, err
		}
	}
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
	var passed []passedFile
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
			passed = append(passed, passedFile{c, false})
			search.pass(c, b)
			continue
		}
		if len(passed) == 0 {
			return b, nil, nil
		}
		if ok, err := search.reaches(ctx, b.hdr); err != nil {
			return nil, nil, err
		} else if !ok {
			// It may hold what none of the others does, too.
			passed = append(passed, passedFile{c, true})
			search.pass(c, b)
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

// passedFile is a snapshot findSnapshot passed over. lacksNothing: it is complete or can be
// completed, but did not get to the positions of an older one passed over.
type passedFile struct {
	snapshotFile
	lacksNothing bool
}

// findOpen is findSnapshot if none of cands can be used that lacks nothing. passed are those
// passed over, oldest first. Open ones whose author wrote a newer one that covers them are no
// start. The oldest of the other open ones is used if no valid snapshot contradicts it
// (compareOpen). If one does, nobody can tell which of the two is wrong, and the scope does not
// start. The one that is used has to cover the open ones left out before it, as otherwise
// nobody compared it with them, and to get to the positions of all before it. For one that
// lacks nothing that is enough, whether or not its author replaced it: what it holds is in the
// segments up to there, and if one of them is gone, the notice about the open one says so.
func (e *Engine) findOpen(ctx context.Context, chain []*acl.Version, s db.Scope, cands []snapshotFile, passed []passedFile) (*base, *ScopeStart, error) {
	search, err := e.newOpenSearch(ctx, chain, s)
	if err != nil {
		return nil, nil, err
	}
	var left []map[string]segment.Frontier
	for _, p := range passed {
		c := p.snapshotFile
		b, err := e.startCandidate(ctx, chain, c)
		if err != nil {
			return nil, nil, err
		}
		if b == nil {
			continue
		}
		if p.lacksNothing {
			search.pass(c, b)
			continue
		}
		if over, err := e.replaced(ctx, chain, s, b, cands, nil); err != nil {
			return nil, nil, err
		} else if over {
			left = append(left, b.hdr.Streams)
			search.pass(c, b)
			continue
		}
		if ok, err := search.reaches(ctx, b.hdr); err != nil {
			return nil, nil, err
		} else if !ok || slices.ContainsFunc(left, func(at map[string]segment.Frontier) bool { return !covers(b.hdr.Streams, at) }) {
			search.pass(c, b)
			continue
		}
		done, err := e.complete(ctx, chain, s, b)
		if err != nil {
			return nil, nil, err
		}
		if done.gone != nil {
			search.pass(c, b)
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
			search.pass(c, b)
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

// openRebuild chooses among the open snapshots for a rebuild of a scope without a checkpoint
// entry (rebuildSnapshot), by the rules of searchBase.
type openRebuild struct {
	*openSearch
	files []snapshotFile
	// over are the positions of those passed over because they contradict another snapshot and
	// their author replaced them. One that does not cover them was not compared with them.
	over []map[string]segment.Frontier
	// contradiction is the first one found, or nil. Once it is one between two snapshots that
	// are not replaced (ends), only the base the scope rests on may still be used.
	contradiction *ScopeStart
	ends          bool
}

// accepts reports whether the scope may be rebuilt from b, as far as the other snapshots show.
// What the base the scope rests on holds is in the state already, so that one is not compared.
func (o *openRebuild) accepts(ctx context.Context, b *base) (bool, error) {
	done, err := o.e.complete(ctx, o.chain, o.scope, b)
	if err != nil || done.gone != nil {
		return false, err
	}
	own, err := o.e.ownBase(ctx, o.scope)
	if err != nil {
		return false, err
	}
	if own != nil && own.hash == b.hash {
		return true, nil
	}
	if o.ends || slices.ContainsFunc(o.over, func(at map[string]segment.Frontier) bool { return !covers(b.hdr.Streams, at) }) {
		return false, nil
	}
	others, err := o.e.compareOpen(ctx, o.chain, o.scope, b, b.mayLack(), nil)
	if err != nil || (others.unread && others.contradicts == nil) {
		return false, err
	}
	if others.contradicts == nil {
		return true, nil
	}
	o.contradiction = cmp.Or(o.contradiction, contradicted(o.scope, b, others))
	over, err := o.e.replaced(ctx, o.chain, o.scope, b, o.files, nil)
	if err != nil {
		return false, err
	}
	if over {
		o.over = append(o.over, b.hdr.Streams)
	} else {
		o.ends = true
	}
	return false, nil
}

// finalAfter returns the first snapshot that searchBase takes instead of the open
// one b it found at index at of cands: a later one that lacks nothing or can be completed,
// meets the same rules, contradicts none it covers and gets to the positions of all before it,
// whether or not they could be used. Otherwise nothing would say that it may lack a change only
// they hold, as b does by being open. In a rebuild it has to get to need instead: then it holds
// what the device has. over are the ones passed over for a contradiction, and
// replacement and minHLC those of searchBase. It returns nil if there is none: then b is used,
// as nothing speaks against it. So nothing is reported about the others. With the snapshot it
// returns the older ones that contradict a floor.
func (e *Engine) finalAfter(ctx context.Context, chain []*acl.Version, cp *checkpoint.Checkpoint, s db.Scope, sc checkpoint.Scope, b *base, cands []snapshotFile, at int, over []passedOver, replacement bool, minHLC string, need map[string]target) (*base, []FloorConflict, error) {
	search, err := e.newOpenSearch(ctx, chain, s)
	if err != nil {
		return nil, nil, err
	}
	search.pass(cands[at], b)
	if _, err := search.lacksNothing(ctx, b); err != nil { // notes what is missing
		return nil, nil, err
	}
	for i, c := range cands {
		if i == at || (sc.Snapshot != nil && c.path == sc.Snapshot.Path) || (replacement && c.en.HLC < minHLC) {
			continue
		}
		n, err := e.startCandidate(ctx, chain, c)
		if err != nil {
			return nil, nil, err
		}
		if n == nil || floorConflict(n.hdr.Streams, sc.Frontiers) {
			continue
		}
		if i < at { // searchBase could not use it
			search.pass(c, n)
			continue
		}
		if ok, err := search.lacksNothing(ctx, n); err != nil {
			return nil, nil, err
		} else if !ok {
			search.pass(c, n)
			continue
		}
		ok := usable(n.hdr.Streams, search.segs) &&
			(!replacement || (n.hdr.ACLVersion >= cp.ACL.Version && reachesFloors(n.hdr.Streams, sc.Frontiers))) &&
			!slices.ContainsFunc(over, func(o passedOver) bool { return !covers(n.hdr.Streams, o.streams) })
		switch {
		case !ok:
		case need != nil:
			var v gapVerdict
			if n.gap, v, err = e.bridge(ctx, chain, s, n.hdr.Streams, search.segs, need); err != nil {
				return nil, nil, err
			}
			ok = v == gapClosed
		default:
			if ok, err = search.reaches(ctx, n.hdr); err != nil {
				return nil, nil, err
			}
		}
		if ok {
			st := &ScopeStart{Scope: s}
			used, _, _, err := e.replayAccepts(ctx, chain, s, sc, n, baseUse{candidate: true, passed: true, rebuild: need != nil}, nil, st)
			if err != nil {
				return nil, nil, err
			}
			if used != nil {
				return used, st.FloorConflicts, nil
			}
		}
		// It may hold what none of the later ones does, too.
		search.pass(c, n)
	}
	return nil, nil, nil
}
