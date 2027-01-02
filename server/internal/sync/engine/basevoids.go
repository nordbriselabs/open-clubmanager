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
// If one of them is void or invalid, the base is no proof any more
// (replayFromOwnBase). That must not depend on the file, which anybody with
// access to the folder can delete, nor on the caches of the engine, which end
// with it and with every new ACL version. So the find is recorded (§15.1, ADR
// 0010 section 4): a void segment in sync_void_runs like one that pull passes
// over, an invalid one in sync_base_invalid (migration 64), as no stream passes
// over it. While the stream cannot be read in full, the latter also keeps a base that
// is due to be checked due (suspectBase), and other snapshots that cover the segment
// unchecked as long as it is (onlyDueBaseVouches). It has no effect on streams.

// find is what a check found about a segment that may lie below the base.
type find int

const (
	findVoid find = iota + 1
	// findInvalid: refused for good, not only for now (segmentCheck.later).
	findInvalid
	// findOther: neither, although sync_base_invalid holds it.
	findOther
)

// noteFind keeps what a check found about segment seq of device's stream of
// scope s, until rememberBaseFinds looked at it. It only says where to look: that
// one follows the hash chain of the base and decides.
func (e *Engine) noteFind(device string, s db.Scope, seq uint64, f find) {
	if e.found == nil {
		e.found = map[db.Scope]map[string]map[uint64]find{}
	}
	if e.found[s] == nil {
		e.found[s] = map[string]map[uint64]find{}
	}
	if e.found[s][device] == nil {
		e.found[s][device] = map[uint64]find{}
	}
	e.found[s][device][seq] = f
}

// foundVoid notes that verify found the segment void.
func (e *Engine) foundVoid(device string, s db.Scope, seq uint64) {
	e.noteFind(device, s, seq, findVoid)
}

// rememberBaseFinds records the void and the invalid segments found in scope s
// that this device's own base covers and that are not recorded yet, and drops
// the record of an invalid one that counts or is void under chain (after a change
// of branch). Only what the hash chain links to the frontiers of the base
// counts: another snapshot may name another segment at the same seq. Void
// segments of own streams are left to settleOwn. What cannot be decided now,
// because a file is missing or cannot be read or the accepted ACL changed, is
// looked at again the next time.
func (e *Engine) rememberBaseFinds(ctx context.Context, chain []*acl.Version, s db.Scope) error {
	if len(e.found[s]) == 0 {
		return nil
	}
	var path, hash string
	err := e.DB.QueryRowContext(ctx, `SELECT snapshot, hash FROM sync_scopes WHERE scope = ?`, s).Scan(&path, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	runs, err := voidRuns(ctx, e.DB, s)
	if err != nil {
		return err
	}
	invalid, err := e.baseInvalid(ctx, s, hash)
	if err != nil {
		return err
	}
	// One found on a branch that was left is recorded once more (rememberedInvalid).
	found, err := e.invalidUnder(ctx, chain, s)
	if err != nil {
		return err
	}
	// Most finds are recorded already: then the file of the base is not read.
	e.dropFinds(s, func(d string, seq uint64, f find) bool {
		recorded := slices.Contains(invalid[d], seq)
		switch f {
		case findVoid:
			held := slices.ContainsFunc(runs, func(r voidRun) bool { return r.device == d && r.holds(seq) })
			return (held || d == e.self()) && !recorded
		case findInvalid:
			return recorded && slices.Contains(found[d], seq)
		}
		return !recorded
	})
	if len(e.found[s]) == 0 {
		return nil
	}
	h, err := e.baseHeader(ctx, path, hash)
	if err != nil || h == nil {
		return err
	}
	streams := h.Streams
	e.dropFinds(s, func(d string, seq uint64, _ find) bool { return seq > streams[d].Seq })

	voids := map[string][]voidSegment{}
	add, drop := map[string][]uint64{}, map[string][]uint64{} // of sync_base_invalid
	var known []string                                        // devices whose stream below the base could be read in full
	for _, d := range slices.Sorted(maps.Keys(e.found[s])) {
		fr := streams[d]
		c, err := e.checkStream(ctx, chain, s, d, fr.Seq, frontierHash(fr), 0, nil)
		if err != nil {
			return err
		}
		if len(c.allVoids) > 0 && d != e.self() {
			voids[d] = c.allVoids
		}
		for _, seq := range c.refused {
			if !slices.Contains(invalid[d], seq) || !slices.Contains(found[d], seq) {
				add[d] = append(add[d], seq)
			}
		}
		if !c.known {
			continue
		}
		known = append(known, d)
		for _, seq := range invalid[d] {
			// Not one that names a version beyond the head: that is no verdict.
			if slices.Contains(c.passed, seq) {
				drop[d] = append(drop[d], seq)
			}
		}
	}
	if len(voids)+len(add)+len(drop) > 0 {
		saved, head := false, chain[len(chain)-1].Hash()
		if err := e.inTx(ctx, func(tx *sql.Tx) error {
			if ok, err := onHead(ctx, tx, head); err != nil || !ok {
				return err
			}
			for _, d := range slices.Sorted(maps.Keys(voids)) {
				if err := addRuns(ctx, tx, d, s, voids[d]); err != nil {
					return err
				}
			}
			if err := recordInvalid(ctx, tx, head, s, hash, add); err != nil {
				return err
			}
			for d, seqs := range drop {
				for _, seq := range seqs {
					if _, err := tx.ExecContext(ctx, `DELETE FROM sync_base_invalid WHERE scope = ? AND base_hash = ? AND device_id = ? AND seq = ?`, s, hash, d, seq); err != nil {
						return err
					}
				}
			}
			saved = true
			return nil
		}); err != nil || !saved {
			return err
		}
	}
	if len(voids) > 0 {
		if err := e.explainVoids(ctx, chain); err != nil {
			return err
		}
	}
	// Of the others the find stays until the chain down to it can be read, or
	// until it is recorded.
	for _, d := range known {
		delete(e.found[s], d)
	}
	return nil
}

// dropFinds forgets the noted finds of scope s that done reports true for.
func (e *Engine) dropFinds(s db.Scope, done func(device string, seq uint64, f find) bool) {
	for d, finds := range e.found[s] {
		maps.DeleteFunc(finds, func(seq uint64, f find) bool { return done(d, seq, f) })
		if len(finds) == 0 {
			delete(e.found[s], d)
		}
	}
}

// recordInvalid records in tx the segments seqs, by device, as found invalid under the ACL
// version head, below the snapshot of scope s with the complete-file hash base.
func recordInvalid(ctx context.Context, tx *sql.Tx, head string, s db.Scope, base string, seqs map[string][]uint64) error {
	for d := range seqs {
		for _, seq := range seqs[d] {
			if _, err := tx.ExecContext(ctx, `INSERT INTO sync_base_invalid (scope, base_hash, device_id, seq, acl_head) VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
				s, base, d, seq, head); err != nil {
				return err
			}
		}
	}
	return nil
}

// baseInvalid returns, by device, the segments recorded as invalid below the
// snapshot of scope s with the complete-file hash, under whatever ACL version.
func (e *Engine) baseInvalid(ctx context.Context, s db.Scope, hash string) (map[string][]uint64, error) {
	return e.invalidSegments(ctx, `SELECT DISTINCT device_id, seq FROM sync_base_invalid WHERE scope = ? AND base_hash = ? ORDER BY device_id, seq`, s, hash)
}

// invalidUnder returns, by device, the segments of scope s recorded as invalid below any
// snapshot, as far as they were found under a version of chain or it is not known under
// which. One found on a branch the device left may count now.
func (e *Engine) invalidUnder(ctx context.Context, chain []*acl.Version, s db.Scope) (map[string][]uint64, error) {
	heads, err := headList(chain)
	if err != nil {
		return nil, err
	}
	return e.invalidSegments(ctx, `SELECT DISTINCT device_id, seq FROM sync_base_invalid WHERE scope = ?
		AND (acl_head = '' OR acl_head IN (SELECT value FROM json_each(?))) ORDER BY device_id, seq`, s, heads)
}

func (e *Engine) invalidSegments(ctx context.Context, query string, args ...any) (map[string][]uint64, error) {
	rows, err := e.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]uint64{}
	for rows.Next() {
		var d string
		var seq uint64
		if err := rows.Scan(&d, &seq); err != nil {
			return nil, err
		}
		out[d] = append(out[d], seq)
	}
	return out, rows.Err()
}

// coversInvalid reports whether the snapshot with header h and the given
// complete-file hash covers a segment recorded as invalid, which it can only be
// if the scope started from it. cv is what coveredVoids found. A stream read in
// full without an invalid segment decides against its record: that is from
// another branch of the ACL then, and rememberBaseFinds drops it.
func (e *Engine) coversInvalid(ctx context.Context, h *segment.SnapshotHeader, hash string, cv voidCover) (bool, error) {
	invalid, err := e.baseInvalid(ctx, h.Scope, hash)
	if err != nil {
		return false, err
	}
	covers := false
	for d, seqs := range invalid {
		if _, read := cv.named[d]; !read {
			covers = true
			continue
		}
		for _, seq := range seqs {
			e.noteFind(d, h.Scope, seq, findOther)
		}
	}
	return covers, nil
}

// baseHeader returns the header of the snapshot at path with the given
// complete-file hash, or nil if that file cannot be read now.
func (e *Engine) baseHeader(ctx context.Context, path, hash string) (*segment.SnapshotHeader, error) {
	raw, err := e.get(ctx, path)
	if err != nil && !errors.Is(err, transport.ErrNotExist) {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, nil
	}
	return headerOf(raw, hash), nil
}

// headerOf returns the header of the snapshot raw, or nil if its hash is not hash.
func headerOf(raw []byte, hash string) *segment.SnapshotHeader {
	if wire.Hash(raw) != hash {
		return nil
	}
	f, err := segment.Parse(raw)
	if err != nil {
		return nil
	}
	h, err := f.SnapshotHeader()
	if err != nil {
		return nil
	}
	return h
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
