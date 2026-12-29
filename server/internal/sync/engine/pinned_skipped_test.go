package engine

import (
	"slices"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The tests of this file start and rebuild scopes on a device that lacks the
// key of a skipped epoch (§9, ADR 0009): it is not needed. The key of any
// other epoch is.

// badKeyFiles are the states of a key file that gives its device no key.
var badKeyFiles = []string{"missing", "unreadable", "foreign"}

// spoilKey puts n's key file of epoch e of members.core into state and
// removes the copy n has. It returns what puts the file back.
func (n *node) spoilKey(mem *transport.Memory, e uint64, state string) (putBack func()) {
	n.t.Helper()
	path := layout.KeyPath(core, e, n.dev.ID)
	old, err := mem.Get(ctx, path)
	if err == nil {
		if err := mem.Delete(ctx, path); err != nil {
			n.t.Fatal(err)
		}
	}
	switch state {
	case "unreadable":
		mem.Put(path, []byte("of another branch"))
	case "foreign":
		w, err := keys.Wrap(randomKey(n.t), n.dev.AgeRecipient())
		if err != nil {
			n.t.Fatal(err)
		}
		mem.Put(path, w)
	}
	n.exec(`DELETE FROM sync_keys WHERE scope = ? AND epoch = ?`, core, e)
	return func() { mem.Put(path, old) }
}

// spoilKeyInTurn puts n's key file of epoch e of members.core into every state
// of badKeyFiles, last at the end, and runs check in each. A device that waits
// for the key keeps waiting, so all states are checked on one device. It
// returns what puts the original file back.
func (n *node) spoilKeyInTurn(mem *transport.Memory, e uint64, last string, check func()) (putBack func()) {
	n.t.Helper()
	i := slices.Index(badKeyFiles, last)
	if i < 0 {
		n.t.Fatalf("setup: unknown state %q", last)
	}
	for _, state := range slices.Concat(badKeyFiles[i+1:], badKeyFiles[:i+1]) {
		n.t.Logf("key file of epoch %d: %s", e, state)
		restore := n.spoilKey(mem, e, state)
		if putBack == nil {
			putBack = restore // later calls find the spoiled file
		}
		check()
	}
	return putBack
}

// wantNoKey checks that n lacks the key of epoch e of members.core, and
// whether e is skipped in its chain.
func (n *node) wantNoKey(e uint64, skipped bool) {
	n.t.Helper()
	if k, err := n.club.ScopeKey(ctx, core, e); err == nil {
		n.t.Fatalf("setup: %s has the key %x of epoch %d", n.name, k[:4], e)
	}
	if got := club.SkippedEpoch(n.club.Chain(), core, e); got != skipped {
		n.t.Fatalf("setup: epoch %d skipped on %s: %v, want %v", e, n.name, got, skipped)
	}
}

// skippedClub is a club of a and b (board) in which skip epochs of
// members.core after the first one are skipped, since files lay there when a
// revoked a device. b, an admin device, lacks their keys: the files have its
// name. Both wrote a member after that.
func skippedClub(t *testing.T, skip uint64) (mem *transport.Memory, a, b *node) {
	t.Helper()
	mem = transport.NewMemory()
	a, b = newNode(t, "a", mem), newNode(t, "b", mem)
	c := newNode(t, "c", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	a.admit(c, acl.RoleBoard)
	a.member(1, "Before", "Epoch")
	syncAll(a, b, c)
	for e := uint64(2); e < 2+skip; e++ {
		mem.Put(layout.KeyPath(core, e, b.dev.ID), []byte("of another branch"))
	}
	v, err := a.club.Revoke(ctx, c.dev.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if v.Epochs[core] != 2+skip {
		t.Fatalf("setup: epoch %d", v.Epochs[core])
	}
	b.refresh()
	for e := uint64(2); e < 2+skip; e++ {
		b.wantNoKey(e, true)
	}
	a.member(2, "After", "A")
	b.member(3, "After", "B")
	syncAll(a, b)
	converged(t, nil, a, b)
	return mem, a, b
}

// joinPinned admits d on b with a checkpoint of the given kind for members.core.
// For kind "snapshot" the app's own approval pins a snapshot of the current
// epoch, so nothing d loads needs an earlier key.
func joinPinned(t *testing.T, b, d *node, kind string) {
	t.Helper()
	if kind == "streams" {
		b.admitPinned(d, acl.RoleBoard, nil)
		return
	}
	c := b.writeSnapshot(core, 1, nil)
	if _, err := b.eng.Approve(ctx, d.dev.ID, b.request(d, acl.RoleBoard)); err != nil {
		t.Fatal(err)
	}
	wantPinned(t, b.tr, b.finish(d).Scopes[core], c.path)
}

// An admin device without the keys of two skipped epochs admits a device with
// a checkpoint: the scope starts there, without a warning.
func TestPinnedStartWithoutSkippedKey(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"streams", "snapshot"} {
		for _, state := range badKeyFiles {
			t.Run(kind+" "+state, func(t *testing.T) {
				mem, a, b := skippedClub(t, 2)
				d := newNode(t, "d", mem)
				joinPinned(t, b, d, kind)
				for _, e := range []uint64{2, 3} {
					d.spoilKey(mem, e, state)
				}
				rep := d.sync()
				for _, e := range []uint64{2, 3} {
					d.wantNoKey(e, true)
				}
				if len(rep.Starts) != 0 || len(rep.Incomplete) != 0 {
					t.Fatalf("starts %+v, incomplete %v", rep.Starts, rep.Incomplete)
				}
				if n := d.count(`SELECT COUNT(*) FROM members`); n != 3 {
					t.Errorf("%d of 3 members", n)
				}
				d.member(4, "New", "Device")
				syncAll(a, b, d)
				converged(t, nil, a, b, d)
			})
		}
	}
}

// The key of an epoch that was the current one in some version is needed,
// also beside a skipped one and if the pinned snapshot does not use it: the
// scope waits with a warning and starts once the key is there.
func TestPinnedStartWaitsForUsedKey(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind, name string
		epoch      uint64
		last       string // the state the key file is in before it is put back
	}{
		{"streams", "earlier", 1, "missing"},
		{"streams", "current", 3, "unreadable"},
		{"snapshot", "earlier", 1, "foreign"},
		{"snapshot", "current", 3, "missing"},
	} {
		t.Run(tc.kind+" "+tc.name, func(t *testing.T) {
			mem, a, b := skippedClub(t, 1)
			d := newNode(t, "d", mem)
			joinPinned(t, b, d, tc.kind)
			putBack := d.spoilKeyInTurn(mem, tc.epoch, tc.last, func() {
				d.wantNoKey(2, true)
				d.wantNoKey(tc.epoch, false)
				for range 2 {
					wantIncomplete(t, d, d.sync(), ScopeStart{Reason: StartScopeKey, SecurityWarning: true})
				}
			})
			putBack()
			if rep := d.sync(); len(rep.Starts) != 0 || len(rep.Incomplete) != 0 {
				t.Fatalf("starts %+v, incomplete %v", rep.Starts, rep.Incomplete)
			}
			syncAll(a, b, d)
			converged(t, nil, a, b, d)
		})
	}
}

// Segments and snapshots that name a skipped epoch do not count, also on
// devices that have its key.
func TestSkippedEpochNeverCounts(t *testing.T) {
	t.Parallel()
	mem := transport.NewMemory()
	a, b, c := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "c", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	a.admit(c, acl.RoleBoard)
	syncAll(a, b, c)
	mem.Put(layout.KeyPath(core, 2, layout.RootRecipient), []byte("of another branch"))
	if _, err := a.club.Revoke(ctx, c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	b.refresh()
	b.member(1, "Counts", "B")
	syncAll(a, b)

	fr := b.frontiers(core)
	last := fr[b.dev.ID]
	mem.Put(layout.SegmentPath(b.dev.ID, core, last.Seq+1),
		b.craft(craft{scope: core, seq: last.Seq + 1, prev: last.Hash, epoch: 2, ops: []op.Op{memberOp("m2", "0000019a1b2c-0002", 2)}}))
	// The oldest one, so that a joining device would take it first.
	path, _ := b.sealSnapshotEpoch(core, 2, b.club.Head().ACL.Version, "000000000001-0000", nil, map[string]segment.Frontier{})
	d := newNode(t, "d", mem)
	a.admitPinned(d, acl.RoleBoard, nil)
	for _, n := range []*node{a, d} {
		if _, err := n.club.ScopeKey(ctx, core, 2); err != nil || !club.SkippedEpoch(n.club.Chain(), core, 2) {
			t.Fatalf("setup: %s: %v", n.name, err)
		}
		if rep := n.sync(); len(rep.Starts) != 0 || len(rep.Incomplete) != 0 {
			t.Errorf("%s: starts %+v, incomplete %v", n.name, rep.Starts, rep.Incomplete)
		}
		if got := n.voids(b, core); !strings.HasSuffix(got, " "+VoidEpoch) {
			t.Errorf("%s: void segments %q", n.name, got)
		}
		if n.has("m2") || n.count(`SELECT COUNT(*) FROM members`) != 1 {
			t.Errorf("%s: the segment of the skipped epoch counts", n.name)
		}
		if n.issueOf(path) != snapInvalid || n.coreBase() == path {
			t.Errorf("%s: the snapshot of the skipped epoch counts", n.name)
		}
	}
}

// After a revocation the scopes are rebuilt from the pinned base, though the
// key of the epoch the revocation skipped is missing.
func TestPinnedRebuildWithoutSkippedKey(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"streams", "snapshot"} {
		for _, state := range badKeyFiles {
			t.Run(kind+" "+state, func(t *testing.T) {
				var a, b, j *node
				var path string
				if kind == "streams" {
					a, b, j = rebuildStreamsClub(t)
					path = a.initialSnapshot(core)
				} else {
					var c *base
					a, b, j, c = rebuildClub(t, false)
					path = c.path
				}
				mem := a.tr.(*transport.Memory)
				mem.Put(layout.KeyPath(core, 2, layout.RootRecipient), []byte("of another branch"))
				revoke(t, a, b)
				own := ownChange(j)
				j.spoilKey(mem, 2, state)
				rep := j.sync()
				j.wantNoKey(2, true)
				if len(rep.Starts) != 0 {
					t.Errorf("starts %+v", rep.Starts)
				}
				wantRebuilt(t, j, rep, path, own)
				syncAll(a, j)
				converged(t, nil, a, j)
			})
		}
	}
}

// lostRevocation is a fork in which d followed the branch that loses. There
// b revokes c in epoch 2, which d has the key of, and writes a member. On the
// chosen branch a revokes c as well and skips epoch 2, as b's key files are
// there: d lacks the key that branch names for it. d has a member of its own
// that it sent before the fork, and one it has not sent.
func lostRevocation(t *testing.T) (s *branchClub, bad string, own []string) {
	t.Helper()
	s = newBranchClub(t, acl.RoleBoard)
	own = append(own, s.d.member(2, "Sent", "Before").ID)
	syncAll(s.d, s.a, s.b, s.c)
	v, err := s.b.club.Revoke(ctx, s.c.dev.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.d)
	bad = s.b.member(3, "Lost", "Branch").ID
	s.follow(s.b, s.d)
	if !s.d.has(bad) || club.SkippedEpoch(s.d.club.Chain(), core, 2) {
		t.Fatal("setup: d does not follow b into epoch 2")
	}
	s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.club.Revoke(ctx, s.c.dev.ID, nil) })
	if e := s.a.club.Head().Epochs[core]; e != 3 {
		t.Fatalf("setup: epoch %d", e)
	}
	own = append(own, s.d.member(4, "Not", "Sent").ID)
	return s, bad, own
}

// wantFollowed checks that d rebuilt members.core for the chosen branch: what
// does not count is gone, and its own changes stay and reach the others.
func (s *branchClub) wantFollowed(rep *Report, bad string, own []string) {
	s.t.Helper()
	if !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 || len(rep.Starts) != 0 {
		s.t.Fatalf("rebuilt %v, incomplete %v, starts %+v", rep.Rebuilt, rep.Incomplete, rep.Starts)
	}
	if s.d.has(bad) {
		s.t.Error("d still has the member of the lost branch")
	}
	s.d.wantSettled()
	syncAll(s.d, s.a)
	for _, n := range []*node{s.d, s.a} {
		for _, m := range own {
			if !n.has(m) {
				s.t.Errorf("%s lacks a member of d", n.name)
			}
		}
	}
	converged(s.t, nil, s.a, s.d)
}

// A member device rebuilds after a fork without the key of an epoch that is
// skipped on the chosen branch and used on the one it left.
func TestForkRebuildWithoutSkippedKey(t *testing.T) {
	t.Parallel()
	s, bad, own := lostRevocation(t)
	s.d.refresh()
	s.d.wantNoKey(2, true)
	s.wantFollowed(s.d.sync(), bad, own)
}

// The key of a used epoch keeps the rebuild waiting, also beside a skipped
// one: no data changes, and it goes on once the key is there. A device an
// earlier app version left waiting for the key of a skipped epoch has the same
// stored state, and goes on the same way.
func TestForkRebuildWaitsForUsedKey(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		epoch uint64
		last  string // the state the key file is in before it is put back
	}{
		// TestForkRebuildEpochUsedOnlyOnChosenBranch goes on after "missing".
		{"earlier", 1, "unreadable"},
		{"current", 3, "foreign"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, bad, own := lostRevocation(t)
			before := s.d.dump()
			putBack := s.d.spoilKeyInTurn(s.mem, tc.epoch, tc.last, func() {
				for range 2 {
					rep := s.d.sync()
					s.d.wantNoKey(2, true)
					s.d.wantNoKey(tc.epoch, false)
					wantStarts(t, rep, ScopeStart{Scope: core, Reason: StartScopeKey, SecurityWarning: true})
					if len(rep.Rebuilt) != 0 || !slices.Contains(rep.Incomplete, core) {
						t.Errorf("rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
					}
					if p := s.d.pending()[core]; p.reason != StartScopeKey || !p.warning {
						t.Errorf("pending %+v", p)
					}
					if after := s.d.dump(); after != before {
						t.Fatalf("data changed while waiting:\n--- before\n%s\n--- after\n%s", before, after)
					}
				}
			})
			putBack()
			s.d.attach(s.d.club)
			s.wantFollowed(s.d.sync(), bad, own)
		})
	}
}

// An epoch that is skipped on the branch d left, but used on the chosen one,
// is judged by the chosen one: d waits for its key.
func TestForkRebuildEpochUsedOnlyOnChosenBranch(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleBoard)
	s.mem.Put(layout.KeyPath(core, 2, s.d.dev.ID), []byte("of another branch"))
	v, err := s.b.club.Revoke(ctx, s.c.dev.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.d)
	bad := s.b.member(3, "Lost", "Branch").ID
	s.follow(s.b, s.d)
	if !s.d.has(bad) {
		t.Fatal("setup: d does not follow b")
	}
	s.d.wantNoKey(2, true)

	// a does not see b's key files yet either, so it takes epoch 2.
	s.choose([]*acl.Version{v}, func() (*acl.Version, error) {
		files, err := s.mem.List(ctx, layout.KeysDir)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if en, ok := layout.Parse(f.Path); ok && en.Epoch > 1 {
				if err := s.mem.Delete(ctx, f.Path); err != nil {
					return nil, err
				}
			}
		}
		return s.a.club.Revoke(ctx, s.c.dev.ID, nil)
	})
	if e := s.a.club.Head().Epochs[core]; e != 2 {
		t.Fatalf("setup: epoch %d", e)
	}
	own := s.d.member(4, "Not", "Sent").ID

	// Neither d's key file nor a copy of it (§9) has arrived.
	files, err := s.mem.List(ctx, "keys/"+string(core)+"/2/"+s.d.dev.ID)
	if err != nil || len(files) == 0 {
		t.Fatalf("setup: key files of d: %v, %v", files, err)
	}
	var putBack []func()
	for _, f := range files {
		putBack = append(putBack, s.remove(f.Path))
	}
	rep := s.d.sync()
	s.d.wantNoKey(2, false)
	wantStarts(t, rep, ScopeStart{Scope: core, Reason: StartScopeKey, SecurityWarning: true})
	if len(rep.Rebuilt) != 0 || !s.d.has(bad) {
		t.Errorf("rebuilt %v without the key of a used epoch", rep.Rebuilt)
	}
	for _, put := range putBack {
		put()
	}
	s.wantFollowed(s.d.sync(), bad, []string{own})
}
