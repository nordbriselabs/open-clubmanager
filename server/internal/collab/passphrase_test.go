package collab

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/atomicfile"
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
	if _, err := n.newClub(ctx, t.TempDir(), "TSV Beispielstadt e.V.", "Petra Schmidt", "Laptop", "old-password"); err != nil {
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

// TestChangePassphraseDirSyncFailure: when only the directory sync after the
// key file rename fails, the keys are already protected by the new
// passphrase. The change must report success, so the user does not keep
// believing the old passphrase holds.
func TestChangePassphraseDirSyncFailure(t *testing.T) {
	ctx := context.Background()
	n := newNode(t)
	if _, err := n.newClub(ctx, t.TempDir(), "TSV Beispielstadt e.V.", "Petra Schmidt", "Laptop", "old-password"); err != nil {
		t.Fatal(err)
	}
	deviceID := n.status(t).DeviceID
	t.Cleanup(atomicfile.SetDirSyncForTest(func(string) error { return errors.New("injected dir sync failure") }))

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
	if st, err := fresh.Status(ctx); err != nil || st.Locked || st.DeviceID != deviceID {
		t.Fatalf("new password: status %+v, %v; want unlocked device %s", st, err, deviceID)
	}
}

// TestChangePassphraseVerifyFailure checks the read-back after re-encrypting:
// a failed read-back puts the old protection back, and if that fails too the
// error says that the keys may now need the new passphrase.
func TestChangePassphraseVerifyFailure(t *testing.T) {
	ctx := context.Background()

	t.Run("restored", func(t *testing.T) {
		n := newNode(t)
		if _, err := n.newClub(ctx, t.TempDir(), "TSV Beispielstadt e.V.", "Petra Schmidt", "Laptop", "old-password"); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(filepath.Dir(n.path), "keys")
		n.svc.afterRewrap = func() {
			for name := range keyFiles(t, n) {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("garbage"), 0o600); err != nil {
					t.Error(err)
				}
			}
		}
		rewrapped, err := n.svc.ChangePassphrase(ctx, "old-password", "new-password")
		if err == nil || rewrapped || errors.Is(err, ErrKeysPassphraseUnknown) {
			t.Fatalf("ChangePassphrase = %v, %v; want false and a plain error", rewrapped, err)
		}
		fresh := n.restarted(t)
		if err := fresh.Unlock(ctx, "old-password"); err != nil {
			t.Fatal(err)
		}
		if st, err := fresh.Status(ctx); err != nil || st.Locked {
			t.Fatalf("old password: status %+v, %v; want unlocked", st, err)
		}
	})

	t.Run("restore fails", func(t *testing.T) {
		n := newNode(t)
		if _, err := n.newClub(ctx, t.TempDir(), "TSV Beispielstadt e.V.", "Petra Schmidt", "Laptop", "old-password"); err != nil {
			t.Fatal(err)
		}
		// A regular file in place of the key folder makes both the
		// read-back and the restore fail, even for root.
		dir := filepath.Join(filepath.Dir(n.path), "keys")
		n.svc.afterRewrap = func() {
			if err := os.RemoveAll(dir); err != nil {
				t.Error(err)
			}
			if err := os.WriteFile(dir, nil, 0o600); err != nil {
				t.Error(err)
			}
		}
		deviceID := n.status(t).DeviceID
		rewrapped, err := n.svc.ChangePassphrase(ctx, "old-password", "new-password")
		if rewrapped || !errors.Is(err, ErrKeysPassphraseUnknown) {
			t.Fatalf("ChangePassphrase = %v, %v; want false, ErrKeysPassphraseUnknown", rewrapped, err)
		}
		// The text ends up in the log (#597): it names both causes, but not the
		// key file, whose path holds the user's name and the device id. Both
		// are only text here, so the log could not cut them out of a chain.
		msg := err.Error()
		if strings.Contains(msg, filepath.Dir(n.path)) || strings.Contains(msg, deviceID) {
			t.Errorf("error names the key file: %s", msg)
		}
		if !strings.Contains(msg, "verify re-encrypted keys: ") || !strings.Contains(msg, "; restore: ") || strings.HasSuffix(msg, "restore: ") {
			t.Errorf("error lacks the causes of the read-back and the restore: %s", msg)
		}
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			t.Errorf("error holds the file error %v", pathErr)
		}
	})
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
		if _, err := n.newClub(ctx, t.TempDir(), "TSV Beispielstadt e.V.", "Petra Schmidt", "Laptop", "owner-password"); err != nil {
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
		if _, err := n.newClub(ctx, t.TempDir(), "TSV Beispielstadt e.V.", "Petra Schmidt", "Laptop", "owner-password"); err != nil {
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
		if _, err := n.newClub(ctx, t.TempDir(), "TSV Beispielstadt e.V.", "Petra Schmidt", "Laptop", "owner-password"); err != nil {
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
