package engine

import (
	"context"
	"crypto/sha256"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// This file records what the mark of an unverified state will depend on (ADR 0014,
// section 5; migration 68): the type of the pinned snapshots, and whether a scope ever
// reached all its floors. Nothing decides by either yet.

// Types of a pinned snapshot in sync_pinned_types. One that is not known has no row.
const (
	pinnedOrdinary   = "ordinary"
	pinnedUnverified = "unverified"
)

// pinnedType returns the type of the snapshot raw, or "" if this app does not know it.
// The checks of §15.1 play no part: the checkpoint pins these very bytes.
func pinnedType(raw []byte) string {
	f, err := segment.Parse(raw)
	if err != nil {
		return ""
	}
	if _, err := f.SnapshotHeader(); err == nil {
		return pinnedOrdinary
	}
	if _, err := f.UnverifiedSnapshotHeader(); err == nil {
		return pinnedUnverified
	}
	return ""
}

// unknownPins returns the snapshots the pinned enrollment checkpoint names whose type
// is not recorded, by scope. It is worked out once per sync.
func (e *Engine) unknownPins(ctx context.Context) (map[db.Scope]checkpoint.SnapshotRef, error) {
	if e.untyped != nil {
		return e.untyped, nil
	}
	cp, err := e.Club.PinnedCheckpoint(ctx)
	if err != nil {
		return nil, err
	}
	out := map[db.Scope]checkpoint.SnapshotRef{}
	if cp != nil {
		for s, sc := range cp.Scopes {
			if sc.Snapshot == nil {
				continue
			}
			var known bool
			if err := e.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sync_pinned_types WHERE scope = ? AND hash = ?)`,
				s, wire.FormatHash(sc.Snapshot.Hash)).Scan(&known); err != nil {
				return nil, err
			}
			if !known {
				out[s] = *sc.Snapshot
			}
		}
	}
	e.untyped = out
	return out, nil
}

// notePinnedType records the type of raw if that is the pinned snapshot of scope s and
// its type is not known yet. Every check of a snapshot calls it, so that the type is
// known from the first time on, also if the file is not used and vanishes.
func (e *Engine) notePinnedType(ctx context.Context, s db.Scope, raw []byte) error {
	pins, err := e.unknownPins(ctx)
	if err != nil {
		return err
	}
	ref, ok := pins[s]
	if !ok || sha256.Sum256(raw) != ref.Hash {
		return nil
	}
	typ := pinnedType(raw)
	if typ == "" {
		return nil
	}
	if _, err := e.DB.ExecContext(ctx, `INSERT INTO sync_pinned_types (scope, hash, type) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
		s, wire.FormatHash(ref.Hash), typ); err != nil {
		return err
	}
	delete(pins, s)
	return nil
}

// readPinnedTypes looks for every pinned snapshot whose type is not known. Nothing else
// may read it: a scope that started from another base does not need it any more. A file
// that cannot be read now is tried again on the next sync.
func (e *Engine) readPinnedTypes(ctx context.Context) error {
	e.untyped = nil
	pins, err := e.unknownPins(ctx)
	if err != nil {
		return err
	}
	for s, ref := range pins {
		raw, err := e.Tr.GetLimited(ctx, ref.Path, segment.MaxFile)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			continue
		}
		if err := e.notePinnedType(ctx, s, raw); err != nil {
			return err
		}
	}
	return nil
}

// recordFloorsReached records, at the end of a sync, the scopes that have a state, have
// reached every floor and wait for no rebuild. Nothing takes that back while the device
// keeps the state. A scope it may not read now is left out: its state does not follow
// the folder, and a revocation may have dropped a floor it never reached.
func (e *Engine) recordFloorsReached(ctx context.Context, head *acl.Version) error {
	for _, s := range readable(head, e.self()) {
		if _, err := e.DB.ExecContext(ctx,
			`INSERT INTO sync_scope_marks (scope, floors_reached)
			 SELECT scope, 1 FROM sync_scopes WHERE scope = ?1
			   AND NOT EXISTS (SELECT 1 FROM sync_checkpoint_floors WHERE scope = ?1 AND reached_at IS NULL)
			   AND NOT EXISTS (SELECT 1 FROM sync_rebuild_pending WHERE scope = ?1)
			 ON CONFLICT (scope) DO UPDATE SET floors_reached = 1 WHERE floors_reached = 0`, s); err != nil {
			return err
		}
	}
	return nil
}
