package engine

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The floors of the pinned enrollment checkpoint (ADR 0005, section 6) are
// kept in sync_checkpoint_floors (migration 37), one row per scope and
// stream of another device whose floor lies beyond sequence 0, as every
// check uses it (effectiveFloors). A floor `{seq, hash}` is reached when
//  1. the scope's base has the frontier seq with hash for the stream
//     (loadBase, floorsFromBase);
//  2. the base's frontier lies beyond seq, and the segment at seq is no
//     longer in the folder or has hash (refreshFloors, from base_seq);
//  3. this device verified and applied the segment at seq with hash
//     (applyIn), or its stream stands at seq with hash (refreshFloors). The
//     same holds for a void segment it verified and recorded (recordVoid).
//
// A scope with a floor not reached is incomplete: it is reported in
// Report.Incomplete and never as converged, while its data is shown and may
// be written. A segment at a floor's seq signed by the stream's device with
// another hash proves a fork: a verified one quarantines the stream from that
// seq. The finding is stored (fork_seen_at): the floor is then never reached,
// by any rule, and the security warning (Report.FloorForks) is repeated on
// every sync, also once the file is gone from the folder. Only a changed
// floor (lowered to a revocation's cutoff below the fork) drops it. The rows
// survive a restart, and a restore keeps every floor the replaced database
// had not reached, with its fork (club.CarryOverSyncState).
//
// The same holds for a fork between the pinned snapshot and the stream after
// it (base_fork_seq, migration 38): the segment right after the pinned
// snapshot's frontier, signed by the stream's device, names another hash in
// prev than the header, while the floor lies beyond the header. The stream is
// quarantined from that seq, the floor is never reached, and every sync warns
// naming the snapshot author (Report.BaseForks). A floor lowered below the
// finding's seq drops it.

// BaseFork is a security warning (ADR 0005, section 7): the segment of
// Device's stream of Scope at Seq, right after the pinned snapshot's
// frontier and signed by Device, names another predecessor than the header
// of the pinned snapshot written by Author, while the floor of the stream
// lies beyond the header. The snapshot and the pinning admin's position
// belong to different forks; the stream is quarantined from Seq and the scope
// stays incomplete.
type BaseFork struct {
	Scope  db.Scope
	Device string
	Seq    uint64
	Author string
}

// FloorFork is a security warning (ADR 0005, section 7): Device signed a
// segment of Scope at Seq, the seq of a floor of the pinned enrollment
// checkpoint, with another hash than the checkpoint names there. The stream
// is quarantined from Seq and the scope stays incomplete.
type FloorFork struct {
	Scope  db.Scope
	Device string
	Seq    uint64
}

// floor is a floor of sync_checkpoint_floors: its seq and its hash in the
// form of the stream positions ("" when unknown, never reached), and the
// frontier of the scope's base for the stream (0 when none is loaded).
type floor struct {
	seq     uint64
	hash    string
	baseSeq uint64
}

// sqlNow is the timestamp the sync tables use.
const sqlNow = `strftime('%Y-%m-%dT%H:%M:%fZ', 'now')`

// syncFloors makes sync_checkpoint_floors hold exactly the floors of the
// pinned checkpoint cp beyond sequence 0, as lowered under head
// (effectiveFloors), for the streams of other devices; none without cp. A
// row whose floor is unchanged keeps its state; a floor that changed (a
// revocation lowered it) is not reached until it is checked anew, a fork
// seen at the old floor, beyond the device's cutoff, no longer counts, and a
// base fork counts only while its seq lies at or below the new floor.
func (e *Engine) syncFloors(ctx context.Context, head *acl.Version, cp *checkpoint.Checkpoint) error {
	want := map[db.Scope]map[string]floor{}
	if cp != nil {
		self := e.self()
		for s, sc := range cp.Scopes {
			eff, _ := effectiveFloors(head, s, sc.Frontiers, cp.ACL.Version)
			for d, f := range eff {
				if d == self || f.Seq == 0 {
					continue
				}
				fl := floor{seq: f.Seq}
				if f.Hash != nil {
					fl.hash = wire.FormatHash(*f.Hash)
				}
				if want[s] == nil {
					want[s] = map[string]floor{}
				}
				want[s][d] = fl
			}
		}
	}
	have, err := e.floors(ctx)
	if err != nil {
		return err
	}
	return e.inTx(ctx, func(tx *sql.Tx) error {
		for s, byDevice := range have {
			for d := range byDevice {
				if _, ok := want[s][d]; ok {
					continue
				}
				if _, err := tx.ExecContext(ctx, `DELETE FROM sync_checkpoint_floors WHERE scope = ? AND device_id = ?`, s, d); err != nil {
					return err
				}
			}
		}
		for s, byDevice := range want {
			for d, f := range byDevice {
				if _, err := tx.ExecContext(ctx,
					`INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash) VALUES (?, ?, ?, ?)
					 ON CONFLICT (scope, device_id) DO UPDATE SET seq = excluded.seq, hash = excluded.hash, reached_at = NULL, fork_seen_at = NULL,
					   base_fork_seq = CASE WHEN base_fork_seq <= excluded.seq THEN base_fork_seq END,
					   base_fork_author = CASE WHEN base_fork_seq <= excluded.seq THEN base_fork_author END
					 WHERE seq != excluded.seq OR hash != excluded.hash`,
					s, d, f.seq, f.hash); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// floors returns the stored floors by scope and device.
func (e *Engine) floors(ctx context.Context) (map[db.Scope]map[string]floor, error) {
	rows, err := e.DB.QueryContext(ctx, `SELECT scope, device_id, seq, hash, COALESCE(base_seq, 0) FROM sync_checkpoint_floors`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[db.Scope]map[string]floor{}
	for rows.Next() {
		var s db.Scope
		var d string
		var f floor
		if err := rows.Scan(&s, &d, &f.seq, &f.hash, &f.baseSeq); err != nil {
			return nil, err
		}
		if out[s] == nil {
			out[s] = map[string]floor{}
		}
		out[s][d] = f
	}
	return out, rows.Err()
}

// floorsFromBase records, in the transaction tx that loads a base of scope
// s with header frontiers hdr, the base's frontier for every floor of s and
// whether the base reaches it by rule 1 (frontier exactly seq with the
// floor's hash). Every floor of s is checked anew: the base replaces the
// scope's state (on joining, and when rebuilding after a revocation). A fork
// seen at a floor, and a base fork, stay: that floor is never reached.
func floorsFromBase(ctx context.Context, tx *sql.Tx, s db.Scope, hdr map[string]segment.Frontier) error {
	rows, err := tx.QueryContext(ctx, `SELECT device_id, seq, hash FROM sync_checkpoint_floors WHERE scope = ?`, s)
	if err != nil {
		return err
	}
	type row struct {
		device string
		f      floor
	}
	var all []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.device, &r.f.seq, &r.f.hash); err != nil {
			rows.Close()
			return err
		}
		all = append(all, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range all {
		fr := hdr[r.device]
		reached := r.f.hash != "" && fr.Seq == r.f.seq && fr.Hash != nil && *fr.Hash == r.f.hash
		if _, err := tx.ExecContext(ctx,
			`UPDATE sync_checkpoint_floors SET base_seq = ?, reached_at = CASE WHEN ? AND fork_seen_at IS NULL AND base_fork_seq IS NULL THEN `+sqlNow+` END
			 WHERE scope = ? AND device_id = ?`,
			fr.Seq, reached, s, r.device); err != nil {
			return err
		}
	}
	return nil
}

// floorApplied records in tx that the segment of device's stream of scope s
// at seq with hash was verified and applied (rule 3).
func floorApplied(ctx context.Context, tx *sql.Tx, s db.Scope, device string, seq uint64, hash string) error {
	_, err := tx.ExecContext(ctx,
		`UPDATE sync_checkpoint_floors SET reached_at = `+sqlNow+`
		 WHERE scope = ? AND device_id = ? AND seq = ? AND hash = ? AND hash != '' AND reached_at IS NULL
		   AND fork_seen_at IS NULL AND base_fork_seq IS NULL`,
		s, device, seq, hash)
	return err
}

// baseForked stores that the segment of device's stream of scope s at seq,
// right after the pinned snapshot's frontier and signed by device, names
// another predecessor than the header of the snapshot written by author: the
// floor is never reached while the finding is stored, and every sync warns
// again (refreshFloors).
func (e *Engine) baseForked(ctx context.Context, s db.Scope, device string, seq uint64, author string) error {
	_, err := e.DB.ExecContext(ctx,
		`UPDATE sync_checkpoint_floors SET base_fork_seq = ?, base_fork_author = ?, reached_at = NULL
		 WHERE scope = ? AND device_id = ? AND base_fork_seq IS NULL`,
		seq, author, s, device)
	return err
}

// floorForked stores that a segment of device's stream of scope s at the
// floor's seq, signed by device, has another hash than the floor fl: the
// floor is never reached while the row holds this floor, and every sync
// warns again (refreshFloors).
func (e *Engine) floorForked(ctx context.Context, s db.Scope, device string, fl floor) error {
	_, err := e.DB.ExecContext(ctx,
		`UPDATE sync_checkpoint_floors SET fork_seen_at = COALESCE(fork_seen_at, `+sqlNow+`), reached_at = NULL
		 WHERE scope = ? AND device_id = ? AND seq = ? AND hash = ?`,
		s, device, fl.seq, fl.hash)
	return err
}

// refreshFloors marks the floors reached that are not yet: the stream stands
// at the floor's seq with its hash (rule 3, also for a stream this device
// verified before the floor was stored), or the base's frontier lies beyond
// the floor and the segment at its seq is gone from the folder or has the
// floor's hash (rule 2). A segment file there with another hash, one larger
// than any segment, or one that cannot be read leaves the floor unreached,
// and the check is repeated on every sync; only a cancelled ctx stops the
// sync. When that file is signed by the stream's device in head (it signed
// two segments at the floor's seq), the fork is stored (floorForked): a
// folder writer or a file still being synced cannot produce a valid
// signature. Every floor with a stored fork is reported in rep.FloorForks on
// every sync and is never reached, also once the file is gone; so is every
// floor with a stored base fork, in rep.BaseForks.
func (e *Engine) refreshFloors(ctx context.Context, head *acl.Version, rep *Report) error {
	rows, err := e.DB.QueryContext(ctx,
		`SELECT f.scope, f.device_id, f.seq, f.hash, f.base_seq, f.fork_seen_at IS NOT NULL,
		        f.base_fork_seq, COALESCE(f.base_fork_author, ''), COALESCE(st.seq, 0), COALESCE(st.hash, '')
		 FROM sync_checkpoint_floors f
		 LEFT JOIN sync_streams st ON st.device_id = f.device_id AND st.scope = f.scope
		 WHERE f.reached_at IS NULL
		 ORDER BY f.scope, f.device_id`)
	if err != nil {
		return err
	}
	type row struct {
		scope      db.Scope
		device     string
		f          floor
		baseSeq    sql.NullInt64
		forked     bool
		baseFork   sql.NullInt64
		forkAuthor string
		pos        floor
	}
	var open []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.scope, &r.device, &r.f.seq, &r.f.hash, &r.baseSeq, &r.forked, &r.baseFork, &r.forkAuthor, &r.pos.seq, &r.pos.hash); err != nil {
			rows.Close()
			return err
		}
		open = append(open, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range open {
		if r.baseFork.Valid {
			rep.BaseForks = append(rep.BaseForks, BaseFork{Scope: r.scope, Device: r.device, Seq: uint64(r.baseFork.Int64), Author: r.forkAuthor})
		}
		fork := FloorFork{Scope: r.scope, Device: r.device, Seq: r.f.seq}
		if r.forked {
			rep.FloorForks = append(rep.FloorForks, fork)
			continue
		}
		if r.baseFork.Valid || r.f.hash == "" {
			continue
		}
		// A floor may name a void segment (§13.2): it is reached once this
		// device verified the stream up to it, or beyond it as in rule 2.
		reached := r.pos == r.f
		beyond := r.baseSeq.Valid && uint64(r.baseSeq.Int64) > r.f.seq
		runs, err := streamRuns(ctx, e.DB, r.device, r.scope)
		if err != nil {
			return err
		}
		for _, run := range runs {
			reached = reached || (run.last == r.f.seq && run.hash == r.f.hash)
			beyond = beyond || (run.first <= r.f.seq && r.f.seq < run.last)
		}
		if !reached && beyond {
			raw, err := e.Tr.GetLimited(ctx, layout.SegmentPath(r.device, r.scope, r.f.seq), segment.MaxFile)
			switch {
			case err != nil && ctx.Err() != nil:
				return ctx.Err()
			case errors.Is(err, transport.ErrNotExist):
				reached = true
			case err != nil:
				// Too large for a segment, or unreadable now: not reached.
			case wire.Hash(raw) == r.f.hash:
				reached = true
			case e.signedSegment(head, r.device, r.scope, r.f.seq, raw):
				if err := e.floorForked(ctx, r.scope, r.device, r.f); err != nil {
					return err
				}
				rep.FloorForks = append(rep.FloorForks, fork)
			}
		}
		if !reached {
			continue
		}
		if _, err := e.DB.ExecContext(ctx,
			`UPDATE sync_checkpoint_floors SET reached_at = `+sqlNow+`
			 WHERE scope = ? AND device_id = ? AND reached_at IS NULL AND fork_seen_at IS NULL AND base_fork_seq IS NULL`,
			r.scope, r.device); err != nil {
			return err
		}
	}
	return nil
}

// signedSegment reports whether raw is a segment of device d's stream of
// scope s at seq in this club, signed with d's key in head. Its chain and ops
// are not checked.
func (e *Engine) signedSegment(head *acl.Version, d string, s db.Scope, seq uint64, raw []byte) bool {
	dev := head.Device(d)
	if dev == nil {
		return false
	}
	pub, err := wire.ParsePublicKey(dev.SignPub)
	if err != nil {
		return false
	}
	f, err := segment.Parse(raw)
	if err != nil {
		return false
	}
	h, err := f.SegmentHeader()
	if err != nil || h.DeviceID != d || h.Scope != s || h.Seq != seq || h.ClubID != e.Club.Genesis().ClubID {
		return false
	}
	return f.Verify(pub) == nil
}

// UnreachedFloorScopes returns the scopes, as stored in conn, with a floor
// of the pinned enrollment checkpoint not reached yet. They are incomplete
// and never reported as converged, also after a restart.
func UnreachedFloorScopes(ctx context.Context, conn *sql.DB) ([]db.Scope, error) {
	rows, err := conn.QueryContext(ctx, `SELECT DISTINCT scope FROM sync_checkpoint_floors WHERE reached_at IS NULL ORDER BY scope`)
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

// floorIncomplete adds to rep.Incomplete every scope of ready with a floor
// not reached yet.
func (e *Engine) floorIncomplete(ctx context.Context, ready []db.Scope, rep *Report) error {
	open, err := UnreachedFloorScopes(ctx, e.DB)
	if err != nil {
		return err
	}
	for _, s := range ready {
		if slices.Contains(open, s) {
			rep.Incomplete = addScope(rep.Incomplete, s)
		}
	}
	return nil
}
