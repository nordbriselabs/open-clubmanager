package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file cover periodic snapshots while a stream is stopped by
// a segment of a branch of the ACL the root key decided against (§15.1
// "Periodic snapshots", ADR 0004 section 7).

// onlyThere is a club in which the device x was admitted on the lost branch
// only and wrote a member there, which b and d applied. It is no admin, so that it
// could not write snapshots there (mayHoldForged, lostadmin_test.go).
func onlyThere(t *testing.T) (s *branchClub, x *node, member string) {
	t.Helper()
	s = newBranchClub(t, acl.RoleCoach)
	x = newNode(t, "x", s.mem)
	before := s.b.club.Head().ACL.Version
	s.b.admit(x, acl.RoleSecretary)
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
	t.Parallel()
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
	t.Parallel()
	s, late, top := aboveHead(t)
	// b rebuilds while the base is there; d comes back when it is gone.
	if rep := s.b.sync(); !slices.Contains(rep.Rebuilt, core) || s.b.has(late) {
		t.Fatalf("b: rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
	}
	s.remove(s.a.initialSnapshot(core))
	if rep := s.d.sync(); len(rep.Rebuilt) != 0 || !slices.Contains(rep.Incomplete, core) {
		t.Fatalf("d without a base: rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
	}
	// c is still on the lost branch. Its last version is gone before a saw it.
	if v := s.c.club.Head(); v.ACL.Version != top {
		t.Fatalf("c is at version %d, want %d", v.ACL.Version, top)
	} else {
		s.forgets(s.a, v)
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
	t.Parallel()
	s, x, _ := onlyThere(t)
	for range DefaultMaxAttempts + 1 {
		s.a.sync()
	}
	if st, _ := s.a.stream(x.dev.ID, core); st != StatusQuarantined {
		t.Fatalf("x's stream is %s", st)
	}
	defer s.a.eng.withKeys()()
	before := len(s.a.snapshotsBy(core, s.a.dev.ID))
	if ok, err := s.a.eng.writeToPin(ctx, s.a.club.Chain(), core, "", false); err != nil || !ok {
		t.Fatalf("snapshot to pin: %v, %v", ok, err)
	}
	got := s.a.snapshotsBy(core, s.a.dev.ID)
	if len(got) != before+1 {
		t.Fatalf("snapshots of a: %v", got)
	}
	s.a.wantFrontiers(got[len(got)-1], x.dev.ID)
	s.remove(layout.SegmentPath(x.dev.ID, core, 1))
	if ok, err := s.a.eng.writeToPin(ctx, s.a.club.Chain(), core, "", false); err != nil || ok {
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
	t.Parallel()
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
		s.a.sync()
		if ok, err := s.a.heldByLostBranch(x.dev.ID); err != nil || !ok {
			t.Fatalf("with the file as it is: %v, %v", ok, err)
		}
		// Readable when the stream was pulled, and no more when the snapshot is due.
		s.a.eng.Tr = &getFails{Transport: s.mem, fail: layout.SegmentPath(x.dev.ID, core, 1)}
		if ok, err := s.a.heldByLostBranch(x.dev.ID); err != nil || ok {
			t.Errorf("passed over: %v, %v", ok, err)
		}
		if stop, err := s.a.eng.streamsStop(ctx, s.a.club.Chain(), core); err != nil || !stop {
			t.Errorf("the snapshot is not stopped: %v, %v", stop, err)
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
	t.Run("prev names another segment", func(t *testing.T) {
		s, _, _ := aboveHead(t)
		s.b.sync()
		c := s.c.dev.ID
		if ok, err := s.b.heldByLostBranch(c); err != nil || !ok {
			t.Fatalf("with the stream as it is: %v, %v", ok, err)
		}
		// The first segment of a stream names none before it. As if b had
		// verified another stream of c than the one this file starts.
		other := strings.Repeat("0", 64)
		s.b.exec(`UPDATE sync_streams SET hash = ? WHERE device_id = ? AND scope = ?`, other, c, core)
		if ok, err := s.b.heldByLostBranch(c); err != nil || ok {
			t.Errorf("a first segment passed over after another one: %v, %v", ok, err)
		}

		// c, which has not heard of the decision, writes a second segment on
		// the lost branch. With b at the first one, the second is the held file.
		s.c.member(3, "Second", "Segment")
		if _, err := s.c.eng.Sync(ctx); err != nil {
			t.Fatal(err)
		}
		raw, err := s.mem.Get(ctx, layout.SegmentPath(c, core, 1))
		if err != nil {
			t.Fatal(err)
		}
		first, err := segment.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		at := `UPDATE sync_streams SET seq = 1, hash = ? WHERE device_id = ? AND scope = ?`
		s.b.exec(at, first.Hash(), c, core)
		if ok, err := s.b.heldByLostBranch(c); err != nil || !ok {
			t.Fatalf("the second segment after the first: %v, %v", ok, err)
		}
		// A fork within the stream: b holds another first segment than the one
		// c's second names.
		s.b.exec(at, other, c, core)
		if ok, err := s.b.heldByLostBranch(c); err != nil || ok {
			t.Errorf("passed over: %v, %v", ok, err)
		}
	})
	t.Run("file above the size limit", func(t *testing.T) {
		s, x, _ := onlyThere(t)
		s.a.sync()
		if ok, err := s.a.heldByLostBranch(x.dev.ID); err != nil || !ok {
			t.Fatalf("with the file as it is: %v, %v", ok, err)
		}
		path := layout.SegmentPath(x.dev.ID, core, 1)
		raw, err := s.mem.Get(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		// x's segment with bytes after it, one more than a segment may have.
		s.mem.Put(path, append(slices.Clone(raw), make([]byte, segment.MaxFile+1-len(raw))...))
		tr := &readsOf{Transport: s.mem, path: path}
		s.a.tr = tr
		s.a.eng = New(s.a.conn, s.a.club, s.a.tr)
		if ok, err := s.a.heldByLostBranch(x.dev.ID); err != nil || ok {
			t.Errorf("passed over: %v, %v", ok, err)
		}
		// The file is not read beyond the size of a segment.
		if tr.whole != 0 || !slices.Equal(tr.limits, []int64{segment.MaxFile}) {
			t.Errorf("%d reads without a limit, limits %v, want one read of at most %d bytes", tr.whole, tr.limits, segment.MaxFile)
		}
		if n := due(s); n != 0 {
			t.Errorf("%d snapshots", n)
		}
	})
	t.Run("seq of another place", func(t *testing.T) {
		s, _, _ := aboveHead(t)
		s.b.sync()
		if ok, err := s.b.heldByLostBranch(s.c.dev.ID); err != nil || !ok {
			t.Fatalf("with the stream as it is: %v, %v", ok, err)
		}
		// As if b's position in c's stream were one further, with nothing else
		// changed: the file at the next place is c's first one again, which
		// fits in all but the place it names.
		s.b.exec(`UPDATE sync_streams SET seq = 1 WHERE device_id = ? AND scope = ?`, s.c.dev.ID, core)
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
	t.Run("no lost version with that number", func(t *testing.T) {
		s, _, top := aboveHead(t)
		s.b.sync()
		// As if b had never stored the version the segment names: nothing
		// explains the segment then.
		s.forgets(s.b, s.c.club.Head())
		if ok, err := s.b.heldByLostBranch(s.c.dev.ID); err != nil || ok {
			t.Errorf("passed over without a version %d: %v, %v", top, ok, err)
		}
	})
	t.Run("lost version without the write right", func(t *testing.T) {
		s, _, _ := aboveHead(t)
		s.b.sync()
		c := s.c.dev.ID
		if ok, err := s.b.heldByLostBranch(c); err != nil || !ok {
			t.Fatalf("with the versions as they are: %v, %v", ok, err)
		}
		// As if c had been a coach on the lost branch too: listed there with the
		// key that signed the segment, but without rw on members.core.
		s.b.alterLost(func(a *acl.ACL) {
			if !a.Perm(c, core).CanWrite() {
				t.Fatalf("version %d gives c %q", a.Version, a.Perm(c, core))
			}
			a.Device(c).Role = acl.RoleCoach
			if p := a.Perm(c, core); p == "" || p.CanWrite() {
				t.Fatalf("a coach has %q on members.core", p)
			}
		})
		if ok, err := s.b.heldByLostBranch(c); err != nil || ok {
			t.Errorf("passed over: %v, %v", ok, err)
		}
	})
	t.Run("lost version with another epoch", func(t *testing.T) {
		s, _, _ := aboveHead(t)
		s.b.sync()
		if ok, err := s.b.heldByLostBranch(s.c.dev.ID); err != nil || !ok {
			t.Fatalf("with the versions as they are: %v, %v", ok, err)
		}
		// As if the lost branch had rotated the key of the scope: the epoch the
		// segment header names is not the one of the version it names.
		s.b.alterLost(func(a *acl.ACL) { a.Epochs[core]++ })
		if ok, err := s.b.heldByLostBranch(s.c.dev.ID); err != nil || ok {
			t.Errorf("passed over: %v, %v", ok, err)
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
	t.Run("quarantined stream of a device the head lists", func(t *testing.T) {
		s, _, top := aboveHead(t)
		s.b.sync()
		c := s.c.dev.ID
		if ok, err := s.b.heldByLostBranch(c); err != nil || !ok {
			t.Fatalf("while the version lies above the head: %v, %v", ok, err)
		}
		// The selected chain reaches the version the segment names, with c
		// active in it: the chain judges the segment now. As if b had put the
		// stream into quarantine, which pullStream does not look at again.
		for s.a.club.Head().ACL.Version < top {
			if _, err := s.unchanged(); err != nil {
				t.Fatal(err)
			}
		}
		s.b.exec(`UPDATE sync_streams SET status = ? WHERE device_id = ? AND scope = ?`, StatusQuarantined, c, core)
		if ok, err := s.b.heldByLostBranch(c); err != nil || ok {
			t.Errorf("passed over: %v, %v", ok, err)
		}
		if head := s.b.club.Head(); head.ACL.Version < top || !head.ACL.Perm(c, core).CanWrite() {
			t.Fatalf("b's head is version %d, c has %q there", head.ACL.Version, head.ACL.Perm(c, core))
		}
		s.remove(s.a.initialSnapshot(core))
		if n := s.b.written(DefaultMaxAttempts + 1); n != 0 {
			t.Errorf("%d snapshots", n)
		}
		if st, seq := s.b.stream(c, core); st != StatusQuarantined || seq != 0 {
			t.Fatalf("c's stream is %s at %d", st, seq)
		}
	})
	t.Run("cancelled while reading", func(t *testing.T) {
		s, x, _ := onlyThere(t)
		s.a.sync()
		lost, err := s.a.eng.lostACLs(ctx, s.a.club.Chain())
		if err != nil {
			t.Fatal(err)
		}
		// The context ends in the read of the held file, not before: everything
		// up to it has run.
		reading, cancel := context.WithCancel(ctx)
		defer cancel()
		tr := &cancelsGet{Transport: s.mem, path: layout.SegmentPath(x.dev.ID, core, 1), cancel: cancel}
		s.a.tr = tr
		s.a.eng = New(s.a.conn, s.a.club, s.a.tr)
		ok, err := s.a.eng.heldByLostBranch(reading, s.a.club.Chain(), lost, core, x.dev.ID)
		if ok || !errors.Is(err, context.Canceled) {
			t.Errorf("passed over: %v, %v", ok, err)
		}
		if tr.reads != 1 {
			t.Errorf("%d reads of the held file", tr.reads)
		}
	})
}

// readsOf records how the file at path is read: whole, or up to which limits.
type readsOf struct {
	transport.Transport
	path   string
	whole  int
	limits []int64
}

func (r *readsOf) Get(ctx context.Context, path string) ([]byte, error) {
	if path == r.path {
		r.whole++
	}
	return r.Transport.Get(ctx, path)
}

func (r *readsOf) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if path == r.path {
		r.limits = append(r.limits, limit)
	}
	return r.Transport.GetLimited(ctx, path, limit)
}

// cancelsGet ends the context of the caller while the file at path is read.
type cancelsGet struct {
	transport.Transport
	path   string
	cancel func()
	reads  int
}

func (c *cancelsGet) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if path != c.path {
		return c.Transport.GetLimited(ctx, path, limit)
	}
	c.reads++
	c.cancel()
	return nil, ctx.Err()
}

// alterLost rewrites the versions of the ACL n knows outside its chain, as if
// the lost branch had said something else.
func (n *node) alterLost(fn func(*acl.ACL)) {
	n.t.Helper()
	rows, err := n.conn.Query(`SELECT hash, body FROM sync_acl_branches WHERE hash NOT IN (SELECT hash FROM sync_acl)`)
	if err != nil {
		n.t.Fatal(err)
	}
	bodies := map[string][]byte{}
	for rows.Next() {
		var hash string
		var body []byte
		if err := rows.Scan(&hash, &body); err != nil {
			n.t.Fatal(err)
		}
		bodies[hash] = body
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil || len(bodies) == 0 {
		n.t.Fatalf("%d versions outside the chain: %v", len(bodies), err)
	}
	for hash, body := range bodies {
		var a acl.ACL
		if err := wire.DecodeStrict(body, &a); err != nil {
			n.t.Fatal(err)
		}
		fn(&a)
		raw, err := json.Marshal(&a)
		if err != nil {
			n.t.Fatal(err)
		}
		n.exec(`UPDATE sync_acl_branches SET body = ? WHERE hash = ?`, raw, hash)
	}
	lost, err := n.eng.lostACLs(ctx, n.club.Chain())
	if err != nil || len(lost) != len(bodies) {
		n.t.Fatalf("%d of %d altered versions can be read: %v", len(lost), len(bodies), err)
	}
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
