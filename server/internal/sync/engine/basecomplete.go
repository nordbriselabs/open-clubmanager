package engine

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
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
	if out.found = known; known != nil && !known.final() {
		// The stream of a device removed since may not count any more (stillCounts).
		known.changed = slices.DeleteFunc(known.changed, func(r segmentRef) bool { return removedSince(chain, known.at, r.device) })
	}
	if known != nil && known.final() {
		return out, nil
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
	if len(out.changed) == 0 {
		return nil
	}
	return out
}

// completeState reports whether the state of scope s is complete (ADR 0015, section 6):
// fillBelow could read and judge every segment below the positions that this device did not
// apply itself, or the base is known to be complete. In both cases this device applied the
// rest itself. No own segment may be missing either.
func (e *Engine) completeState(ctx context.Context, chain []*acl.Version, s db.Scope) (bool, error) {
	var missing bool
	if err := e.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sync_streams s WHERE s.device_id = ? AND s.scope = ? AND `+missingOwn+`)`, e.self(), s).Scan(&missing); err != nil || missing {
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
	if err != nil || known == nil || known.verdict != snapComplete {
		return false, err
	}
	// A device may have been removed since.
	h, err := e.baseHeader(ctx, path, hash)
	if err != nil || h == nil {
		return false, err
	}
	stands, wait, err := e.stillCounts(ctx, chain, s, h, known)
	return stands && wait == nil, err
}
