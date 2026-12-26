package engine

import (
	"context"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// A stream that waits or is quarantined stops the periodic snapshots of its
// scope (§15.1). After an ACL fork two kinds of segments of the lost branch
// stop a stream although nothing is wrong with the folder, and no void verdict
// (voids.go) passes them over: those of a device only the lost branch admitted
// (rejected, then quarantined for good), and those that name a version above
// the head (waiting until the selected chain gets there, ADR 0010 section 3).
// If every admin device sees such a stream, none writes the snapshot that a
// device without a base waits for. This file tells these streams apart.

// streamsStop reports whether a stream of scope s that is not ok stops a
// snapshot of it: every one does, unless a segment of a lost branch holds it
// (heldByLostBranch).
func (e *Engine) streamsStop(ctx context.Context, chain []*acl.Version, s db.Scope) (bool, error) {
	rows, err := e.DB.QueryContext(ctx, `SELECT device_id FROM sync_streams WHERE scope = ? AND status != ? ORDER BY device_id`, s, StatusOK)
	if err != nil {
		return false, err
	}
	var devices []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			rows.Close()
			return false, err
		}
		devices = append(devices, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(devices) == 0 {
		return false, err
	}
	lost, err := e.lostACLs(ctx, chain)
	if err != nil {
		return false, err
	}
	for _, d := range devices {
		if ok, err := e.heldByLostBranch(ctx, chain, lost, s, d); err != nil || !ok {
			return true, err
		}
	}
	return false, nil
}

// heldByLostBranch reports whether the stream of device d of scope s is held
// by a segment written in good faith on a branch of the ACL that the root key
// decided against. The status and its text are not used: the file right after
// the last segment this device verified is read again, as pullStream stops at
// the first one it cannot take. That file has to
//
//   - be the segment of this club its name says (§13.2 rules 1 and 2),
//   - name the verified segment before it in prev (rule 4), so that a fork
//     within the stream is not passed over,
//   - name a version for which this device knows a lost one with that number
//     which lists d, gives it rw on s and has the epoch of the header, and
//   - be signed with the key that version lists for d.
//
// And the selected chain must not judge the segment itself: d is not in the
// head, so nothing of the stream can count, or d is active there and the
// version lies above the head. For a listed device and a version of the chain,
// the stream is stopped by something else (a missing key, a newer schema,
// invalid content), and a revoked device has its cutoff rules. Everything
// that cannot be read or checked now answers false, so that the snapshot is
// not written (fail closed).
//
// lost are the versions known outside chain (lostACLs). They decide only that
// a file which does not count is no sign of an incomplete folder. No right
// follows from them: nothing of the segment gets into a snapshot, whose
// frontier stays the position before it.
func (e *Engine) heldByLostBranch(ctx context.Context, chain []*acl.Version, lost []*acl.ACL, s db.Scope, d string) (bool, error) {
	head := chain[len(chain)-1]
	listed := head.Device(d)
	if listed != nil && !listed.Active() {
		return false, nil
	}
	pos, err := e.position(ctx, d, s)
	if err != nil {
		return false, err
	}
	runs, err := streamRuns(ctx, e.DB, d, s)
	if err != nil {
		return false, err
	}
	read := target{seq: pos.seq, hash: pos.hash}
	if tail := tailOf(runs, d, pos.seq, pos.hash); tail != nil {
		read = target{seq: tail.last, hash: tail.hash}
	}
	next := read.seq + 1
	raw, err := e.Tr.GetLimited(ctx, layout.SegmentPath(d, s, next), segment.MaxFile)
	switch {
	case err != nil && ctx.Err() != nil:
		return false, ctx.Err()
	case err != nil:
		// Gone, too large for a segment or not readable now.
		return false, nil
	}
	f, err := segment.Parse(raw)
	if err != nil {
		return false, nil
	}
	h, err := f.SegmentHeader()
	if err != nil || h.DeviceID != d || h.Scope != s || h.Seq != next || h.ClubID != e.Club.Genesis().ClubID {
		return false, nil
	}
	if (h.Prev == nil) != (read.hash == "") || (h.Prev != nil && *h.Prev != read.hash) {
		return false, nil
	}
	if listed != nil && h.ACLVersion <= head.ACL.Version {
		return false, nil
	}
	for _, a := range lost {
		if a.Version != h.ACLVersion || !a.Perm(d, s).CanWrite() || a.Epochs[s] != h.Epoch {
			continue
		}
		dev := a.Device(d)
		if dev == nil {
			continue
		}
		if pub, err := wire.ParsePublicKey(dev.SignPub); err == nil && f.Verify(pub) == nil {
			return true, nil
		}
	}
	return false, nil
}
