package collab

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
)

// The status of an admin device names a device that may have a key its role does
// not allow, until the next change starts a new epoch.
func TestStatusNamesKeyHolders(t *testing.T) {
	ctx := context.Background()
	shared := t.TempDir()
	a, b := newNode(t), newNode(t)
	if _, err := a.svc.Create(ctx, shared, "TSV", "Petra", "Laptop", "pw-a"); err != nil {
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
	if st := a.sync(t); st.LastError != "" {
		t.Fatalf("last error %q", st.LastError)
	}

	// What a change that failed at the ACL version leaves (package club tests
	// how it gets there).
	head := a.svc.club.Head()
	if _, err := a.conn.Exec(`INSERT INTO sync_key_recipients (scope, key_check, recipient) VALUES ('finance', ?, ?)`,
		head.KeyChecks["finance"][0], id); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		st := a.sync(t)
		if !strings.Contains(st.LastError, "finance: Max / PC ("+id+")") || st.LastSync == nil {
			t.Fatalf("last error %q", st.LastError)
		}
	}
	if st := b.sync(t); st.LastError != "" {
		t.Errorf("a device without admin rights is told %q", st.LastError)
	}
	if err := a.svc.ChangeRole(ctx, id, acl.RoleCoach); err != nil {
		t.Fatal(err)
	}
	if st := a.sync(t); st.LastError != "" || a.svc.club.Head().Epochs["finance"] != 2 {
		t.Errorf("last error %q after the new epoch", st.LastError)
	}
	if files, err := filepath.Glob(filepath.Join(a.status(t).StoragePath, "keys", "finance", "2", id+"*")); err != nil || len(files) != 0 {
		t.Errorf("b got the new key: %v, %v", files, err)
	}
}
