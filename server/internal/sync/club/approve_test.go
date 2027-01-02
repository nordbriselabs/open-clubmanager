package club

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// These tests cover approval from the pinned join request (§17.2 step 4,
// issue #396): the ACL entry and the returned request hash come from the
// pinned bytes, never from a later read of the folder.

// pinnedRequest returns the request bytes the admin node n pinned for m.
func (n *node) pinnedRequest(m *node) []byte {
	n.t.Helper()
	var raw []byte
	if err := n.conn.QueryRow(`SELECT request FROM sync_join_pins WHERE device_id = ?`, m.dev.ID).Scan(&raw); err != nil {
		n.t.Fatalf("pinned request of %s: %v", m.name, err)
	}
	return raw
}

// swapAfterRead replaces the request file of one device with other bytes
// right after the admin read it, like a sync program delivering another
// version while the approval runs.
type swapAfterRead struct {
	*transport.Memory
	path string
	with []byte
}

func (s *swapAfterRead) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	raw, err := s.Memory.GetLimited(ctx, path, limit)
	if path == s.path && s.with != nil {
		s.Memory.Put(path, s.with)
		s.with = nil
	}
	return raw, err
}

// The approved device enters the ACL with the fields of the pinned request,
// and Approve returns the hash of exactly those bytes: the one the new
// device stored as join_request_hash and the enrollment checkpoint names.
// Bytes that reach the folder after the admin read the request change
// neither.
func TestApproveUsesPinnedRequest(t *testing.T) {
	mem := transport.NewMemory()
	sw := &swapAfterRead{Memory: mem}
	a, b := newNode(t, "a", sw), newNode(t, "b", mem)
	a.create("TSV").Wipe()
	code := a.invite(acl.RoleCoach)
	b.join(code)
	shown := a.exchange(b)
	pinned := a.pinnedRequest(b)
	want := sha256.Sum256(pinned)

	// While Approve runs, the folder gets another version of b's request,
	// signed with b's key (another person and commitment).
	other := putRequestAs(t, transport.NewMemory(), a.club.Genesis(), b, code, seqBytes(32, 5), wire.EncodeB64(seqBytes(32, 5)), "Person x")
	sw.path, sw.with = layout.RequestPath(b.dev.ID), other

	ap, err := a.club.Approve(ctx, b.dev.ID, shown)
	if err != nil {
		t.Fatal(err)
	}
	if sw.with != nil {
		t.Fatal("the request was not replaced while Approve ran")
	}
	if ap.RequestHash != want {
		t.Fatalf("approval names request hash %x, pinned %x", ap.RequestHash, want)
	}
	if got := storedRequestHash(t, b); string(got) != string(want[:]) {
		t.Fatalf("b stored request hash %x, pinned %x", got, want)
	}
	var req joinRequest
	if err := wire.DecodeStrict(pinned, &req); err != nil {
		t.Fatal(err)
	}
	d := ap.Version.Device(b.dev.ID)
	if d == nil || d.SignPub != req.SignPub || d.AgeRecipient != req.AgeRecipient || d.Person != req.Person ||
		d.Person != "Person b" || d.DeviceName != req.DeviceName || d.Role != acl.RoleCoach || d.AddedIn != ap.Version.ACL.Version {
		t.Fatalf("ACL entry %+v, pinned request %+v", d, req)
	}
	if a.club.Head().Sum != ap.Version.Sum {
		t.Fatal("approval returns another version than the head")
	}
}

// A request that differs from the pinned one when the admin types the code
// (replaced, broken or removed in the folder between comparing the code and
// approving) aborts the approval: no ACL version, the invite stays unused.
func TestApproveAbortsOnChangedRequest(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, mem *transport.Memory, a, b *node, code string)
		want   error
	}{
		{"other version signed by the device", func(t *testing.T, mem *transport.Memory, a, b *node, code string) {
			putRequestAs(t, mem, a.club.Genesis(), b, code, seqBytes(32, 5), wire.EncodeB64(seqBytes(32, 5)), "Person x")
		}, ErrContested},
		{"pinned fields with a broken signature", func(t *testing.T, mem *transport.Memory, a, b *node, code string) {
			raw := a.pinnedRequest(b)
			mem.Put(layout.RequestPath(b.dev.ID), []byte(strings.Replace(string(raw), "Person b", "Person x", 1)))
		}, ErrBadRequest},
		{"request removed", func(t *testing.T, mem *transport.Memory, a, b *node, code string) {
			mem.Delete(ctx, layout.RequestPath(b.dev.ID))
			mem.Delete(ctx, layout.SigPath(layout.RequestPath(b.dev.ID)))
		}, ErrNoRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mem := transport.NewMemory()
			a, b := newNode(t, "a", mem), newNode(t, "b", mem)
			a.create("TSV").Wipe()
			code := a.invite(acl.RoleCoach)
			b.join(code)
			shown := a.exchange(b)
			if shown == "" || !a.request(b).Ready {
				t.Fatal("exchange did not finish")
			}
			version := a.club.Head().ACL.Version

			tc.change(t, mem, a, b, code)
			ap, err := a.club.Approve(ctx, b.dev.ID, shown)
			if !errors.Is(err, tc.want) || ap != nil {
				t.Fatalf("approve: %+v, %v; want %v", ap, err, tc.want)
			}
			if a.club.Head().Device(b.dev.ID) != nil || a.club.Head().ACL.Version != version {
				t.Fatal("changed request entered the ACL")
			}
			if n := queryInt(t, a.conn, `SELECT COUNT(*) FROM sync_invites WHERE used_at IS NOT NULL`); n != 0 {
				t.Fatal("invite marked used")
			}
		})
	}
}

// failingWrites fails Create or Delete of paths with a prefix a number of
// times, like a full disk or a sync folder that went offline.
type failingWrites struct {
	transport.Transport
	prefix           string
	creates, deletes int
}

func (f *failingWrites) Create(ctx context.Context, path string, data []byte) error {
	if f.creates > 0 && strings.HasPrefix(path, f.prefix) {
		f.creates--
		return errors.New("disk full")
	}
	return f.Transport.Create(ctx, path, data)
}

func (f *failingWrites) Delete(ctx context.Context, path string) error {
	if f.deletes > 0 && strings.HasPrefix(path, f.prefix) {
		f.deletes--
		return errors.New("folder offline")
	}
	return f.Transport.Delete(ctx, path)
}

// A failed ACL write leaves the device out of the ACL and keeps the pin, so
// the same code approves it on the next try. A failure after the ACL version
// was accepted still returns the approval with the pinned request hash: the
// device is in the ACL and the pin is gone, so the checkpoint can only be
// written with that hash.
func TestApproveWriteErrors(t *testing.T) {
	t.Run("ACL write", func(t *testing.T) {
		mem := transport.NewMemory()
		ft := &failingWrites{Transport: mem}
		a, b := newNode(t, "a", ft), newNode(t, "b", mem)
		a.create("TSV").Wipe()
		b.join(a.invite(acl.RoleCoach))
		shown := a.exchange(b)
		want := sha256.Sum256(a.pinnedRequest(b))
		version := a.club.Head().ACL.Version

		ft.prefix, ft.creates = layout.ACLDir, 1
		if ap, err := a.club.Approve(ctx, b.dev.ID, shown); err == nil || ap != nil {
			t.Fatalf("failed ACL write: %+v, %v", ap, err)
		}
		if a.club.Head().Device(b.dev.ID) != nil || a.club.Head().ACL.Version != version {
			t.Fatal("device in the ACL after a failed write")
		}
		if n := queryInt(t, a.conn, `SELECT COUNT(*) FROM sync_join_pins WHERE wrong_codes = 0`); n != 1 {
			t.Fatal("pin lost or code counted as wrong after a failed write")
		}
		if n := queryInt(t, a.conn, `SELECT COUNT(*) FROM sync_invites WHERE used_at IS NOT NULL`); n != 0 {
			t.Fatal("invite marked used after a failed write")
		}
		ap, err := a.club.Approve(ctx, b.dev.ID, shown)
		if err != nil || ap.RequestHash != want || ap.Version.Device(b.dev.ID) == nil {
			t.Fatalf("retry: %+v, %v", ap, err)
		}
	})

	for _, tc := range []struct {
		name string
		set  func(ft *failingWrites, b *node)
	}{
		{"invite marker", func(ft *failingWrites, _ *node) { ft.prefix, ft.creates = layout.InvitesDir, 1 }},
		{"request removal", func(ft *failingWrites, b *node) { ft.prefix, ft.deletes = layout.RequestPath(b.dev.ID), 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mem := transport.NewMemory()
			ft := &failingWrites{Transport: mem}
			a, b := newNode(t, "a", ft), newNode(t, "b", mem)
			a.create("TSV").Wipe()
			b.join(a.invite(acl.RoleCoach))
			shown := a.exchange(b)
			want := sha256.Sum256(a.pinnedRequest(b))

			tc.set(ft, b)
			ap, err := a.club.Approve(ctx, b.dev.ID, shown)
			if err == nil {
				t.Fatal("failed write not reported")
			}
			if ap == nil || ap.RequestHash != want || ap.Version.Device(b.dev.ID) == nil || a.club.Head().Sum != ap.Version.Sum {
				t.Fatalf("approval after the ACL was written: %+v", ap)
			}
			if _, err := a.club.Approve(ctx, b.dev.ID, shown); err == nil {
				t.Fatal("device approved twice")
			}
		})
	}
}
