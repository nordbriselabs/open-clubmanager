package club

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// These tests cover what a device does about a fork of the access list
// (§8.3, §8.4): it stops, remembers the fork, and goes on only once the
// recovery kit decided. The choice itself is tested in package acl.

// forkSetup is a club with two admin devices a and c and the coach b, all at
// version 3.
type forkSetup struct {
	t       *testing.T
	mem     *transport.Memory
	a, b, c *node
	kit     string
	base    *acl.Version
}

func newForkSetup(t *testing.T) *forkSetup {
	t.Helper()
	mem := transport.NewMemory()
	s := &forkSetup{t: t, mem: mem, a: newNode(t, "a", mem), b: newNode(t, "b", mem), c: newNode(t, "c", mem)}
	kit := s.a.create("TSV")
	s.kit = kit.Text()
	kit.Wipe()
	s.a.admit(s.b, acl.RoleCoach)
	s.a.admit(s.c, acl.RoleBoard)
	for _, n := range []*node{s.a, s.b, s.c} {
		n.refresh()
	}
	s.base = s.a.club.Head()
	return s
}

// signed returns a valid version after prev, signed by n and changed by fn.
func (s *forkSetup) signed(n *node, prev *acl.Version, ms uint64, fn func(a *acl.ACL)) *acl.Version {
	s.t.Helper()
	next := prev.Next(n.dev.ID, hlc.Timestamp{MS: ms})
	if fn != nil {
		fn(next)
	}
	raw, sig, err := acl.Sign(next, n.dev.Sign)
	if err != nil {
		s.t.Fatal(err)
	}
	v, err := acl.Verify(s.a.club.Genesis(), prev, raw, sig)
	if err != nil {
		s.t.Fatal(err)
	}
	return v
}

func (s *forkSetup) publish(vs ...*acl.Version) {
	s.t.Helper()
	for _, v := range vs {
		if err := publish(ctx, s.mem, v); err != nil {
			s.t.Fatal(err)
		}
	}
}

func (s *forkSetup) remove(v *acl.Version) {
	s.t.Helper()
	for _, p := range []string{v.Path(), layout.SigPath(v.Path())} {
		if err := s.mem.Delete(ctx, p); err != nil {
			s.t.Fatal(err)
		}
	}
}

// reopen restarts n on conn (its own database if nil).
func (n *node) reopen() {
	n.t.Helper()
	c, err := Open(ctx, n.conn, n.dev, n.tr)
	if err != nil {
		n.t.Fatal(err)
	}
	n.club = c
}

func (n *node) mustFork(head *acl.Version) {
	n.t.Helper()
	if n.club.Fork() == nil || n.club.Head().Sum != head.Sum {
		n.t.Fatalf("%s: head v%d, fork %+v", n.name, n.club.Head().ACL.Version, n.club.Fork())
	}
}

func (n *node) mustFollow(head *acl.Version) {
	n.t.Helper()
	if n.club.Fork() != nil || n.club.Head().Sum != head.Sum {
		n.t.Fatalf("%s: head v%d, fork %+v", n.name, n.club.Head().ACL.Version, n.club.Fork())
	}
}

func (n *node) recover(kit, branch string) *acl.Version {
	n.t.Helper()
	v, err := n.club.Recover(ctx, kit, "", "", branch)
	if err != nil {
		n.t.Fatalf("%s recover: %v", n.name, err)
	}
	return v
}

// A competing version that would have won by hash, whose rival is gone from
// the folder afterwards, moves nobody: after two refreshes and a restart the
// device is on its branch and approvals stay refused. The same holds when
// the competing file is gone instead.
func TestForkIsRemembered(t *testing.T) {
	for _, gone := range []string{"own", "competing"} {
		t.Run(gone+" file deleted", func(t *testing.T) {
			s := newIssueSetup(t)
			first := s.a.club.Head()
			own, err := s.a.club.ChangeRole(ctx, s.a.dev.ID, acl.RoleBoard)
			if err != nil {
				t.Fatal(err)
			}
			rival := concurrentVersion(t, s.a, first, own)
			s.put(rival)
			s.a.refresh()
			s.a.mustFork(own)
			drop := own
			if gone == "competing" {
				drop = rival
			}
			for _, p := range []string{drop.Path(), layout.SigPath(drop.Path())} {
				if err := s.mem.Delete(ctx, p); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				if r := s.a.refresh(); r.Reorged || r.Fork == nil {
					t.Fatalf("refresh: %+v", r)
				}
			}
			s.a.reopen()
			s.a.mustFork(own) // from local state alone
			s.a.club.Now = s.b.club.Now
			s.refused()
			s.a.mustFork(own)

			// The way out needs no deleted file either: what another device
			// needs is written again.
			root := s.a.recover(s.kit, "")
			s.a.mustFollow(root)
			fresh := newNode(t, "f", s.mem)
			c, _, err := RecoverNew(ctx, fresh.conn, fresh.dev, s.mem, s.kit, "F", "PC", "")
			if err != nil || c.Chain()[1].Sum != own.Sum {
				t.Fatalf("new device after the resolution: %v", err)
			}
		})
	}
}

// A club that went on after a fork an older app decided by hash: with the
// update every device keeps its access list, keys and unsent changes, stops,
// and one use of the recovery kit continues the club where it was.
func TestForkDecidedByHashBeforeTheUpdate(t *testing.T) {
	s := newForkSetup(t)
	v4, err := s.a.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleTreasurer)
	if err != nil {
		t.Fatal(err)
	}
	v5 := s.a.lowerRole(s.b.dev.ID, acl.RoleSecretary)
	all := []*node{s.a, s.b, s.c}
	for _, n := range all {
		n.refresh()
		if _, err := n.conn.Exec(`INSERT INTO sync_outbox (scope, hlc, op) VALUES (?, '0000019a1b2c-0009', '{}')`, db.ScopeMembersCore); err != nil {
			t.Fatal(err)
		}
	}
	// The loser of that time is still in the folder.
	s.publish(s.signed(s.c, s.base, 7, nil))
	keysBefore := len(s.b.cachedScopes())
	for _, n := range all {
		n.reopen()
		n.refresh()
		n.mustFork(v5)
		if n.club.Status() != StatusMember {
			t.Errorf("%s is %s", n.name, n.club.Status())
		}
	}
	root := s.a.recover(s.kit, "")
	for _, n := range all {
		if r := n.refresh(); r.Reorged {
			t.Errorf("%s left its access list", n.name)
		}
		n.mustFollow(root)
		if n.club.Chain()[3].Sum != v4.Sum || queryInt(t, n.conn, `SELECT COUNT(*) FROM sync_outbox`) != 1 {
			t.Errorf("%s lost state", n.name)
		}
	}
	if len(s.b.cachedScopes()) != keysBefore {
		t.Error("b lost scope keys")
	}
	if _, err := s.a.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard); err != nil {
		t.Errorf("role change after the resolution: %v", err)
	}
	// New epochs work as well: b loses read access.
	if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
		t.Errorf("revocation after the resolution: %v", err)
	}
}

// a revokes the admin c, which signs a competing version based on the one
// before. Nobody follows either until the kit decides; then c is out, and
// nothing c signs later on its branch counts.
func TestForkWithRevocationInOneBranch(t *testing.T) {
	for _, revocationFirst := range []bool{true, false} {
		s := newForkSetup(t)
		rival := s.signed(s.c, s.base, 7, nil)
		var revoked *acl.Version
		if revocationFirst {
			var err error
			if revoked, err = s.a.club.Revoke(ctx, s.c.dev.ID, nil); err != nil {
				t.Fatal(err)
			}
			s.b.refresh() // b saw the revocation before the fork
			s.publish(rival)
			s.b.refresh()
			s.b.mustFork(revoked)
		} else {
			s.publish(rival)
			s.b.refresh() // b saw c's version before the fork
			revoked = s.signed(s.a, s.base, 8, func(a *acl.ACL) {
				d := a.Device(s.c.dev.ID)
				d.Status, d.RevokedIn, d.Cutoff = acl.StatusRevoked, a.Version, map[db.Scope]acl.Cutoff{}
				for _, sc := range db.Scopes {
					d.Cutoff[sc] = acl.Cutoff{}
				}
			})
			s.publish(revoked)
			s.b.refresh()
			s.b.mustFork(rival)
		}
		s.a.refresh()
		if _, err := s.a.club.Revoke(ctx, s.c.dev.ID, nil); !errors.Is(err, ErrACLFork) {
			t.Fatalf("revocation during the fork: %v", err)
		}
		root := s.a.recover(s.kit, revoked.Hash())
		late := s.signed(s.c, rival, 9, nil)
		s.publish(late, s.signed(s.c, s.base, 10, nil))
		for _, n := range []*node{s.a, s.b, s.c} {
			n.refresh()
			n.mustFollow(root)
		}
		if s.c.club.Status() != StatusRevoked || s.b.club.Status() != StatusMember {
			t.Errorf("c %s, b %s", s.c.club.Status(), s.b.club.Status())
		}
		// b keeps the version it had accepted, for a later check.
		left, err := BranchLeftAt(ctx, s.b.conn)
		if err != nil || (left != nil) == revocationFirst {
			t.Errorf("b left its branch at %v, %v", left, err)
		}
		if !revocationFirst && queryString(t, s.b.conn, `SELECT hash FROM sync_acl_branches WHERE left_at IS NOT NULL`) != rival.Hash() {
			t.Error("the old pin is not kept")
		}
	}
}

// A competing version that arrives while a writes its own: a stays on the
// version it signed, and nothing depends on which file it saw first.
func TestForkFoundRightAfterPublishing(t *testing.T) {
	s := newForkSetup(t)
	rival := s.signed(s.c, s.base, 7, nil)
	arrived := false
	s.a.club.tr = &onACLCreate{Transport: s.mem, fn: func() {
		if !arrived {
			arrived = true
			s.publish(rival)
		}
	}}
	v, err := s.a.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleTreasurer)
	if err != nil || !arrived {
		t.Fatalf("role change: %v", err)
	}
	s.a.mustFork(v)
	s.b.refresh()
	s.b.mustFork(s.base)
}

// The kit was used on both branches: it has to be used once more.
func TestForkKitUsedOnBothBranches(t *testing.T) {
	s := newForkSetup(t)
	x, y := s.signed(s.a, s.base, 7, nil), s.signed(s.c, s.base, 8, nil)
	s.publish(x)
	s.a.refresh()
	rx := s.rootSigned(x, 9)
	s.publish(y, rx, s.rootSigned(y, 10))
	all := []*node{s.a, s.b, s.c}
	for _, n := range all {
		n.refresh()
		if f := n.club.Fork(); f == nil || !f.RootConflict {
			t.Fatalf("%s: fork %+v", n.name, f)
		}
	}
	s.a.mustFork(x)
	v := s.a.recover(s.kit, rx.Hash())
	if v.ACL.Version != 6 || s.a.club.Chain()[3].Sum != x.Sum {
		t.Fatalf("resolution v%d", v.ACL.Version)
	}
	for _, n := range all {
		n.refresh()
		n.mustFollow(v)
	}
}

// If the kit extended c's branch further while it is used on a, c's branch
// stands: a follows it, and the caller learns that its version does not.
func TestForkKitUsedElsewhereMeanwhile(t *testing.T) {
	s := newForkSetup(t)
	x, y := s.signed(s.a, s.base, 7, nil), s.signed(s.c, s.base, 8, nil)
	s.publish(x)
	s.a.refresh()
	s.publish(y)
	y5 := s.rootSigned(y, 9)
	y6 := s.rootSigned(y5, 10)
	arrived := false
	s.a.club.tr = &onACLCreate{Transport: s.mem, fn: func() {
		if !arrived {
			arrived = true
			s.publish(y5, y6)
		}
	}}
	if _, err := s.a.club.Recover(ctx, s.kit, "", "", ""); !errors.Is(err, acl.ErrLostConcurrent) || !arrived {
		t.Fatalf("recover: %v", err)
	}
	s.a.mustFollow(y6)
	if at, err := BranchLeftAt(ctx, s.a.conn); err != nil || at == nil {
		t.Fatalf("a does not say that it left its branch: %v, %v", at, err)
	}
}

// rootSigned signs the version after prev with the root key.
func (s *forkSetup) rootSigned(prev *acl.Version, ms uint64) *acl.Version {
	s.t.Helper()
	kit, err := s.a.club.openKit(s.kit)
	if err != nil {
		s.t.Fatal(err)
	}
	defer kit.Wipe()
	raw, sig, err := acl.Sign(prev.Next(acl.AuthorRoot, hlc.Timestamp{MS: ms}), kit.Root.Sign)
	if err != nil {
		s.t.Fatal(err)
	}
	v, err := acl.Verify(s.a.club.Genesis(), prev, raw, sig)
	if err != nil {
		s.t.Fatal(err)
	}
	return v
}

// Choosing a branch the kit extended less far than the others signs as many
// versions as it takes to outweigh them.
func TestForkResolutionOutweighsLongerBranches(t *testing.T) {
	s := newForkSetup(t)
	x, y := s.signed(s.a, s.base, 7, nil), s.signed(s.c, s.base, 8, nil)
	s.publish(x)
	s.a.refresh()
	s.publish(y)
	// Below y: two branches the kit extended up to version 8, and version 5.
	low := s.signed(s.c, y, 22, nil)
	s.publish(low)
	for i := range uint64(2) {
		v := s.signed(s.c, y, 20+i, nil)
		s.publish(v)
		for j := range uint64(3) {
			v = s.rootSigned(v, 30+j)
			s.publish(v)
		}
	}
	s.a.refresh()
	s.a.mustFork(x) // the kit chose y's side, but no chain up to its versions
	if _, err := s.a.club.Recover(ctx, s.kit, "", "", ""); !errors.Is(err, ErrACLFork) {
		t.Fatalf("a is on none of the branches: %v", err)
	}
	if tip := s.a.club.Fork().Tip(low.Hash()); tip == nil || tip.Rival != 8 {
		t.Fatalf("tip %+v", tip)
	}
	first := s.a.recover(s.kit, low.Hash())
	if first.ACL.Version != 6 || s.a.club.Fork() != nil || s.a.club.Head().ACL.Version != 9 {
		t.Fatalf("first v%d, head v%d, fork %+v", first.ACL.Version, s.a.club.Head().ACL.Version, s.a.club.Fork())
	}
	s.b.refresh()
	s.b.mustFollow(s.a.club.Head())
}

// onACLCreate runs fn before a file is created in acl/.
type onACLCreate struct {
	transport.Transport
	fn func()
}

func (o *onACLCreate) Create(c context.Context, path string, data []byte) error {
	if e, ok := layout.Parse(path); ok && e.Kind == layout.KindACLSig {
		o.fn()
	}
	return o.Transport.Create(c, path, data)
}

// A device before the fork, or a new one, follows no branch: the person has
// to name it, and nothing is written or left behind until then.
func TestForkBranchHasToBeNamed(t *testing.T) {
	s := newForkSetup(t)
	x, y := s.signed(s.a, s.base, 7, nil), s.signed(s.c, s.base, 8, nil)
	s.publish(x, y)
	s.b.refresh()
	s.b.mustFork(s.base)
	before, err := s.mem.List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	var fork *ForkError
	if _, err := s.b.club.Recover(ctx, s.kit, "", "", ""); !errors.As(err, &fork) || len(fork.Fork.Tips) != 2 {
		t.Fatalf("without a branch: %v", err)
	}
	if _, err := s.b.club.Recover(ctx, s.kit, "", "", s.base.Hash()); !errors.Is(err, ErrUnknownBranch) {
		t.Fatalf("not a branch: %v", err)
	}
	d := newNode(t, "d", s.mem)
	for branch, want := range map[string]error{"": ErrACLFork, "sha256:x": ErrUnknownBranch} {
		if _, _, err := RecoverNew(ctx, d.conn, d.dev, s.mem, s.kit, "D", "PC", branch); !errors.Is(err, want) {
			t.Fatalf("new device, branch %q: %v", branch, err)
		}
		if n := queryInt(t, d.conn, `SELECT (SELECT COUNT(*) FROM sync_club) + (SELECT COUNT(*) FROM sync_acl) + (SELECT COUNT(*) FROM sync_acl_branches)`); n != 0 {
			t.Fatal("the new device kept state of the club")
		}
	}
	if after, _ := s.mem.List(ctx, ""); len(after) != len(before) {
		t.Fatalf("%d files written", len(after)-len(before))
	}
	c, v, err := RecoverNew(ctx, d.conn, d.dev, s.mem, s.kit, "D", "PC", y.Hash())
	if err != nil || !c.Head().IsAdmin(d.dev.ID) || *v.Prev != y.Hash() {
		t.Fatalf("new device with a branch: %v", err)
	}
	s.b.refresh()
	s.b.mustFollow(v)
	// Decided meanwhile: a choice made before is refused.
	if _, err := s.a.club.Recover(ctx, s.kit, "", "", x.Hash()); !errors.Is(err, ErrUnknownBranch) {
		t.Fatalf("choice after the decision: %v", err)
	}
}

// The own branch has a version this device stopped before: it is not
// confirmed silently, the person names the branch.
func TestForkOwnBranchWentOn(t *testing.T) {
	s := newForkSetup(t)
	x, y := s.signed(s.a, s.base, 7, nil), s.signed(s.c, s.base, 8, nil)
	s.publish(x)
	s.a.refresh()
	x2 := s.signed(s.c, x, 9, nil)
	s.publish(y, x2)
	s.a.refresh()
	s.a.mustFork(x)
	if _, err := s.a.club.Recover(ctx, s.kit, "", "", ""); !errors.Is(err, ErrACLFork) {
		t.Fatalf("without a branch: %v", err)
	}
	s.a.mustFollow(s.a.recover(s.kit, x2.Hash()))
}

// If the first version of the recovery is published and a further one
// fails, the device is in the access list: it keeps the club, shows the
// fork, and the recovery is repeated there.
func TestRecoverNewKeepsClubAfterPublishing(t *testing.T) {
	s := newForkSetup(t)
	x, y := s.signed(s.a, s.base, 7, nil), s.signed(s.c, s.base, 8, nil)
	low := s.signed(s.c, y, 22, nil)
	s.publish(x, y, low)
	for i := range uint64(2) {
		v := s.signed(s.c, y, 20+i, nil)
		s.publish(v)
		for j := range uint64(3) {
			v = s.rootSigned(v, 30+j)
			s.publish(v)
		}
	}
	d := newNode(t, "d", s.mem)
	n := 0
	offline := &failBefore{Transport: s.mem, part: "acl/00000007", fn: func(string) error { n++; return errors.New("folder offline") }}
	c, v, err := RecoverNew(ctx, d.conn, d.dev, offline, s.kit, "D", "PC", low.Hash())
	if n == 0 {
		t.Fatal("setup: the second version did not fail")
	}
	if err != nil || c == nil || v == nil || c.Fork() == nil {
		t.Fatalf("club not kept: %v", err)
	}
	offline.part = ""
	d.club = c
	d.recover(s.kit, v.Hash())
	if c.Fork() != nil || !c.Head().IsAdmin(d.dev.ID) {
		t.Fatalf("after the second attempt: %+v", c.Fork())
	}

	// Already listed, and only the branch is missing: kept as well.
	s2 := newForkSetup(t)
	s2.publish(s2.signed(s2.a, s2.base, 7, nil), s2.signed(s2.c, s2.base, 8, nil))
	if err := s2.b.club.forgetNew(ctx); err != nil {
		t.Fatal(err)
	}
	c, v, err = RecoverNew(ctx, s2.b.conn, s2.b.dev, s2.mem, s2.kit, "B", "PC", "")
	if !errors.Is(err, ErrACLFork) || c == nil || v != nil || queryInt(t, s2.b.conn, `SELECT COUNT(*) FROM sync_club`) != 1 {
		t.Fatalf("listed device: %v, %v", c, err)
	}
}

// The kit was used on both sides of a fork below the branch that wins the
// outer one: a device with a pinned checkpoint keeps its chain and goes on
// refreshing, also when the competing version itself is root-signed. After
// the decision it follows a chain that is shorter than its pinned version.
func TestPinnedDeviceWithTiedDecision(t *testing.T) {
	s := newForkSetup(t)
	c1, c2 := s.rootSigned(s.base, 7), s.signed(s.a, s.base, 8, nil)
	s.publish(c2)
	s.a.refresh()
	d := s.joins(s.a, "d") // pins version 5, on c2
	pinned := d.club.Head()
	if pinned.ACL.Version != 5 {
		t.Fatalf("setup: v%d", pinned.ACL.Version)
	}
	p, q := s.signed(s.a, c1, 9, nil), s.signed(s.a, c1, 10, nil)
	s.publish(c1, p, q, s.rootSigned(p, 11), s.rootSigned(q, 12))
	d.refresh()
	d.mustFork(pinned)

	s = newForkSetup(t)
	x, y := s.signed(s.a, s.base, 7, nil), s.signed(s.c, s.base, 8, nil)
	s.publish(x)
	s.a.refresh()
	if _, err := s.a.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleTreasurer); err != nil {
		t.Fatal(err)
	}
	d = s.joins(s.a, "d") // pins version 6, on x
	root := s.rootSigned(y, 9)
	s.publish(y, root)
	d.refresh()
	d.mustFollow(root)
	next := s.signed(s.c, root, 10, nil)
	last := s.signed(s.c, next, 11, nil)
	s.publish(next, last)
	d.refresh()
	d.mustFollow(last)
}

// A device that types its confirmation code while the ACL is forked waits
// instead of failing its join, and finishes it after the decision.
func TestJoinWaitsDuringFork(t *testing.T) {
	s := newPinSetup(t)
	code := s.write(s.honest(nil))
	// b has not seen the version that admits it: it only sees the fork.
	chain := s.a.club.Chain()
	if _, err := s.b.conn.Exec(`UPDATE sync_club SET acl_version = 1, acl_hash = ?, status = 'joining'`, chain[0].Hash()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.b.conn.Exec(`DELETE FROM sync_acl WHERE version > 1`); err != nil {
		t.Fatal(err)
	}
	s.b.reopen()
	if err := publish(ctx, s.mem, concurrentVersion(t, s.a, chain[0], chain[1])); err != nil {
		t.Fatal(err)
	}
	s.b.refresh()
	s.b.mustFork(chain[0])
	s.fix()
	if st, err := s.b.club.EnterCheckpointCode(ctx, code); err != nil || st.State != CheckpointConfirmed {
		t.Fatalf("code during the fork: %+v, %v", st, err)
	}
	s.rootAfter(chain[1])
	s.b.refresh()
	if st, err := s.b.club.JoinStep(ctx); err != nil || st.State != CheckpointPinned {
		t.Fatalf("after the decision: %+v, %v", st, err)
	}
}

// Restoring a backup from before the fork does not forget it, also when the
// competing file is gone and when the marks were only remembered; a backup
// of a branch the kit decided against does not bring it back.
func TestRestoreKeepsFork(t *testing.T) {
	s := newForkSetup(t)
	before := backupOf(t, s.a.conn)
	own, err := s.a.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleTreasurer)
	if err != nil {
		t.Fatal(err)
	}
	own5 := s.a.lowerRole(s.b.dev.ID, acl.RoleSecretary)
	onOwn := backupOf(t, s.a.conn)
	rival := s.signed(s.c, s.base, 7, nil)
	s.publish(rival)
	s.a.refresh()
	s.a.mustFork(own5)
	s.remove(rival)

	conn, reason := restoreOver(t, s.a.conn, before)
	if reason != "" {
		t.Fatalf("blocked: %s", reason)
	}
	restored := &node{t: t, name: "restored", conn: conn, dev: s.a.dev, tr: s.mem}
	restored.reopen()
	restored.mustFork(own5)
	restored.refresh()
	restored.mustFork(own5)

	// Over a database without a club the marks are remembered.
	plain, _ := restoreOver(t, s.a.conn, backupOf(t, newNode(t, "p", s.mem).conn))
	conn, reason = restoreOver(t, plain, before)
	if reason != "" {
		t.Fatalf("restore over remembered marks: %s", reason)
	}
	restored.conn = conn
	restored.reopen()
	restored.mustFork(own5)

	// The kit decides for c's version, which leaves a at a lower version than
	// before. Its old state does not come back with the backup.
	s.publish(rival)
	s.c.refresh()
	root := s.c.recover(s.kit, rival.Hash())
	if _, err := s.a.conn.Exec(`INSERT INTO sync_streams (device_id, scope, seq, hash, own_checked) VALUES (?, 'inventory', 1, 'sha256:x', 1)`, s.a.dev.ID); err != nil {
		t.Fatal(err)
	}
	// So is what vouches for snapshots; an ordinary refresh keeps it.
	const vouched = `SELECT (SELECT COUNT(*) FROM sync_own_snapshots) * 100 + (SELECT COUNT(*) FROM sync_scopes WHERE accepted IS NOT NULL AND accepted != 'unproven') * 10
		+ (SELECT COUNT(*) FROM sync_scopes WHERE accepted = 'unproven')`
	record := func(conn *sql.DB) {
		t.Helper()
		for _, q := range []string{
			`INSERT INTO sync_own_snapshots (path, scope, hash) VALUES ('p', 'finance', 'h')`,
			`INSERT OR REPLACE INTO sync_scopes (scope, snapshot, hash, accepted, assumed) VALUES ('finance', 'p', 'h', 'proven', '{}'), ('inventory', 'q', 'h', 'unproven', '{"d":1}')`,
		} {
			if _, err := conn.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
	}
	record(s.b.conn)
	was := queryInt(t, s.b.conn, vouched)
	if s.b.refresh(); queryInt(t, s.b.conn, vouched) != was {
		t.Error("a refresh without a change of branch forgot own snapshots")
	}
	record(s.a.conn)
	if r := s.a.refresh(); !r.Reorged {
		t.Fatal("a did not follow the decision")
	}
	if n := queryInt(t, s.a.conn, vouched); n != 1 {
		t.Errorf("after the change of branch: %d, want 1", n)
	}
	if n := queryInt(t, s.a.conn, `SELECT (SELECT assumed IS NULL FROM sync_scopes WHERE scope = 'finance') + (SELECT assumed = '{"d":1}' FROM sync_scopes WHERE scope = 'inventory')`); n != 2 {
		t.Error("the proof of the branch left still counts, or what is known was forgotten")
	}
	conn, reason = restoreOver(t, s.a.conn, onOwn)
	if reason != "" {
		t.Fatalf("backup of the branch left: blocked %s", reason)
	}
	restored.conn = conn
	restored.reopen()
	restored.mustFollow(root)
	if at, err := BranchLeftAt(ctx, conn); err != nil || at == nil {
		t.Errorf("left at %v, %v", at, err)
	}
	if n := queryInt(t, conn, `SELECT COUNT(*) FROM sync_acl_branches WHERE hash IN (?, ?) AND left_at IS NOT NULL`, own.Hash(), own5.Hash()); n != 2 {
		t.Errorf("%d of 2 old versions kept", n)
	}
	// The restored data comes from that branch: it has to be checked again,
	// also when the replaced database had done so.
	if n := queryInt(t, s.a.conn, `SELECT COUNT(*) FROM sync_streams WHERE own_checked = 1`); n != 0 {
		t.Error("an own stream counts as checked after the branch was left")
	}
	for _, q := range []string{
		`UPDATE sync_acl_branches SET recheck = 'done' WHERE recheck = 'due'`,
		`UPDATE sync_streams SET own_checked = 1`,
	} {
		if _, err := s.a.conn.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for name, backup := range map[string]string{"on the lost branch": onOwn, "after it": backupOf(t, s.a.conn)} {
		conn, reason := restoreOver(t, s.a.conn, backup)
		if reason != "" {
			t.Fatalf("%s: blocked %s", name, reason)
		}
		if n := queryInt(t, conn, `SELECT COUNT(*) FROM sync_acl_branches WHERE hash IN (?, ?) AND recheck = 'due'`, own.Hash(), own5.Hash()); n != 2 {
			t.Errorf("%s: %d of 2 versions due", name, n)
		}
		if n := queryInt(t, conn, `SELECT COUNT(*) FROM sync_streams WHERE own_checked = 1`); n != 0 {
			t.Errorf("%s: an own stream counts as checked", name)
		}
	}
}

// A device that sees a fork only after the kit decided it remembers all
// versions that lost, those with the same number and later ones of a branch
// too, and has nothing to check.
func TestDecidedForkIsRemembered(t *testing.T) {
	s := newForkSetup(t)
	chosen := s.signed(s.a, s.base, 5, nil)
	s.publish(chosen)
	s.a.refresh()
	for ms := range uint64(12) {
		v := s.signed(s.c, s.base, 10+ms, nil)
		s.publish(v, s.signed(s.c, v, 50+ms, nil))
	}
	s.a.refresh()
	root := s.a.recover(s.kit, chosen.Hash())
	for range 2 {
		s.b.refresh()
		s.b.mustFollow(root)
		if n := queryInt(t, s.b.conn, `SELECT COUNT(*) * 100 + COUNT(recheck) * 10 + COUNT(left_at) FROM sync_acl_branches WHERE version = ? AND hash != ?`,
			chosen.ACL.Version, chosen.Hash()); n != 1200 {
			t.Errorf("remembered versions: %d, want 1200 (all 12, not accepted before)", n)
		}
		if n := queryInt(t, s.b.conn, `SELECT COUNT(*) FROM sync_acl_branches WHERE version > ?`, chosen.ACL.Version); n != 12 {
			t.Errorf("later versions of the branches: %d, want 12", n)
		}
	}
}

// A database whose chain another version of the same number replaces was on
// that version without having left it: its data is due to be checked too. A
// scope pending for a revocation in one database stays so in the restored one,
// and one unchecked in either of them stays unchecked.
func TestRestoreChecksReplacedChain(t *testing.T) {
	s := newForkSetup(t)
	backup := backupOf(t, s.a.conn)
	other := s.signed(s.a, s.base, 5, nil)
	mine := s.signed(s.a, s.base, 6, nil)
	replace := func(conn *sql.DB, v *acl.Version, branch int) {
		t.Helper()
		for _, q := range []struct {
			q    string
			args []any
		}{
			{`INSERT INTO sync_acl (version, hash, body, sig) VALUES (?, ?, ?, ?)`, []any{v.ACL.Version, v.Hash(), v.Raw, v.Sig}},
			{`UPDATE sync_club SET acl_version = ?, acl_hash = ?`, []any{v.ACL.Version, v.Hash()}},
			{`INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, reason, acl_branch, unchecked) VALUES ('finance', 'dev-b', 'finance', 'no_base', ?1, ?1)`, []any{branch}},
		} {
			if _, err := conn.Exec(q.q, q.args...); err != nil {
				t.Fatal(err)
			}
		}
	}
	old, err := db.Open(ctx, backup)
	if err != nil {
		t.Fatal(err)
	}
	replace(old, other, 0)
	backup = backupOf(t, old)
	old.Close()
	replace(s.a.conn, mine, 1)
	conn, reason := restoreOver(t, s.a.conn, backup)
	if reason != "" {
		t.Fatalf("blocked: %s", reason)
	}
	if n := queryInt(t, conn, `SELECT COUNT(*) FROM sync_acl_branches WHERE hash = ? AND recheck = 'due'`, other.Hash()); n != 1 {
		t.Error("the replaced version is not due to be checked")
	}
	if n := queryInt(t, conn, `SELECT acl_branch FROM sync_rebuild_pending WHERE scope = 'finance'`); n != 0 {
		t.Error("the pending rebuild after a revocation became one after a branch was left")
	}
	if n := queryInt(t, conn, `SELECT unchecked FROM sync_rebuild_pending WHERE scope = 'finance'`); n != 1 {
		t.Error("the restore made unchecked data count as checked")
	}
}
