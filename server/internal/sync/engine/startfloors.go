package engine

import (
	"context"
	"database/sql"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
)

// A later approval of this device never names lower floors than an earlier one (§8.4,
// "Floors of earlier approvals"). An earlier one may have named a position only the
// snapshot of another admin device vouched for, and this device then replaced that
// snapshot with one of its own that names a lower one. Or this device went back to a
// backup. So it records what it names (sync_start_floors, migration 69).
//
// What counts of a record follows from the access list (raiseToEarlier), so that nothing
// holds up the club for ever: a removed device's stream counts up to its cutoff, and a
// snapshot of a device that may not write any more vouches for nothing.

// startFloors are the floors of one scope for the checkpoint of an approval.
type startFloors struct {
	pos map[string]segment.Frontier
	// by names, per stream, the device that vouches for the position: this one, if it
	// verified the stream up to there, or the author of a snapshot.
	by map[string]string
}

// verifiedFloors returns the positions pos this device verified as floors.
func (e *Engine) verifiedFloors(pos map[string]segment.Frontier) startFloors {
	f := startFloors{pos: map[string]segment.Frontier{}, by: map[string]string{}}
	f.raise(pos, e.self())
	return f
}

// raise lifts every floor to the position in to, which author vouches for, if that is
// higher.
func (f startFloors) raise(to map[string]segment.Frontier, author string) {
	for d, fr := range to {
		if o, ok := f.pos[d]; !ok || fr.Seq > o.Seq {
			f.pos[d], f.by[d] = fr, author
		}
	}
}

// raiseTo lifts the floors to the frontiers of the snapshot hdr a new device starts
// from. At the same seq its hash counts: the new device could not reach an earlier
// floor with another one from there. This device did not verify that one either, as the
// snapshot would contradict it then (contradicts).
func (f startFloors) raiseTo(hdr *segment.SnapshotHeader) {
	f.raise(hdr.Streams, hdr.DeviceID)
	for d, fr := range hdr.Streams {
		if o := f.pos[d]; fr.Seq == o.Seq && frontierHash(fr) != frontierHash(o) {
			f.pos[d], f.by[d] = fr, hdr.DeviceID
		}
	}
}

// raiseToEarlier lifts the floors f of scope s to those this device recorded for earlier
// approvals, as they count under head: none a device vouched for that may not write
// snapshots of the scope any more, none of a stream the head does not know, and for a
// removed device at most its cutoff (nothing without one for the scope).
func (e *Engine) raiseToEarlier(ctx context.Context, head *acl.Version, s db.Scope, f startFloors) error {
	self := e.self()
	// The positions this device verified itself come first, so they stay at equal seq.
	rows, err := e.DB.QueryContext(ctx,
		`SELECT device_id, author, seq, hash FROM sync_start_floors WHERE scope = ? ORDER BY author != ?, author`, s, self)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var d, author, hash string
		var seq uint64
		if err := rows.Scan(&d, &author, &seq, &hash); err != nil {
			return err
		}
		dev := head.Device(d)
		if dev == nil || (author != self && (!head.IsAdmin(author) || !head.Perm(author, s).CanWrite())) {
			continue
		}
		fr := segment.Frontier{Seq: seq, Hash: &hash}
		if !dev.Active() {
			c, ok := dev.Cutoff[s]
			if !ok || c.Seq == 0 {
				continue
			}
			if seq >= c.Seq {
				fr = segment.Frontier{Seq: c.Seq, Hash: c.Hash}
			}
		}
		f.raise(map[string]segment.Frontier{d: fr}, author)
	}
	return rows.Err()
}

// recordFloors records the floors f of scope s an approval is about to name. A higher
// position of the same author stays. This device's own position in its own stream is not
// recorded: no restore lowers it, and void segments at its end may.
func (e *Engine) recordFloors(ctx context.Context, s db.Scope, f startFloors) error {
	self := e.self()
	return e.inTx(ctx, func(tx *sql.Tx) error {
		for d, fr := range f.pos {
			if frontierHash(fr) == "" || (d == self && f.by[d] == self) {
				continue
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO sync_start_floors (scope, device_id, author, seq, hash) VALUES (?, ?, ?, ?, ?)
				 ON CONFLICT (scope, device_id, author) DO UPDATE SET seq = excluded.seq, hash = excluded.hash
				 WHERE excluded.seq >= seq`,
				s, d, f.by[d], fr.Seq, frontierHash(fr)); err != nil {
				return err
			}
		}
		return nil
	})
}
