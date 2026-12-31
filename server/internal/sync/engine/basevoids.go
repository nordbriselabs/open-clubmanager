package engine

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// A device reads the segments its own base covers only to check a snapshot.
// If one of them is void, the base is no proof any more (replayFromOwnBase).
// That must not depend on the file, which anybody with access to the folder can
// delete, nor on the caches of the engine, which end with it and with every new
// ACL version. So such a segment is recorded in sync_void_runs like one that
// pull passes over (§15.1, ADR 0010 section 4).

// foundVoid remembers that verify found segment seq of device's stream of scope
// s void, until rememberBaseVoids looked at it.
func (e *Engine) foundVoid(device string, s db.Scope, seq uint64) {
	if e.found == nil {
		e.found = map[db.Scope]map[string]map[uint64]bool{}
	}
	if e.found[s] == nil {
		e.found[s] = map[string]map[uint64]bool{}
	}
	if e.found[s][device] == nil {
		e.found[s][device] = map[uint64]bool{}
	}
	e.found[s][device][seq] = true
}

// rememberBaseVoids records the void segments found in scope s that this
// device's own base covers and that are not recorded yet. Only what the hash
// chain links to the frontiers of the base counts: another snapshot may name
// another segment at the same seq. Own streams are left to settleOwn. What
// cannot be decided now, because a file cannot be read or the accepted ACL
// changed, is looked at again the next time.
func (e *Engine) rememberBaseVoids(ctx context.Context, chain []*acl.Version, s db.Scope) error {
	if len(e.found[s]) == 0 {
		return nil
	}
	streams, err := e.baseStreams(ctx, s)
	if err != nil || streams == nil {
		return err
	}
	runs, err := voidRuns(ctx, e.DB, s)
	if err != nil {
		return err
	}
	failedBefore := e.readFailed
	defer func() { e.readFailed = e.readFailed || failedBefore }()
	voids := map[string][]voidSegment{}
	var unread []string // devices with a file below the base that is there but not readable now
	for d, seqs := range e.found[s] {
		fr := streams[d]
		unknown := func(seq uint64) bool {
			return seq <= fr.Seq && !slices.ContainsFunc(runs, func(r voidRun) bool { return r.device == d && r.holds(seq) })
		}
		if d == e.self() || !slices.ContainsFunc(slices.Collect(maps.Keys(seqs)), unknown) {
			delete(e.found[s], d)
			continue
		}
		e.readFailed = false
		c, err := e.checkStream(ctx, chain, s, d, fr.Seq, frontierHash(fr), 0, nil)
		if err != nil {
			return err
		}
		if len(c.voids) > 0 {
			voids[d] = c.voids
		}
		if e.readFailed {
			unread = append(unread, d)
		} else if len(c.voids) == 0 {
			delete(e.found[s], d)
		}
	}
	if len(voids) == 0 {
		return nil
	}
	saved := false
	if err := e.inTx(ctx, func(tx *sql.Tx) error {
		if ok, err := onHead(ctx, tx, chain[len(chain)-1].Hash()); err != nil || !ok {
			return err
		}
		for _, d := range slices.Sorted(maps.Keys(voids)) {
			if err := addRuns(ctx, tx, d, s, voids[d]); err != nil {
				return err
			}
		}
		saved = true
		return nil
	}); err != nil || !saved {
		return err
	}
	for d := range voids {
		if !slices.Contains(unread, d) {
			delete(e.found[s], d)
		}
	}
	return e.explainVoids(ctx, chain)
}

// baseStreams returns the frontiers of the snapshot scope s started from, or
// nil without one or if its file cannot be read now.
func (e *Engine) baseStreams(ctx context.Context, s db.Scope) (map[string]segment.Frontier, error) {
	var path, hash string
	err := e.DB.QueryRowContext(ctx, `SELECT snapshot, hash FROM sync_scopes WHERE scope = ?`, s).Scan(&path, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	raw, err := e.Tr.Get(ctx, path)
	if err != nil && !errors.Is(err, transport.ErrNotExist) {
		return nil, ctx.Err()
	}
	if err != nil || wire.Hash(raw) != hash {
		return nil, nil
	}
	f, err := segment.Parse(raw)
	if err != nil {
		return nil, nil
	}
	h, err := f.SnapshotHeader()
	if err != nil {
		return nil, nil
	}
	return h.Streams, nil
}

// addRuns records in tx the void segments voids of device's stream of scope s
// that no run holds yet, joined with the runs right before and after them.
// Unlike recordVoid it leaves the state of the stream alone: it may wait for a
// later segment.
func addRuns(ctx context.Context, tx *sql.Tx, device string, s db.Scope, voids []voidSegment) error {
	ascending := slices.SortedFunc(slices.Values(voids), func(a, b voidSegment) int { return cmp.Compare(a.seq, b.seq) })
	for _, v := range ascending {
		runs, err := streamRuns(ctx, tx, device, s)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(runs, func(r voidRun) bool { return r.holds(v.seq) }) {
			continue
		}
		run := voidRun{device: device, scope: s, first: v.seq, prev: v.prev}
		for _, r := range runs {
			if r.last+1 == v.seq && r.hash == v.prev {
				run = r
			}
		}
		run.last, run.hash = v.seq, v.hash
		run.addCause(v.cause)
		for _, r := range runs {
			if r.first != v.seq+1 || r.prev != v.hash {
				continue
			}
			run.last, run.hash, run.chainBroken = r.last, r.hash, run.chainBroken || r.chainBroken
			for _, c := range r.causes {
				run.addCause(c)
			}
		}
		if err := dropRunsAt(ctx, tx, device, s, run.first, run.last); err != nil {
			return err
		}
		if err := putRun(ctx, tx, &run); err != nil {
			return err
		}
	}
	return nil
}
