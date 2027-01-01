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

// This file holds the mark of an unverified state (ADR 0014, section 5; migration 68),
// and what it will depend on: the type of the pinned snapshots, and whether a scope ever
// reached all its floors. Nothing sets the mark, and nothing decides by the other two yet.
//
// A marked scope receives, sends and may be edited like any other, but this device
// vouches for nothing in it. It writes no snapshot of it (snapshotKey), its state is not
// settled (settledState), the snapshots it wrote before count like those of another
// device (wroteSettled), its base proves no other snapshot and refutes none
// (replayBase, replayFromOwnBase), it approves nobody who may read it (planStart), and a
// cutoff does not rest on a position in it without asking (club.Club.Revoke). The mark
// alone decides that: what sync_scopes says about the base (base_due, accepted) goes on
// by its own rules and may change meanwhile.

// Reasons of a mark, as sync_scope_marks holds them.
const (
	// MarkHandover: an admin knowingly handed the state over as not verified.
	MarkHandover = "handover"
	// MarkOtherBase: the scope rests on another base than one the enrollment
	// checkpoint vouches for. Nobody agreed to anything there.
	MarkOtherBase = "other_base"
)

// UnverifiedScope is a marked scope in a Report.
type UnverifiedScope struct {
	Scope db.Scope
	// Reason is MarkHandover or MarkOtherBase.
	Reason string
	// Device is the one a handover came from. It is "" for the other reason, and if the
	// pinned checkpoint names no snapshot of the scope.
	Device string
}

// scopeMarks returns the reason of each marked scope.
func (e *Engine) scopeMarks(ctx context.Context) (map[db.Scope]string, error) {
	rows, err := e.DB.QueryContext(ctx, `SELECT scope, mark FROM sync_scope_marks WHERE mark IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[db.Scope]string{}
	for rows.Next() {
		var s db.Scope
		var mark string
		if err := rows.Scan(&s, &mark); err != nil {
			return nil, err
		}
		out[s] = mark
	}
	return out, rows.Err()
}

// markedBase returns the complete-file hash of the base of scope s if that is marked, and
// "" otherwise. Nothing may be concluded from a replay that starts there.
func (e *Engine) markedBase(ctx context.Context, s db.Scope) (string, error) {
	var hash string
	err := e.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(b.hash), '') FROM sync_scopes b JOIN sync_scope_marks m USING (scope)
		WHERE b.scope = ? AND m.mark IS NOT NULL`, s).Scan(&hash)
	return hash, err
}

// markedBases names all bases of marked scopes. What a replay proved depends on them.
func (e *Engine) markedBases(ctx context.Context) (string, error) {
	var out string
	err := e.DB.QueryRowContext(ctx, `SELECT COALESCE(group_concat(scope || ' ' || hash), '') FROM (SELECT b.scope, b.hash
		FROM sync_scopes b JOIN sync_scope_marks m USING (scope) WHERE m.mark IS NOT NULL ORDER BY b.scope)`).Scan(&out)
	return out, err
}

// unverified returns the marked scopes this device may read in head, for the report. A
// handover comes from the author of the pinned checkpoint cp, who also wrote the
// snapshot it names.
func (e *Engine) unverified(ctx context.Context, head *acl.Version, cp *checkpoint.Checkpoint) ([]UnverifiedScope, error) {
	marks, err := e.scopeMarks(ctx)
	if err != nil {
		return nil, err
	}
	var out []UnverifiedScope
	for _, s := range readable(head, e.self()) {
		if marks[s] == "" {
			continue
		}
		u := UnverifiedScope{Scope: s, Reason: marks[s]}
		if sc, pinned := pinnedScope(cp, s); u.Reason == MarkHandover && pinned && sc.Snapshot != nil {
			u.Device = cp.Author
		}
		out = append(out, u)
	}
	return out, nil
}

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
