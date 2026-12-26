package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The tests of this file cover periodic snapshots while a stream is stopped by
// a segment of a branch of the ACL the root key decided against (§15.1
// "Periodic snapshots", ADR 0004 section 7).

// onlyThere is a club in which the device x was admitted on the lost branch
// only and wrote a member there, which b and d applied.
func onlyThere(t *testing.T) (s *branchClub, x *node, member string) {
	t.Helper()
	s = newBranchClub(t, acl.RoleCoach)
	x = newNode(t, "x", s.mem)
	before := s.b.club.Head().ACL.Version
	s.b.admit(x, acl.RoleBoard)
	s.follow(s.b, x, s.d)
	member = x.member(2, "Never", "Admitted").ID
	s.follow(x, s.b, s.d)
	if !s.d.has(member) {
		t.Fatal("d did not apply x's member")
	}
	s.choose(s.b.club.Chain()[before:], s.unchanged)
	return s, x, member
}

// aboveHead is a club whose lost branch is longer than the selected one: the
// board member c wrote a member that names a version the selected chain does
// not have yet, which b and d applied.
func aboveHead(t *testing.T) (s *branchClub, member string, top uint64) {
	t.Helper()
	s = newBranchClub(t, acl.RoleBoard)
	before := s.b.club.Head().ACL.Version
	for range 3 {
		if _, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard); err != nil {
			t.Fatal(err)
		}
	}
	s.follow(s.b, s.c, s.d)
	member = s.c.member(2, "Above", "Head").ID
	s.follow(s.c, s.b, s.d)
	if !s.d.has(member) {
		t.Fatal("d did not apply c's member")
	}
	s.choose(s.b.club.Chain()[before:], s.unchanged)
	top = s.b.club.Head().ACL.Version
	if head := s.a.club.Head().ACL.Version; top <= head {
		t.Fatalf("the lost branch ends at %d, the selected one at %d", top, head)
	}
	return s, member, top
}

// wantFrontiers checks that the snapshot at path names exactly n's positions
// of members.core, and none for the stream of device.
func (n *node) wantFrontiers(path, device string) {
	n.t.Helper()
	b := n.validSnapshot(path)
	if _, ok := b.hdr.Streams[device]; ok {
		n.t.Errorf("the snapshot names a frontier of the stopped stream: %+v", b.hdr.Streams)
	}
	got := ""
	for _, d := range slices.Sorted(maps.Keys(b.hdr.Streams)) {
		got += fmt.Sprintf("device_id=%s seq=%d hash=%s \n", d, b.hdr.Streams[d].Seq, frontierHash(b.hdr.Streams[d]))
	}
	if want := n.rows(`SELECT device_id, seq, hash FROM sync_streams WHERE scope = ? AND seq > 0 ORDER BY device_id`, core); got != want {
		n.t.Errorf("frontiers\n%swant the positions\n%s", got, want)
	}
}

// A device admitted only on the lost branch leaves a stream that never counts.
// It stays quarantined on the admin device, which still writes the snapshot a
// device without a base waits for: once, also over a restart, and without
// anything of that stream.
func TestPeriodicSnapshotDespiteDeviceOfLostBranch(t *testing.T) {
	s, x, bad := onlyThere(t)
	s.remove(s.a.initialSnapshot(core))
	unsent := s.d.member(3, "Not", "Sent").ID
	if rep := s.d.sync(); len(rep.Rebuilt) != 0 || !slices.Contains(rep.Incomplete, core) {
		t.Fatalf("d without a base: rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
	}
	for range DefaultMaxAttempts + 1 {
		s.a.sync()
	}
	if st, seq := s.a.stream(x.dev.ID, core); st != StatusQuarantined || seq != 0 {
		t.Fatalf("a holds x's stream as %s at %d", st, seq)
	}
	got := s.a.snapshotsBy(core, s.a.dev.ID)
	if len(got) != 1 {
		t.Fatalf("snapshots of a: %v, want one", got)
	}
	s.a.wantFrontiers(got[0], x.dev.ID)
	if b := s.a.validSnapshot(got[0]); len(b.state.Rows) != 1 {
		t.Errorf("the snapshot holds %d rows, want the member from before the fork", len(b.state.Rows))
	}
	s.a.eng = New(s.a.conn, s.a.club, s.a.tr)
	if n := s.a.written(3); n != 0 {
		t.Errorf("%d more snapshots after a restart", n)
	}

	// The waiting device builds the scope from it without anybody's help.
	if rep := s.d.sync(); !slices.Contains(rep.Rebuilt, core) || slices.Contains(rep.Incomplete, core) {
		t.Fatalf("d: rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
	}
	if s.d.has(bad) || !s.d.has(unsent) {
		t.Errorf("d has x's member: %v, its own: %v", s.d.has(bad), s.d.has(unsent))
	}
	s.d.wantSettled()
	syncAll(s.a, s.b, s.d)
	converged(t, nil, s.a, s.b, s.d)
	if !s.a.has(unsent) || s.a.has(bad) {
		t.Error("a has not the expected members")
	}
}

// A segment that names a version above the head, which only the lost branch
// has, keeps its stream waiting. An admin device that knows that version, as it
// had followed the branch, writes the snapshot, which ends before the segment.
// One that never saw the version cannot tell the segment from one of a version
// of the selected chain it has not received, and writes none. When the
// selected chain gets there and the segment counts, everybody applies it.
func TestPeriodicSnapshotDespiteVersionAboveHead(t *testing.T) {
	s, late, top := aboveHead(t)
	// b rebuilds while the base is there; d comes back when it is gone.
	if rep := s.b.sync(); !slices.Contains(rep.Rebuilt, core) || s.b.has(late) {
		t.Fatalf("b: rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
	}
	s.remove(s.a.initialSnapshot(core))
	if rep := s.d.sync(); len(rep.Rebuilt) != 0 || !slices.Contains(rep.Incomplete, core) {
		t.Fatalf("d without a base: rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
	}
	if n := s.a.written(DefaultMaxAttempts + 1); n != 0 {
		t.Errorf("a, which does not know version %d, wrote %d snapshots", top, n)
	}
	for _, n := range []*node{s.a, s.b} {
		if st, seq := n.stream(s.c.dev.ID, core); st != StatusWaiting || seq != 0 {
			t.Fatalf("%s holds c's stream as %s at %d", n.name, st, seq)
		}
	}
	if n := s.b.written(1); n != 1 {
		t.Fatalf("b wrote %d snapshots, want one", n)
	}
	got := s.b.snapshotsBy(core, s.b.dev.ID)
	s.b.wantFrontiers(got[0], s.c.dev.ID)
	s.b.eng = New(s.b.conn, s.b.club, s.b.tr)
	if n := s.b.written(3); n != 0 {
		t.Errorf("%d more snapshots after a restart", n)
	}
	if rep := s.d.sync(); !slices.Contains(rep.Rebuilt, core) || slices.Contains(rep.Incomplete, core) {
		t.Fatalf("d: rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
	}
	if s.d.has(late) {
		t.Error("d kept a change that does not count yet")
	}
	s.d.wantSettled()
	syncAll(s.a, s.b, s.d)
	converged(t, nil, s.a, s.b, s.d)

	// The selected chain reaches the version: c may write there, so its
	// segment counts, and no snapshot stands in its way.
	for s.a.club.Head().ACL.Version < top {
		if _, err := s.unchanged(); err != nil {
			t.Fatal(err)
		}
	}
	syncAll(s.a, s.b, s.d)
	for _, n := range []*node{s.a, s.b, s.d} {
		if st, seq := n.stream(s.c.dev.ID, core); st != StatusOK || seq != 1 || !n.has(late) {
			t.Errorf("%s: c's stream %s at %d, its member %v", n.name, st, seq, n.has(late))
		}
	}
	converged(t, nil, s.a, s.b, s.d)
}

// The snapshot an approving device writes to pin it (ADR 0010, section 4)
// follows the same rule: the stream of a device of the lost branch does not
// stop it, a stream stopped by anything else does.
func TestSnapshotToPinDespiteDeviceOfLostBranch(t *testing.T) {
	s, x, _ := onlyThere(t)
	for range DefaultMaxAttempts + 1 {
		s.a.sync()
	}
	if st, _ := s.a.stream(x.dev.ID, core); st != StatusQuarantined {
		t.Fatalf("x's stream is %s", st)
	}
	defer s.a.eng.withKeys()()
	before := len(s.a.snapshotsBy(core, s.a.dev.ID))
	if ok, err := s.a.eng.writeToPin(ctx, s.a.club.Chain(), core); err != nil || !ok {
		t.Fatalf("snapshot to pin: %v, %v", ok, err)
	}
	got := s.a.snapshotsBy(core, s.a.dev.ID)
	if len(got) != before+1 {
		t.Fatalf("snapshots of a: %v", got)
	}
	s.a.wantFrontiers(got[len(got)-1], x.dev.ID)
	s.remove(layout.SegmentPath(x.dev.ID, core, 1))
	if ok, err := s.a.eng.writeToPin(ctx, s.a.club.Chain(), core); err != nil || ok {
		t.Errorf("snapshot to pin without the file: %v, %v", ok, err)
	}
}

// getFails fails every GetLimited of a path with the prefix fail.
type getFails struct {
	transport.Transport
	fail string
}

func (f *getFails) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if f.fail != "" && strings.HasPrefix(path, f.fail) {
		return nil, errors.New("folder not reachable")
	}
	return f.Transport.GetLimited(ctx, path, limit)
}

// Whatever else stops a stream still stops the snapshot, also right beside a
// lost branch: only a segment this device can read and knows a lost version
// for is passed over.
func TestPeriodicSnapshotStillStopped(t *testing.T) {
	// due makes members.core due on a and returns how many snapshots a adds.
	due := func(s *branchClub) int {
		s.t.Helper()
		s.remove(s.a.initialSnapshot(core))
		return s.a.written(DefaultMaxAttempts + 1)
	}
	t.Run("file gone", func(t *testing.T) {
		s, x, _ := onlyThere(t)
		raw, err := s.mem.Get(ctx, layout.SegmentPath(x.dev.ID, core, 1))
		if err != nil {
			t.Fatal(err)
		}
		s.remove(layout.SegmentPath(x.dev.ID, core, 1))
		// A file at the next place shows the gap.
		s.mem.Put(layout.SegmentPath(x.dev.ID, core, 2), raw)
		if n := due(s); n != 0 {
			t.Errorf("%d snapshots", n)
		}
		if st, _ := s.a.stream(x.dev.ID, core); st != StatusWaiting {
			t.Errorf("x's stream is %s", st)
		}
	})
	t.Run("file not readable", func(t *testing.T) {
		s, x, _ := onlyThere(t)
		s.a.tr = &getFails{Transport: s.mem, fail: layout.SegmentPath(x.dev.ID, core, 1)}
		s.a.eng = New(s.a.conn, s.a.club, s.a.tr)
		if n := due(s); n != 0 {
			t.Errorf("%d snapshots", n)
		}
	})
	t.Run("not signed by the device", func(t *testing.T) {
		s, x, _ := onlyThere(t)
		path := layout.SegmentPath(x.dev.ID, core, 1)
		raw, err := s.mem.Get(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		raw = slices.Clone(raw)
		raw[len(raw)-1] ^= 1
		s.mem.Put(path, raw)
		if n := due(s); n != 0 {
			t.Errorf("%d snapshots", n)
		}
	})
	t.Run("device no version lists", func(t *testing.T) {
		s, x, _ := onlyThere(t)
		raw, err := s.mem.Get(ctx, layout.SegmentPath(x.dev.ID, core, 1))
		if err != nil {
			t.Fatal(err)
		}
		// A folder writer puts a file where the stream of some device would be.
		unknown := strings.Repeat("a", len(x.dev.ID))
		s.mem.Put(layout.SegmentPath(unknown, core, 1), raw)
		if n := due(s); n != 0 {
			t.Errorf("%d snapshots", n)
		}
		if st, _ := s.a.stream(unknown, core); st != StatusQuarantined {
			t.Errorf("the planted stream is %s", st)
		}
	})
	t.Run("fork within the stream", func(t *testing.T) {
		s, _, _ := aboveHead(t)
		s.b.sync()
		if ok, err := s.b.heldByLostBranch(s.c.dev.ID); err != nil || !ok {
			t.Fatalf("with the stream as it is: %v, %v", ok, err)
		}
		// As if b held c's stream at another segment than the one c's next names.
		s.b.exec(`UPDATE sync_streams SET seq = 1, hash = ? WHERE device_id = ? AND scope = ?`, strings.Repeat("0", 64), s.c.dev.ID, core)
		raw, err := s.mem.Get(ctx, layout.SegmentPath(s.c.dev.ID, core, 1))
		if err != nil {
			t.Fatal(err)
		}
		s.mem.Put(layout.SegmentPath(s.c.dev.ID, core, 2), raw)
		if ok, err := s.b.heldByLostBranch(s.c.dev.ID); err != nil || ok {
			t.Errorf("passed over: %v, %v", ok, err)
		}
	})
	t.Run("revoked device", func(t *testing.T) {
		s, _, _ := aboveHead(t)
		s.b.sync()
		if ok, err := s.b.heldByLostBranch(s.c.dev.ID); err != nil || !ok {
			t.Fatalf("before the revocation: %v, %v", ok, err)
		}
		if _, err := s.b.club.Revoke(ctx, s.c.dev.ID, nil, club.AcceptUnknown(core)); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.b.heldByLostBranch(s.c.dev.ID); err != nil || ok {
			t.Errorf("passed over: %v, %v", ok, err)
		}
	})
	t.Run("epoch the lost version does not have", func(t *testing.T) {
		s, _, top := aboveHead(t)
		s.b.sync()
		// As if the version b knows had another epoch than the segment names: it
		// does not explain the segment then.
		s.b.exec(`DELETE FROM sync_acl_branches WHERE version = ?`, top)
		if ok, err := s.b.heldByLostBranch(s.c.dev.ID); err != nil || ok {
			t.Errorf("passed over without a version %d: %v, %v", top, ok, err)
		}
	})
	t.Run("judged under the selected chain", func(t *testing.T) {
		// The device c is a coach on the selected branch: its segment of the lost
		// one names a version the chain has, and is void. The stream is not
		// stopped by it, so nothing has to be passed over.
		s, _ := promoted(t)
		s.a.sync()
		if st, _ := s.a.stream(s.c.dev.ID, core); st != StatusOK {
			t.Fatalf("c's stream is %s", st)
		}
		if ok, err := s.a.heldByLostBranch(s.c.dev.ID); err != nil || ok {
			t.Errorf("passed over: %v, %v", ok, err)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		s, x, _ := onlyThere(t)
		s.a.sync()
		stopped, cancel := context.WithCancel(ctx)
		cancel()
		lost, err := s.a.eng.lostACLs(ctx, s.a.club.Chain())
		if err != nil {
			t.Fatal(err)
		}
		s.a.tr = &getFails{Transport: s.mem, fail: layout.SegmentPath(x.dev.ID, core, 1)}
		s.a.eng = New(s.a.conn, s.a.club, s.a.tr)
		if ok, err := s.a.eng.heldByLostBranch(stopped, s.a.club.Chain(), lost, core, x.dev.ID); ok || err == nil {
			t.Errorf("passed over: %v, %v", ok, err)
		}
	})
}

// heldByLostBranch asks n's engine about the stream of device of members.core.
func (n *node) heldByLostBranch(device string) (bool, error) {
	n.t.Helper()
	n.refresh()
	chain := n.club.Chain()
	lost, err := n.eng.lostACLs(ctx, chain)
	if err != nil {
		n.t.Fatal(err)
	}
	return n.eng.heldByLostBranch(ctx, chain, lost, core, device)
}
