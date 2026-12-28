package engine

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The tests of this file check when the floors of a pinned enrollment
// checkpoint count as reached (ADR 0005, section 6, rules 1 to 3), that a
// scope stays incomplete until they are, and the deviations of section 7 at
// a floor.

// floorOf returns the stored floor of device's members.core stream on n: its
// seq and whether it is reached; ok is false without a row.
func (n *node) floorOf(device string) (seq int, reached, ok bool) {
	n.t.Helper()
	var at sql.NullString
	err := n.conn.QueryRow(`SELECT seq, reached_at FROM sync_checkpoint_floors WHERE scope = ? AND device_id = ?`,
		db.ScopeMembersCore, device).Scan(&seq, &at)
	if err == sql.ErrNoRows {
		return 0, false, false
	}
	if err != nil {
		n.t.Fatal(err)
	}
	return seq, at.Valid, true
}

// wantFloor checks the stored floor of device's members.core stream on n.
func wantFloor(t *testing.T, n *node, device string, seq int, reached bool) {
	t.Helper()
	got, r, ok := n.floorOf(device)
	if !ok || got != seq || r != reached {
		t.Errorf("floor of %s: seq %d, reached %v, stored %v; want seq %d, reached %v", device, got, r, ok, seq, reached)
	}
}

// wantCoreIncomplete checks that the run reported exactly members.core
// incomplete and no floor fork.
func wantCoreIncomplete(t *testing.T, rep *Report) {
	t.Helper()
	if !slices.Equal(rep.Incomplete, []db.Scope{db.ScopeMembersCore}) {
		t.Errorf("incomplete %v, want members.core", rep.Incomplete)
	}
	if len(rep.FloorForks) != 0 {
		t.Errorf("floor forks %+v", rep.FloorForks)
	}
}

// streamsFloor returns an edit that pins members.core as kind "streams"
// with the floor f for a's stream.
func streamsFloor(a *node, f checkpoint.Floor) func(*checkpoint.Checkpoint) {
	return func(cp *checkpoint.Checkpoint) {
		cp.Scopes[db.ScopeMembersCore] = checkpoint.Scope{Kind: checkpoint.KindStreams,
			Frontiers: map[string]checkpoint.Floor{a.dev.ID: f}}
	}
}

// Rule 1: the pinned snapshot's frontier is the floor. After compaction
// deleted every segment up to it, the floor is still reached.
func TestFloorReachedByPinnedFrontier(t *testing.T) {
	a, j := pinnedClub(t)
	c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
	for seq := uint64(1); seq <= 3; seq++ {
		if err := a.tr.Delete(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, seq)); err != nil {
			t.Fatal(err)
		}
	}
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
	rep := j.sync()
	wantStarted(t, j, rep, c.path)
	wantFloor(t, j, a.dev.ID, 3, true)
}

// replacementClub sets up a with two segments of members.core, the snapshot
// c at seq 2, a third segment, and j pinning c with the floor at seq 2. c is
// then deleted, so j starts from a replacement beyond the floor.
func replacementClub(t *testing.T) (a, j *node, initial string) {
	t.Helper()
	a = newNode(t, "a", transport.NewMemory())
	a.create()
	a.member(1, "Erika", "Muster")
	a.sync()
	a.member(2, "Max", "Muster")
	a.sync()
	c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
	a.member(3, "Moritz", "Muster")
	a.sync()
	j = newNode(t, "j", a.tr)
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
	initial = a.initialSnapshot(db.ScopeMembersCore)
	if err := a.tr.Delete(ctx, c.path); err != nil {
		t.Fatal(err)
	}
	return a, j, initial
}

// Rule 2: a replacement beyond the floor reaches it when the segment at the
// floor's seq is gone or has the pinned hash. Another file there (not signed
// by a) leaves the scope incomplete without a warning until it is right.
func TestFloorReachedByReplacementBeyond(t *testing.T) {
	t.Parallel()
	t.Run("segment in the folder", func(t *testing.T) {
		a, j, _ := replacementClub(t)
		r := a.writeSnapshot(db.ScopeMembersCore, 2, nil)
		rep := j.sync()
		wantStarted(t, j, rep, r.path)
		wantFloor(t, j, a.dev.ID, 2, true)
	})
	t.Run("segment compacted", func(t *testing.T) {
		a, j, _ := replacementClub(t)
		r := a.writeSnapshot(db.ScopeMembersCore, 2, nil)
		for seq := uint64(1); seq <= 2; seq++ {
			if err := a.tr.Delete(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, seq)); err != nil {
				t.Fatal(err)
			}
		}
		wantStarted(t, j, j.sync(), r.path)
		wantFloor(t, j, a.dev.ID, 2, true)
	})
	t.Run("other file at the floor", func(t *testing.T) {
		a, j, initial := replacementClub(t)
		// Without an older snapshot the replay comparison does not read the
		// file at seq 2, so only the floor check sees it.
		if err := a.tr.Delete(ctx, initial); err != nil {
			t.Fatal(err)
		}
		r := a.writeSnapshot(db.ScopeMembersCore, 2, nil)
		path := layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 2)
		seg2, err := a.tr.Get(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		a.tr.(*transport.Memory).Put(path, []byte("partial"))
		rep := j.sync()
		wantCoreIncomplete(t, rep)
		if base := j.coreBase(); base != r.path {
			t.Errorf("members.core started from %q, want %q", base, r.path)
		}
		if n := j.count(`SELECT COUNT(*) FROM members`); n != 3 {
			t.Errorf("%d members shown, want 3", n)
		}
		wantFloor(t, j, a.dev.ID, 2, false)
		a.tr.(*transport.Memory).Put(path, seg2)
		if rep := j.sync(); len(rep.Incomplete) != 0 {
			t.Errorf("incomplete %v once the segment is right", rep.Incomplete)
		}
		wantFloor(t, j, a.dev.ID, 2, true)
	})
}

// Rule 3 and section 7: a withheld segment below the floor leaves the
// stream waiting and the scope incomplete, across a restart; once it is
// there, it is verified and applied and the floor is reached.
func TestFloorWithheldSegment(t *testing.T) {
	a, j := pinnedClub(t)
	a.admitPinned(j, acl.RoleBoard, streamsFloor(a, segmentFloor(t, a, 3)))
	path := layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 3)
	seg3, err := a.tr.Get(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.tr.Delete(ctx, path); err != nil {
		t.Fatal(err)
	}
	rep := j.sync()
	wantCoreIncomplete(t, rep)
	if st, seq := j.stream(a.dev.ID, db.ScopeMembersCore); st != StatusOK || seq != 2 {
		t.Errorf("stream of a: %s at %d, want ok at 2", st, seq)
	}
	// The device shows what it has.
	if n := j.count(`SELECT COUNT(*) FROM members`); n != 2 {
		t.Errorf("%d members, want 2", n)
	}
	wantFloor(t, j, a.dev.ID, 3, false)

	// A restart keeps the state.
	j.attach(j.club)
	if open, err := UnreachedFloorScopes(ctx, j.conn); err != nil || !slices.Equal(open, []db.Scope{db.ScopeMembersCore}) {
		t.Errorf("unreached after restart %v, %v", open, err)
	}
	wantCoreIncomplete(t, j.sync())

	a.tr.(*transport.Memory).Put(path, seg3)
	if rep := j.sync(); len(rep.Incomplete) != 0 {
		t.Errorf("incomplete %v after the segment arrived", rep.Incomplete)
	}
	wantFloor(t, j, a.dev.ID, 3, true)
	if open, err := UnreachedFloorScopes(ctx, j.conn); err != nil || len(open) != 0 {
		t.Errorf("unreached %v, %v", open, err)
	}
}

// Section 7: a verified segment at a floor's seq with another hash
// quarantines the stream from that seq with a warning naming its device;
// the scope stays incomplete.
func TestFloorSegmentOtherHash(t *testing.T) {
	a, j := pinnedClub(t)
	// The floor at seq 2 names the hash of segment 1: segment 2 in the
	// folder is not the one the pinning admin verified.
	floor := segmentFloor(t, a, 1)
	floor.Seq = 2
	a.admitPinned(j, acl.RoleBoard, streamsFloor(a, floor))
	rep := j.sync()
	if !slices.Equal(rep.Incomplete, []db.Scope{db.ScopeMembersCore}) {
		t.Errorf("incomplete %v, want members.core", rep.Incomplete)
	}
	if want := []FloorFork{{Scope: db.ScopeMembersCore, Device: a.dev.ID, Seq: 2}}; !slices.Equal(rep.FloorForks, want) {
		t.Errorf("floor forks %+v, want %+v", rep.FloorForks, want)
	}
	if st, seq := j.stream(a.dev.ID, db.ScopeMembersCore); st != StatusQuarantined || seq != 1 {
		t.Errorf("stream of a: %s at %d, want quarantined at 1", st, seq)
	}
	if n := j.count(`SELECT COUNT(*) FROM members`); n != 1 {
		t.Errorf("%d members, want 1", n)
	}
	// The quarantine and the stored fork stay: every sync warns again.
	rep = j.sync()
	if want := []FloorFork{{Scope: db.ScopeMembersCore, Device: a.dev.ID, Seq: 2}}; !slices.Equal(rep.FloorForks, want) {
		t.Errorf("floor forks on the next sync %+v, want %+v", rep.FloorForks, want)
	}
	if st, _ := j.stream(a.dev.ID, db.ScopeMembersCore); st != StatusQuarantined {
		t.Errorf("stream of a: %s", st)
	}
	wantFloor(t, j, a.dev.ID, 2, false)
	if n := j.count(`SELECT COUNT(*) FROM sync_checkpoint_floors WHERE fork_seen_at IS NOT NULL`); n != 1 {
		t.Errorf("%d floors with a fork, want 1", n)
	}
	// Neither the stream position nor rule 2 reaches a floor with a fork.
	j.exec(`UPDATE sync_streams SET seq = 2, hash = (SELECT hash FROM sync_checkpoint_floors) WHERE device_id = ? AND scope = ?`,
		a.dev.ID, db.ScopeMembersCore)
	j.exec(`UPDATE sync_checkpoint_floors SET base_seq = 3`)
	if err := a.tr.Delete(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 2)); err != nil {
		t.Fatal(err)
	}
	if rep := j.sync(); len(rep.FloorForks) != 1 {
		t.Errorf("floor forks %+v, want the stored one", rep.FloorForks)
	}
	wantFloor(t, j, a.dev.ID, 2, false)
}

// A floor changed by a revocation's cutoff below it drops a fork seen at the
// old floor: the stored row is checked anew.
func TestFloorForkDroppedWhenFloorChanges(t *testing.T) {
	a, j := pinnedClub(t)
	floor := segmentFloor(t, a, 1)
	floor.Seq = 2
	a.admitPinned(j, acl.RoleBoard, streamsFloor(a, floor))
	j.sync()
	j.exec(`UPDATE sync_checkpoint_floors SET seq = 3`)
	j.refresh()
	cp, err := j.club.PinnedCheckpoint(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.eng.syncFloors(ctx, j.club.Head(), cp); err != nil {
		t.Fatal(err)
	}
	if n := j.count(`SELECT COUNT(*) FROM sync_checkpoint_floors WHERE fork_seen_at IS NOT NULL`); n != 0 {
		t.Errorf("%d floors with a fork after the floor changed", n)
	}
	wantFloor(t, j, a.dev.ID, 2, false)
}

// limitedTransport makes GetLimited of path fail with err, after calling
// before if it is set.
type limitedTransport struct {
	transport.Transport
	path   string
	err    error
	before func()
}

func (l limitedTransport) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if path == l.path {
		if l.before != nil {
			l.before()
		}
		if l.err != nil {
			return nil, l.err
		}
		return nil, ctx.Err()
	}
	return l.Transport.GetLimited(ctx, path, limit)
}

// Rule 2 reads the file at the floor's seq with the size limit of a
// segment: a larger file, or one that cannot be read now, leaves the floor
// open without a warning, and the sync of the other scopes goes on. Only a
// cancelled sync stops.
func TestFloorRule2FileUnusable(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (a, j *node, path string) {
		a, j, initial := replacementClub(t)
		if err := a.tr.Delete(ctx, initial); err != nil {
			t.Fatal(err)
		}
		a.writeSnapshot(db.ScopeMembersCore, 2, nil)
		return a, j, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 2)
	}
	t.Run("too large", func(t *testing.T) {
		a, j, path := setup(t)
		a.tr.(*transport.Memory).Put(path, make([]byte, segment.MaxFile+1))
		j.eng.Tr = failGet{j.tr, path} // only a limited read is allowed
		wantCoreIncomplete(t, j.sync())
		wantFloor(t, j, a.dev.ID, 2, false)
	})
	t.Run("read error", func(t *testing.T) {
		a, j, path := setup(t)
		j.eng.Tr = limitedTransport{Transport: j.tr, path: path, err: errors.New("read error")}
		rep := j.sync()
		wantCoreIncomplete(t, rep)
		wantFloor(t, j, a.dev.ID, 2, false)
		if n := j.count(`SELECT COUNT(*) FROM sync_scopes`); n < 2 {
			t.Errorf("%d scopes started, want the other scopes too", n)
		}
		j.eng.Tr = j.tr
		if rep := j.sync(); len(rep.Incomplete) != 0 {
			t.Errorf("incomplete %v once the file is readable", rep.Incomplete)
		}
		wantFloor(t, j, a.dev.ID, 2, true)
	})
	t.Run("cancelled", func(t *testing.T) {
		a, j, path := setup(t)
		cctx, cancel := context.WithCancel(ctx)
		defer cancel()
		j.eng.Tr = limitedTransport{Transport: j.tr, path: path, before: cancel}
		j.refresh()
		if _, err := j.eng.Sync(cctx); !errors.Is(err, context.Canceled) {
			t.Errorf("sync = %v, want cancelled", err)
		}
		wantFloor(t, j, a.dev.ID, 2, false)
	})
}

// A device revoked after the checkpoint at a lower cutoff: its floor is
// stored lowered to the cutoff and reached by the honest replacement.
func TestFloorLoweredToCutoffReached(t *testing.T) {
	t.Parallel()
	a, x, b, j, c := cutoffClub(t)
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
	revokeOnX(t, x, b)
	r := replacementOnX(t, a, x, b, "")
	wantCutoffState(t, j, j.sync(), r)
	wantFloor(t, j, b.dev.ID, 1, true)
	wantFloor(t, j, a.dev.ID, 3, true)
}

// Devices without a pinned checkpoint, and checkpoints without floors above
// 0, store no floor and are never incomplete for one.
func TestFloorsWithoutCheckpoint(t *testing.T) {
	a := replayClub(t)
	if n := a.count(`SELECT COUNT(*) FROM sync_checkpoint_floors`); n != 0 {
		t.Errorf("%d floors on the club's creator", n)
	}
	b := newNode(t, "b", a.tr)
	a.admit(b, acl.RoleBoard)
	if rep := b.sync(); len(rep.Incomplete) != 0 || len(rep.FloorForks) != 0 {
		t.Errorf("incomplete %v, floor forks %+v", rep.Incomplete, rep.FloorForks)
	}
	if n := b.count(`SELECT COUNT(*) FROM sync_checkpoint_floors`); n != 0 {
		t.Errorf("%d floors for a checkpoint without floors", n)
	}
	if n := b.count(`SELECT COUNT(*) FROM members`); n != 3 {
		t.Errorf("%d members, want 3", n)
	}
}

// Writing the floor state is part of the sync: if storing the floors fails,
// nothing starts; if marking a floor reached fails, the segment is not
// applied either, and the next sync does both.
func TestFloorWriteErrors(t *testing.T) {
	t.Parallel()
	t.Run("store", func(t *testing.T) {
		a, j := pinnedClub(t)
		a.admitPinned(j, acl.RoleBoard, streamsFloor(a, segmentFloor(t, a, 3)))
		j.exec(`CREATE TRIGGER floors_fail BEFORE INSERT ON sync_checkpoint_floors BEGIN SELECT RAISE(ABORT, 'floors broken'); END`)
		j.refresh()
		if _, err := j.eng.Sync(ctx); err == nil {
			t.Fatal("sync succeeded although the floors could not be stored")
		}
		if n := j.count(`SELECT COUNT(*) FROM sync_scopes`); n != 0 {
			t.Errorf("%d scopes started", n)
		}
	})
	t.Run("reached", func(t *testing.T) {
		a, j := pinnedClub(t)
		a.admitPinned(j, acl.RoleBoard, streamsFloor(a, segmentFloor(t, a, 3)))
		path := layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 3)
		seg3, err := a.tr.Get(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		if err := a.tr.Delete(ctx, path); err != nil {
			t.Fatal(err)
		}
		wantCoreIncomplete(t, j.sync())
		a.tr.(*transport.Memory).Put(path, seg3)
		j.exec(`CREATE TRIGGER floors_kept BEFORE UPDATE ON sync_checkpoint_floors BEGIN SELECT RAISE(ABORT, 'floors kept'); END`)
		j.refresh()
		if _, err := j.eng.Sync(ctx); err == nil {
			t.Fatal("sync succeeded although the floor could not be marked reached")
		}
		if _, seq := j.stream(a.dev.ID, db.ScopeMembersCore); seq != 2 {
			t.Errorf("stream of a at %d, want 2 (segment 3 rolled back)", seq)
		}
		wantFloor(t, j, a.dev.ID, 3, false)
		j.exec(`DROP TRIGGER floors_kept`)
		if rep := j.sync(); len(rep.Incomplete) != 0 {
			t.Errorf("incomplete %v after the error was gone", rep.Incomplete)
		}
		wantFloor(t, j, a.dev.ID, 3, true)
	})
	t.Run("base", func(t *testing.T) {
		a, j, _ := replacementClub(t)
		r := a.writeSnapshot(db.ScopeMembersCore, 2, nil)
		j.exec(`CREATE TRIGGER floors_kept BEFORE UPDATE ON sync_checkpoint_floors BEGIN SELECT RAISE(ABORT, 'floors kept'); END`)
		j.refresh()
		if _, err := j.eng.Sync(ctx); err == nil {
			t.Fatal("sync succeeded although the base's floors could not be stored")
		}
		if base := j.coreBase(); base != "" {
			t.Errorf("members.core started from %q", base)
		}
		wantFloor(t, j, a.dev.ID, 2, false)
		j.exec(`DROP TRIGGER floors_kept`)
		wantStarted(t, j, j.sync(), r.path)
		wantFloor(t, j, a.dev.ID, 2, true)
	})
	t.Run("rule 2", func(t *testing.T) {
		a, j, initial := replacementClub(t)
		if err := a.tr.Delete(ctx, initial); err != nil {
			t.Fatal(err)
		}
		a.writeSnapshot(db.ScopeMembersCore, 2, nil)
		path := layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 2)
		seg2, err := a.tr.Get(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		a.tr.(*transport.Memory).Put(path, []byte("partial"))
		wantCoreIncomplete(t, j.sync())
		a.tr.(*transport.Memory).Put(path, seg2)
		j.exec(`CREATE TRIGGER floors_kept BEFORE UPDATE ON sync_checkpoint_floors BEGIN SELECT RAISE(ABORT, 'floors kept'); END`)
		j.refresh()
		if _, err := j.eng.Sync(ctx); err == nil {
			t.Fatal("sync succeeded although the floor could not be marked reached")
		}
		wantFloor(t, j, a.dev.ID, 2, false)
		j.exec(`DROP TRIGGER floors_kept`)
		if rep := j.sync(); len(rep.Incomplete) != 0 {
			t.Errorf("incomplete %v after the error was gone", rep.Incomplete)
		}
		wantFloor(t, j, a.dev.ID, 2, true)
	})
	t.Run("fork", func(t *testing.T) {
		a, j := pinnedClub(t)
		floor := segmentFloor(t, a, 1)
		floor.Seq = 2
		a.admitPinned(j, acl.RoleBoard, streamsFloor(a, floor))
		j.sync()
		j.exec(`UPDATE sync_streams SET status = ?, seq = 1 WHERE device_id = ? AND scope = ?`, StatusOK, a.dev.ID, db.ScopeMembersCore)
		j.exec(`UPDATE sync_checkpoint_floors SET fork_seen_at = NULL`)
		j.exec(`CREATE TRIGGER floors_kept BEFORE UPDATE ON sync_checkpoint_floors BEGIN SELECT RAISE(ABORT, 'floors kept'); END`)
		j.refresh()
		if _, err := j.eng.Sync(ctx); err == nil {
			t.Fatal("sync succeeded although the fork could not be stored")
		}
	})
}
