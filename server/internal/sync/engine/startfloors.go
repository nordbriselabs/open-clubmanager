package engine

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
)

// A later approval of this device never names lower floors than an earlier one (§8.4,
// "Floors of earlier approvals"). An earlier one may have named a position only the
// snapshot of another admin device vouched for, and this device then replaced that
// snapshot with one of its own that names a lower one. Or this device went back to a
// backup. So it records what it names (sync_start_floors, migration 69), for every
// device that vouched for a position, not only for the highest one: that one may not
// count any more later.
//
// What counts of a record follows from the access list (raiseToEarlier), so that nothing
// holds up the club for ever: a removed device's stream counts up to its cutoff, and a
// snapshot of a device that may not write any more vouches for nothing.

// startFloors are the floors of one scope for the checkpoint of an approval.
type startFloors struct {
	pos map[string]segment.Frontier
	// by names, per device that vouches for positions and per stream, the highest one
	// it vouches for: this device, if it verified the stream up to there, or the author
	// of a snapshot.
	by map[string]map[string]segment.Frontier
}

func newStartFloors() startFloors {
	return startFloors{pos: map[string]segment.Frontier{}, by: map[string]map[string]segment.Frontier{}}
}

// verifiedFloors returns this device's positions pos in scope s as floors. It vouches
// itself for what it read. A position that comes from the snapshot its state started
// from is one the author of that vouches for, so a made-up one does not outlast the
// author. This device also vouches if it is not known which of both it is, or if that
// snapshot is its own.
func (e *Engine) verifiedFloors(ctx context.Context, s db.Scope, pos map[string]segment.Frontier) (startFloors, error) {
	f := newStartFloors()
	by, upTo, err := e.takenOver(ctx, s)
	if err != nil {
		return f, err
	}
	self := e.self()
	for d, fr := range pos {
		author := self
		if d != self && fr.Seq <= upTo[d] {
			author = by
		}
		f.raise(d, fr, author)
	}
	return f, nil
}

// takenOver returns up to which positions the state of scope s comes from the snapshot
// it started from, and the author of that one. They are nil if that is not known, also
// if the file cannot be read now: that is no reason to refuse an approval.
//
// What is stored may be wrong, so the header decides if the file can be read. The check
// of old bases (examineBase) uses what is stored only if the file is missing or another
// one; here it also counts if the file cannot be read now. Only if this device proved or
// wrote the snapshot itself does its header not say how far the state rests on it: that
// is what is stored then.
func (e *Engine) takenOver(ctx context.Context, s db.Scope) (author string, upTo assumed, err error) {
	own, err := e.ownBase(ctx, s)
	if unreadable(ctx, err) {
		return "", nil, nil
	}
	if err != nil || own == nil {
		return "", nil, err
	}
	en, ok := layout.Parse(own.path)
	if !ok || en.Kind != layout.KindSnapshot {
		return "", nil, nil
	}
	if own.accepted != baseProven && own.accepted != baseOwn {
		h, err := e.baseHeader(ctx, own.path, own.hash)
		if err != nil {
			return "", nil, err
		}
		if h != nil {
			return en.DeviceID, assumedOf(h.Streams), nil
		}
	}
	return en.DeviceID, own.assumed, nil
}

// raise lifts the floor of stream d to fr, which author vouches for, if that is higher.
func (f startFloors) raise(d string, fr segment.Frontier, author string) {
	if o, ok := f.pos[d]; !ok || fr.Seq > o.Seq {
		f.pos[d] = fr
	}
	if fr.Seq > f.by[author][d].Seq {
		f.vouch(d, fr, author)
	}
}

func (f startFloors) vouch(d string, fr segment.Frontier, author string) {
	if f.by[author] == nil {
		f.by[author] = map[string]segment.Frontier{}
	}
	f.by[author][d] = fr
}

// raiseTo lifts the floors to the frontiers of the snapshot hdr a new device starts
// from. At the same seq its hash counts: the new device could not reach an earlier floor
// with another one from there. What this device verified itself, now or for an earlier
// approval, does not contradict the snapshot of another device then (known, contradicts).
//
// own are this device's positions. A snapshot of its own vouches only for what lies
// beyond them, after a restore: for the others it is known who does (verifiedFloors).
func (f startFloors) raiseTo(hdr *segment.SnapshotHeader, self string, own map[string]segment.Frontier) {
	for d, fr := range hdr.Streams {
		if o, ok := f.pos[d]; !ok || fr.Seq >= o.Seq {
			f.pos[d] = fr
		}
		if hdr.DeviceID == self && fr.Seq <= own[d].Seq {
			continue
		}
		if fr.Seq > 0 && fr.Seq >= f.by[hdr.DeviceID][d].Seq {
			f.vouch(d, fr, hdr.DeviceID)
		}
	}
}

// known returns the highest position per stream this device vouches for itself, now or in
// an earlier approval. A snapshot by author must not contradict them, also where the
// present position is as high or higher but only comes from the snapshot its state started
// from: that one may hold a made-up hash. If the stream forked, this names an honest
// author, as the two cannot be told apart. Once this device has read the stream that far
// itself again, what it read decides. Its own snapshots are not compared with them: a
// conflict names the author, and removing that device has to end it.
func (f startFloors) known(author, self string) map[string]segment.Frontier {
	if author == self {
		return nil
	}
	return f.by[self]
}

// gapAt is the ErrSnapshotGap for the missing file at path. If a single other device
// vouches for a position the file is needed for, it names that device, as it may have
// made the position up.
func (f startFloors) gapAt(path, self string) error {
	err := fmt.Errorf("%w: %s", ErrSnapshotGap, path)
	en, ok := layout.Parse(path)
	if !ok {
		return err
	}
	only := ""
	for author, streams := range f.by {
		if streams[en.DeviceID].Seq < en.Seq {
			continue
		}
		if author == self || only != "" {
			return err
		}
		only = author
	}
	if only == "" {
		return err
	}
	return fmt.Errorf("%w (only device %s vouches for this position)", err, only)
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
		f.raise(d, fr, author)
	}
	return rows.Err()
}

// recordFloors records who vouches for which position of scope s, for the floors f an
// approval is about to name. A higher position of the same device stays. This device's own
// word for its own stream is not recorded: no restore lowers that position, and void
// segments at its end may.
func (e *Engine) recordFloors(ctx context.Context, s db.Scope, f startFloors) error {
	self := e.self()
	return e.inTx(ctx, func(tx *sql.Tx) error {
		for author, streams := range f.by {
			for d, fr := range streams {
				if frontierHash(fr) == "" || (d == self && author == self) {
					continue
				}
				if _, err := tx.ExecContext(ctx,
					`INSERT INTO sync_start_floors (scope, device_id, author, seq, hash) VALUES (?, ?, ?, ?, ?)
					 ON CONFLICT (scope, device_id, author) DO UPDATE SET seq = excluded.seq, hash = excluded.hash
					 WHERE excluded.seq >= seq`,
					s, d, author, fr.Seq, frontierHash(fr)); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
