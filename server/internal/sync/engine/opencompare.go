package engine

import (
	"context"
	"errors"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// This file compares an open snapshot, one below which a segment could not be checked, with
// the other snapshots in the folder (ADR 0015, section 3). The segments cannot show what such
// a snapshot lacks, but another snapshot may.

// openComparison is the result of compareOpen.
type openComparison struct {
	// contradicts is a snapshot that differs in a way no segment explains, or nil, and waits
	// what is open below it.
	contradicts *base
	waits       []snapWait
	// unread: a segment with changes another snapshot lacks is there and cannot be read now,
	// so nothing is known about that one. A contradiction with any other counts all the same.
	unread bool
	// floorConflicts lists the snapshots that were left out as they name the seq of a floor
	// with another hash, oldest first.
	floorConflicts []FloorConflict
}

// openCompare is one run of compareOpen.
type openCompare struct {
	e      *Engine
	chain  []*acl.Version
	scope  db.Scope
	b      *base
	floors map[string]checkpoint.Floor
	files  []snapshotFile
	segs   map[string]map[uint64]string
	marked string
	// state is that of b, with the changes it lacks.
	state *replica.Holding
	out   openComparison
}

// compareOpen compares b, which complete was called for, with every other valid snapshot of
// scope s, whatever its HLC: a device that is behind may write one later than b that covers
// less.
//
//   - b has to hold everything a snapshot holds that b covers, also if its author replaced it,
//     and whether or not the segments between them are there.
//   - With above set, a snapshot that covers b has to follow from b, as far as the segments
//     between them are there, and otherwise to hold everything b holds.
//
// A snapshot that fails a check of §15.1 or cannot be checked does not count, nor does the
// base of a marked scope (ADR 0014), nor one that contradicts floors (replayBase). They are
// read one after another, so the memory does not grow with their number: beside the state of b
// there are at most the one that is compared, that one completed, and b with the changes up to
// it. It runs within a sync run (scope keys of the run) and writes only what the checks of a
// snapshot record.
func (e *Engine) compareOpen(ctx context.Context, chain []*acl.Version, s db.Scope, b *base, above bool, floors map[string]checkpoint.Floor) (openComparison, error) {
	c := &openCompare{e: e, chain: chain, scope: s, b: b, floors: floors}
	err := c.run(ctx, above)
	return c.out, err
}

func (c *openCompare) run(ctx context.Context, above bool) (err error) {
	if c.files, err = c.e.snapshotFiles(ctx, c.scope); err != nil {
		return err
	}
	if c.segs, err = c.e.scopeSegments(ctx, c.scope); err != nil {
		return err
	}
	if c.marked, err = c.e.markedBase(ctx, c.scope); err != nil {
		return err
	}
	for _, f := range c.files {
		o, err := c.other(ctx, f)
		if err != nil {
			return err
		}
		if o == nil {
			continue
		}
		below, above := covers(c.b.hdr.Streams, o.hdr.Streams), above && covers(o.hdr.Streams, c.b.hdr.Streams)
		if !below && !above {
			continue
		}
		if c.state == nil {
			if c.state, err = replica.NewHolding(ctx, c.scope, c.b.completion.state, nil); err != nil {
				return err
			}
		}
		theirs, err := replica.NewHolding(ctx, c.scope, o.state, nil)
		if err != nil {
			return err
		}
		if below {
			if lacks, err := c.state.Lacks(theirs); err != nil {
				return err
			} else if lacks != nil {
				c.out.contradicts = o
				return nil
			}
		}
		if above {
			if err := c.above(ctx, o, theirs); err != nil || c.out.contradicts != nil {
				return err
			}
		}
	}
	return nil
}

// other returns the snapshot f if it counts for compareOpen, or nil.
func (c *openCompare) other(ctx context.Context, f snapshotFile) (*base, error) {
	if f.path == c.b.path {
		return nil, nil
	}
	raw, err := c.e.get(ctx, f.path)
	if errors.Is(err, transport.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// o is also set for one that fails §15.1 only at a cutoff, as in replayBase.
	o, issue, err := c.e.examineSnapshot(ctx, c.chain, f.en, raw, snapUse{})
	if err != nil || o == nil || o.hash == c.b.hash {
		return nil, err
	}
	if floorConflict(o.hdr.Streams, c.floors) {
		if covers(c.b.hdr.Streams, o.hdr.Streams) {
			c.out.floorConflicts = append(c.out.floorConflicts, FloorConflict{Path: f.path, Author: o.hdr.DeviceID})
		}
		return nil, nil
	}
	if issue != snapOK || o.hash == c.marked {
		return nil, nil
	}
	o.path = f.path
	return o, nil
}

// above compares b with the snapshot o, which covers it and has the state theirs.
func (c *openCompare) above(ctx context.Context, o *base, theirs *replica.Holding) error {
	between, err := c.e.segmentsBetween(ctx, c.chain, c.scope, c.segs, c.b.hdr.Streams, o.hdr.Streams)
	if err != nil {
		return err
	}
	// follows is what has to follow from b, if that can be told.
	known, follows := between.stop == ReplayEqual, c.state
	if known && len(between.changes) > 0 {
		if follows, err = replica.NewHolding(ctx, c.scope, c.b.completion.state, between.changes); err != nil {
			return err
		}
	}
	agrees := func(theirs *replica.Holding) (bool, error) {
		compare := theirs.Lacks
		if known {
			compare = theirs.Differs
		}
		diff, err := compare(follows)
		return diff == nil, err
	}
	if ok, err := agrees(theirs); err != nil || ok {
		return err
	}
	done, err := c.e.complete(ctx, c.chain, c.scope, o)
	if err != nil {
		return err
	}
	if done.gone != nil && done.gone.unread {
		c.out.unread = true
		return nil
	}
	if done.gone == nil && len(done.added) > 0 {
		completed, err := replica.NewHolding(ctx, c.scope, done.state, nil)
		if err != nil {
			return err
		}
		if ok, err := agrees(completed); err != nil || ok {
			return err
		}
	}
	// What o lacks itself says nothing against b if o is known to lack the changes of a
	// segment that is gone, or is open and was replaced by its author: the newer one covers b
	// as well. But b still has to explain what o holds, if that can be told, and otherwise at
	// least hold no other value with the same clock.
	excused := done.gone != nil
	if !excused && !done.found.final() {
		if excused, err = c.e.replaced(ctx, c.chain, c.scope, o, c.files, c.floors); err != nil {
			return err
		}
	}
	if excused && known {
		lacks, err := follows.Lacks(theirs)
		if err != nil {
			return err
		}
		excused = lacks == nil
	} else if excused {
		excused = follows.Clashes(theirs) == nil
	}
	if !excused {
		c.out.contradicts, c.out.waits = o, done.found.waits
	}
	return nil
}

// replaced reports whether the author of the snapshot b wrote a newer valid one that covers
// it (ADR 0015, section 3). files are the snapshots of scope s. That only keeps an open b from
// being what others have to follow from: one that is used still has to hold all b holds
// (compareOpen), and in a search to cover b (searchBase).
func (e *Engine) replaced(ctx context.Context, chain []*acl.Version, s db.Scope, b *base, files []snapshotFile, floors map[string]checkpoint.Floor) (bool, error) {
	for _, f := range slices.Backward(files) {
		if f.en.DeviceID != b.hdr.DeviceID || f.en.HLC <= b.hdr.HLC {
			continue
		}
		raw, err := e.get(ctx, f.path)
		if errors.Is(err, transport.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		n, issue, err := e.examineSnapshot(ctx, chain, f.en, raw, snapUse{})
		if err != nil {
			return false, err
		}
		if issue == snapOK && covers(n.hdr.Streams, b.hdr.Streams) && !floorConflict(n.hdr.Streams, floors) {
			return true, nil
		}
	}
	return false, nil
}
