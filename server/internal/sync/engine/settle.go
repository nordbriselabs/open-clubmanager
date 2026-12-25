package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
)

// Own segments written on a branch of the ACL the root key decided against may
// be void for every other device (§8.3, ADR 0010 section 2). This file settles
// each own stream: it records which segments are void and puts their changes
// back into the outbox with their original HLC, so that flush sends them again
// under the selected chain. Files and sequence numbers stay as they are.
//
// A stream is settled while sync_streams.own_checked is 1. Leaving a branch, a
// restore and migration 53 reset it, so the check also runs for a branch left
// long ago, whether that was recorded or not.
//
// Not settled yet, and left exactly as they were (their changes stay in the
// local data and the history, new changes are sent as always, no snapshot is
// written of a state with void changes): a stream with a change that needs
// another clock epoch, a final erasure this device may not send any more, a
// segment that cannot be read or names a version above the head, or a void one
// whose changes the history lacks.

// unsettledOwn returns the readable scopes whose own stream has segments and is
// not settled.
func (e *Engine) unsettledOwn(ctx context.Context, head *acl.Version) ([]db.Scope, error) {
	rows, err := e.DB.QueryContext(ctx, `SELECT scope FROM sync_streams WHERE device_id = ? AND seq > 0 AND own_checked = 0`, e.self())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	may := readable(head, e.self())
	var out []db.Scope
	for rows.Next() {
		var s db.Scope
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		if slices.Contains(may, s) {
			out = append(out, s)
		}
	}
	return sortedScopes(out), rows.Err()
}

// settleOwn settles the own streams that are not. held are the scopes in which
// nothing may be written yet, because what was applied on the branch left was
// not checked or rebuilt so far: that comes first. moved reports whether
// changes went back into the outbox.
func (e *Engine) settleOwn(ctx context.Context, chain []*acl.Version) (held []db.Scope, moved bool, err error) {
	open, err := e.unsettledOwn(ctx, chain[len(chain)-1])
	if err != nil || len(open) == 0 {
		return nil, false, err
	}
	lost, err := e.lostBranches(ctx, chain)
	if err != nil {
		return nil, false, err
	}
	pending, err := e.pendingRebuilds(ctx)
	if err != nil {
		return nil, false, err
	}
	for _, s := range open {
		if _, ok := pending[s]; ok || len(lost.due) > 0 {
			held = append(held, s)
			continue
		}
		m, err := e.settleScope(ctx, chain, s)
		if err != nil {
			return nil, false, err
		}
		moved = moved || m
	}
	return held, moved, nil
}

// ownFiles is what settleScope read from the files of an own stream.
type ownFiles struct {
	// written are the ops of void segments, by HLC, as far as they open with a
	// key of the selected chain. The history may lack values a purge erased
	// that does not count any more.
	written map[string]op.Op
	// sent are the HLCs of the ops in segments that count and that the history
	// lacks after a restore.
	sent map[string]bool
	// whole is the last segment up to which the history lacks none that counts.
	whole uint64
}

// settleScope settles the own stream of scope s, if all of it can be checked
// and every change of its void segments can be sent as it is. It reports
// whether changes went back into the outbox. All of it happens in one
// transaction, so an interruption repeats it from the same files.
func (e *Engine) settleScope(ctx context.Context, chain []*acl.Version, s db.Scope) (bool, error) {
	self := e.self()
	pos, err := e.position(ctx, self, s)
	if err != nil {
		return false, err
	}
	epochs, err := e.ownEpochs(ctx, s)
	if err != nil {
		return false, err
	}
	c, err := e.checkStream(ctx, chain, s, self, pos.seq, pos.hash, 0, epochs)
	if err != nil || !c.known || c.invalid > 0 {
		return false, err
	}
	files, ok, err := e.ownFiles(ctx, chain, s, pos, epochs, len(c.voids) > 0)
	if err != nil {
		return false, err
	}
	settled, moved := ok && !c.stale, false
	err = e.inTx(ctx, func(tx *sql.Tx) error {
		// Not if a refresh changed the ACL meanwhile, or made the device leave
		// another branch.
		if ok, err := onHead(ctx, tx, chain[len(chain)-1].Hash()); err != nil || !ok {
			return err
		}
		var before uint64
		err := tx.QueryRowContext(ctx,
			`SELECT settled_seq FROM sync_streams WHERE device_id = ? AND scope = ? AND seq = ? AND hash = ? AND own_checked = 0
			   AND NOT EXISTS (SELECT 1 FROM sync_acl_branches WHERE recheck = 'due')`, self, s, pos.seq, pos.hash).Scan(&before)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if settled && len(c.voids) > 0 {
			if settled, moved, err = e.takeBack(ctx, tx, chain, s, c.voids, files, before); err != nil {
				return err
			}
		}
		// Which ones are void is recorded in any case: the last one that counts
		// goes into floors, and the status lists them.
		if err := e.saveOwnVoids(ctx, tx, s, c.voids); err != nil || !settled {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE sync_streams SET own_checked = 1, settled_seq = MAX(settled_seq, ?) WHERE device_id = ? AND scope = ?`,
			files.whole, self, s)
		return err
	})
	return moved && err == nil, err
}

// ownEpochs returns the clock epochs of this device's changes in the history of
// scope s, by the seq of their segment.
func (e *Engine) ownEpochs(ctx context.Context, s db.Scope) (map[uint64]uint64, error) {
	rows, err := e.DB.QueryContext(ctx, `SELECT DISTINCT seq, clock_epoch FROM sync_history WHERE device_id = ? AND scope = ?`, e.self(), s)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uint64]uint64{}
	for rows.Next() {
		var seq, epoch uint64
		if err := rows.Scan(&seq, &epoch); err != nil {
			return nil, err
		}
		out[seq] = epoch
	}
	return out, rows.Err()
}

// ownFiles reads the own segments of scope s that takeBack needs, after
// checkStream found all of them up to pos readable. held are the seqs the
// history holds. Without voids there is nothing to take back. It returns false
// if a file it needs has gone meanwhile.
func (e *Engine) ownFiles(ctx context.Context, chain []*acl.Version, s db.Scope, pos position, held map[uint64]uint64, voids bool) (ownFiles, bool, error) {
	out := ownFiles{written: map[string]op.Op{}, sent: map[string]bool{}, whole: pos.seq}
	hash := pos.hash
	for seq := pos.seq; seq > 0; seq-- {
		ref := segmentRef{e.self(), s, seq, hash}
		c, ok, err := e.checkSegment(ctx, chain, ref)
		if err != nil || !ok {
			return out, false, err
		}
		hash = c.prev
		_, have := held[seq]
		if c.valid && have {
			continue
		}
		if c.valid {
			out.whole = seq - 1
		}
		if !voids {
			continue
		}
		ops, err := e.openOwn(ctx, ref)
		if err != nil {
			return out, false, err
		}
		if c.valid && ops == nil {
			return out, false, nil
		}
		for _, o := range ops {
			if c.valid {
				out.sent[o.HLC] = true
			} else {
				out.written[o.HLC] = o
			}
		}
	}
	return out, true, nil
}

// openOwn returns the ops of this device's own segment r, or nil if its file is
// not there or does not open with a key the selected chain commits to.
func (e *Engine) openOwn(ctx context.Context, r segmentRef) ([]op.Op, error) {
	raw, err := e.ownSegment(ctx, r)
	if err != nil || raw == nil {
		return nil, err
	}
	f, err := segment.Parse(raw)
	if err != nil {
		return nil, nil
	}
	h, err := f.SegmentHeader()
	if err != nil {
		return nil, nil
	}
	key, err := e.key(ctx, r.scope, h.Epoch)
	if err != nil || key == nil {
		return nil, err
	}
	plain, err := f.Open(key, h.Nonce)
	if err != nil {
		return nil, nil
	}
	ops, err := segment.DecodeOps(plain)
	if err != nil {
		return nil, nil
	}
	return ops, nil
}

// takeBack moves the changes of the void segments voids of the own stream of
// scope s from the history back into the outbox in tx, with their original HLC
// and clock epoch: every other device then gives them the same place in the
// order as this one. A change that is in a segment that counts, or waits in the
// outbox already, is only removed from the history. before is settled_seq.
//
// It returns false and changes nothing if one of the changes is missing or
// cannot be sent like that.
func (e *Engine) takeBack(ctx context.Context, tx *sql.Tx, chain []*acl.Version, s db.Scope, voids []voidSegment, files ownFiles, before uint64) (settled, moved bool, err error) {
	self, head := e.self(), chain[len(chain)-1]
	seqs := make([]uint64, 0, len(voids))
	missing := map[uint64]bool{}
	for _, v := range voids {
		seqs = append(seqs, v.seq)
		missing[v.seq] = v.seq > before
	}
	list, err := json.Marshal(seqs)
	if err != nil {
		return false, false, err
	}
	const inVoids = ` FROM sync_history WHERE device_id = ? AND scope = ? AND seq IN (SELECT value FROM json_each(?))`
	rows, err := tx.QueryContext(ctx, `SELECT seq, clock_epoch, op`+inVoids+` ORDER BY id`, self, s, string(list))
	if err != nil {
		return false, false, err
	}
	type change struct {
		epoch uint64
		op    op.Op
	}
	var back []change
	for rows.Next() {
		var seq uint64
		var ch change
		var raw string
		if err := rows.Scan(&seq, &ch.epoch, &raw); err != nil {
			rows.Close()
			return false, false, err
		}
		if ch.op, err = decodeOp(raw); err != nil {
			rows.Close()
			return false, false, err
		}
		delete(missing, seq)
		back = append(back, ch)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, false, err
	}
	for _, m := range missing {
		if m {
			return false, false, nil
		}
	}

	known := files.sent
	rows, err = tx.QueryContext(ctx,
		`SELECT hlc FROM sync_outbox WHERE scope = ?1
		 UNION SELECT hlc FROM sync_history WHERE device_id = ?2 AND scope = ?1 AND seq NOT IN (SELECT value FROM json_each(?3))`, s, self, string(list))
	if err != nil {
		return false, false, err
	}
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			rows.Close()
			return false, false, err
		}
		known[h] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, false, err
	}

	send := back[:0]
	for _, ch := range back {
		if known[ch.op.HLC] {
			continue
		}
		known[ch.op.HLC] = true
		if ch.op.Purge != nil && !head.IsAdmin(self) {
			return false, false, nil
		}
		if sendEpoch(chain, self, s, ch.epoch) != ch.epoch {
			return false, false, nil
		}
		if o, ok := files.written[ch.op.HLC]; ok {
			restoreValues(&ch.op, o)
		}
		if err := replica.ScrubOp(ctx, tx, &ch.op); err != nil {
			return false, false, err
		}
		// Every other device would stop the stream at an invalid one.
		if err := replica.Validate(ctx, tx, segment.SchemaVersion, s, &ch.op); err != nil {
			if errors.Is(err, replica.ErrInvalidOp) {
				err = nil
			}
			return false, false, err
		}
		send = append(send, ch)
	}
	for _, ch := range send {
		raw, err := json.Marshal(ch.op)
		if err != nil {
			return false, false, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO sync_outbox (scope, hlc, op, clock_epoch) VALUES (?, ?, ?, ?)`, s, ch.op.HLC, string(raw), ch.epoch); err != nil {
			return false, false, err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE`+inVoids, self, s, string(list)); err != nil {
		return false, false, err
	}
	return true, len(send) > 0, nil
}

// sendEpoch returns the clock epoch a change with the clock epoch c gets when
// it is sent again (ADR 0010, section 2): that of the newest version of the
// chain in which self has rw on scope s, whose clock epoch is not above c and
// whose key epoch is the current one, and without one that of the head.
func sendEpoch(chain []*acl.Version, self string, s db.Scope, c uint64) uint64 {
	head := chain[len(chain)-1]
	for _, v := range slices.Backward(chain) {
		if v.Perm(self, s).CanWrite() && v.ClockEpochs[s] <= c && v.Epochs[s] == head.Epochs[s] {
			return v.ClockEpochs[s]
		}
	}
	return head.ClockEpochs[s]
}

// UnsentArea is a scope with changes made on this device that it may not send.
type UnsentArea struct {
	Scope   db.Scope
	Changes int
}

// UnsentAreas returns the scopes in which device self has no rw under head
// while changes made on it wait in the outbox. They stay there, and in the
// local data, until it gets that right.
func UnsentAreas(ctx context.Context, conn *sql.DB, head *acl.Version, self string) ([]UnsentArea, error) {
	rows, err := conn.QueryContext(ctx, `SELECT scope, COUNT(*) FROM sync_outbox GROUP BY scope ORDER BY scope`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UnsentArea{}
	for rows.Next() {
		var a UnsentArea
		if err := rows.Scan(&a.Scope, &a.Changes); err != nil {
			return nil, err
		}
		if !head.Perm(self, a.Scope).CanWrite() {
			out = append(out, a)
		}
	}
	return out, rows.Err()
}
