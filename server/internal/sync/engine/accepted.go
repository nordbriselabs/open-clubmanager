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
	// frontiers are the positions it covers; known is false when neither the
	// record nor the folder tells them.
	frontiers map[string]uint64
	known     bool
}

// ownBase returns the base of scope s, or nil without one.
func (e *Engine) ownBase(ctx context.Context, s db.Scope) (*ownBase, error) {
	b := &ownBase{}
	var frontiers sql.NullString
	err := e.DB.QueryRowContext(ctx, `SELECT snapshot, hash, COALESCE(accepted, ''), frontiers FROM sync_scopes WHERE scope = ?`, s).
		Scan(&b.path, &b.hash, &b.accepted, &frontiers)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if frontiers.Valid {
		b.known = true
		return b, json.Unmarshal([]byte(frontiers.String), &b.frontiers)
	}
	// Loaded before migration 47: only the file tells them.
	raw, err := e.Tr.Get(ctx, b.path)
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
	b.known, b.frontiers = true, map[string]uint64{}
	for d, fr := range h.Streams {
		b.frontiers[d] = fr.Seq
	}
	return b, nil
}

// vouches reports whether the state built on b holds no effect of a void
// segment, given the lowest one of each stream it covers: this device passed
// over those behind b itself, and b holds none of those before.
func (b *ownBase) vouches(lowest map[string]uint64) bool {
	if len(lowest) == 0 || b.accepted == baseProven || b.accepted == baseOwn {
		return true
	}
	if !b.known {
		return false
	}
	for d, seq := range lowest {
		if seq <= b.frontiers[d] {
			return false
		}
	}
	return true
}

// settledState returns the base of scope s if this device derived its state of
// s itself from segments that count under chain, so that a snapshot of it
// needs no replay, and nil otherwise. That takes: no check after leaving a
// branch is due, every own stream was checked since and holds no void segment
// (its changes are in the local state), the history holds all own segments
// (after a restore it may not), and the base is not one that only the
// approving device vouched for.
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
	var open, written, held int
	if err := e.DB.QueryRowContext(ctx,
		`SELECT (SELECT COUNT(*) FROM sync_void_runs WHERE device_id = ?1)
		   + (SELECT COUNT(*) FROM sync_streams WHERE ?2 AND device_id = ?1 AND seq > 0 AND own_checked = 0 AND scope IN (SELECT value FROM json_each(?3))),
		 COALESCE((SELECT seq FROM sync_streams WHERE device_id = ?1 AND scope = ?4), 0),
		 (SELECT COUNT(DISTINCT seq) FROM sync_history WHERE device_id = ?1 AND scope = ?4)`,
		self, lost.left, string(scopes), s).Scan(&open, &written, &held); err != nil {
		return nil, err
	}
	if open > 0 || written != held {
		return nil, nil
	}
	b, err := e.ownBase(ctx, s)
	if err != nil || b == nil || b.accepted == baseUnproven {
		return nil, err
	}
	return b, nil
}

// wroteSettled reports whether this device wrote the snapshot with the given
// complete-file hash from a settled state (settledState).
func (e *Engine) wroteSettled(ctx context.Context, s db.Scope, hash string) (bool, error) {
	var n int
	err := e.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sync_own_snapshots WHERE scope = ? AND hash = ?`, s, hash).Scan(&n)
	return n > 0, err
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
// settled state under head.
func recordOwnSnapshot(ctx context.Context, tx *sql.Tx, head *acl.Version, s db.Scope, path, hash string) error {
	if ok, err := onHead(ctx, tx, head.Hash()); err != nil || !ok {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO sync_own_snapshots (path, scope, hash) VALUES (?, ?, ?)`, path, s, hash)
	return err
}

// replayFromOwnBase returns the snapshot scope s started from as S0 for a
// replay that has to prove a snapshot over void segments, or nil. Unlike any
// other S0 its author may have lost the right to write it since: its state is
// part of this device's own already. It must have been accepted under these
// rules after the device last left a branch, or provably cover no void
// segment; one known to cover any without proof by a replay is no S0.
func (e *Engine) replayFromOwnBase(ctx context.Context, chain []*acl.Version, s db.Scope) (*base, error) {
	own, err := e.ownBase(ctx, s)
	if err != nil || own == nil {
		return nil, err
	}
	raw, err := e.Tr.Get(ctx, own.path)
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
	use := snapUse{own: true, proven: own.accepted == baseProven}
	// Not accepted under these rules: it has to be read in full.
	use.s0 = own.accepted == "" || own.accepted == baseUnproven
	b, issue, err := e.examineSnapshot(ctx, chain, en, raw, use)
	if err != nil || issue != snapOK {
		return nil, err
	}
	b.path = own.path
	return b, nil
}

// proofState describes everything local and in the folder that may change
// whether a snapshot of scope s can be proven by a replay: the names, sizes and
// times of the files, the scope keys, the recorded void segments and the
// scope's base. While it stays the same, an attempt without a result is not
// repeated.
func (e *Engine) proofState(ctx context.Context, head *acl.Version, s db.Scope) (string, error) {
	h := sha256.New()
	for _, prefix := range []string{"segments/", "snapshots/" + string(s) + "/"} {
		files, err := e.Tr.List(ctx, prefix)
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
	own, err := e.ownBase(ctx, s)
	if err != nil {
		return "", err
	}
	if own != nil {
		fmt.Fprintln(h, own.hash, own.accepted)
	}
	return string(h.Sum(nil)), nil
}
