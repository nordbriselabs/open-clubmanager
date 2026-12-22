package collab

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

// A role with fewer write rights takes the way the dialog and the guide name:
// the device syncs once more, is removed, and joins again on the same computer
// with a new database file and a new invite. What it wrote before stays.
func TestSmallerRoleByRemoveAndInvite(t *testing.T) {
	ctx := context.Background()
	shared := t.TempDir()
	a, b := newNode(t), newNode(t)
	if _, err := a.svc.Create(ctx, shared, "TSV", "Petra", "Laptop", "pw-a"); err != nil {
		t.Fatal(err)
	}
	join := func(role string) *Status {
		t.Helper()
		inv, err := a.svc.CreateInvite(ctx, role, "Max")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.svc.Join(ctx, shared, inv.Code, "Max", "PC", "pw-b", false); err != nil {
			t.Fatal(err)
		}
		safety := exchange(t, a, b)
		return b.confirm(t, a.approve(t, a.svc.Requests()[0].DeviceID, safety))
	}
	first := join(acl.RoleSecretary)
	written, err := store.New(b.conn).CreateMember(ctx, store.MemberInput{Number: 1, FirstName: "Erika", LastName: "Mustermann"})
	if err != nil {
		t.Fatal(err)
	}
	b.sync(t)
	a.sync(t)

	if err := a.svc.ChangeRole(ctx, first.DeviceID, acl.RoleCoach); !errors.Is(err, club.ErrRoleLosesWrite) {
		t.Fatalf("role change: %v", err)
	}
	if err := a.svc.Revoke(ctx, first.DeviceID); err != nil {
		t.Fatal(err)
	}
	if st := b.sync(t); st.Mode != "revoked" {
		t.Fatalf("mode %s after the removal", st.Mode)
	}

	b.path = filepath.Join(filepath.Dir(b.path), "new.db")
	if b.conn, err = db.Open(ctx, b.path); err != nil {
		t.Fatal(err)
	}
	conn := b.conn
	t.Cleanup(func() { conn.Close() })
	second := join(acl.RoleCoach)
	if second.Mode != "member" || second.Role != acl.RoleCoach || second.DeviceID == first.DeviceID ||
		second.Permissions[db.ScopeMembersCore] != PermRead {
		t.Fatalf("after the second join: %+v", second)
	}
	a.sync(t)
	for name, n := range map[string]*node{"a": a, "b": b} {
		if m, err := store.New(n.conn).GetMember(ctx, written.ID); err != nil || m.LastName != "Mustermann" {
			t.Errorf("%s: the member written before the removal: %+v, %v", name, m, err)
		}
	}
}
