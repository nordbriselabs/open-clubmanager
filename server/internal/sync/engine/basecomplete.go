package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// This file finds out whether the snapshot a scope started from lacks changes, and whether
// the state built on it is complete (ADR 0015, section 6). fillBelow completes the state
// and not the file. A later change may hide in the state what the file lacks, and a rebuild
// from the file may take that later change away. So the file is checked itself, and what is
// found is stored like for any other snapshot (sync_snapshot_verdicts).

// baseCheck is what is known about the base of a scope before fillBelow applies anything.
type baseCheck struct {
	path, hash string
	// upTo are the positions the base covers, or nil if that is not known.
	upTo assumed
	// found is what the check of its file found, or what is stored about it if the file is
	// not there or cannot be read. nil: nothing is known.
	found *completeness
	// stored are the segments with changes it lacks that were remembered before.
	stored []segmentRef
}

// checkOwnBase checks the file of the base of scope s against its own segments and stores
// the result (checkComplete), unless a final one is stored. The file is not needed: without
// it, what fillBelow finds says something about the base as well (lacks).
func (e *Engine) checkOwnBase(ctx context.Context, chain []*acl.Version, s db.Scope) (*baseCheck, error) {
	out := &baseCheck{}
	var stored sql.NullString
	// For one this device proved or wrote, assumed says something else.
	if err := e.DB.QueryRowContext(ctx, `SELECT snapshot, hash, CASE WHEN accepted IN ('proven', 'own') THEN NULL ELSE assumed END FROM sync_scopes WHERE scope = ?`, s).
		Scan(&out.path, &out.hash, &stored); err != nil {
		return nil, err
	}
	var err error
	if out.upTo, err = scanAssumed(stored); err != nil {
		return nil, err
	}
	known, err := e.recallVerdict(ctx, chain, out.hash)
	if err != nil {
		return nil, err
	}
	if out.found = known; known != nil {
		if known.final() {
			return out, nil
		}
		out.stored = known.changed
	}
	raw, err := e.getLimited(ctx, out.path)
	if errors.Is(err, transport.ErrNotExist) || errors.Is(err, transport.ErrTooLarge) || unreadable(ctx, err) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	if wire.Hash(raw) != out.hash {
		return out, nil
	}
	b, err := e.openSnapshot(ctx, s, raw)
	if err != nil || b == nil {
		return out, err
	}
	b.path, out.upTo = out.path, assumedOf(b.hdr.Streams)
	out.found, err = e.checkComplete(ctx, chain, s, b)
	return out, err
}

// covers reports whether the base covers the segment seq of device. If its positions are
// not known, it covers all this device did not apply itself: the position below which
// these lie came with the base.
func (c *baseCheck) covers(device string, seq uint64) bool {
	return c.upTo == nil || seq <= c.upTo[device]
}

// lacks returns what to store about the base in the transaction that applies the segments
// changed, or nil if nothing new is known. The state holds all its base holds, so a
// segment the base covers and that changes the state is one the base lacks.
//
// What was remembered before stays in the list, also for a device removed since: without
// it the base could be used although such a segment is gone. Whether the stream of that
// device still counts is left to checkComplete, which always looks again because of the gap.
func (c *baseCheck) lacks(changed []segmentRef) *completeness {
	out := &completeness{verdict: snapLacking, gap: true}
	if c.found != nil {
		if c.found.final() {
			return nil
		}
		out.changed = slices.Clone(c.found.changed)
	}
	for _, r := range changed {
		if c.covers(r.device, r.seq) && !slices.Contains(out.changed, r) {
			out.changed = append(out.changed, r)
		}
	}
	if !slices.ContainsFunc(out.changed, func(r segmentRef) bool { return !slices.Contains(c.stored, r) }) {
		return nil
	}
	return out
}

// completeState reports whether the state of scope s is complete (ADR 0015, section 6):
// fillBelow could read and judge every segment below the positions that this device did not
// apply itself, or the base is known to be complete. In both cases this device applied the
// rest itself. No own segment may be missing either. And the positions streams of the state
// have to lead to the cutoffs of removed devices: this device may have applied another
// branch of such a stream, and then the real one may hold what the state lacks.
func (e *Engine) completeState(ctx context.Context, chain []*acl.Version, s db.Scope, streams map[string]segment.Frontier) (bool, error) {
	var missing bool
	if err := e.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sync_streams s WHERE s.device_id = ? AND s.scope = ? AND `+missingOwn+`)`, e.self(), s).Scan(&missing); err != nil || missing {
		return false, err
	}
	if leads, err := e.allLeadToCutoff(ctx, chain[len(chain)-1], s, streams); err != nil || !leads {
		return false, err
	}
	st, err := e.filledState(ctx, chain, s)
	if err != nil || !st.done || !st.gap {
		return st.done, err
	}
	var path, hash string
	if err := e.DB.QueryRowContext(ctx, `SELECT snapshot, hash FROM sync_scopes WHERE scope = ?`, s).Scan(&path, &hash); err != nil {
		return false, err
	}
	known, err := e.recallVerdict(ctx, chain, hash)
	if err != nil {
		return false, err
	}
	// What is stored from this lasts, so the file of the base has to be there, unlike for a
	// notice.
	h, err := e.baseHeader(ctx, path, hash)
	if err != nil || h == nil {
		return false, err
	}
	return e.baseComplete(ctx, chain, s, path, hash, known, h)
}

// baseComplete reports whether the base of scope s with path and hash, about which known is
// stored, is known to be complete. Its file is read only if a device was removed since that
// was found, and then the answer is no while the file, or one on the way to the cutoff, is
// missing. A yes is stored under the newest version of chain. A no is kept in memory until
// the file it waits for is there, as every sync asks (baseNotices). h is the header of the
// base if the caller has just read it, or nil.
func (e *Engine) baseComplete(ctx context.Context, chain []*acl.Version, s db.Scope, path, hash string, known *completeness, h *segment.SnapshotHeader) (bool, error) {
	if known == nil || known.verdict != snapComplete {
		return false, nil
	}
	head := chain[len(chain)-1]
	if !slices.ContainsFunc(head.ACL.Devices, func(d acl.Device) bool { return removedSince(chain, known.at, d.DeviceID) }) {
		return true, nil
	}
	key := head.Hash() + " " + hash
	if waits, ok := e.baseWaits[key]; ok {
		if over, err := e.waitOver(ctx, head, s, waits); err != nil || !over {
			return false, err
		}
		delete(e.baseWaits, key)
	}
	if h == nil {
		// Another file at the place of the base is not read again until its size or time
		// changes, as in fileArrived.
		files, err := e.list(ctx, path)
		if err != nil {
			return false, ctx.Err()
		}
		stamp := ""
		for _, f := range files {
			if f.Path == path {
				stamp = fmt.Sprintf("%d %s", f.Size, f.ModTime)
			}
		}
		if stamp == "" {
			// The next file there may be the real one, also with the same size and time.
			delete(e.otherBases, hash)
			return false, nil
		}
		if e.otherBases[hash] == stamp {
			return false, nil
		}
		raw, err := e.get(ctx, path)
		if err != nil {
			return false, ctx.Err()
		}
		if h = headerOf(raw, hash); h == nil {
			if e.otherBases == nil {
				e.otherBases = map[string]string{}
			}
			e.otherBases[hash] = stamp
			return false, nil
		}
	}
	delete(e.otherBases, hash)
	stands, wait, err := e.stillCounts(ctx, chain, s, h, known)
	if err != nil {
		return false, err
	}
	if stands && wait == nil {
		return true, e.storeVerdict(ctx, head, s, &base{path: path, hash: hash}, known)
	}
	var waits []snapWait
	if wait != nil {
		waits = append(waits, *wait)
	}
	if e.baseWaits == nil {
		e.baseWaits = map[string][]snapWait{}
	}
	e.baseWaits[key] = waits
	return false, nil
}
