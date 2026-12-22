package club

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// These tests cover the revocation with the recovery kit (§17.4): a second
// root-signed version follows it, so that the revoked admin cannot stop the
// club again with a competitor of the revocation (§8.3).

var errOffline = errors.New("folder offline")

// aclHook watches the ACL files written through it. before runs before a file
// is created and can prevent that, after runs once it is there. While offline
// is set, the folder cannot be listed.
type aclHook struct {
	transport.Transport
	before, after func(path string) error
	offline       bool
}

func (h *aclHook) Create(c context.Context, path string, data []byte) error {
	watched := strings.HasPrefix(path, layout.ACLDir)
	if watched && h.before != nil {
		if err := h.before(path); err != nil {
			return err
		}
	}
	if err := h.Transport.Create(c, path, data); err != nil {
		return err
	}
	if watched && h.after != nil {
		return h.after(path)
	}
	return nil
}

func (h *aclHook) List(c context.Context, prefix string) ([]transport.FileInfo, error) {
	if h.offline {
		return nil, errOffline
	}
	return h.Transport.List(c, prefix)
}

// isVersion reports whether path is the ACL file (not the signature) of
// version n.
func isVersion(path string, n uint64) bool {
	e, ok := layout.Parse(path)
	return ok && e.Kind == layout.KindACL && e.Version == n
}

func isSignature(path string, n uint64) bool {
	return strings.HasPrefix(path, layout.ACLPath(n, [32]byte{})[:len("acl/00000000-")]) && !isVersion(path, n)
}

// mustBeFinal checks that n's chain revokes target and that a root-signed
// version without any other change follows the revocation, both only once.
func (s *forkSetup) mustBeFinal(n, target *node) {
	s.t.Helper()
	head := n.club.Head()
	d := head.Device(target.dev.ID)
	if n.club.Fork() != nil || d.Active() || head.Author != acl.AuthorRoot || head.ACL.Version != d.RevokedIn+1 {
		s.t.Fatalf("%s: head v%d by %s, %s in v%d, fork %+v", n.name, head.ACL.Version, head.Author, d.Status, d.RevokedIn, n.club.Fork())
	}
	prev := n.club.Chain()[d.RevokedIn-1]
	if !maps.Equal(head.Epochs, prev.Epochs) || len(head.Devices) != len(prev.Devices) {
		s.t.Error("the second version changes the access list")
	}
	if files := s.snapshotOf(layout.ACLPath(head.ACL.Version, head.Sum)[:len("acl/00000000-")]); len(files) != 2 {
		s.t.Errorf("%d files of version %d, want one version with its signature", len(files), head.ACL.Version)
	}
}

// After the revocation with the kit the revoked admin signs competitors of
// it. Nobody stops, also not a device that had accepted one before.
func TestRevokeWithRootIsFinal(t *testing.T) {
	s := newForkSetup(t)
	rival := s.signed(s.c, s.base, 7, nil)
	late := s.signed(s.c, rival, 8, nil)
	v, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if v.ACL.Version != 4 || v.Device(s.c.dev.ID).Active() {
		t.Errorf("returned v%d", v.ACL.Version)
	}
	s.mustBeFinal(s.a, s.c)
	head := s.a.club.Head()

	s.b.club.tr = transport.NewMemory() // b sees only c's branch at first
	mem := s.mem
	s.mem = s.b.club.tr.(*transport.Memory)
	s.publish(s.a.club.Chain()[0], s.a.club.Chain()[1], s.base, rival)
	s.mem = mem
	s.b.refresh()
	s.b.mustFollow(rival)
	s.b.club.tr = mem

	s.publish(rival, late)
	for _, n := range []*node{s.a, s.b, s.c} {
		n.refresh()
		n.mustFollow(head)
	}
	if s.c.club.Status() != StatusRevoked || s.b.club.Status() != StatusMember {
		t.Errorf("c %s, b %s", s.c.club.Status(), s.b.club.Status())
	}
	s.currentKey([]*node{s.a, s.b}, s.c)
	if _, err := s.a.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleTreasurer); err != nil {
		t.Errorf("the club cannot go on: %v", err)
	}
}

// The competitor arrives while the revocation is being written.
func TestRevokeWithRootDuringCompetitor(t *testing.T) {
	s := newForkSetup(t)
	rival := s.signed(s.c, s.base, 7, nil)
	arrived := false
	s.a.club.tr = &aclHook{Transport: s.mem, after: func(path string) error {
		if isVersion(path, 4) && !arrived {
			arrived = true
			s.publish(rival)
		}
		return nil
	}}
	if _, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); err != nil || !arrived {
		t.Fatalf("revocation: %v, arrived %v", err, arrived)
	}
	for _, n := range []*node{s.a, s.b, s.c} {
		n.refresh()
		s.mustFollowRevocation(n)
	}
}

func (s *forkSetup) mustFollowRevocation(n *node) {
	s.t.Helper()
	n.mustFollow(s.a.club.Head())
	if n.club.Head().Device(s.c.dev.ID).Active() {
		s.t.Errorf("%s: c is active", n.name)
	}
}

// Wherever the second version fails, the revocation stays valid, and the
// same call on the restarted app adds exactly what is missing. No key file
// changes, and a call when nothing is missing writes nothing.
func TestRevokeWithRootCatchesUp(t *testing.T) {
	for _, tc := range []struct {
		name string
		hook func(h *aclHook)
		// written: the second version was in the folder already.
		written bool
		// rival: c's competitor arrives before the second attempt.
		rival bool
	}{
		{name: "before the second version", hook: func(h *aclHook) {
			h.before = func(p string) error {
				if isSignature(p, 5) {
					return errOffline
				}
				return nil
			}
		}},
		{name: "competitor before the second attempt", rival: true, hook: func(h *aclHook) {
			h.before = func(p string) error {
				if isSignature(p, 5) {
					return errOffline
				}
				return nil
			}
		}},
		{name: "after the second version", written: true, hook: func(h *aclHook) {
			h.after = func(p string) error {
				h.offline = h.offline || isVersion(p, 5)
				return nil
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newForkSetup(t)
			h := &aclHook{Transport: s.mem}
			tc.hook(h)
			s.a.club.tr = h
			v, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil)
			if !errors.Is(err, errOffline) || v == nil || v.ACL.Version != 4 {
				t.Fatalf("first attempt: returned a version: %v, %v", v != nil, err)
			}
			s.a.mustFollow(v)
			s.a.reopen()
			s.a.mustFollow(v)
			if !tc.written {
				s.b.refresh()
				s.b.mustFollow(v)
			}
			if tc.rival {
				s.publish(s.signed(s.c, s.base, 7, nil))
				s.b.refresh()
				s.b.mustFork(v)
			}
			keyFiles := s.snapshotOf("keys/")

			_, err = s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil)
			if tc.written {
				if !errors.Is(err, ErrDeviceRevoked) {
					t.Fatalf("nothing was missing: %v", err)
				}
			} else if err != nil {
				t.Fatalf("second attempt: %v", err)
			}
			s.mustBeFinal(s.a, s.c)
			s.b.refresh()
			s.mustFollowRevocation(s.b)

			all := s.snapshotOf("")
			if _, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); !errors.Is(err, ErrDeviceRevoked) {
				t.Errorf("third attempt: %v", err)
			}
			if !maps.Equal(all, s.snapshotOf("")) || !maps.Equal(keyFiles, s.snapshotOf("keys/")) {
				t.Error("files were written without need")
			}
		})
	}
}

// The app ends, or loses the folder, right after the revocation itself was
// written: this device has not recorded it yet.
func TestRevokeWithRootInterruptedAfterRevocation(t *testing.T) {
	s := newForkSetup(t)
	h := &aclHook{Transport: s.mem}
	h.after = func(p string) error {
		h.offline = h.offline || isVersion(p, 4)
		return nil
	}
	s.a.club.tr = h
	if _, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); !errors.Is(err, errOffline) {
		t.Fatalf("first attempt: %v", err)
	}
	s.a.reopen()
	s.a.mustFollow(s.base)
	if _, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.mustBeFinal(s.a, s.c)
	s.currentKey([]*node{s.a, s.b}, s.c)
}

// A revocation an admin device signed is made final the same way.
func TestRevokeWithRootAfterRevoke(t *testing.T) {
	s := newForkSetup(t)
	if _, err := s.a.club.Revoke(ctx, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.mustBeFinal(s.a, s.c)
}

// Another admin's change arrives between the two versions: the second one
// follows it, and the change is kept.
func TestRevokeWithRootAfterOtherChange(t *testing.T) {
	s := newForkSetup(t)
	d := s.joins(s.a, "d")
	s.a.refresh()
	base := s.a.club.Head()
	var change *acl.Version
	s.a.club.tr = &aclHook{Transport: s.mem, after: func(path string) error {
		if !isVersion(path, base.ACL.Version+1) || change != nil {
			return nil
		}
		d.refresh()
		var err error
		change, err = d.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleTreasurer)
		return err
	}}
	if _, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); err != nil || change == nil {
		t.Fatalf("revocation: %v", err)
	}
	head := s.a.club.Head()
	if head.Author != acl.AuthorRoot || *head.Prev != change.Hash() || head.Device(s.b.dev.ID).Role != acl.RoleTreasurer {
		t.Errorf("head v%d by %s", head.ACL.Version, head.Author)
	}
	s.publish(s.signed(s.c, base, 7, nil))
	s.b.refresh()
	s.b.mustFollow(head)
}

// The kit is used on another device for a competing branch while the second
// version is written. The caller always learns that its revocation does not
// stand, or not yet, and the other decision is not overruled silently.
func TestRevokeWithRootKitUsedElsewhere(t *testing.T) {
	for _, higher := range []bool{true, false} {
		s := newForkSetup(t)
		y := s.signed(s.c, s.base, 7, nil)
		y5 := s.rootSigned(y, 8)
		other := []*acl.Version{y, y5}
		if higher {
			other = append(other, s.rootSigned(y5, 9))
		}
		arrived := false
		s.a.club.tr = &aclHook{Transport: s.mem, before: func(path string) error {
			if isSignature(path, 5) && !arrived {
				arrived = true
				s.publish(other...)
			}
			return nil
		}}
		v, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil)
		if !arrived {
			t.Fatal("setup: the other branch did not arrive")
		}
		if higher {
			if v != nil || !errors.Is(err, acl.ErrLostConcurrent) {
				t.Errorf("lost revocation: returned a version: %v, %v", v != nil, err)
			}
			s.a.mustFollow(other[2])
			continue
		}
		var fork *ForkError
		if v == nil || !errors.As(err, &fork) || !fork.Fork.RootConflict {
			t.Fatalf("tie: returned a version: %v, %v", v != nil, err)
		}
		if n := s.a.club.Head().ACL.Version; n != 5 {
			t.Errorf("head v%d", n)
		}
		// Repeating it is a decision for this device's branch.
		if _, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); err != nil {
			t.Fatal(err)
		}
		s.b.refresh()
		s.mustFollowRevocation(s.b)
	}
}

// The other kit's decision is known before the second version is signed: a
// version on that branch would confirm it, so none is written.
func TestRevokeWithRootLostBeforeSecondVersion(t *testing.T) {
	s := newForkSetup(t)
	y := s.signed(s.c, s.base, 7, nil)
	y5 := s.rootSigned(y, 8)
	lists := -1
	h := &listHook{Transport: s.mem}
	h.fn = func() {
		// The first listing after version 4 is written belongs to it; the
		// second one starts the second version.
		if lists >= 0 {
			if lists++; lists == 2 {
				s.publish(y, y5)
			}
		}
	}
	s.a.club.tr = &aclHook{Transport: h, after: func(path string) error {
		if isVersion(path, 4) && lists < 0 {
			lists = 0
		}
		return nil
	}}
	v, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil)
	if v != nil || !errors.Is(err, acl.ErrLostConcurrent) || lists < 2 {
		t.Fatalf("lost revocation: returned a version: %v, %v", v != nil, err)
	}
	s.a.mustFollow(y5)
	if files := s.snapshotOf("acl/00000006"); len(files) != 0 {
		t.Error("a version on the other branch was written")
	}
}

// competeOnce publishes vs right after version n of the access list is there.
func (s *forkSetup) competeOnce(n uint64, fn func()) *aclHook {
	done := false
	return &aclHook{Transport: s.mem, after: func(path string) error {
		if isVersion(path, n) && !done {
			done = true
			fn()
		}
		return nil
	}}
}

// The kit signed a competitor of the revocation elsewhere, e.g. another
// revocation, and it is known before the second version is signed: the person
// learns of it, and only the repeated call decides.
func TestRevokeWithRootDuringRootCompetitor(t *testing.T) {
	s := newForkSetup(t)
	rival := s.rootSigned(s.base, 8)
	s.a.club.tr = s.competeOnce(4, func() { s.publish(rival) })
	v, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil)
	var fork *ForkError
	if v == nil || v.ACL.Version != 4 || !errors.As(err, &fork) || fork.Fork.Tip(rival.Hash()) == nil {
		t.Fatalf("returned a version: %v, %v", v != nil, err)
	}
	if files := s.snapshotOf("acl/00000005"); len(files) != 0 {
		t.Fatal("a second version was written")
	}
	s.a.mustFork(v)
	if _, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.mustBeFinal(s.a, s.c)
	s.b.refresh()
	s.mustFollowRevocation(s.b)
}

// The first attempt failed for another reason, and the other use of the kit
// arrives before the second one: that call reports it, the next one decides.
func TestRevokeWithRootRetryMeetsRootCompetitor(t *testing.T) {
	s := newForkSetup(t)
	s.a.club.tr = &aclHook{Transport: s.mem, before: func(p string) error {
		if isSignature(p, 5) {
			return errOffline
		}
		return nil
	}}
	if _, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); !errors.Is(err, errOffline) {
		t.Fatalf("first attempt: %v", err)
	}
	s.a.club.tr = s.mem
	s.publish(s.rootSigned(s.base, 8))
	if v, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); v != nil || !errors.Is(err, ErrACLFork) {
		t.Fatalf("second attempt: returned a version: %v, %v", v != nil, err)
	}
	if files := s.snapshotOf("acl/00000005"); len(files) != 0 {
		t.Fatal("a second version was written")
	}
	s.a.reopen() // the fork stays known
	if _, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.mustBeFinal(s.a, s.c)
}

// Knowing a fork is not knowing the other use of the kit in it: that one is
// first seen by the repeated call, which reports it. The next one decides.
func TestRevokeWithRootRetryMeetsNewDecisionInKnownFork(t *testing.T) {
	s := newForkSetup(t)
	s.a.club.tr = &aclHook{Transport: s.mem, before: func(p string) error {
		if isSignature(p, 5) {
			return errOffline
		}
		return nil
	}}
	if _, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); !errors.Is(err, errOffline) {
		t.Fatalf("first attempt: %v", err)
	}
	s.a.club.tr = s.mem
	revocation := s.a.club.Head()
	s.publish(s.signed(s.c, s.base, 7, nil))
	s.a.refresh()
	s.a.mustFork(revocation)
	s.publish(s.rootSigned(s.base, 8))
	if v, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); v != nil || !errors.Is(err, ErrACLFork) {
		t.Fatalf("second attempt: returned a version: %v, %v", v != nil, err)
	}
	if files := s.snapshotOf("acl/00000005"); len(files) != 0 {
		t.Fatal("a second version was written")
	}
	if _, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.mustBeFinal(s.a, s.c)
}

// During a known fork the kit signs an equally high version on the other
// branch while this device writes version 5, the revocation or (retry) the
// one that confirms it: version 6 would outweigh it, so it waits for the
// next call.
func TestRevokeWithRootTieWhileWriting(t *testing.T) {
	t.Run("revocation", func(t *testing.T) { testTieWhileWriting(t, false) })
	t.Run("retry", func(t *testing.T) { testTieWhileWriting(t, true) })
}

func testTieWhileWriting(t *testing.T, retry bool) {
	s := newForkSetup(t)
	y := s.signed(s.c, s.base, 7, nil)
	if retry {
		s.a.club.tr = &aclHook{Transport: s.mem, before: func(p string) error {
			if isSignature(p, 5) {
				return errOffline
			}
			return nil
		}}
		if _, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); !errors.Is(err, errOffline) {
			t.Fatalf("first attempt: %v", err)
		}
	} else if _, err := s.a.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleTreasurer); err != nil {
		t.Fatal(err)
	}
	s.publish(y)
	s.a.club.tr = s.competeOnce(5, func() { s.publish(s.rootSigned(y, 8)) })
	own := s.a.club.Head()
	s.a.refresh()
	s.a.mustFork(own)

	v, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil)
	var fork *ForkError
	if v == nil || v.ACL.Version != 5 || !errors.As(err, &fork) || !fork.Fork.RootConflict {
		t.Fatalf("returned a version: %v, %v", v != nil, err)
	}
	if files := s.snapshotOf("acl/00000006"); len(files) != 0 {
		t.Fatal("a further version was written")
	}
	if _, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.b.refresh()
	s.mustFollowRevocation(s.b)
}

// A kit decision that arrives after the check, while a version is written,
// loses to it. The caller learns which one: also if the revocation itself
// was that version.
func TestRevokeWithRootReportsOutvotedDecision(t *testing.T) {
	t.Run("by the revocation", func(t *testing.T) { testOutvoted(t, true) })
	t.Run("by the second version", func(t *testing.T) { testOutvoted(t, false) })
}

func testOutvoted(t *testing.T, byRevocation bool) {
	s := newForkSetup(t)
	if byRevocation {
		// The revocation is version 5 and decides for a's version 4.
		if _, err := s.a.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleTreasurer); err != nil {
			t.Fatal(err)
		}
	}
	rival := s.rootSigned(s.base, 8)
	s.a.club.tr = s.competeOnce(5, func() { s.publish(rival) })
	v, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil)
	var lost *OutvotedError
	if v == nil || !errors.As(err, &lost) || len(lost.Versions) != 1 || lost.Versions[0].Sum != rival.Sum {
		t.Fatalf("returned a version: %v, %v", v != nil, err)
	}
	s.mustBeFinal(s.a, s.c)
	// Reported once: it is known as lost now.
	if _, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); !errors.Is(err, ErrDeviceRevoked) || errors.As(err, &lost) {
		t.Errorf("repeated: %v", err)
	}
}

// The first use of the kit for a revocation meets a fork in which it already
// signed a version on another branch: it writes nothing, whether the device
// is still active or an admin device revoked it.
func TestRevokeWithRootDoesNotOutweighKnownDecision(t *testing.T) {
	for _, revoked := range []bool{false, true} {
		s := newForkSetup(t)
		var own *acl.Version
		var err error
		if revoked {
			own, err = s.a.club.Revoke(ctx, s.c.dev.ID, nil)
		} else {
			own, err = s.a.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleTreasurer)
		}
		if err != nil {
			t.Fatal(err)
		}
		y := s.signed(s.c, s.base, 7, nil)
		own5 := s.rootSigned(own, 8)
		s.publish(own5)
		s.a.refresh()
		s.publish(y, s.rootSigned(y, 9))
		s.a.refresh()
		s.a.mustFork(own5)
		all := s.snapshotOf("")
		if v, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); v != nil || !errors.Is(err, ErrACLFork) {
			t.Errorf("revoked %v: returned a version: %v, %v", revoked, v != nil, err)
		}
		if !maps.Equal(all, s.snapshotOf("")) {
			t.Errorf("revoked %v: files were written", revoked)
		}
	}
}

// A later fork has nothing to do with a revocation that is final: repeating
// the revocation does not decide it, on whatever side this device is.
func TestRevokeWithRootFinalBeforeLaterFork(t *testing.T) {
	s := newForkSetup(t)
	d := s.joins(s.a, "d")
	s.a.refresh()
	if _, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.b.refresh()
	final := s.a.club.Head()
	x := s.signed(s.a, final, 7, nil)
	s.publish(x)
	s.a.refresh()
	s.publish(s.signed(d, final, 8, nil))
	for n, head := range map[*node]*acl.Version{s.a: x, s.b: final} {
		n.refresh()
		n.mustFork(head)
		all := s.snapshotOf("")
		if v, err := n.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); v != nil || !errors.Is(err, ErrDeviceRevoked) {
			t.Errorf("%s: returned a version: %v, %v", n.name, v != nil, err)
		}
		if !maps.Equal(all, s.snapshotOf("")) {
			t.Errorf("%s: files were written", n.name)
		}
		n.refresh()
		n.mustFork(head)
	}
}

// The recorded cutoff never changes. A caller that asks for another one is
// told so, whether the second version is missing or not.
func TestRevokeWithRootOtherCutoff(t *testing.T) {
	s := newForkSetup(t)
	revoked, err := s.a.club.Revoke(ctx, s.c.dev.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	same := revoked.Device(s.c.dev.ID).Cutoff
	hash := s.base.Hash()
	other := maps.Clone(same)
	other[core] = acl.Cutoff{Seq: 3, Hash: &hash}

	v, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, other)
	if v == nil || !errors.Is(err, ErrCutoffRecorded) || errors.Is(err, ErrDeviceRevoked) {
		t.Fatalf("second version missing: returned a version: %v, %v", v != nil, err)
	}
	s.mustBeFinal(s.a, s.c)
	if v, err = s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, other); v != nil || !errors.Is(err, ErrCutoffRecorded) || !errors.Is(err, ErrDeviceRevoked) {
		t.Errorf("nothing missing: returned a version: %v, %v", v != nil, err)
	}
	if _, err = s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, same); !errors.Is(err, ErrDeviceRevoked) || errors.Is(err, ErrCutoffRecorded) {
		t.Errorf("the recorded cutoff: %v", err)
	}
	if !maps.EqualFunc(s.a.club.Head().Device(s.c.dev.ID).Cutoff, same, acl.Cutoff.Equal) {
		t.Error("the cutoff changed")
	}
}

// Repeating the revocation cannot decide where this device's own head is not
// the end of a branch: a competitor arrived together with a change on top of
// the revocation, or before this device recorded the revocation. The kit
// then decides for the named branch (Recover), which makes it final too.
func TestRevokeWithRootNeedsNamedBranch(t *testing.T) {
	for _, unrecorded := range []bool{false, true} {
		s := newForkSetup(t)
		d := s.joins(s.a, "d")
		s.a.refresh()
		base := s.a.club.Head()
		n := base.ACL.Version + 1
		var hook *aclHook
		var branch string
		hook = s.competeOnce(n, func() {
			d.refresh()
			branch = d.club.Head().Hash()
			if unrecorded {
				hook.offline = true
			} else {
				change, err := d.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleTreasurer)
				if err != nil {
					t.Fatal(err)
				}
				branch = change.Hash()
			}
			s.publish(s.signed(s.c, base, 7, nil))
		})
		s.a.club.tr = hook
		want := ErrACLFork
		if unrecorded {
			want = errOffline
		}
		if v, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); (v == nil) != unrecorded || !errors.Is(err, want) {
			t.Fatalf("first attempt: returned a version: %v, %v", v != nil, err)
		}
		s.a.reopen()
		if v, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); v != nil || !errors.Is(err, ErrACLFork) {
			t.Fatalf("second attempt: returned a version: %v, %v", v != nil, err)
		}
		s.a.recover(s.kit, branch)
		s.b.refresh()
		s.mustFollowRevocation(s.b)
		if _, err := s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil); !errors.Is(err, ErrDeviceRevoked) {
			t.Errorf("after the decision: %v", err)
		}
	}
}

// listHook runs fn before acl/ is listed.
type listHook struct {
	transport.Transport
	fn func()
}

func (l *listHook) List(c context.Context, prefix string) ([]transport.FileInfo, error) {
	if prefix == layout.ACLDir {
		l.fn()
	}
	return l.Transport.List(c, prefix)
}
