package engine

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// This file holds what this device can vouch for itself when a snapshot
// covers void segments (§15.1, ADR 0010 section 4): the snapshots it wrote
// (sync_own_snapshots) and the one each scope started from (sync_scopes).
// Both are forgotten when it leaves a branch of the ACL and on a restore
// (club.forgetAccepted).

// How this device came to use the snapshot a scope started from
// (sync_scopes.accepted, migration 47).
const (
	baseAccepted = "accepted" // every check passed; no void segment it covers was known
	baseProven   = "proven"   // a replay yielded exactly its state
	baseOwn      = "own"      // one of this device's own snapshots
	baseUnproven = "unproven" // only the approving device vouches for it
)

// ownBase describes the snapshot a scope's local state started from.
type ownBase struct {
	path, hash string
	accepted   string
	// assumed says how far the state built on it rests on a snapshot this
	// device neither derived nor proved itself.
	assumed assumed
	// rests is the number of the ACL version named by the snapshot that state rests
	// on: this one, or if it is proven or an own one, the snapshot its proof or the
	// state it was written from began with. It may hold what a device made up on a
	// branch that left the chain before it (mayHoldForged). 0 if it is not known.
	// Unlike assumed this stays true whatever is found out later about the segments
	// behind that snapshot, so neither a change of branch nor a due check resets it.
	rests uint64
	// due: it still has to be checked (baserecheck.go).
	due bool
}

// assumed are the positions, by device, up to which a state may hold effects
// of void segments that are not known yet, or lack changes of ones that count
// (mayOmit); nil means that they are not known.
type assumed map[string]uint64

// assumedOf returns the positions a snapshot with the header frontiers covers.
func assumedOf(streams map[string]segment.Frontier) assumed {
	out := make(assumed, len(streams))
	for d, fr := range streams {
		out[d] = fr.Seq
	}
	return out
}

// vouches reports whether the state holds no effect of a void segment, given
// the lowest one known in each stream: beyond a, this device passed over them
// itself. The same goes for the segments whose changes it may lack (mayOmit):
// beyond a, this device applied them itself.
func (a assumed) vouches(lowest map[string]uint64) bool {
	for d, seq := range lowest {
		if a == nil || seq <= a[d] {
			return false
		}
	}
	return true
}

// scanAssumed parses assumed as sync_scopes and sync_own_snapshots hold it.
func scanAssumed(raw sql.NullString) (assumed, error) {
	if !raw.Valid {
		return nil, nil
	}
	var out assumed
	err := json.Unmarshal([]byte(raw.String), &out)
	return out, err
}

// ownBase returns the base of scope s, or nil without one. While that is due to be
// checked (recheckBases), a proof or an own snapshot vouches for nothing. Nor does
// an own snapshot from before the floor (snapshotFloor), ever.
func (e *Engine) ownBase(ctx context.Context, s db.Scope) (*ownBase, error) {
	b := &ownBase{}
	var stored sql.NullString
	err := e.DB.QueryRowContext(ctx, `SELECT snapshot, hash, COALESCE(accepted, ''),
		CASE WHEN base_due = 1 AND accepted IN ('proven', 'own') THEN NULL ELSE assumed END, COALESCE(rests_acl, 0), base_due FROM sync_scopes WHERE scope = ?`, s).
		Scan(&b.path, &b.hash, &b.accepted, &stored, &b.rests, &b.due)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if b.accepted == baseOwn {
		if old, err := e.supersededPath(ctx, s, b.path); err != nil {
			return nil, err
		} else if old {
			stored.Valid = false
		}
	}
	if stored.Valid {
		b.assumed, err = scanAssumed(stored)
		return b, err
	}
	// Not recorded, or forgotten: all the file covers.
	raw, err := e.get(ctx, b.path)
	if errors.Is(err, transport.ErrNotExist) || (err == nil && wire.Hash(raw) != b.hash) {
		return b, nil
	}
	if err != nil {
		return nil, err
	}
	f, err := segment.Parse(raw)
	if err != nil {
		return b, nil
	}
	h, err := f.SnapshotHeader()
	if err != nil {
		return b, nil
	}
	b.assumed = assumedOf(h.Streams)
	return b, nil
}

// settledState returns the base of scope s if this device derived its state of
// s itself from segments that count under chain, so that a snapshot of it
// needs no replay, and nil otherwise. That takes: no check after leaving a
// branch is due, every own stream was settled since (until then the changes of
// its void segments are in the local state only), the history holds all own
// segments that count (after a restore it may not), and the base is neither due to
// be checked (recheckBases) nor one that only the approving device vouched for. The
// state of a marked scope is never settled (scopemarks.go).
func (e *Engine) settledState(ctx context.Context, chain []*acl.Version, s db.Scope) (*ownBase, error) {
	lost, err := e.lostBranches(ctx, chain)
	if err != nil || e.proven || len(lost.due) > 0 {
		return nil, err
	}
	self := e.self()
	scopes, err := json.Marshal(readable(chain[len(chain)-1], self))
	if err != nil {
		return nil, err
	}
	var open, missing, due int
	if err := e.DB.QueryRowContext(ctx,
		`SELECT (SELECT COUNT(*) FROM sync_void_runs v WHERE v.device_id = ?1 AND NOT `+settledRun+`)
		   + (SELECT COUNT(*) FROM sync_streams WHERE ?2 AND device_id = ?1 AND seq > 0 AND own_checked = 0 AND scope IN (SELECT value FROM json_each(?3))),
		 (SELECT COUNT(*) FROM sync_streams s WHERE s.device_id = ?1 AND s.scope = ?4 AND `+missingOwn+`),
		 (SELECT COUNT(*) FROM sync_scopes WHERE scope = ?4 AND base_due = 1)
		   + (SELECT COUNT(*) FROM sync_scope_marks WHERE scope = ?4 AND mark IS NOT NULL)`,
		self, lost.left, string(scopes), s).Scan(&open, &missing, &due); err != nil {
		return nil, err
	}
	if open > 0 || missing > 0 || due > 0 {
		return nil, nil
	}
	b, err := e.ownBase(ctx, s)
	if err != nil || b == nil || b.accepted == baseUnproven {
		return nil, err
	}
	return b, nil
}

// wroteSettled reports whether this device wrote the snapshot with the given
// complete-file hash from a settled state (settledState), and what that state
// rested on (ownBase.assumed and rests); assumed is not known while the base of s is
// due to be checked. One from before the floor does not count (snapshotFloor), and none
// does while the scope is marked (scopemarks.go).
func (e *Engine) wroteSettled(ctx context.Context, s db.Scope, hash string) (a assumed, rests uint64, wrote bool, err error) {
	var path string
	var stored sql.NullString
	err = e.DB.QueryRowContext(ctx, `SELECT o.path, CASE WHEN EXISTS (SELECT 1 FROM sync_scopes b WHERE b.scope = o.scope AND b.base_due = 1) THEN NULL ELSE o.assumed END,
		COALESCE(o.rests_acl, 0) FROM sync_own_snapshots o WHERE o.scope = ? AND o.hash = ?
		  AND NOT EXISTS (SELECT 1 FROM sync_scope_marks m WHERE m.scope = o.scope AND m.mark IS NOT NULL)`, s, hash).Scan(&path, &stored, &rests)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, false, nil
	}
	if err != nil {
		return nil, 0, false, err
	}
	if old, err := e.supersededPath(ctx, s, path); err != nil || old {
		return nil, 0, false, err
	}
	a, err = scanAssumed(stored)
	return a, rests, err == nil, err
}

// fillRests stores which ACL version the base of each scope names where
// sync_scopes.rests_acl is not known: after the update that added it. So it does not
// depend on the file of the base later. While that is missing or cannot be read it stays
// unknown, unless it is gone and was the first snapshot of the club. That is no reason
// to stop a sync: this runs in every club, also in one without a fork.
func (e *Engine) fillRests(ctx context.Context, chain []*acl.Version) error {
	rows, err := e.DB.QueryContext(ctx, `SELECT scope, snapshot, hash FROM sync_scopes WHERE rests_acl IS NULL`)
	if err != nil {
		return err
	}
	defer rows.Close()
	bases := map[db.Scope]*ownBase{}
	for rows.Next() {
		var s db.Scope
		own := &ownBase{}
		if err := rows.Scan(&s, &own.path, &own.hash); err != nil {
			return err
		}
		bases[s] = own
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for s, own := range bases {
		version := uint64(0)
		_, err := e.Tr.Get(ctx, own.path)
		if errors.Is(err, transport.ErrNotExist) {
			if isFirstSnapshot(chain, own.path) {
				version = 1
			}
		} else if h, err := e.baseHeader(ctx, own.path, own.hash); err != nil {
			return err // only the context
		} else if h != nil {
			version = h.ACLVersion
		}
		if version == 0 {
			continue
		}
		if err := e.storeRests(ctx, s, own, version); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// storeRests records that the state of scope s, built on own, rests on a snapshot that
// names ACL version rests, unless it is known to rest on an older one.
func (e *Engine) storeRests(ctx context.Context, s db.Scope, own *ownBase, rests uint64) error {
	return e.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE sync_scopes SET rests_acl = ?1 WHERE scope = ?2 AND hash = ?3 AND ?1 > 0 AND (rests_acl IS NULL OR rests_acl > ?1)`, rests, s, own.hash)
		return err
	})
}

// isFirstSnapshot reports whether path is that of a first snapshot of the club (§15.4).
// The device that created the club writes it with the HLC of version 1, which the root
// key signed, and its clock is later for any other one.
func isFirstSnapshot(chain []*acl.Version, path string) bool {
	en, ok := layout.Parse(path)
	return ok && en.Kind == layout.KindSnapshot && en.Epoch == 1 && en.HLC == chain[0].CreatedHLC && writesSnapshots(chain[0].ACL, en.DeviceID, en.Scope)
}

// onHead reports in tx whether head is still the accepted ACL version. What
// was checked under it before the transaction may be void if the device has
// left its branch meanwhile.
func onHead(ctx context.Context, tx *sql.Tx, head string) (bool, error) {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sync_club WHERE acl_hash = ?`, head).Scan(&n)
	return n > 0, err
}

// recordOwnSnapshot records in tx a snapshot this device writes from a
// settled state under head, with what that state rests on.
func recordOwnSnapshot(ctx context.Context, tx *sql.Tx, head *acl.Version, s db.Scope, path, hash string, a assumed, rests uint64) error {
	if ok, err := onHead(ctx, tx, head.Hash()); err != nil || !ok {
		return err
	}
	raw, err := json.Marshal(a)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO sync_own_snapshots (path, scope, hash, assumed, rests_acl) VALUES (?, ?, ?, NULLIF(?, 'null'), NULLIF(?, 0))`, path, s, hash, string(raw), rests)
	return err
}

// replayFromOwnBase returns the snapshot scope s started from as S0 for a
// replay that has to prove a snapshot over void segments, or nil. Unlike any
// other S0 its author may have lost the right to write it since: its state is
// part of this device's own already. It must have been accepted under these
// rules after the device last left a branch, or provably cover no void
// segment. Whatever its files and the records show of the segments it covers
// is read here again: one that covers any void segment is no S0, unless a
// replay had proven it and that proof still holds, and one that covers an
// invalid segment never is. Nor is the base of a marked scope (scopemarks.go): it may be a
// manipulated snapshot, which would prove another one like it and refute an honest one.
func (e *Engine) replayFromOwnBase(ctx context.Context, chain []*acl.Version, s db.Scope) (*base, error) {
	marks, err := e.scopeMarks(ctx)
	if err != nil || marks[s] != "" {
		return nil, err
	}
	own, err := e.ownBase(ctx, s)
	if err != nil || own == nil {
		return nil, err
	}
	raw, err := e.get(ctx, own.path)
	if errors.Is(err, transport.ErrNotExist) || (err == nil && wire.Hash(raw) != own.hash) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	en, ok := layout.Parse(own.path)
	if !ok || en.Kind != layout.KindSnapshot || en.Scope != s {
		return nil, nil
	}
	use := snapUse{own: own}
	// Not accepted under these rules: it has to be read in full.
	use.s0 = own.accepted == "" || own.accepted == baseUnproven
	b, issue, err := e.examineSnapshot(ctx, chain, en, raw, use)
	if err != nil || issue != snapOK {
		return nil, err
	}
	b.path, b.assumed = own.path, own.assumed
	if use.s0 {
		b.assumed = assumed{}
	}
	return b, nil
}

// proofState describes everything local and in the folder that may change
// whether a snapshot of scope s can be proven by a replay: the names, sizes and
// times of the files, the scope keys, the recorded void segments, whether the scope is
// marked, and its base with the invalid segments recorded below it. While it stays the
// same, neither an attempt without a result nor a replay from the own base is repeated.
func (e *Engine) proofState(ctx context.Context, head *acl.Version, s db.Scope) (string, error) {
	h := sha256.New()
	for _, prefix := range []string{"segments/", "snapshots/" + string(s) + "/"} {
		files, err := e.list(ctx, prefix)
		if err != nil {
			return "", err
		}
		slices.SortFunc(files, func(a, b transport.FileInfo) int { return cmp.Compare(a.Path, b.Path) })
		for _, f := range files {
			if en, ok := layout.Parse(f.Path); ok && en.Scope == s {
				fmt.Fprintln(h, f.Path, f.Size, f.ModTime.UnixNano())
			}
		}
	}
	for ep := uint64(1); ep <= head.Epochs[s]; ep++ {
		k, err := e.key(ctx, s, ep)
		if err != nil {
			return "", err
		}
		fmt.Fprintln(h, k != nil)
	}
	runs, err := voidRuns(ctx, e.DB, s)
	if err != nil {
		return "", err
	}
	for _, r := range runs {
		fmt.Fprintln(h, r.device, r.first, r.last, r.hash)
	}
	marks, err := e.scopeMarks(ctx)
	if err != nil {
		return "", err
	}
	fmt.Fprintln(h, marks[s] != "")
	own, err := e.ownBase(ctx, s)
	if err != nil {
		return "", err
	}
	if own != nil {
		invalid, err := e.baseInvalid(ctx, s, own.hash)
		if err != nil {
			return "", err
		}
		fmt.Fprintln(h, own.hash, own.accepted, own.due, own.assumed == nil, own.assumed, own.rests, invalid) // fmt sorts the maps
	}
	return string(h.Sum(nil)), nil
}
