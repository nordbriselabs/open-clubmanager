package collab

import (
	"context"
	"os"
	"testing"
)

// The account that opens the device keys is only recorded to name it. If that
// fails, the keys are opened all the same.
func TestKeyAccount(t *testing.T) {
	kim, max := WithAccount(context.Background(), "kim"), WithAccount(context.Background(), "max")
	n := newNode(t)
	if _, err := n.newClub(kim, t.TempDir(), "TSV", "Kim", "PC", "pw"); err != nil {
		t.Fatal(err)
	}
	path := n.svc.accountFile(n.svc.dev.ID)
	locked := func(want string) {
		t.Helper()
		n.restart(t, "wrong")
		if st := n.status(t); !st.Locked || st.KeyAccount != want {
			t.Errorf("locked %v by %q, want by %q", st.Locked, st.KeyAccount, want)
		}
	}
	unlocked := func(ctx context.Context, password string) {
		t.Helper()
		if err := n.svc.Unlock(ctx, password); err != nil {
			t.Fatal(err)
		}
		if st := n.status(t); st.Locked || st.KeyAccount != "" {
			t.Fatalf("locked %v by %q", st.Locked, st.KeyAccount)
		}
	}
	locked("kim")

	// The wrong password of another account says nothing about the record.
	if err := n.svc.Unlock(max, "other"); err != nil {
		t.Fatal(err)
	}
	locked("kim")

	// Two accounts with the same password: the one that changes it takes the
	// keys along.
	unlocked(kim, "pw")
	if ok, err := n.svc.ChangePassphrase(max, "pw", "new-pw"); err != nil || !ok {
		t.Fatalf("change: %v, %v", ok, err)
	}
	locked("max")

	// The record cannot be read or written.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	locked("")
	unlocked(max, "new-pw")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	// Without an account nothing is recorded.
	locked("")
	unlocked(context.Background(), "new-pw")
	locked("")
}

// An id that is not a plain file name never leads out of the key folder.
func TestAccountFileStaysInKeyFolder(t *testing.T) {
	n := newNode(t)
	for _, id := range []string{"", "x/../../y", "../y"} {
		if path := n.svc.accountFile(id); path != "" {
			t.Errorf("%q: %s", id, path)
		}
	}
}
