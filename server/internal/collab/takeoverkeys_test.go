package collab

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

// takeOverNode is a device in a club whose keys kim's password "old" opens.
func takeOverNode(t *testing.T) (n *node, kim, max context.Context) {
	t.Helper()
	kim, max = WithAccount(context.Background(), "kim"), WithAccount(context.Background(), "max")
	n = newNode(t)
	if _, err := n.newClub(kim, t.TempDir(), "TSV", "Kim", "PC", "old"); err != nil {
		t.Fatal(err)
	}
	return n, kim, max
}

// opensWith reports whether password opens the keys after a restart. Nothing
// is recorded.
func (n *node) opensWith(t *testing.T, password string) bool {
	t.Helper()
	svc := n.restarted(t)
	if err := svc.Unlock(context.Background(), password); err != nil && password != "" {
		t.Logf("unlock: %v", err)
	}
	return svc.dev != nil
}

func TestTakeOverKeys(t *testing.T) {
	n, _, max := takeOverNode(t)
	id := n.svc.dev.ID
	if err := n.svc.TakeOverKeys(max, "new"); err != nil {
		t.Fatal(err)
	}
	if n.opensWith(t, "old") || !n.opensWith(t, "new") {
		t.Error("the new password alone has to open the keys")
	}
	if got := n.svc.keyAccount(id); got != "max" {
		t.Errorf("recorded account %q", got)
	}
	if st := n.status(t); st.Locked || st.DeviceID != id || st.Mode != club.StatusMember {
		t.Errorf("status %+v", st)
	}
	if files := keyFiles(t, n); len(files) != 2 {
		t.Errorf("%d files in the key folder, want the keys and the record", len(files))
	}
	// It can be repeated.
	if err := n.svc.TakeOverKeys(max, "newer"); err != nil || !n.opensWith(t, "newer") {
		t.Errorf("again: %v", err)
	}
}

// Nothing changes when there is nothing to take over.
func TestTakeOverKeysRefused(t *testing.T) {
	n, _, max := takeOverNode(t)
	before := keyFiles(t, n)
	for name, err := range map[string]error{
		"no password": n.svc.TakeOverKeys(max, ""),
		"no account":  n.svc.TakeOverKeys(context.Background(), "new"),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	locked := n.restarted(t)
	if err := locked.TakeOverKeys(max, "new"); !errors.Is(err, ErrLocked) {
		t.Errorf("locked: %v", err)
	}
	if err := newNode(t).svc.TakeOverKeys(max, "new"); !errors.Is(err, club.ErrNoClub) {
		t.Errorf("without a club: %v", err)
	}
	if _, err := n.conn.Exec(`UPDATE sync_device SET sign_key_ref = 'file:renamed.key.age'`); err != nil {
		t.Fatal(err)
	}
	if err := n.svc.TakeOverKeys(max, "new"); err == nil {
		t.Error("a reference to another file was accepted")
	}
	if after := keyFiles(t, n); !maps.EqualFunc(before, after, bytes.Equal) {
		t.Error("the key folder changed")
	}
}

// If the new file cannot be read, the former one is put back as it was.
func TestTakeOverKeysFailure(t *testing.T) {
	n, _, max := takeOverNode(t)
	id := n.svc.dev.ID
	path := n.svc.keyStore("").Path(id)
	before := keyFiles(t, n)
	n.svc.afterRewrap = func() {
		if n.svc.keyAccount(id) != "" {
			t.Error("the record names an account while the keys change")
		}
		if err := os.WriteFile(path, []byte("garbage"), 0o600); err != nil {
			t.Error(err)
		}
	}
	if err := n.svc.TakeOverKeys(max, "new"); err == nil || errors.Is(err, ErrKeysPassphraseUnknown) {
		t.Fatalf("take over: %v", err)
	}
	if after := keyFiles(t, n); !maps.EqualFunc(before, after, bytes.Equal) {
		t.Error("the key folder is not as before")
	}
	if !n.opensWith(t, "old") {
		t.Error("the old password does not open the keys")
	}

	// The former file cannot be put back either. The keys are still open, so
	// taking them over again saves them.
	dir := filepath.Dir(path)
	n.svc.afterRewrap = func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
		if err := os.WriteFile(dir, nil, 0o600); err != nil {
			t.Error(err)
		}
	}
	if err := n.svc.TakeOverKeys(max, "new"); !errors.Is(err, ErrKeysPassphraseUnknown) {
		t.Fatalf("take over: %v", err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	n.svc.afterRewrap = nil
	if err := n.svc.TakeOverKeys(max, "new"); err != nil || !n.opensWith(t, "new") || n.svc.keyAccount(id) != "max" {
		t.Errorf("take over without a former file: %v", err)
	}
}

// Without the former file the keys are in memory only, so a failure must not
// say that the former password still opens them. Once the folder can be written
// again, taking them over saves them.
func TestTakeOverKeysMissingFileFailure(t *testing.T) {
	n, kim, _ := takeOverNode(t)
	id := n.svc.dev.ID
	path := n.svc.keyStore("").Path(id)
	dir := filepath.Dir(path)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	// A link to nowhere: there is no file, and none can be written.
	if err := os.Rename(dir, dir+"-away"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "missing"), dir); err != nil {
		t.Fatal(err)
	}
	if err := n.svc.TakeOverKeys(kim, "new"); !errors.Is(err, ErrKeysPassphraseUnknown) {
		t.Fatalf("take over: %v, want ErrKeysPassphraseUnknown", err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir+"-away", dir); err != nil {
		t.Fatal(err)
	}
	if err := n.svc.TakeOverKeys(kim, "new"); err != nil || !n.opensWith(t, "new") {
		t.Errorf("second attempt: %v", err)
	}
}

// If it is unknown what opens the keys, an account that took over its own keys
// is still named, so that it can try again. Another account is not named.
func TestTakeOverKeysUnknownKeepsOwnRecord(t *testing.T) {
	for _, c := range []struct{ account, recorded string }{{"kim", "kim"}, {"max", ""}} {
		n, kim, _ := takeOverNode(t)
		id := n.svc.dev.ID
		path := n.svc.keyStore("").Path(id)
		n.svc.afterRewrap = func() {
			if err := os.Remove(path); err != nil {
				t.Error(err)
			}
			if err := os.MkdirAll(filepath.Join(path, "blocked"), 0o700); err != nil {
				t.Error(err)
			}
		}
		ctx := WithAccount(context.Background(), c.account)
		if err := n.svc.TakeOverKeys(ctx, "new"); !errors.Is(err, ErrKeysPassphraseUnknown) {
			t.Fatalf("%s: %v", c.account, err)
		}
		if got := n.svc.keyAccount(id); got != c.recorded {
			t.Errorf("%s: recorded account %q, want %q", c.account, got, c.recorded)
		}
		n.svc.afterRewrap = nil
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		loss, err := n.svc.KeyLoss(kim, c.account, func(string) bool { return true })
		if err != nil || loss == nil || loss.Locked || loss.AccountKnown != (c.recorded != "") {
			t.Errorf("%s: %+v, %v", c.account, loss, err)
		}
		if err := n.svc.TakeOverKeys(ctx, "newer"); err != nil || !n.opensWith(t, "newer") || n.svc.keyAccount(id) != c.account {
			t.Errorf("%s: second attempt: %v", c.account, err)
		}
	}
}

// If the new account cannot be recorded, the former one is not named any more:
// it does not open the keys, and the right one would be deleted unasked.
func TestKeyAccountForgottenIfNotRecorded(t *testing.T) {
	n, _, max := takeOverNode(t)
	id := n.svc.dev.ID
	record := n.svc.accountFile(id)
	n.svc.afterRewrap = func() {
		if err := os.Mkdir(record, 0o700); err != nil {
			t.Error(err)
		}
	}
	if err := n.svc.TakeOverKeys(max, "new"); err != nil {
		t.Fatal(err)
	}
	exists := func(string) bool { return true }
	for _, account := range []string{"kim", "max"} {
		if loss, err := n.svc.KeyLoss(max, account, exists); err != nil || loss == nil || loss.AccountKnown {
			t.Errorf("%s: %+v, %v", account, loss, err)
		}
	}
}

func TestKeyLoss(t *testing.T) {
	ctx := context.Background()
	n, _, _ := takeOverNode(t)
	all := func(string) bool { return true }
	if loss, err := n.svc.KeyLoss(ctx, "kim", all); err != nil || loss == nil || !loss.AccountKnown || loss.Locked || loss.Mode != club.StatusMember {
		t.Errorf("kim: %+v, %v", loss, err)
	}
	if loss, err := n.svc.KeyLoss(ctx, "max", all); err != nil || loss != nil {
		t.Errorf("max: %+v, %v", loss, err)
	}
	if loss, err := n.svc.KeyLoss(ctx, "max", func(string) bool { return false }); err != nil || loss == nil || loss.AccountKnown {
		t.Errorf("max, and kim is gone: %+v, %v", loss, err)
	}
	if loss, err := n.restarted(t).KeyLoss(ctx, "kim", all); err != nil || loss == nil || !loss.Locked {
		t.Errorf("after a restart: %+v, %v", loss, err)
	}
	if loss, err := newNode(t).svc.KeyLoss(ctx, "kim", all); err != nil || loss != nil {
		t.Errorf("without a club: %+v, %v", loss, err)
	}

	// A new club that is not confirmed yet.
	c := newNode(t)
	if _, err := c.svc.Create(WithAccount(ctx, "kim"), t.TempDir(), "TSV", "Kim", "PC", "old"); err != nil {
		t.Fatal(err)
	}
	if loss, err := c.svc.KeyLoss(ctx, "kim", all); err != nil || loss == nil || loss.Mode != ModeCreating {
		t.Errorf("creating: %+v, %v", loss, err)
	}
	if err := c.svc.TakeOverKeys(WithAccount(ctx, "max"), "new"); err != nil || !c.opensWith(t, "new") {
		t.Errorf("take over while creating: %v", err)
	}
}
