package collab

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// restarted returns a fresh service on the same database, as after an app
// restart: no keys in memory.
func (n *node) restarted(t *testing.T) *Service {
	t.Helper()
	svc := New(func() *sql.DB { return n.conn }, func() string { return n.path })
	svc.WorkFactor = n.svc.WorkFactor
	return svc
}

func keyFiles(t *testing.T, n *node) map[string][]byte {
	t.Helper()
	dir := filepath.Join(filepath.Dir(n.path), "keys")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = data
	}
	return out
}

func TestChangePassphraseRewrapsDeviceKeys(t *testing.T) {
	ctx := context.Background()
	n := newNode(t)
	if _, err := n.svc.Create(ctx, t.TempDir(), "TSV Beispielstadt e.V.", "Petra Schmidt", "Laptop", "old-password"); err != nil {
		t.Fatal(err)
	}
	deviceID := n.status(t).DeviceID

	rewrapped, err := n.svc.ChangePassphrase(ctx, "old-password", "new-password")
	if err != nil || !rewrapped {
		t.Fatalf("ChangePassphrase = %v, %v; want true, nil", rewrapped, err)
	}
	if files := keyFiles(t, n); len(files) != 1 {
		t.Fatalf("key files = %d, want 1", len(files))
	}

	old := n.restarted(t)
	if err := old.Unlock(ctx, "old-password"); err != nil {
		t.Fatal(err)
	}
	if st, err := old.Status(ctx); err != nil || !st.Locked {
		t.Fatalf("old password: status %+v, %v; want locked", st, err)
	}

	fresh := n.restarted(t)
	if err := fresh.Unlock(ctx, "new-password"); err != nil {
		t.Fatal(err)
	}
	st, err := fresh.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Locked || st.DeviceID != deviceID || st.Mode != "member" {
		t.Fatalf("new password: status %+v; want unlocked device %s", st, deviceID)
	}
}

func TestChangePassphraseLeavesOtherKeysAlone(t *testing.T) {
	ctx := context.Background()

	t.Run("no identity", func(t *testing.T) {
		n := newNode(t)
		rewrapped, err := n.svc.ChangePassphrase(ctx, "old-password", "new-password")
		if err != nil || rewrapped {
			t.Fatalf("ChangePassphrase = %v, %v; want false, nil", rewrapped, err)
		}
	})

	t.Run("keys of another user", func(t *testing.T) {
		n := newNode(t)
		if _, err := n.svc.Create(ctx, t.TempDir(), "TSV Beispielstadt e.V.", "Petra Schmidt", "Laptop", "owner-password"); err != nil {
			t.Fatal(err)
		}
		before := keyFiles(t, n)
		rewrapped, err := n.svc.ChangePassphrase(ctx, "other-password", "new-password")
		if err != nil || rewrapped {
			t.Fatalf("ChangePassphrase = %v, %v; want false, nil", rewrapped, err)
		}
		after := keyFiles(t, n)
		for name, data := range before {
			if !bytes.Equal(after[name], data) {
				t.Fatalf("key file %s changed", name)
			}
		}
		fresh := n.restarted(t)
		if err := fresh.Unlock(ctx, "owner-password"); err != nil {
			t.Fatal(err)
		}
		if st, err := fresh.Status(ctx); err != nil || st.Locked {
			t.Fatalf("owner password: status %+v, %v; want unlocked", st, err)
		}
	})

	t.Run("key reference under another name", func(t *testing.T) {
		n := newNode(t)
		if _, err := n.svc.Create(ctx, t.TempDir(), "TSV Beispielstadt e.V.", "Petra Schmidt", "Laptop", "owner-password"); err != nil {
			t.Fatal(err)
		}
		// Move the keys to a name Save would not write, and point the
		// reference there.
		dir := filepath.Join(filepath.Dir(n.path), "keys")
		var orig string
		for name := range keyFiles(t, n) {
			orig = name
		}
		if err := os.Rename(filepath.Join(dir, orig), filepath.Join(dir, "renamed.key.age")); err != nil {
			t.Fatal(err)
		}
		if _, err := n.conn.ExecContext(ctx, `UPDATE sync_device SET sign_key_ref = 'file:renamed.key.age' WHERE id = 1`); err != nil {
			t.Fatal(err)
		}
		before := keyFiles(t, n)

		if _, err := n.svc.ChangePassphrase(ctx, "owner-password", "new-password"); err == nil {
			t.Fatal("mismatching key reference accepted")
		}
		after := keyFiles(t, n)
		if len(after) != len(before) {
			t.Fatalf("key files = %d, want %d: no second copy of the keys", len(after), len(before))
		}
		for name, data := range before {
			if !bytes.Equal(after[name], data) {
				t.Fatalf("key file %s changed", name)
			}
		}
	})

	t.Run("empty new passphrase", func(t *testing.T) {
		n := newNode(t)
		if _, err := n.svc.Create(ctx, t.TempDir(), "TSV Beispielstadt e.V.", "Petra Schmidt", "Laptop", "owner-password"); err != nil {
			t.Fatal(err)
		}
		if _, err := n.svc.ChangePassphrase(ctx, "owner-password", ""); err == nil {
			t.Fatal("empty new passphrase accepted")
		}
		fresh := n.restarted(t)
		if err := fresh.Unlock(ctx, "owner-password"); err != nil {
			t.Fatal(err)
		}
		if st, err := fresh.Status(ctx); err != nil || st.Locked {
			t.Fatalf("owner password: status %+v, %v; want unlocked", st, err)
		}
	})
}
