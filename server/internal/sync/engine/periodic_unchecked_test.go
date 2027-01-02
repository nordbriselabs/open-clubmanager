package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The tests of this file cover periodic snapshots and approvals while the
// newest snapshot cannot be checked, since a segment it covers is missing
// (§15.1 "Periodic snapshots", ADR 0010 section 4).

// wantAnotherAdmin checks that n admits nobody, and that the message says who can.
func (n *node) wantAnotherAdmin(mem *transport.Memory) {
	n.t.Helper()
	n.wantNotApproved(mem, ErrSnapshotUnchecked)
	if _, err := n.startOf(core, n.club.Chain()); err == nil || !strings.Contains(err.Error(), "another admin device") {
		n.t.Errorf("the message does not name another admin device: %v", err)
	}
}

// The newest snapshot is from the lost branch and covers a segment that is gone.
// The next sync of an admin device writes one it can vouch for, and admits a
// device with that one.
func TestPeriodicSnapshotReplacesUncheckedOfLostBranch(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	// Without a new epoch, which alone would make the snapshot invalid.
	v := s.b.oldRaise(s.c, acl.RoleBoard)
	s.follow(s.b, s.c)
	bad := s.c.member(2, "Not", "Allowed").ID
	s.follow(s.c, s.b)
	lost := s.b.writeSnapshot(core, 0, nil)
	s.choose([]*acl.Version{v}, s.unchanged)
	s.remove(layout.SegmentPath(s.c.dev.ID, core, 1))
	s.d.refresh()
	if got := s.d.issueOf(lost.path); got != snapUnchecked {
		t.Fatalf("the snapshot of the lost branch: issue %d, want unchecked", got)
	}
	if n := s.d.written(1); n != 1 {
		t.Fatalf("%d snapshots in the next sync, want 1", n)
	}
	own := s.d.snapshotsBy(core, s.d.dev.ID)[0]
	s.d.wantFrontiers(own, s.c.dev.ID)
	s.d.eng = New(s.d.conn, s.d.club, s.d.tr)
	if n := s.d.written(3); n != 0 {
		t.Errorf("%d more snapshots after a restart", n)
	}
	wantPinned(t, s.mem, s.d.joins(s.mem).Scopes[core], own)
	if s.d.has(bad) || s.d.count(`SELECT COUNT(*) FROM members`) != 1 {
		t.Errorf("d has the member of the lost branch: %v", s.d.has(bad))
	}
}

// A segment of the admitting device's own stream is gone before it checked the
// stream again. Nothing it writes would help: it writes no snapshot, and says that
// another admin device can admit. One that read the stream can.
func TestUncheckedForMissingOwnSegment(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	own := s.d.member(2, "Own", "Before").ID
	syncAll(s.d, s.a, s.b)
	v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.d)
	s.choose([]*acl.Version{v}, s.unchanged)
	s.a.sync()
	s.a.writeSnapshot(core, 0, nil)
	putBack := s.remove(layout.SegmentPath(s.d.dev.ID, core, 1))
	if n := s.d.written(3); n != 0 {
		t.Errorf("%d snapshots", n)
	}
	s.d.wantAnotherAdmin(s.mem)
	s.a.joins(s.mem)
	if !s.a.has(own) {
		t.Error("a lacks d's member")
	}
	putBack()
	s.d.sync()
	s.d.joins(s.mem)
}

// A segment of another stream is gone before the admitting device read it, and the
// next one is there. The stream waits at the gap, so the device writes no snapshot,
// and says that another admin device can admit. One that read the stream can.
func TestUncheckedForSegmentAhead(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.d)
	s.choose([]*acl.Version{v}, s.unchanged)
	syncAll(s.a, s.b, s.d)
	first := s.b.member(2, "First", "Of B").ID
	s.b.sync()
	s.b.member(3, "Second", "Of B")
	syncAll(s.b, s.a)
	putBack := s.remove(layout.SegmentPath(s.b.dev.ID, core, 1))
	s.a.writeSnapshot(core, 0, nil)
	if n := s.d.written(DefaultMaxAttempts + 1); n != 0 {
		t.Errorf("%d snapshots", n)
	}
	if st, seq := s.d.stream(s.b.dev.ID, core); st != StatusWaiting || seq != 0 {
		t.Fatalf("d holds b's stream as %s at %d", st, seq)
	}
	s.d.wantAnotherAdmin(s.mem)
	s.a.joins(s.mem)
	putBack()
	s.d.sync()
	if !s.d.has(first) {
		t.Error("d lacks b's member with the file back")
	}
	s.d.joins(s.mem)
}

// The author of a snapshot nobody else can check has a clock that runs ahead, so
// that it stays the newest. The other admin device writes one of its own, and then
// the normal thresholds apply again. An approval takes that one without waiting until
// a new one would be newer.
func TestUncheckedSnapshotWithClockAhead(t *testing.T) {
	t.Parallel()
	for _, ahead := range []time.Duration{50 * time.Minute, 2 * time.Hour} {
		t.Run(ahead.String(), func(t *testing.T) {
			t.Parallel()
			c := unprovable(t)
			c.a.eng.Now = func() time.Time { return time.Now().Add(ahead) }
			other := c.ownSnapshot(c.a)
			if got := c.r.issueOf(other); got != snapUnchecked {
				t.Fatalf("a's snapshot: issue %d, want unchecked", got)
			}
			c.r.eng.SnapshotSegments = 5
			n := 0
			for range 5 {
				c.write("c")
				n += c.r.written(1)
			}
			if n != 1 {
				t.Errorf("%d snapshots in 5 syncs with a new segment each, want 1", n)
			}
			all, err := c.r.eng.snapshotFiles(ctx, core)
			if err != nil {
				t.Fatal(err)
			}
			if newest := all[len(all)-1].path; newest != other {
				t.Fatalf("the newest snapshot is %s, want a's %s", newest, other)
			}
			own := c.r.snapshotsBy(core, c.r.dev.ID)[0]
			if sc := c.r.mustStart(core); sc.Snapshot == nil || sc.Snapshot.Path != own {
				t.Errorf("checkpoint entry %+v, want %s", sc, own)
			}
			c.write("cc")
			if n := c.r.written(1); n != 1 {
				t.Errorf("%d snapshots at the threshold, want 1", n)
			}
		})
	}
}

// An admin device whose own segment names a version above the head, which only the
// lost branch has, writes no snapshot with it: everybody else would refuse one.
func TestPeriodicSnapshotOwnSegmentAboveHead(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleBoard)
	before := s.b.club.Head().ACL.Version
	for range 3 {
		if _, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard); err != nil {
			t.Fatal(err)
		}
	}
	s.b.sync()
	late := s.b.member(2, "Above", "Head").ID
	s.b.sync()
	top := s.b.club.Head().ACL.Version
	s.choose(s.b.club.Chain()[before:], s.unchanged)
	if head := s.a.club.Head().ACL.Version; top <= head {
		t.Fatalf("the lost branch ends at %d, the selected one at %d", top, head)
	}
	// b goes over to the selected branch while the base is there, so that nothing
	// but its own segment stops a snapshot.
	if rep := s.b.sync(); len(rep.Incomplete) != 0 || len(s.b.pending()) != 0 {
		t.Fatalf("b: incomplete %v, pending %+v", rep.Incomplete, s.b.pending())
	}
	s.remove(s.a.initialSnapshot(core))
	if due, err := s.b.eng.snapshotDue(ctx, s.b.club.Chain(), core); err != nil || !due {
		t.Fatalf("due %v, %v", due, err)
	}
	for _, restart := range []bool{false, true} {
		if restart {
			s.b.eng = New(s.b.conn, s.b.club, s.b.tr)
		}
		if n := s.b.written(3); n != 0 {
			t.Errorf("%d snapshots, restart %v", n, restart)
		}
	}
	if !s.b.has(late) {
		t.Error("b lost its own member")
	}
	if s.a.sync(); s.a.has(late) {
		t.Error("a has a member that does not count")
	}
}
