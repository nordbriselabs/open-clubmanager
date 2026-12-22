package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// When the root key decides an ACL fork for another branch than the one this
// device had accepted (§8.3), data applied under the branch it left may come
// from devices without the right to write it. This file checks what was
// applied again under the selected chain; revalidate then rebuilds the scopes
// concerned as after a revocation (§17.4).
//
// The check is due while sync_acl_branches holds a version with recheck
// 'due' (set in the transaction that leaves the branch, by migration 45 for
// a branch left before, and by a restore). It turns 'done' in the
// transaction that finds nothing to rebuild or that rebuilds everything
// found, so a crash or a failed rebuild repeats the check.

// StartScopeUnread is the reason of a scope kept pending because this device
// may not read it under the selected chain, so its data cannot be checked.
// It is rebuilt should the device be allowed to read it again.
const StartScopeUnread = "scope_not_readable"

// lostBranches describes the ACL versions this device knows outside its
// chain.
type lostBranches struct {
	// from is the lowest version number among them, 0 when there are none. A
	// segment or snapshot naming a lower version cannot stem from a lost
	// branch.
	from uint64
	// due are the hashes of the versions this device had accepted and left
	// whose data has not been checked.
	due []string
	// left is set when this device had accepted any of them.
	left bool
}

func (e *Engine) lostBranches(ctx context.Context, chain []*acl.Version) (lostBranches, error) {
	var out lostBranches
	in := map[string]bool{}
	for _, v := range chain {
		in[v.Hash()] = true
	}
	rows, err := e.DB.QueryContext(ctx, `SELECT version, hash, COALESCE(recheck, '') FROM sync_acl_branches ORDER BY version, hash`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var version uint64
		var hash, recheck string
		if err := rows.Scan(&version, &hash, &recheck); err != nil {
			return out, err
		}
		if in[hash] {
			continue
		}
		if out.from == 0 {
			out.from = version
		}
		out.left = out.left || recheck != ""
		if recheck == "due" {
			out.due = append(out.due, hash)
		}
	}
	return out, rows.Err()
}

// segmentRef names one segment by its position and complete-file hash.
type segmentRef struct {
	device string
	scope  db.Scope
	seq    uint64
	hash   string
}

// segmentCheck is the result of checking a segment under one ACL head.
type segmentCheck struct {
	// valid: the segment passes §13.2 on its own (all rules but the cutoffs).
	valid bool
	// badValue: it is invalid for a value its table refuses (rule 9).
	badValue bool
	// prev is the hash its header names for the segment before it, or "".
	prev string
	// clockEpoch of the scope in the ACL version it names, when valid.
	clockEpoch uint64
}

// checkSegment verifies the segment r under chain. It returns false when
// that is not possible now: the file is missing, is another one, or its key
// has not arrived. The hash fixes the bytes, so any other result is final for
// the head and kept in e.checked.
func (e *Engine) checkSegment(ctx context.Context, chain []*acl.Version, r segmentRef) (segmentCheck, bool, error) {
	head := chain[len(chain)-1]
	if e.checked == nil || e.checkedHead != head.Sum {
		e.checked, e.checkedHead = map[segmentRef]segmentCheck{}, head.Sum
	}
	if c, ok := e.checked[r]; ok {
		return c, true, nil
	}
	raw, err := e.Tr.GetLimited(ctx, layout.SegmentPath(r.device, r.scope, r.seq), segment.MaxFile)
	switch {
	case err != nil && ctx.Err() != nil:
		return segmentCheck{}, false, ctx.Err()
	case err != nil || wire.Hash(raw) != r.hash:
		return segmentCheck{}, false, nil
	}
	var res segmentCheck
	if f, err := segment.Parse(raw); err == nil {
		if h, err := f.SegmentHeader(); err == nil {
			if h.Prev != nil {
				res.prev = *h.Prev
			}
			// A version beyond the selected chain was accepted on a lost
			// branch only; verify would wait for it.
			if h.ACLVersion <= head.ACL.Version && (r.seq == 1) == (h.Prev == nil) {
				c, err := e.verify(ctx, chain, r.device, r.scope, r.seq, res.prev, raw)
				if err != nil {
					return segmentCheck{}, false, err
				}
				if c.verdict == wait {
					return segmentCheck{}, false, nil
				}
				res.valid, res.badValue, res.clockEpoch = c.verdict == accept, c.badValue, c.clockEpoch
			}
		}
	}
	e.checked[r] = res
	return res, true, nil
}

// streamCheck is the result of checking a stream prefix.
type streamCheck struct {
	// known: every segment of the prefix could be checked.
	known bool
	// invalid is the lowest seq found invalid, or 0, and prev the hash of the
	// segment before it: the stream counts up to there at most.
	invalid uint64
	prev    string
	// badValue: the segment at invalid fails for a value only.
	badValue bool
	// stale: a valid segment was applied with another clock epoch than the
	// selected chain gives it (§12).
	stale bool
}

// checkStream checks the segments of device d's stream of scope s from the
// one at seq with hash back to the one after stop, following the hash chain.
// applied holds the clock epochs the segments were applied with, by seq, or
// is nil.
func (e *Engine) checkStream(ctx context.Context, chain []*acl.Version, s db.Scope, d string, seq uint64, hash string, stop uint64, applied map[uint64]uint64) (streamCheck, error) {
	var out streamCheck
	for ; seq > stop; seq-- {
		c, ok, err := e.checkSegment(ctx, chain, segmentRef{d, s, seq, hash})
		if err != nil || !ok {
			return out, err
		}
		if !c.valid {
			out.invalid, out.prev, out.badValue = seq, c.prev, c.badValue
		} else if ce, ok := applied[seq]; ok && ce != c.clockEpoch {
			out.stale = true
		}
		hash = c.prev
	}
	out.known = true
	return out, nil
}

// branchSnapshot checks a snapshot that names an ACL version at or after a
// fork this device knows: it may have been derived on a branch the root key
// decided against, since its header names the version by number only. It is
// invalid when a segment it covers does not count under chain or it holds a
// clock epoch its version does not have. When a covered segment cannot be
// checked, the snapshot counts only as far as this device verified the
// stream itself (verifiedPosition); otherwise the result is snapUnchecked.
func (e *Engine) branchSnapshot(ctx context.Context, chain []*acl.Version, b *base) (snapIssue, error) {
	lost, err := e.lostBranches(ctx, chain)
	if err != nil {
		return snapInvalid, err
	}
	h := b.hdr
	if lost.from == 0 || h.ACLVersion < lost.from {
		return snapOK, nil
	}
	newest := versionAt(chain, h.ACLVersion).ClockEpochs[h.Scope]
	for i := range b.state.Rows {
		for _, c := range b.state.Rows[i].Cells {
			if c.Epoch > newest {
				return snapInvalid, nil
			}
		}
	}
	for i := range b.state.Pending {
		if b.state.Pending[i].Clock.Epoch > newest {
			return snapInvalid, nil
		}
		for _, c := range b.state.Pending[i].Clocks {
			if c.Epoch > newest {
				return snapInvalid, nil
			}
		}
	}
	issue := snapOK
	for d, fr := range h.Streams {
		if fr.Seq == 0 {
			continue
		}
		c, err := e.checkStream(ctx, chain, h.Scope, d, fr.Seq, frontierHash(fr), 0, nil)
		if err != nil {
			return snapInvalid, err
		}
		if c.invalid > 0 {
			return snapInvalid, nil
		}
		if c.known {
			continue
		}
		ok, err := e.verifiedPosition(ctx, chain, lost, h.Scope, d, fr)
		if err != nil {
			return snapInvalid, err
		}
		if !ok {
			issue = snapUnchecked
		}
	}
	return issue, nil
}

// verifiedPosition reports whether this device verified device d's stream of
// scope s up to fr itself: its own position lies at fr, or beyond it on the
// same hash chain. Its positions prove nothing while they are due to be
// checked themselves (e.proven). Its own stream may hold segments it wrote on
// a branch it left, so that position counts only if it never left one or has
// checked the whole stream since (checkOwnStreams).
func (e *Engine) verifiedPosition(ctx context.Context, chain []*acl.Version, lost lostBranches, s db.Scope, d string, fr segment.Frontier) (bool, error) {
	if e.proven {
		return false, nil
	}
	if d == e.self() && lost.left {
		var checked bool
		err := e.DB.QueryRowContext(ctx, `SELECT own_checked FROM sync_streams WHERE device_id = ? AND scope = ?`, d, s).Scan(&checked)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		if !checked {
			return false, nil
		}
	}
	pos, err := e.position(ctx, d, s)
	if err != nil {
		return false, err
	}
	hash := pos.hash
	for seq := pos.seq; seq > fr.Seq; seq-- {
		c, ok, err := e.checkSegment(ctx, chain, segmentRef{d, s, seq, hash})
		if err != nil || !ok || !c.valid {
			return false, err
		}
		hash = c.prev
	}
	return pos.seq >= fr.Seq && hash == frontierHash(fr), nil
}

// checkOwnStreams checks this device's own streams against the selected chain
// after it left a branch, and stores for each one whose segments all count
// that this is so (sync_streams.own_checked): what it writes from then on
// names the selected chain. A stream with a segment that does not count, or
// cannot be read, is checked again on the next sync.
func (e *Engine) checkOwnStreams(ctx context.Context, chain []*acl.Version) error {
	lost, err := e.lostBranches(ctx, chain)
	if err != nil || !lost.left || len(lost.due) > 0 {
		return err
	}
	self := e.self()
	for _, s := range readable(chain[len(chain)-1], self) {
		var r segmentRef
		err := e.DB.QueryRowContext(ctx, `SELECT device_id, scope, seq, hash FROM sync_streams WHERE device_id = ? AND scope = ? AND seq > 0 AND own_checked = 0`, self, s).
			Scan(&r.device, &r.scope, &r.seq, &r.hash)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		c, err := e.checkStream(ctx, chain, s, self, r.seq, r.hash, 0, nil)
		if err != nil {
			return err
		}
		if !c.known || c.invalid > 0 {
			continue
		}
		// Not if a refresh made the device leave another branch meanwhile.
		if _, err := e.DB.ExecContext(ctx,
			`UPDATE sync_streams SET own_checked = 1 WHERE device_id = ? AND scope = ? AND seq = ? AND hash = ?
			   AND NOT EXISTS (SELECT 1 FROM sync_acl_branches WHERE recheck = 'due')`, self, s, r.seq, r.hash); err != nil {
			return err
		}
	}
	return nil
}

// recheckScope checks what scope s was built from under the selected chain:
// the snapshot it started from and every segment of other devices applied
// since. from is lostBranches.from. It returns nil when all of it counts,
// and otherwise the device whose snapshot or stream does not, or cannot be
// checked now (fail closed: the scope then waits as if it did not).
func (e *Engine) recheckScope(ctx context.Context, chain []*acl.Version, from uint64, s db.Scope) (*rebuildCause, error) {
	var path, hash string
	err := e.DB.QueryRowContext(ctx, `SELECT snapshot, hash FROM sync_scopes WHERE scope = ?`, s).Scan(&path, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil // nothing was applied yet
	}
	if err != nil {
		return nil, err
	}
	en, _ := layout.Parse(path)
	cause := &rebuildCause{device: en.DeviceID, scope: s, branch: true}
	raw, err := e.Tr.Get(ctx, path)
	if errors.Is(err, transport.ErrNotExist) || (err == nil && wire.Hash(raw) != hash) {
		return cause, nil
	}
	if err != nil {
		return nil, err
	}
	f, err := segment.Parse(raw)
	if err != nil {
		return cause, nil
	}
	h, err := f.SnapshotHeader()
	if err != nil {
		return cause, nil
	}
	if h.ACLVersion >= from {
		if _, issue, err := e.checkSnapshot(ctx, chain, en, raw); err != nil || issue != snapOK {
			return cause, err
		}
	}

	applied := map[string]map[uint64]uint64{}
	rows, err := e.DB.QueryContext(ctx, `SELECT DISTINCT device_id, seq, clock_epoch FROM sync_history WHERE scope = ? AND device_id != ?`, s, e.self())
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var d string
		var seq, epoch uint64
		if err := rows.Scan(&d, &seq, &epoch); err != nil {
			rows.Close()
			return nil, err
		}
		if applied[d] == nil {
			applied[d] = map[uint64]uint64{}
		}
		applied[d][seq] = epoch
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var streams []segmentRef
	rows, err = e.DB.QueryContext(ctx, `SELECT device_id, seq, COALESCE(hash, '') FROM sync_streams WHERE scope = ? AND device_id != ? AND seq > 0 ORDER BY device_id`, s, e.self())
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		r := segmentRef{scope: s}
		if err := rows.Scan(&r.device, &r.seq, &r.hash); err != nil {
			rows.Close()
			return nil, err
		}
		streams = append(streams, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, r := range streams {
		// A base from before the fork holds only segments from before it.
		var stop uint64
		if h.ACLVersion < from {
			stop = h.Streams[r.device].Seq
		}
		c, err := e.checkStream(ctx, chain, s, r.device, r.seq, r.hash, stop, applied[r.device])
		if err != nil {
			return nil, err
		}
		if !c.known || c.invalid > 0 || c.stale {
			return &rebuildCause{device: r.device, scope: s, branch: true}, nil
		}
	}
	return nil, nil
}

// capNeed lowers the positions need a rebuild of scope s has to reach to the
// segments that count under chain. A segment that cannot be checked lowers
// nothing: the rebuild then waits instead of losing it.
func (e *Engine) capNeed(ctx context.Context, chain []*acl.Version, s db.Scope, need map[string]target) error {
	lost, err := e.lostBranches(ctx, chain)
	if err != nil || lost.from == 0 {
		return err
	}
	_, err = e.lowerNeed(ctx, chain, s, need, false)
	return err
}

// lowerNeed lowers each position in need to the segment before the first one
// of its stream that does not count, and reports whether it lowered any. With
// onlyValues it does so only where that one was accepted by an app version
// without the check of §13.2 rule 9 and holds an invalid value. It reads
// every stream back to its first segment.
func (e *Engine) lowerNeed(ctx context.Context, chain []*acl.Version, s db.Scope, need map[string]target, onlyValues bool) (bool, error) {
	lowered := false
	for d, t := range need {
		if t.seq == 0 || t.hash == "" {
			continue
		}
		c, err := e.checkStream(ctx, chain, s, d, t.seq, t.hash, 0, nil)
		if err != nil {
			return false, err
		}
		if c.invalid > 0 && (!onlyValues || c.badValue) {
			need[d] = target{seq: c.invalid - 1, hash: c.prev}
			lowered = true
		}
	}
	return lowered, nil
}

// ownOps returns this device's ops of scope s by HLC, as far as its own
// segments can be read back along the hash chain. A purge accepted on a lost
// branch erased the values of its row from sync_history too; the rebuild
// takes them from here, because every other device still has them.
func (e *Engine) ownOps(ctx context.Context, s db.Scope) (map[string]op.Op, error) {
	self := e.self()
	pos, err := e.position(ctx, self, s)
	if err != nil {
		return nil, err
	}
	out := map[string]op.Op{}
	hash := pos.hash
	for seq := pos.seq; seq > 0; seq-- {
		path := layout.SegmentPath(self, s, seq)
		var raw []byte
		err := e.DB.QueryRowContext(ctx, `SELECT data FROM sync_uploads WHERE path = ?`, path).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			raw, err = e.Tr.GetLimited(ctx, path, segment.MaxFile)
			if err != nil && ctx.Err() == nil {
				return out, nil
			}
		}
		if err != nil {
			return nil, err
		}
		if wire.Hash(raw) != hash {
			return out, nil
		}
		f, err := segment.Parse(raw)
		if err != nil {
			return out, nil
		}
		h, err := f.SegmentHeader()
		if err != nil {
			return out, nil
		}
		key, err := e.key(ctx, s, h.Epoch)
		if err != nil {
			return nil, err
		}
		if key != nil {
			if plain, err := f.Open(key, h.Nonce); err == nil {
				if ops, err := segment.DecodeOps(plain); err == nil {
					for _, o := range ops {
						out[o.HLC] = o
					}
				}
			}
		}
		if h.Prev == nil {
			break
		}
		hash = *h.Prev
	}
	return out, nil
}

// ownErasedMissing reports whether the history of scope s holds an own op on
// a purged row that own (ownOps) lacks. While a branch left is checked, the
// purge may not count, and rebuilding without the op would lose its values.
func (e *Engine) ownErasedMissing(ctx context.Context, s db.Scope, own map[string]op.Op) (bool, error) {
	rows, err := e.DB.QueryContext(ctx,
		`SELECT hlc FROM sync_history h WHERE scope = ? AND device_id = ? AND json_extract(op, '$.purge') IS NULL
		   AND EXISTS (SELECT 1 FROM sync_field_clock c WHERE c.tbl = h.tbl AND c.pk = h.pk AND c.purged = 1)`, s, e.self())
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return false, err
		}
		if _, ok := own[h]; !ok {
			return true, nil
		}
	}
	return false, rows.Err()
}

// restoreValues puts the values of the written op back into o, its copy from
// sync_history. It adds no column.
func restoreValues(o *op.Op, written op.Op) {
	if written.T != o.T || op.EncodePK(written.PK) != op.EncodePK(o.PK) {
		return
	}
	for c := range o.Set {
		if v, ok := written.Set[c]; ok {
			o.Set[c] = v
		}
	}
}

// settleBranches records in tx that the data applied under the versions due
// was checked and, where needed, rebuilt, for every scope of readable. Data of
// a scope this device cannot read stays pending: it has no key to check it.
func settleBranches(ctx context.Context, tx *sql.Tx, readable []db.Scope, due []string) error {
	if len(due) == 0 {
		return nil
	}
	if err := clearBranchPending(ctx, tx, readable); err != nil {
		return err
	}
	for _, s := range db.Scopes {
		if slices.Contains(readable, s) {
			continue
		}
		var path string
		err := tx.QueryRowContext(ctx, `SELECT snapshot FROM sync_scopes WHERE scope = ?`, s).Scan(&path)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		en, _ := layout.Parse(path)
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, reason, acl_branch) VALUES (?, ?, ?, ?, 1)
			 ON CONFLICT (scope) DO NOTHING`, s, en.DeviceID, s, StartScopeUnread); err != nil {
			return err
		}
	}
	hashes, err := json.Marshal(due)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE sync_acl_branches SET recheck = 'done' WHERE hash IN (SELECT value FROM json_each(?))`, string(hashes))
	return err
}

// clearBranchPending removes the pending state of scopes that stems only
// from the check after a branch was left.
func clearBranchPending(ctx context.Context, tx *sql.Tx, scopes []db.Scope) error {
	for _, s := range scopes {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sync_rebuild_pending WHERE scope = ? AND acl_branch = 1`, s); err != nil {
			return err
		}
	}
	return nil
}
