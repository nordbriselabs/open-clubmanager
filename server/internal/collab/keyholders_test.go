package collab

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

// mayHoldFinance stores what a change that failed at the ACL version leaves
// (package club tests how it gets there): the device may have the current key.
func (n *node) mayHoldFinance(t *testing.T, id string) {
	t.Helper()
	head := n.svc.club.Head()
	if _, err := n.conn.Exec(`INSERT INTO sync_key_recipients (scope, key_check, recipient) VALUES ('finance', ?, ?)`,
		head.KeyChecks[db.ScopeFinance][head.Epochs[db.ScopeFinance]-1], id); err != nil {
		t.Fatal(err)
	}
}

// The status of an admin device names a device that may have a key its role does
// not allow, until the next change starts a new epoch. It is a warning of its
// own: the last error is only about the sync.
func TestStatusNamesKeyHolders(t *testing.T) {
	ctx := context.Background()
	shared := t.TempDir()
	a, b := newNode(t), newNode(t)
	if _, err := a.newClub(ctx, shared, "TSV", "Petra", "Laptop", "pw-a"); err != nil {
		t.Fatal(err)
	}
	inv, err := a.svc.CreateInvite(ctx, acl.RoleCoach, "Max")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.svc.Join(ctx, shared, inv.Code, "Max", "PC", "pw-b", false); err != nil {
		t.Fatal(err)
	}
	id := b.svc.dev.ID
	b.confirm(t, a.approve(t, id, exchange(t, a, b)))
	if st := a.sync(t); st.LastError != "" || st.KeyWarning != nil {
		t.Fatalf("last error %q, warning %+v", st.LastError, st.KeyWarning)
	}

	a.mayHoldFinance(t, id)
	want := &KeyWarning{Holders: []KeyHolder{{DeviceID: id, Person: "Max", DeviceName: "PC", Scopes: []db.Scope{db.ScopeFinance}}}}
	for range 2 {
		st := a.sync(t)
		if !reflect.DeepEqual(st.KeyWarning, want) || st.LastError != "" || st.StorageError || st.LastSync == nil {
			t.Fatalf("warning %+v, last error %q, storage error %v", st.KeyWarning, st.LastError, st.StorageError)
		}
	}
	if st := b.sync(t); st.LastError != "" || st.KeyWarning != nil {
		t.Errorf("a device without admin rights is told %q, %+v", st.LastError, st.KeyWarning)
	}

	// The error of a failed sync stays as it is, next to the warning.
	a.svc.mu.Lock()
	a.svc.lastErr = "offline"
	a.svc.mu.Unlock()
	if st := a.status(t); st.LastError != "offline" || !reflect.DeepEqual(st.KeyWarning, want) {
		t.Errorf("last error %q, warning %+v", st.LastError, st.KeyWarning)
	}

	if err := a.svc.ChangeRole(ctx, id, acl.RoleCoach); err != nil {
		t.Fatal(err)
	}
	if st := a.sync(t); st.LastError != "" || st.KeyWarning != nil || a.svc.club.Head().Epochs["finance"] != 2 {
		t.Errorf("last error %q, warning %+v after the new epoch", st.LastError, st.KeyWarning)
	}
	if files, err := filepath.Glob(filepath.Join(a.status(t).StoragePath, "keys", "finance", "2", id+"*")); err != nil || len(files) != 0 {
		t.Errorf("b got the new key: %v, %v", files, err)
	}
}

// The warning is there during a fork of the access list as well.
func TestStatusNamesKeyHoldersDuringFork(t *testing.T) {
	ctx := context.Background()
	a := newNode(t)
	created, err := a.newClub(ctx, t.TempDir(), "TSV", "Petra", "Laptop", "pw-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.svc.Recover(ctx, "", created.RecoveryKit, "", "", "", false, "", nil); err != nil {
		t.Fatal(err)
	}
	a.mayHoldFinance(t, "x")
	chain := a.svc.club.Chain()
	publishCompeting(t, a, chain[0], chain[1])
	st := a.sync(t)
	want := &KeyWarning{Holders: []KeyHolder{{DeviceID: "x", Scopes: []db.Scope{db.ScopeFinance}}}}
	if st.Fork == nil || !reflect.DeepEqual(st.KeyWarning, want) || st.LastError != club.ErrACLFork.Error() {
		t.Errorf("fork %+v, warning %+v, last error %q", st.Fork, st.KeyWarning, st.LastError)
	}
}

// One entry per device; what anybody can invent comes last.
func TestGroupKeyHolders(t *testing.T) {
	max := &acl.Device{DeviceID: "z", Person: "Max", DeviceName: "PC"}
	got := GroupKeyHolders([]club.KeyHolder{
		{Scope: db.ScopeFinance, DeviceID: "a"}, {Scope: db.ScopeFinance, DeviceID: "z", Device: max},
		{Scope: db.ScopeMembersBank, DeviceID: "a"}, {Scope: db.ScopeMembersBank, DeviceID: "z", Device: max},
	})
	both := []db.Scope{db.ScopeFinance, db.ScopeMembersBank}
	if want := []KeyHolder{{DeviceID: "z", Person: "Max", DeviceName: "PC", Scopes: both}, {DeviceID: "a", Scopes: both}}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
