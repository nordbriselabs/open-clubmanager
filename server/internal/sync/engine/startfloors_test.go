package engine

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// A later approval of a device never names lower floors than an earlier one (§8.4,
// "Floors of earlier approvals").

// lateClub is a club in which x is about to approve a device. The newest snapshot is
// a's, which is ahead of x in b's stream (at 2, x at 1). A file behind it is gone, so x
// has to replace it with one of its own, which names b's stream at 1.
type lateClub struct {
	t       *testing.T
	a, x, b *node
	mem     *transport.Memory
}

func newLateClub(t *testing.T) *lateClub {
	t.Helper()
	a, x, b, _, _ := cutoffClub(t)
	c := &lateClub{t: t, a: a, x: x, b: b, mem: a.tr.(*transport.Memory)}
	x.refresh()
	for i := range 2 {
		x.member(7+i, "Of", "X")
		x.sendOnly()
	}
	mustDelete(t, c.mem, layout.SegmentPath(x.dev.ID, core, 1))
	return c
}

// approved lets x approve a device, and then removes b's segment 2 from the folder.
func (c *lateClub) approved() (putBack func()) {
	c.t.Helper()
	sc := c.x.approves(c.mem).Scopes[core]
	if sc.Snapshot == nil || !slices.Contains(c.x.snapshotsBy(core, c.x.dev.ID), sc.Snapshot.Path) {
		c.t.Fatalf("pinned %+v, want a snapshot by x", sc.Snapshot)
	}
	wantIssued(c.t, sc, c.b.dev.ID, segmentFloor(c.t, c.b, 2))
	if _, seq := c.x.stream(c.b.dev.ID, core); seq != 1 {
		c.t.Fatalf("x holds b's stream at %d, want 1", seq)
	}
	f := branchClub{t: c.t, mem: c.mem}
	return f.remove(layout.SegmentPath(c.b.dev.ID, core, 2))
}

// approves lets n approve a new device and returns the checkpoint, without a sync.
func (n *node) approves(mem *transport.Memory) *checkpoint.Checkpoint {
	n.t.Helper()
	e := newNode(n.t, "approved", mem)
	if _, err := n.eng.Approve(ctx, e.dev.ID, n.request(e, acl.RoleBoard)); err != nil {
		n.t.Fatal(err)
	}
	return n.finish(e)
}

// startFloors returns what n recorded of its approvals.
func (n *node) startFloors() string {
	n.t.Helper()
	return n.rows(`SELECT * FROM sync_start_floors ORDER BY scope, device_id, author`)
}

// The second approval finds only x's own snapshot, which names b's stream at 1. The
// floor stays at 2, so it fails until the file is back.
func TestApproveKeepsFloorsOfEarlierApproval(t *testing.T) {
	t.Parallel()
	c := newLateClub(t)
	floor := segmentFloor(t, c.b, 2)
	putBack := c.approved()
	c.x.wantNotApproved(c.mem, ErrSnapshotGap)
	putBack()
	wantIssued(t, c.x.approves(c.mem).Scopes[core], c.b.dev.ID, floor)
	// Once x has the change itself, its own position is the floor.
	c.x.sync()
	wantIssued(t, c.x.approves(c.mem).Scopes[core], c.b.dev.ID, floor)
}

// A newer snapshot of another admin device that holds the change is a start, without
// the file.
func TestApproveEarlierFloorInSnapshot(t *testing.T) {
	t.Parallel()
	c := newLateClub(t)
	floor := segmentFloor(t, c.b, 2)
	fr := c.a.frontiers(core) // as listed while the file is there
	c.approved()
	c.x.wantNotApproved(c.mem, ErrSnapshotGap)
	c.a.refresh()
	path := c.a.writeSnapshotHLC(core, hlcAt(time.Now().Add(time.Minute), 1), nil, fr).path
	sc := c.x.approves(c.mem).Scopes[core]
	wantPinned(t, c.mem, sc, path)
	wantIssued(t, sc, c.b.dev.ID, floor)
}

// The way out if the file never comes back: b is removed with the cutoff x knows.
func TestApproveEarlierFloorBeyondCutoff(t *testing.T) {
	t.Parallel()
	c := newLateClub(t)
	floor := segmentFloor(t, c.b, 1)
	c.approved()
	c.x.wantNotApproved(c.mem, ErrSnapshotGap)
	revokeOnX(t, c.x, c.b)
	wantIssued(t, c.x.approves(c.mem).Scopes[core], c.b.dev.ID, floor)
}

// What only the snapshot of a removed admin device vouched for does not hold up the
// club: it may be made up, and that snapshot is not valid any more either.
func TestApproveEarlierFloorOfRemovedAuthor(t *testing.T) {
	t.Parallel()
	c := newLateClub(t)
	floor := segmentFloor(t, c.b, 1)
	c.approved()
	c.x.wantNotApproved(c.mem, ErrSnapshotGap)
	if _, err := c.x.club.Revoke(ctx, c.a.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	wantIssued(t, c.x.approves(c.mem).Scopes[core], c.b.dev.ID, floor)
}

// A device that had the change, named it and went back to a backup without it does not
// name less than before either.
func TestApproveEarlierFloorAfterRestore(t *testing.T) {
	t.Parallel()
	a := replayClub(t)
	mem := a.tr.(*transport.Memory)
	b := newNode(t, "b", mem)
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)
	b.member(4, "First", "Of B")
	b.sync()
	a.sync()
	backup := a.backupOf()
	b.member(5, "Second", "Of B")
	b.sync()
	a.sync()
	wantIssued(t, a.approves(mem).Scopes[core], b.dev.ID, segmentFloor(t, b, 2))

	f := branchClub{t: t, mem: mem}
	putBack := f.remove(layout.SegmentPath(b.dev.ID, core, 2))
	a.mustRestore(backup)
	a.sync()
	if _, seq := a.stream(b.dev.ID, core); seq != 1 {
		t.Fatalf("a holds b's stream at %d, want 1", seq)
	}
	a.wantNotApproved(mem, ErrSnapshotGap)
	putBack()
	a.sync()
	a.joins(mem)
}

// Each floor is recorded with the device that vouched for it. None is for the own
// stream, whose position this device knows, and none by a refused approval.
func TestStartFloorsRecorded(t *testing.T) {
	t.Parallel()
	c := newLateClub(t)
	c.approved()
	const count = `SELECT COUNT(*) FROM sync_start_floors WHERE `
	if n := c.x.count(count+`device_id = ?1 AND author = ?1`, c.x.dev.ID); n != 0 {
		t.Errorf("%d floors recorded for the own stream", n)
	}
	if n := c.x.count(count+`scope = ? AND device_id = ? AND author = ? AND seq = 2`, core, c.b.dev.ID, c.a.dev.ID); n != 1 {
		t.Errorf("b's floor is not recorded with its author: %s", c.x.startFloors())
	}
	before := c.x.startFloors()
	c.x.wantNotApproved(c.mem, ErrSnapshotGap)
	if after := c.x.startFloors(); after != before {
		t.Errorf("recorded by a refused approval: %s, before %s", after, before)
	}
}

// At the same seq the hash of the snapshot a new device starts from counts, and a higher
// floor stays.
func TestStartFloorsAtSnapshot(t *testing.T) {
	t.Parallel()
	at := func(seq uint64, hash string) segment.Frontier { return segment.Frontier{Seq: seq, Hash: &hash} }
	f := newStartFloors()
	for d, fr := range map[string]segment.Frontier{"same": at(3, "x"), "other hash": at(3, "x"), "higher": at(5, "x"), "lower": at(2, "x")} {
		f.raise(d, fr, "earlier")
	}
	f.raiseTo(&segment.SnapshotHeader{DeviceID: "now", Streams: map[string]segment.Frontier{
		"same": at(3, "x"), "other hash": at(3, "y"), "higher": at(4, "y"), "lower": at(3, "y"), "new": at(1, "y")}}, "self", nil)
	for d, want := range map[string]struct {
		seq  uint64
		hash string
		// The positions each device vouches for.
		earlier, now uint64
	}{"same": {3, "x", 3, 3}, "other hash": {3, "y", 3, 3}, "higher": {5, "x", 5, 4}, "lower": {3, "y", 2, 3}, "new": {1, "y", 0, 1}} {
		if got := f.pos[d]; got.Seq != want.seq || frontierHash(got) != want.hash || f.by["earlier"][d].Seq != want.earlier || f.by["now"][d].Seq != want.now {
			t.Errorf("%s: %d %s, vouched for up to %d and %d, want %+v", d, got.Seq, frontierHash(got), f.by["earlier"][d].Seq, f.by["now"][d].Seq, want)
		}
	}
}

// A snapshot of this device vouches only for what lies beyond its present positions. For
// the others it is known who does.
func TestStartFloorsAtOwnSnapshot(t *testing.T) {
	t.Parallel()
	at := func(seq uint64) segment.Frontier { h := "x"; return segment.Frontier{Seq: seq, Hash: &h} }
	own := map[string]segment.Frontier{"base": at(9), "restored": at(1)}
	f := newStartFloors()
	f.raise("base", at(9), "author")
	f.raise("restored", at(1), "self")
	f.raiseTo(&segment.SnapshotHeader{DeviceID: "self", Streams: map[string]segment.Frontier{"base": at(9), "restored": at(3)}}, "self", own)
	if got := f.by["self"]["base"].Seq; got != 0 {
		t.Errorf("vouches for the base up to %d", got)
	}
	if got := f.by["self"]["restored"].Seq; got != 3 {
		t.Errorf("vouches for the restored stream up to %d, want 3", got)
	}
}

// If the floors cannot be recorded, no snapshot replaces the one they come from.
func TestApproveRecordingFloorsFails(t *testing.T) {
	t.Parallel()
	c := newLateClub(t)
	c.x.exec(`CREATE TRIGGER floors_fail BEFORE INSERT ON sync_start_floors BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	e := newNode(t, "e", c.mem)
	safety := c.x.request(e, acl.RoleBoard)
	version := c.x.club.Head().ACL.Version
	if _, err := c.x.eng.Approve(ctx, e.dev.ID, safety); err == nil {
		t.Fatal("approved")
	}
	if got := c.x.snapshotsBy(core, c.x.dev.ID); len(got) != 0 {
		t.Errorf("snapshots %v", got)
	}
	if c.x.refresh(); c.x.club.Head().ACL.Version != version {
		t.Error("the failed approval wrote an ACL version")
	}
	c.x.exec(`DROP TRIGGER floors_fail`)
	if _, err := c.x.eng.Approve(ctx, e.dev.ID, safety); errors.Is(err, ErrSnapshotGap) || err != nil {
		t.Fatal(err)
	}
}

// The check before anything is written also covers a snapshot this device owes: if a
// newer one stays the newest and a file behind it is gone, the owed one is no start.
func TestApproveOwedSnapshotChecked(t *testing.T) {
	t.Parallel()
	// owing returns a club with the segment after the newest snapshot missing, which
	// lies ahead of the clock.
	owing := func(t *testing.T, ahead time.Duration) (a *node, mem *transport.Memory, putBack func()) {
		a = replayClub(t)
		mem = a.tr.(*transport.Memory)
		fr := a.frontiers(core)
		a.member(4, "Mia", "Muster")
		a.sync()
		if ahead > 0 {
			a.sealSnapshot(core, hlcAt(time.Now().Add(ahead), 0), nil, fr)
		}
		a.exec(`UPDATE sync_streams SET snapshot_owed = 1 WHERE device_id = ? AND scope = ?`, a.dev.ID, core)
		f := branchClub{t: t, mem: mem}
		return a, mem, f.remove(layout.SegmentPath(a.dev.ID, core, 4))
	}
	t.Run("no start", func(t *testing.T) {
		a, mem, putBack := owing(t, 3*time.Hour)
		a.wantNotApproved(mem, ErrSnapshotGap)
		if !a.owed() {
			t.Error("not owed any more")
		}
		putBack()
		a.approves(mem)
		if a.owed() {
			t.Error("still owed")
		}
	})
	for _, tc := range []struct {
		name  string
		ahead time.Duration
		want  int // new snapshots
	}{{"it is the start", 0, 1}, {"one behind the newest is the start", 30 * time.Minute, 2}} {
		t.Run(tc.name, func(t *testing.T) {
			a, mem, _ := owing(t, tc.ahead)
			before := len(a.snapshotsBy(core, a.dev.ID))
			a.joins(mem)
			if got := len(a.snapshotsBy(core, a.dev.ID)) - before; got != tc.want {
				t.Errorf("%d new snapshots, want %d", got, tc.want)
			}
		})
	}
}
