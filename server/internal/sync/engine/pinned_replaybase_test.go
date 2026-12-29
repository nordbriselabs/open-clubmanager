package engine

import (
	"reflect"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file check the replay base S0 of a scope of the pinned
// enrollment checkpoint (ADR 0005, section 6): an older admin-signed
// snapshot X that names a floor's seq with another hash than the floor is
// never S0, so it no longer makes an honest base fail the replay comparison.
// X stays valid by §15.1 only while the segment at that seq is gone, since
// verifySnapshot compares a frontier hash with a segment file still there.

// segmentHash returns the complete-file hash of segment seq of a's
// members.core stream.
func segmentHash(t *testing.T, a *node, seq uint64) string {
	t.Helper()
	raw, err := a.tr.Get(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, seq))
	if err != nil {
		t.Fatal(err)
	}
	return wire.Hash(raw)
}

// deleteSegment deletes segment seq of a's members.core stream.
func deleteSegment(t *testing.T, a *node, seq uint64) {
	t.Helper()
	if err := a.tr.Delete(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, seq)); err != nil {
		t.Fatal(err)
	}
}

// floorConflictX deletes segment seq of a's members.core stream and writes
// X, an older snapshot that names seq with the hash of segment seq-1: a
// floor at seq with the real hash contradicts it.
func floorConflictX(t *testing.T, a *node, seq uint64) *base {
	t.Helper()
	other := segmentHash(t, a, seq-1)
	deleteSegment(t, a, seq)
	return a.writeSnapshotHLC(db.ScopeMembersCore, hlcAt(time.Now().Add(-time.Hour), 0), nil, map[string]segment.Frontier{
		a.dev.ID: {Seq: seq, Hash: ptrTo(other)},
	})
}

// kind "streams" with the floor at seq 2: X names seq 2 with another hash
// and is refused as base; the honest replacement R starts the scope, and X
// is not its S0, so R does not fail as replay_unverified.
func TestPinnedStreamsSkipsFloorConflictS0(t *testing.T) {
	pin := func(a *node, floor checkpoint.Floor) func(*checkpoint.Checkpoint) {
		return func(cp *checkpoint.Checkpoint) {
			cp.Scopes[db.ScopeMembersCore] = checkpoint.Scope{Kind: checkpoint.KindStreams,
				Frontiers: map[string]checkpoint.Floor{a.dev.ID: floor}}
		}
	}
	t.Run("honest replacement", func(t *testing.T) {
		a, j := pinnedClub(t)
		floor := segmentFloor(t, a, 2)
		x := floorConflictX(t, a, 2)
		if a.initialSnapshot(db.ScopeMembersCore) != x.path {
			t.Fatalf("%s is not the oldest snapshot", x.path)
		}
		a.admitPinned(j, acl.RoleBoard, pin(a, floor))
		r := a.writeSnapshot(db.ScopeMembersCore, 2, nil)
		rep := j.sync()
		wantStarts(t, rep, ScopeStart{Scope: db.ScopeMembersCore, Reason: StartFloorHash, SecurityWarning: true,
			Author: a.dev.ID, Replacement: r.path})
		wantStarted(t, j, rep, r.path)
	})
	// With X the only snapshot besides the unusable initial one, nothing
	// starts the scope: a candidate with a floor conflict is never a base.
	t.Run("only X", func(t *testing.T) {
		a, j := pinnedClub(t)
		floor := segmentFloor(t, a, 2)
		floorConflictX(t, a, 2)
		a.admitPinned(j, acl.RoleBoard, pin(a, floor))
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartFloorHash, SecurityWarning: true, Author: a.dev.ID})
	})
}

// kind "snapshot": X, older than the pinned snapshot C, names the floor's
// seq 3 with another hash. C is replayed from the initial snapshot instead
// (segment 3 is gone, so under the trust assumption) and starts the scope;
// X is still reported as a fork with a security warning naming its author.
func TestPinnedSnapshotSkipsFloorConflictS0(t *testing.T) {
	a, j := pinnedClub(t)
	c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
	x := floorConflictX(t, a, 3)
	rep := j.sync()
	wantStarts(t, rep, ScopeStart{Scope: db.ScopeMembersCore,
		FloorConflicts: []FloorConflict{{Path: x.path, Author: a.dev.ID}}})
	if !rep.Starts[0].warns() {
		t.Errorf("no security warning for %s", x.path)
	}
	wantStarted(t, j, rep, c.path)
}

// Without X, the pinned snapshot C starts the scope without a report: a
// warning comes only from a floor conflict.
func TestPinnedSnapshotNoFloorConflictNoWarning(t *testing.T) {
	a, j := pinnedClub(t)
	c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
	rep := j.sync()
	if len(rep.Starts) != 0 {
		t.Errorf("starts %+v", rep.Starts)
	}
	wantStarted(t, j, rep, c.path)
}

// Rebuild after a revocation from the pinned snapshot C: X, older than C
// and against C's floor, is not S0, so the rebuild is not refused as
// replay_unverified; X is reported with a security warning.
func TestPinnedRebuildSkipsFloorConflictS0(t *testing.T) {
	t.Parallel()
	a, b, j, c := rebuildClub(t, false)
	revoke(t, a, b)
	x := floorConflictX(t, a, 3)
	own := ownChange(j)
	rep := j.sync()
	wantStarts(t, rep, ScopeStart{Scope: db.ScopeMembersCore,
		FloorConflicts: []FloorConflict{{Path: x.path, Author: a.dev.ID}}})
	wantRebuilt(t, j, rep, c.path, own)
}

// Without floors (no pinned checkpoint), S0 is chosen as before (§15.1):
// X is S0 and the honest C fails the replay as unverified. With the floor
// X contradicts, X is skipped and no other S0 is usable.
func TestReplayBaseFloorConflict(t *testing.T) {
	a := replayClub(t)
	floor := segmentFloor(t, a, 2)
	x := floorConflictX(t, a, 2)
	c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
	if res := a.compareReplay(c); res.Verdict != ReplaySegmentInvalid || res.Base != x.path || res.FloorConflicts != nil {
		t.Fatalf("without floors: %+v, want base %s", res, x.path)
	}
	a.eng.keys = map[keyRef][]byte{}
	res, err := a.eng.compareReplayFrom(ctx, a.club.Chain(), db.ScopeMembersCore, c, false,
		map[string]checkpoint.Floor{a.dev.ID: floor})
	if err != nil {
		t.Fatal(err)
	}
	if res.Verdict != ReplayNotApplicable || res.Base != "" ||
		!reflect.DeepEqual(res.FloorConflicts, []FloorConflict{{Path: x.path, Author: a.dev.ID}}) {
		t.Fatalf("with floors: %+v", res)
	}
}
