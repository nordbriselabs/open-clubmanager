package club

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// aclReads fails the test when a file of the access list is read without a limit.
type aclReads struct {
	transport.Transport
	t *testing.T
}

func (r aclReads) Get(ctx context.Context, path string) ([]byte, error) {
	if strings.HasPrefix(path, layout.ACLDir) {
		r.t.Errorf("%s read without a limit", path)
	}
	return r.Transport.Get(ctx, path)
}

// A list or signature in the folder that is too large is an invalid file, as a damaged one
// is: the sync goes on with the other versions, the preview of the recovery kit warns, and
// the kit can still be used.
func TestOversizedACLFile(t *testing.T) {
	for _, file := range []string{"list", "signature"} {
		t.Run(file, func(t *testing.T) {
			s := newForkSetup(t)
			bad := s.signed(s.a, s.base, 100, nil)
			list, sig := bad.Raw, bad.Sig
			if file == "list" {
				list = append(slices.Clone(list), make([]byte, acl.MaxFile+1-len(list))...)
			} else {
				sig = append(slices.Clone(sig), bytes.Repeat([]byte("x"), acl.MaxSigFile+1-len(sig))...)
			}
			s.mem.Put(bad.Path(), list)
			s.mem.Put(layout.SigPath(bad.Path()), sig)
			s.b.club.tr = aclReads{s.mem, t}
			res := s.b.refresh()
			if len(res.Rejected) != 1 || res.Rejected[0].Path != bad.Path() || s.b.club.Head().Sum != s.base.Sum {
				t.Fatalf("rejected %v, head %d", res.Rejected, s.b.club.Head().ACL.Version)
			}
			states := s.previews()
			for name, st := range states {
				if st.Gaps != (Gaps{InvalidFile: true}) || st.Head.Sum != s.base.Sum {
					t.Errorf("%s: %+v", name, st)
				}
			}

			// The right file may still arrive.
			s.mem.Put(bad.Path(), bad.Raw)
			s.mem.Put(layout.SigPath(bad.Path()), bad.Sig)
			if res := s.b.refresh(); len(res.Rejected) != 0 || s.b.club.Head().Sum != bad.Sum {
				t.Errorf("with the right files: rejected %v, head %d", res.Rejected, s.b.club.Head().ACL.Version)
			}
			// A version this device has stays, whatever is under its name.
			s.mem.Put(bad.Path(), list)
			s.mem.Put(layout.SigPath(bad.Path()), sig)
			if s.b.refresh(); s.b.club.Head().Sum != bad.Sum {
				t.Errorf("head %d after the file was replaced", s.b.club.Head().ACL.Version)
			}
			st, err := s.b.club.PreviewRecovery(ctx, s.kit)
			if err != nil || st.Gaps != (Gaps{}) {
				t.Fatalf("preview %+v, %v", st, err)
			}
			if _, err := s.b.club.Recover(ctx, s.kit, "", "", "", Confirmed(st.ID)); err != nil {
				t.Errorf("recover: %v", err)
			}
		})
	}
}

// White space around a signature is allowed (wire.Verify), and the limit leaves room for it.
func TestSignatureWithWhiteSpace(t *testing.T) {
	s := newForkSetup(t)
	v := s.signed(s.a, s.base, 100, nil)
	s.mem.Put(v.Path(), v.Raw)
	s.mem.Put(layout.SigPath(v.Path()), slices.Concat([]byte("  "), v.Sig, bytes.Repeat([]byte(" "), 1000)))
	if s.b.refresh(); s.b.club.Head().Sum != v.Sum {
		t.Errorf("head %d", s.b.club.Head().ACL.Version)
	}
}

// A change that would make the list too large for the others is refused, and nothing is
// written to the folder.
func TestChangeTooLargeForOthers(t *testing.T) {
	s := newForkSetup(t)
	large := s.signed(s.a, s.base, 100, func(a *acl.ACL) {
		// Not in a name, which the change could shorten.
		a.Roles["x"] = acl.Role{}
		raw, err := a.Encode()
		if err != nil {
			t.Fatal(err)
		}
		delete(a.Roles, "x")
		a.Roles[strings.Repeat("x", acl.MaxFile-len(raw)-10)] = acl.Role{}
	})
	s.publish(large)
	s.a.refresh()
	if s.a.club.Head().Sum != large.Sum {
		t.Fatalf("setup: head %d", s.a.club.Head().ACL.Version)
	}
	before := s.folderFiles()
	if _, err := s.a.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleTreasurer); !errors.Is(err, acl.ErrTooLarge) {
		t.Errorf("change: %v", err)
	}
	after := s.folderFiles()
	if len(after) != len(before) {
		t.Errorf("%d files before, %d after", len(before), len(after))
	}
	if s.a.club.Head().Sum != large.Sum {
		t.Errorf("head %d after the refused change", s.a.club.Head().ACL.Version)
	}
	if s.a.refresh(); s.a.club.Head().Sum != large.Sum {
		t.Errorf("head %d after the next refresh", s.a.club.Head().ACL.Version)
	}
}

// An admin device can fill the list up to the limit with a name. It can still be removed,
// also with the recovery kit and with the kit on a new device: the new version shortens the
// name, and the other devices accept that.
func TestRemoveWithFullList(t *testing.T) {
	for how, remove := range map[string]func(t *testing.T, s *forkSetup) (*acl.Version, error){
		"admin": func(_ *testing.T, s *forkSetup) (*acl.Version, error) {
			return s.a.club.Revoke(ctx, s.c.dev.ID, nil)
		},
		"kit": func(_ *testing.T, s *forkSetup) (*acl.Version, error) {
			return s.a.club.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil)
		},
		"kit on a new device": func(t *testing.T, s *forkSetup) (*acl.Version, error) {
			n := newNode(t, "n", s.mem)
			c, _, err := RecoverNew(ctx, n.conn, n.dev, s.mem, s.kit, "Person n", "Laptop", "")
			if err != nil {
				return nil, err
			}
			return c.RevokeWithRoot(ctx, s.kit, s.c.dev.ID, nil, AcceptUnknown(db.Scopes...))
		},
	} {
		t.Run(how, func(t *testing.T) {
			s := newForkSetup(t)
			full := s.signed(s.c, s.base, 100, func(a *acl.ACL) {
				raw, err := a.Encode()
				if err != nil {
					t.Fatal(err)
				}
				a.Device(s.c.dev.ID).Person += strings.Repeat("x", acl.MaxFile-len(raw))
			})
			if len(full.Raw) != acl.MaxFile {
				t.Fatalf("setup: list of %d bytes", len(full.Raw))
			}
			s.publish(full)
			if s.a.refresh(); s.a.club.Head().Sum != full.Sum {
				t.Fatalf("setup: head %d", s.a.club.Head().ACL.Version)
			}
			v, err := remove(t, s)
			if err != nil {
				t.Fatal(err)
			}
			s.b.refresh()
			head := s.b.club.Head()
			d := head.Device(s.c.dev.ID)
			// With the kit, a second version confirms the removal.
			if d.Active() || d.RevokedIn != v.ACL.Version || s.b.club.Fork() != nil {
				t.Fatalf("head %d, removed in %d, want %d", head.ACL.Version, d.RevokedIn, v.ACL.Version)
			}
			if !strings.HasPrefix(d.Person, "Person cx") || len(d.Person) != acl.MaxName {
				t.Errorf("name of %d bytes: %.20s", len(d.Person), d.Person)
			}
			for _, n := range []*node{s.a, s.b} {
				if got := head.Device(n.dev.ID); got.Person != "Person "+n.name || got.DeviceName != "Laptop" {
					t.Errorf("names of %s: %q, %q", n.name, got.Person, got.DeviceName)
				}
			}
		})
	}
}

// longNames are names of a new device that no list may get, as person and device name.
// Spaces at the end are not seen in the dialog of the approval.
var longNames = map[string][2]string{
	"person":      {"Anna" + strings.Repeat(" ", acl.MaxName), "Laptop"},
	"device name": {"Anna", "Laptop" + strings.Repeat(" ", acl.MaxName)},
}

// putNames writes a join request of n with these names, which n signed.
func putNames(t *testing.T, mem *transport.Memory, a, n *node, code string, names [2]string) []byte {
	t.Helper()
	id, secret, err := ParseInviteCode(code)
	if err != nil {
		t.Fatal(err)
	}
	commit := Commitment(seqBytes(nonceSize, 5))
	raw, err := encodeJoinRequest(joinRequest{
		Type: joinType, ClubID: a.club.Genesis().ClubID, InviteID: wire.EncodeB64(id), DeviceID: n.dev.ID,
		SignPub: n.dev.SignPubB64(), AgeRecipient: n.dev.AgeRecipient(), Person: names[0], DeviceName: names[1],
		Commit: wire.EncodeB64(commit), Proof: wire.EncodeB64(Proof(secret, id, n.dev.SignPub(), commit, n.dev.AgeRecipient())),
	})
	if err != nil {
		t.Fatal(err)
	}
	mem.Put(layout.SigPath(layout.RequestPath(n.dev.ID)), wire.Sign(n.dev.Sign, raw))
	mem.Put(layout.RequestPath(n.dev.ID), raw)
	return raw
}

// A device without the rights of an admin must not get a name into the list that leaves no
// room for its removal. So its request is refused, also one that an older app version has
// already pinned.
func TestLongNameInRequest(t *testing.T) {
	for kind, names := range longNames {
		t.Run(kind, func(t *testing.T) {
			mem := transport.NewMemory()
			a, b := newNode(t, "a", mem), newNode(t, "b", mem)
			a.create("TSV").Wipe()
			code := a.invite(acl.RoleCoach)
			raw := putNames(t, mem, a, b, code, names)
			if r := a.requests(); len(r) != 1 || !errors.Is(r[0].Err, ErrBadRequest) || r[0].Ready || r[0].Person != "" {
				t.Fatalf("%d requests, first: %v, ready %v, name of %d bytes", len(r), r[0].Err, r[0].Ready, len(r[0].Person))
			}
			id, _, err := ParseInviteCode(code)
			if err != nil {
				t.Fatal(err)
			}
			p, err := a.club.pinRequest(ctx, wire.EncodeB64(id), &JoinRequest{DeviceID: b.dev.ID, raw: raw})
			if err != nil {
				t.Fatal(err)
			}
			head := a.club.Head().Sum
			if _, err := a.club.Approve(ctx, b.dev.ID, "000000"); !errors.Is(err, ErrBadRequest) {
				t.Errorf("approve the pinned request: %v", err)
			}
			if d, err := pinnedDevice(p); !errors.Is(err, ErrBadRequest) {
				t.Errorf("entry of the pinned request with names of %d and %d bytes, %v", len(d.Person), len(d.DeviceName), err)
			}
			if a.club.Head().Sum != head {
				t.Error("the access list changed")
			}
		})
	}
	// The largest names are fine.
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create("TSV").Wipe()
	putNames(t, mem, a, b, a.invite(acl.RoleCoach), [2]string{strings.Repeat("x", acl.MaxName), strings.Repeat("ü", acl.MaxName/2)})
	if r := a.requests(); len(r) != 1 || r[0].Err != nil {
		t.Fatalf("largest names: %d requests, first: %v", len(r), r[0].Err)
	}
}

// Everything that puts a device into the list has the same limit, and says so before
// anything is written.
func TestLongNameOfOwnDevice(t *testing.T) {
	for kind, names := range longNames {
		t.Run(kind, func(t *testing.T) {
			s := newForkSetup(t)
			code := s.a.invite(acl.RoleCoach)
			files := s.folderFiles()
			check := func(what string, n *node, err error) {
				t.Helper()
				if !errors.Is(err, acl.ErrNameTooLong) {
					t.Errorf("%s: %v", what, err)
				}
				if err := RequireNoClub(ctx, n.conn); err != nil {
					t.Errorf("%s: %v", what, err)
				}
			}
			n := newNode(t, "n", s.mem)
			_, err := Join(ctx, n.conn, n.dev, s.mem, code, names[0], names[1])
			check("join", n, err)
			_, _, err = RecoverNew(ctx, n.conn, n.dev, s.mem, s.kit, names[0], names[1], "")
			check("recover", n, err)
			if !maps.Equal(s.folderFiles(), files) {
				t.Error("the folder changed")
			}
			empty := transport.NewMemory()
			_, _, err = Create(ctx, n.conn, n.dev, empty, "TSV", names[0], names[1])
			check("create", n, err)
			if left, err := empty.List(ctx, ""); err != nil || len(left) != 0 {
				t.Errorf("create left %v, %v", left, err)
			}
		})
	}
}

// A list from before the limit may hold a longer name. It stays valid, and the device can
// be removed.
func TestLongNameListedBefore(t *testing.T) {
	s := newForkSetup(t)
	v := s.signed(s.a, s.base, 100, func(a *acl.ACL) { a.Device(s.b.dev.ID).Person = longNames["person"][0] })
	s.publish(v)
	if s.a.refresh(); s.a.club.Head().Sum != v.Sum {
		t.Fatalf("head %d", s.a.club.Head().ACL.Version)
	}
	if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
		t.Errorf("remove: %v", err)
	}
}
