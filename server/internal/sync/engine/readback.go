package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// After a restore, or a switch to an older copy of the database, the
// positions of this device's own streams are those of the replaced database
// (club.CarryOverSyncState), but the data is older: the changes of the
// segments in between are missing (§8.4). This file reads them back.
//
// Which segments are missing is not stored but follows from the database:
// writing a segment adds its changes to sync_history in the same transaction,
// and nothing removes own entries. So a missing segment is a seq up to the own
// position without an entry. That holds after a crash, after another restore
// and for databases restored by an older app version.

// ErrOwnChangesMissing: this device lacks changes it sent itself, since its
// database was restored and they could not be read back yet. What it published
// about the scope would claim them. It is an ErrScopeNotStarted: the next sync
// that finds all files resolves it.
var ErrOwnChangesMissing = fmt.Errorf("%w: changes this device sent before its database was restored are missing", ErrScopeNotStarted)

// ErrSnapshotOwed: this device read own changes back after a restore and could
// not yet write the snapshot that holds them (owedSnapshot), or a snapshot it
// wrote is not in the folder yet (queuedSnapshot), or the one it wrote is gone or
// not usable any more (snapshotFloor). The newest one in the folder may be its own
// from before, without them. It is an ErrScopeNotStarted: the next sync that can
// write and upload the snapshot resolves it.
var ErrSnapshotOwed = fmt.Errorf("%w: a snapshot with the changes this device read back after its database was restored has to be written first", ErrScopeNotStarted)

// heldOwn is the number of own segments of a stream whose changes the history
// holds; s is the stream's row in sync_streams.
const heldOwn = `(SELECT COUNT(DISTINCT h.seq) FROM sync_history h WHERE h.device_id = s.device_id AND h.scope = s.scope AND h.seq BETWEEN 1 AND s.seq)`

// voidOwn is the number of void segments of an own stream whose changes were
// taken back to be sent again: the history does not hold them, and nothing of
// them is missing.
const voidOwn = `(CASE WHEN s.own_checked = 1 THEN (SELECT COALESCE(SUM(v.last_seq - v.first_seq + 1), 0) FROM sync_void_runs v WHERE v.device_id = s.device_id AND v.scope = s.scope) ELSE 0 END)`

// missingOwn tells for the row s of an own stream that the history lacks
// changes of its segments.
const missingOwn = `s.seq > ` + heldOwn + ` + ` + voidOwn

// settledRun tells for the row v of sync_void_runs that it belongs to an own
// stream that is settled (settleOwn).
const settledRun = `EXISTS (SELECT 1 FROM sync_streams c WHERE c.device_id = v.device_id AND c.scope = v.scope AND c.own_checked = 1)`

// MissingOwnScopes returns the scopes, as stored in conn, in which this device
// lacks changes of its own segments. They are incomplete.
func MissingOwnScopes(ctx context.Context, conn *sql.DB) ([]db.Scope, error) {
	rows, err := conn.QueryContext(ctx,
		`SELECT s.scope FROM sync_streams s WHERE s.device_id = (SELECT device_id FROM sync_device WHERE id = 1) AND `+missingOwn+` ORDER BY s.scope`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []db.Scope
	for rows.Next() {
		var s db.Scope
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// readBack applies the changes of this device's own segments that its database
// lacks (§8.4), and lists the scopes in which some remain missing as
// incomplete. It runs before flush, so that a change the restored outbox still
// holds although it was sent is not sent again. That holds only for a segment
// it can read back: while the file or key is missing, flush sends the change
// again under a new seq, and the history shows it twice. Positions are only
// read.
//
// A scope without a starting state or with a pending rebuild waits for these.
// So does, once the device has left a branch of the ACL, a scope whose own
// stream is not settled (settleOwn): its segments may be void.
//
// raiseSettled runs also if nothing was missing: the sync that read the last
// segment back may have been interrupted before it, or was one of an app version
// without it.
func (e *Engine) readBack(ctx context.Context, chain []*acl.Version, rep *Report) error {
	if err := e.readBackMissing(ctx, chain, rep); err != nil {
		return err
	}
	return e.raiseSettled(ctx)
}

// raiseSettled raises settled_seq of the settled own streams that lack nothing
// to their last segment. Settling left it below the first segment that counts
// and that the history lacked (ownFiles.whole). Now the changes of every segment
// are in the history or, for a void one, taken back, which need not happen again
// after the next change of branch. While one segment is missing nothing is
// raised: should it become void, its changes would be lost.
func (e *Engine) raiseSettled(ctx context.Context) error {
	_, err := e.DB.ExecContext(ctx, `UPDATE sync_streams AS s SET settled_seq = s.seq
		WHERE s.device_id = ? AND s.own_checked = 1 AND s.settled_seq < s.seq AND NOT (`+missingOwn+`)`, e.self())
	return err
}

// readBackMissing does the work of readBack.
func (e *Engine) readBackMissing(ctx context.Context, chain []*acl.Version, rep *Report) error {
	missing, err := MissingOwnScopes(ctx, e.DB)
	if err != nil || len(missing) == 0 {
		return err
	}
	lost, err := e.lostBranches(ctx, chain)
	if err != nil {
		return err
	}
	pending, err := e.pendingRebuilds(ctx)
	if err != nil {
		return err
	}
	open, err := e.unsettledOwn(ctx, chain[len(chain)-1])
	if err != nil {
		return err
	}
	may := readable(chain[len(chain)-1], e.self())
	for _, s := range sortedScopes(missing) {
		if !slices.Contains(may, s) {
			continue // nothing of it is shown or published
		}
		base, err := e.hasBase(ctx, s)
		if err != nil {
			return err
		}
		done := false
		if _, rebuild := pending[s]; base && !rebuild && !(lost.left && slices.Contains(open, s)) {
			if done, err = e.readBackScope(ctx, chain, s, rep); err != nil {
				return err
			}
		}
		if !done {
			rep.Incomplete = addScope(rep.Incomplete, s)
		}
	}
	return nil
}

// readBackScope reads the missing own segments of scope s back and reports
// whether none is missing any more. First it follows the hash chain from the
// own position down to the lowest missing segment: only what is on it was
// written by this device before the position it carried over. Then it applies
// the missing ones in seq order, each in its own transaction. If a file, a key
// or a hash does not fit, it stops and the next sync tries again.
func (e *Engine) readBackScope(ctx context.Context, chain []*acl.Version, s db.Scope, rep *Report) (bool, error) {
	self := e.self()
	pos, err := e.position(ctx, self, s)
	if err != nil {
		return false, err
	}
	held, err := e.heldSeqs(ctx, s)
	if err != nil {
		return false, err
	}
	low := uint64(1)
	for low <= pos.seq && held[low] {
		low++
	}
	// By seq: the hash of each missing segment and of the one before it.
	type link struct{ hash, prev string }
	links := map[uint64]link{}
	hash := pos.hash
	for seq := pos.seq; seq >= low; seq-- {
		prev, ok, err := e.ownPrevHash(ctx, segmentRef{self, s, seq, hash})
		if err != nil || !ok {
			return false, err
		}
		if !held[seq] {
			links[seq] = link{hash, prev}
		}
		hash = prev
	}
	for seq := low; seq <= pos.seq; seq++ {
		l, ok := links[seq]
		if !ok {
			continue
		}
		raw, err := e.ownSegment(ctx, segmentRef{self, s, seq, l.hash})
		if err != nil || raw == nil {
			return false, err
		}
		// The rules every other reader applies: what does not count for them
		// must not come back here as sent.
		c, err := e.verify(ctx, chain, self, s, seq, l.prev, raw)
		if err != nil || c.verdict != accept {
			return false, err
		}
		if err := e.inTx(ctx, func(tx *sql.Tx) error { return readBackIn(ctx, tx, s, c) }); err != nil {
			return false, err
		}
		rep.ReadBack++
	}
	clear(e.ownPrev)
	return true, nil
}

// ownPrevHash returns the hash the own segment r names for the one before it, or ""
// for the first one, and false if its file is not there or does not fit.
func (e *Engine) ownPrevHash(ctx context.Context, r segmentRef) (string, bool, error) {
	if prev, ok := e.ownPrev[r]; ok {
		return prev, true, nil
	}
	raw, err := e.ownSegment(ctx, r)
	if err != nil || raw == nil {
		return "", false, err
	}
	prev, ok := prevOf(raw)
	if !ok || (prev == "") != (r.seq == 1) {
		return "", false, nil
	}
	if e.ownPrev == nil {
		e.ownPrev = map[segmentRef]string{}
	}
	e.ownPrev[r] = prev
	return prev, true, nil
}

// readBackIn applies the own segment c, which counts and which the history lacks,
// in tx.
func readBackIn(ctx context.Context, tx *sql.Tx, s db.Scope, c *checked) error {
	if err := dropSent(ctx, tx, s, c); err != nil {
		return err
	}
	if err := applyOps(ctx, tx, s, c); err != nil {
		return err
	}
	// The state changes and the positions do not: a snapshot this device
	// wrote at them lacks these changes (owedSnapshot), and one that was too large
	// may fit now.
	if err := forgetOversize(ctx, tx, s); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE sync_streams SET snapshot_owed = 1 WHERE device_id = ? AND scope = ? AND snapshot_owed = 0`, c.hdr.DeviceID, s)
	return err
}

// Settling a stream and a rebuild bring changes of void segments back that a later own
// segment may have erased for good. If the history lacks that one, the erasure has to
// act before the changes wait in the outbox: until readBack gets to the segment,
// somebody may hold its file back, and flush would send the erased values (issue #789).
// So an own segment that counts and holds a final erasure is read back as soon as it is
// seen, in the transaction that brings the changes back, also while others before it
// are missing. From then on the history has the erasure, and no later sync, restart or
// rebuild needs the file for it.
//
// The outbox of a backup may hold such changes too. While a file is missing further down,
// neither happens: the stream cannot be settled, and readBackScope applies nothing above
// the gap. So whatever else waits, readBackErasures does it right before flush (issue #837).

// readBackErasures reads each own segment back that counts and holds a final erasure, if
// readBack left it out and it can be reached along the hash chain from the own position.
// A gap further down does not matter, and the scope stays incomplete for it. Of a scope
// that waits for a rebuild nothing else is read back either, but its changes are sent.
//
// It skips the scopes held, where flush writes nothing: the check of a branch left comes
// first, as a rebuild for it would have to wait for the missing file if the erasure had
// already taken values from the history (ownErasedMissing).
func (e *Engine) readBackErasures(ctx context.Context, chain []*acl.Version, held []db.Scope, rep *Report) error {
	missing, err := MissingOwnScopes(ctx, e.DB)
	if err != nil {
		return err
	}
	head := chain[len(chain)-1]
	may := readable(head, e.self())
	for _, s := range sortedScopes(missing) {
		if !slices.Contains(may, s) || slices.Contains(held, s) {
			continue
		}
		if base, err := e.hasBase(ctx, s); err != nil {
			return err
		} else if !base {
			continue // changes are only applied to a scope with a starting state
		}
		segs, err := e.reachableErasures(ctx, chain, s)
		if err != nil {
			return err
		}
		if len(segs) == 0 {
			continue
		}
		n := 0
		if err := e.inTx(ctx, func(tx *sql.Tx) error {
			// Not if a refresh changed the ACL meanwhile: they may not count any more, and
			// flush writes nothing then either.
			ok, err := onHead(ctx, tx, head.Hash())
			if err == nil && ok {
				n, err = readBackPurges(ctx, tx, s, segs)
			}
			return err
		}); err != nil {
			return err
		}
		rep.ReadBack += n
	}
	return nil
}

// reachableErasures returns the segments readBackErasures reads back in scope s. One that
// cannot be checked now, such as without its key, is passed over as long as its file shows
// the one before it. Behind a segment every other device refuses none counts.
func (e *Engine) reachableErasures(ctx context.Context, chain []*acl.Version, s db.Scope) ([]*checked, error) {
	self := e.self()
	pos, err := e.position(ctx, self, s)
	if err != nil {
		return nil, err
	}
	held, err := e.heldSeqs(ctx, s)
	if err != nil {
		return nil, err
	}
	var out []*checked
	hash := pos.hash
	for seq := pos.seq; seq > 0; seq-- {
		ref := segmentRef{self, s, seq, hash}
		c, known, err := e.checkSegment(ctx, chain, ref)
		if err != nil {
			return nil, err
		}
		switch {
		case !known:
			prev, ok, err := e.ownPrevHash(ctx, ref)
			if err != nil || !ok {
				return out, err
			}
			hash = prev
			continue
		case !c.valid && !c.void:
			out = nil
		case c.valid && c.named.purge && !held[seq]:
			// The verdict may be an earlier one, and the file gone.
			raw, err := e.ownSegment(ctx, ref)
			if err != nil {
				return nil, err
			}
			if raw == nil {
				break
			}
			seg, err := e.verify(ctx, chain, self, s, seq, c.prev, raw)
			if err != nil {
				return nil, err
			}
			if seg.verdict == accept {
				out = append(out, seg)
			}
		}
		if c.prev == "" {
			break
		}
		hash = c.prev
	}
	return out, nil
}

// countingPurge returns the own segment raw, checked, if it counts and holds a final
// erasure, and nil otherwise. ops are those it holds, and prev is the hash it has to
// name.
func (e *Engine) countingPurge(ctx context.Context, chain []*acl.Version, s db.Scope, seq uint64, prev string, raw []byte, ops []op.Op) (*checked, error) {
	if !slices.ContainsFunc(ops, func(o op.Op) bool { return o.Purge != nil }) {
		return nil, nil
	}
	c, err := e.verify(ctx, chain, e.self(), s, seq, prev, raw)
	if err != nil || c.verdict != accept {
		return nil, err
	}
	return c, nil
}

// readBackPurges reads those of segs (countingPurge) back in tx that the history still
// lacks, and returns their number. While the stream is not settled, their entries are
// marked (sync_history.read_early): settling, which may come much later, has to know that
// the restored history lacked them (takeBack).
func readBackPurges(ctx context.Context, tx *sql.Tx, s db.Scope, segs []*checked) (int, error) {
	n := 0
	for _, c := range segs {
		var held bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sync_history WHERE device_id = ? AND scope = ? AND seq = ?)`,
			c.hdr.DeviceID, s, c.hdr.Seq).Scan(&held); err != nil {
			return n, err
		}
		if held {
			continue
		}
		if err := readBackIn(ctx, tx, s, c); err != nil {
			return n, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sync_history SET read_early = 1 WHERE device_id = ?1 AND scope = ?2 AND seq = ?3
			AND EXISTS (SELECT 1 FROM sync_streams WHERE device_id = ?1 AND scope = ?2 AND own_checked = 0)`,
			c.hdr.DeviceID, s, c.hdr.Seq); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// readBackBasePurges does the same before a rebuild of scopes from bases.
func readBackBasePurges(ctx context.Context, tx *sql.Tx, scopes []db.Scope, bases map[db.Scope]*base) (int, error) {
	n := 0
	for _, s := range scopes {
		read, err := readBackPurges(ctx, tx, s, bases[s].own.purges)
		if err != nil {
			return n, err
		}
		n += read
	}
	return n, nil
}

// owedSnapshot reports whether this device owes a snapshot of scope s: it read
// own segments back since the last one it wrote. An app version before the
// read-back may have written one after the restore that names the own position
// without their changes, and the newest valid snapshot is where a new device
// starts (ADR 0005, section 2). The next snapshot this device writes sets that
// right (writePeriodic). Until then the scope is due, whatever snapshotDue says,
// and a snapshot with the same positions in the folder does not count as the
// same (wroteSame). Writing it clears the mark; until it is uploaded,
// queuedSnapshot stands for it.
func (e *Engine) owedSnapshot(ctx context.Context, s db.Scope) (bool, error) {
	var owed bool
	err := e.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sync_streams WHERE device_id = ? AND scope = ? AND snapshot_owed = 1)`, e.self(), s).Scan(&owed)
	return owed, err
}

// queuedSnapshot reports whether a snapshot of scope s that this device wrote
// still waits for upload. The debt of owedSnapshot is cleared in the
// transaction that queues its snapshot, so until that file is in the folder
// the newest one there may still be the incomplete one: scopeStart treats the
// scope as owed meanwhile. A restore keeps the queued files of both databases.
func (e *Engine) queuedSnapshot(ctx context.Context, s db.Scope) (bool, error) {
	rows, err := e.DB.QueryContext(ctx, `SELECT path FROM sync_uploads`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	self := e.self()
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return false, err
		}
		if en, ok := layout.Parse(path); ok && en.Kind == layout.KindSnapshot && en.Scope == s && en.DeviceID == self {
			return true, nil
		}
	}
	return false, rows.Err()
}

// heldSeqs returns the seqs of this device's own stream of scope s whose
// changes the history holds, and those of the void ones of a settled stream.
func (e *Engine) heldSeqs(ctx context.Context, s db.Scope) (map[uint64]bool, error) {
	rows, err := e.DB.QueryContext(ctx, `SELECT DISTINCT seq FROM sync_history WHERE device_id = ? AND scope = ?`, e.self(), s)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uint64]bool{}
	for rows.Next() {
		var seq uint64
		if err := rows.Scan(&seq); err != nil {
			return nil, err
		}
		out[seq] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	runs, err := queryRuns(ctx, e.DB, `v WHERE device_id = ? AND scope = ? AND `+settledRun, e.self(), s)
	if err != nil {
		return nil, err
	}
	for _, r := range runs {
		for seq := r.first; seq <= r.last; seq++ {
			out[seq] = true
		}
	}
	return out, nil
}

// ownSegment returns the bytes of this device's own segment r, from the files
// waiting for upload or from the folder, or nil if it is not there now, cannot
// be read or is another file. One unreadable file must not stop the sync of
// everything else.
func (e *Engine) ownSegment(ctx context.Context, r segmentRef) ([]byte, error) {
	raw, err := e.readOwnSegment(ctx, r)
	if err != nil && unreadable(ctx, err) {
		return nil, nil
	}
	return raw, err
}

// readOwnSegment is ownSegment, but returns the error of a file that is there and
// cannot be read now (unreadable). One too large for a segment is another file.
func (e *Engine) readOwnSegment(ctx context.Context, r segmentRef) ([]byte, error) {
	path := layout.SegmentPath(r.device, r.scope, r.seq)
	var raw []byte
	err := e.DB.QueryRowContext(ctx, `SELECT data FROM sync_uploads WHERE path = ?`, path).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		raw, err = e.Tr.GetLimited(ctx, path, segment.MaxFile)
		switch {
		case err == nil:
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case errors.Is(err, transport.ErrNotExist), errors.Is(err, transport.ErrTooLarge):
			return nil, nil
		default:
			return nil, readError{err}
		}
	}
	if err != nil {
		return nil, err
	}
	if wire.Hash(raw) != r.hash {
		return nil, nil
	}
	return raw, nil
}

// prevOf returns the hash the segment raw names for the one before it, or ""
// for the first one of a stream.
func prevOf(raw []byte) (string, bool) {
	f, err := segment.Parse(raw)
	if err != nil {
		return "", false
	}
	h, err := f.SegmentHeader()
	if err != nil {
		return "", false
	}
	if h.Prev == nil {
		return "", true
	}
	return *h.Prev, true
}

// dropSent removes from the outbox in tx the changes of the own segment c: a
// backup made before they were sent still holds them (leaveOutbox). Only the very
// same change is removed: all it holds, apart from what a purge erases, is in the
// segment. It may lack columns, if it lost them to a purge since the backup.
func dropSent(ctx context.Context, tx *sql.Tx, s db.Scope, c *checked) error {
	rows, err := tx.QueryContext(ctx, `SELECT seq, hlc, op, taken_back FROM sync_outbox WHERE scope = ? AND hlc BETWEEN ? AND ?`, s, c.hdr.HLCMin, c.hdr.HLCMax)
	if err != nil {
		return err
	}
	waiting := map[string]outboxEntry{}
	for rows.Next() {
		var clock string
		var en outboxEntry
		if err := rows.Scan(&en.id, &clock, &en.raw, &en.taken); err != nil {
			rows.Close()
			return err
		}
		waiting[clock] = en
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, o := range c.ops {
		en, ok := waiting[o.HLC]
		if !ok {
			continue
		}
		if en.op, err = decodeOp(en.raw); err != nil {
			return fmt.Errorf("outbox entry %d: %w", en.id, err)
		}
		// Both as the purges known here leave them.
		have := op.Op{T: en.op.T, PK: en.op.PK, Set: maps.Clone(en.op.Set)}
		o.Set = maps.Clone(o.Set)
		for _, x := range []*op.Op{&have, &o} {
			if _, err := replica.DropPurged(ctx, tx, x, false); err != nil {
				return err
			}
		}
		if !sameRow(have, o) || !slices.Equal(en.op.Purge, o.Purge) || !holds(o.Set, have.Set) {
			continue
		}
		if err := leaveOutbox(ctx, tx, en); err != nil {
			return err
		}
	}
	return nil
}

// holds reports whether set has all columns of part, with the same values.
func holds(set, part map[string]any) bool {
	for c, v := range part {
		if w, ok := set[c]; !ok || w != v {
			return false
		}
	}
	return true
}
