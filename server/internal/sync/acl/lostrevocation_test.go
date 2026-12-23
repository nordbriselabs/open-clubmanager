package acl

import (
	"errors"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// by signs the version after prev as d, or with the root key for nil.
func (f *fixture) by(d *identity.Device, prev *Version, ms uint64, edit func(a *ACL)) *Version {
	f.t.Helper()
	author, key := AuthorRoot, f.root.Sign
	if d != nil {
		author, key = d.ID, d.Sign
	}
	a := prev.Next(author, hlc.Timestamp{MS: ms})
	if edit != nil {
		edit(a)
	}
	return f.mustVerify(prev, a, key)
}

func revoking(ids ...string) func(a *ACL) {
	return func(a *ACL) {
		for _, id := range ids {
			d := a.Device(id)
			d.Status, d.RevokedIn, d.Cutoff = StatusRevoked, a.Version, map[db.Scope]Cutoff{}
			for _, s := range db.Scopes {
				if a.Roles[d.Role][s].CanWrite() {
					d.Cutoff[s] = Cutoff{}
				}
			}
		}
	}
}

func rename(id, person string) func(a *ACL) {
	return func(a *ACL) { a.Device(id).Person = person }
}

// Names come from the last version before the branches parted, for the
// device and for the author: neither side can put another person there.
func TestLostRevocationNames(t *testing.T) {
	f := newFixture(t)
	name := func(id string) string { return "P " + id[:4] }
	// c and b exist since version 1; only the lost branch adds the author d.
	d := newDevice(t)
	lost2 := f.by(f.a, f.v1, 10, func(a *ACL) {
		rename(f.b.ID, "forged by the lost branch")(a)
		rename(f.a.ID, "forged by the lost branch")(a)
		a.Devices = append(a.Devices, entry(d, RoleBoard, 2))
	})
	lost3 := f.by(f.a, lost2, 11, revoking(f.b.ID))
	lost3d := f.by(d, lost2, 12, revoking(f.b.ID, f.c.ID))
	won2 := f.by(f.c, f.v1, 13, rename(f.b.ID, "forged by the winning branch"))
	root := f.by(nil, won2, 14, nil)

	res := f.resolve(nil, cands(f.v1, lost2, lost3, lost3d, won2, root))
	if !same(res.Chain, []*Version{f.v1, won2, root}) {
		t.Fatal("setup: another branch won")
	}
	l := res.Lost()
	got := l.Revocations(res.Chain)
	if len(got) != 2 || got[0].Device.DeviceID != f.b.ID || got[1].Device.DeviceID != f.c.ID {
		t.Fatalf("devices %+v", got)
	}
	if got[0].Device.Person != name(f.b.ID) {
		t.Errorf("device named %q", got[0].Device.Person)
	}
	// The author everybody knows first, then the one of the lost branch.
	by := got[0].By
	if len(by) != 2 || by[0].Author != f.a.ID || by[0].New || by[0].Device.Person != name(f.a.ID) {
		t.Errorf("known author %+v", by)
	}
	if by[1].Author != d.ID || !by[1].New || by[1].Device != nil {
		t.Errorf("unknown author %+v", by[1])
	}
	if ids := l.Devices(); len(ids) != 2 || !ids[f.b.ID] || !ids[f.c.ID] {
		t.Errorf("devices %v", ids)
	}
	if paths := l.ValidPaths(); len(paths) != 6 || !paths[lost3.Path()] {
		t.Errorf("paths %v", paths)
	}
}

// The root key can lose too, and an author counts once, with the highest
// version.
func TestLostRevocationByRoot(t *testing.T) {
	f := newFixture(t)
	first := f.by(f.a, f.v1, 10, revoking(f.c.ID))
	between := f.by(f.a, f.v1, 11, nil)
	second := f.by(f.a, between, 12, revoking(f.c.ID))
	byRoot := f.by(nil, f.v1, 13, revoking(f.c.ID))
	won := f.by(f.a, f.v1, 14, nil)
	root := f.by(nil, won, 15, nil)
	res := f.resolve(nil, cands(f.v1, first, between, second, byRoot, won, root))
	got := res.Lost().Revocations(res.Chain)
	if len(got) != 1 || len(got[0].By) != 2 {
		t.Fatalf("%+v", got)
	}
	if by := got[0].By[0]; by.Sum != second.Sum || by.Device.DeviceID != f.a.ID {
		t.Errorf("device %+v", by)
	}
	if by := got[0].By[1]; by.Sum != byRoot.Sum || by.Device != nil || by.New {
		t.Errorf("root %+v", by)
	}
}

// A device that accepted a version beside the branches of an open fork: that
// version loses whichever of them wins, so its revocation is one for each.
func TestLostRevocationOnAcceptedLine(t *testing.T) {
	f := newFixture(t)
	mine := f.by(f.a, f.v1, 10, revoking(f.c.ID))
	other := f.by(f.a, f.v1, 11, nil)
	x, y := f.by(f.a, other, 12, nil), f.by(f.a, other, 13, revoking(f.b.ID))
	rx, ry := f.by(nil, x, 14, nil), f.by(nil, y, 15, nil)
	res := f.resolve(mine, cands(f.v1, mine, other, x, y, rx, ry))
	if res.Fork == nil || res.Fork.Version != 3 || !same(res.Chain, []*Version{f.v1, mine}) {
		t.Fatalf("setup: chain %d, fork %+v", len(res.Chain), res.Fork)
	}
	l := res.Lost()
	if got := l.Revocations(res.Chain); len(got) != 0 {
		t.Errorf("own list %+v", got)
	}
	for _, tip := range res.Fork.Tips {
		if got := l.Revocations(tip.Line); len(got) != 1 || got[0].Device.DeviceID != f.c.ID {
			t.Errorf("branch %+v", got)
		}
	}
	if got := l.Revocations(nil); got != nil {
		t.Errorf("no list %+v", got)
	}
}

// Only a file whose previous version is absent is reported as such, not one
// whose own content is wrong.
func TestMissingPrevIsTold(t *testing.T) {
	f := newFixture(t)
	v3 := f.by(f.a, f.v2, 10, nil)
	v4 := f.by(f.a, v3, 11, nil)
	noPrev := v3.ACL.Clone()
	noPrev.Prev = nil
	raw, sig := f.sign(noPrev, f.a.Sign)
	for name, tc := range map[string]struct {
		c       Candidate
		missing bool
	}{
		"previous version absent":   {cand(v4), true},
		"no previous version named": {Candidate{Path: layout.ACLPath(3, sum(raw)), Raw: raw, Sig: sig}, false},
		"wrong number in the name":  {Candidate{Path: layout.ACLPath(5, v3.Sum), Raw: v3.Raw, Sig: v3.Sig}, false},
	} {
		res := f.resolve(nil, append(cands(f.v1, f.v2), tc.c))
		if len(res.Rejected) != 1 || !errors.Is(res.Rejected[0].Err, ErrBadPrev) || errors.Is(res.Rejected[0].Err, ErrMissingPrev) != tc.missing {
			t.Errorf("%s: %+v", name, res.Rejected)
		}
	}
}
