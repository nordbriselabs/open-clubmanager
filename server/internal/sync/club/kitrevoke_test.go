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
