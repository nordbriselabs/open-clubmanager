package collab

import (
	"bytes"
	"context"
	"database/sql"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
)

// earlierNode is a device that joined the club of admin twice, so that its
// first id, earlier, is an earlier entry. pw-b protects the keys of both. A
// join that nobody approved left a third key file, which no list names.
func earlierNode(t *testing.T) (admin, b *node, earlier, unlisted string) {
	t.Helper()
	ctx := context.Background()
	admin, dir, _ := invitation(t)
	b = newNode(t)
	b.join(t, dir, admin.invite(t))
	unlisted = b.svc.dev.ID
	if err := b.svc.CancelJoin(ctx); err != nil {
		t.Fatal(err)
	}
	b.join(t, dir, admin.invite(t))
	earlier = b.svc.dev.ID
	admin.approve(t, earlier, exchange(t, admin, b))
	b.sync(t)
	if err := b.svc.CancelJoin(ctx); err != nil {
		t.Fatal(err)
	}
	b.join(t, dir, admin.invite(t))
	admitted(t, admin, b)
	return admin, b, earlier, unlisted
}

// fileOpens reports whether password opens the key file of the device id.
func (n *node) fileOpens(id, password string) bool {
	ks := n.svc.keyStore(password)
	k, err := ks.Load(ks.Ref(id))
	return err == nil && identity.NewDevice(k).ID == id
}

func keyFileName(id string) string { return "device-" + id + ".key.age" }

func (n *node) rewrapEarlier(t *testing.T, oldPassword, newPassword string, want int) {
	t.Helper()
	before := keyFiles(t, n)
	prepared := n.svc.PrepareEarlierKeys(context.Background(), oldPassword, newPassword)
	if !maps.EqualFunc(before, keyFiles(t, n), bytes.Equal) {
		t.Fatal("PrepareEarlierKeys changed a file")
	}
	if failed := prepared.Replace(); failed != want {
		t.Fatalf("%d files failed, want %d", failed, want)
	}
}

// Files of entries the club removed are moved too, those it never listed are
// not, and neither is the current one.
func TestEarlierKeys(t *testing.T) {
	for _, removed := range []bool{false, true} {
		admin, b, earlier, unlisted := earlierNode(t)
		if removed {
			if err := admin.svc.Revoke(context.Background(), earlier); err != nil {
				t.Fatal(err)
			}
			b.sync(t)
			if d := b.svc.club.Head().Device(earlier); d == nil || d.Active() {
				t.Fatalf("the entry was not removed: %+v", d)
			}
		}
		// The keys need not be open.
		b.svc = b.restarted(t)
		before := keyFiles(t, b)
		b.rewrapEarlier(t, "other-password", "new", 0)
		if !maps.EqualFunc(before, keyFiles(t, b), bytes.Equal) {
			t.Error("a password that opens nothing changed the files")
		}
		b.rewrapEarlier(t, "pw-b", "new", 0)
		if b.fileOpens(earlier, "pw-b") || !b.fileOpens(earlier, "new") {
			t.Errorf("removed %v: the new password alone has to open the earlier file", removed)
		}
		after := keyFiles(t, b)
		if bytes.Equal(before[keyFileName(earlier)], after[keyFileName(earlier)]) {
			t.Error("the earlier file is the same")
		}
		delete(before, keyFileName(earlier))
		delete(after, keyFileName(earlier))
		if !maps.EqualFunc(before, after, bytes.Equal) || !b.fileOpens(unlisted, "pw-b") {
			t.Error("another file changed")
		}
	}
}

// Whatever fails, the earlier file opens with the old password as before.
func TestEarlierKeysFailure(t *testing.T) {
	_, b, earlier, _ := earlierNode(t)
	path := b.svc.keyStore("").Path(earlier)
	before := keyFiles(t, b)
	unchanged := func(name string) {
		t.Helper()
		if !maps.EqualFunc(before, keyFiles(t, b), bytes.Equal) || !b.fileOpens(earlier, "pw-b") {
			t.Errorf("%s: the files are not as before", name)
		}
	}

	b.rewrapEarlier(t, "pw-b", "", 1)
	unchanged("empty password")

	// The new file cannot be read back: garbage, gone, or still the old one.
	for name, breakIt := range map[string]func() error{
		"garbage": func() error { return os.WriteFile(path, []byte("garbage"), 0o600) },
		"gone":    func() error { return os.Remove(path) },
		"lost":    func() error { return os.WriteFile(path, before[keyFileName(earlier)], 0o600) },
	} {
		b.svc.afterRewrap = func() {
			if err := breakIt(); err != nil {
				t.Error(err)
			}
		}
		b.rewrapEarlier(t, "pw-b", "new", 1)
		unchanged(name)
	}

	b.svc.afterRewrap = nil

	// A file that is another one by now is not overwritten.
	prepared := b.svc.PrepareEarlierKeys(context.Background(), "pw-b", "new")
	b.rewrapEarlier(t, "pw-b", "newer", 0)
	if failed := prepared.Replace(); failed != 1 || !b.fileOpens(earlier, "newer") {
		t.Errorf("a changed file: %d failed", failed)
	}
	if err := os.WriteFile(path, before[keyFileName(earlier)], 0o600); err != nil {
		t.Fatal(err)
	}

	// That a file which cannot be written stays as it is, atomicfile checks.
	b.rewrapEarlier(t, "pw-b", "new", 0)
	if !b.fileOpens(earlier, "new") {
		t.Error("the next attempt did not move the file")
	}
}

// Files that cannot be read as the keys of their entry are left alone and
// reported.
func TestEarlierKeysUnusableFile(t *testing.T) {
	_, b, earlier, unlisted := earlierNode(t)
	path := b.svc.keyStore("").Path(earlier)
	other, err := os.ReadFile(b.svc.keyStore("").Path(unlisted))
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"empty": nil, "garbage": []byte("garbage"), "keys of another device": other} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		before := keyFiles(t, b)
		b.rewrapEarlier(t, "pw-b", "new", 1)
		if !maps.EqualFunc(before, keyFiles(t, b), bytes.Equal) {
			t.Errorf("%s: a file changed", name)
		}
	}
	// Without the file there is nothing to do.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	b.rewrapEarlier(t, "pw-b", "new", 0)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("a file was written: %v", err)
	}
}

// Without a club or a database nothing counts as an earlier entry. An access
// list that cannot be read is reported.
func TestEarlierKeysWithoutList(t *testing.T) {
	ctx := context.Background()
	admin, dir, _ := invitation(t)
	n := newNode(t)
	n.abandoned(t, admin, dir)
	before := keyFiles(t, n)
	n.rewrapEarlier(t, "pw-b", "new", 0)
	if !maps.EqualFunc(before, keyFiles(t, n), bytes.Equal) {
		t.Error("without a club: a file changed")
	}
	none := New(func() *sql.DB { return nil }, func() string { return filepath.Join(t.TempDir(), "club.db") })
	if failed := none.PrepareEarlierKeys(ctx, "pw-b", "new").Replace(); failed != 0 {
		t.Errorf("without a database: %d failed", failed)
	}
	if _, err := admin.conn.Exec(`UPDATE sync_acl SET body = 'x'`); err != nil {
		t.Fatal(err)
	}
	admin.rewrapEarlier(t, "pw-a", "new", 1)
}
