//go:build !windows

package db

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The database under the shortened name can be the open one, for example if
// "/x/Club" is open and "/x/Club?/club.db" is chosen. Looking for it must not
// drop the locks SQLite holds on it (#720).
func TestCheckMisplacedKeepsLock(t *testing.T) {
	root := realTempDir(t)
	short, path := filepath.Join(root, "Club"), filepath.Join(root, "Club?", "club.db")
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	conn, err := Open(context.Background(), short)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// With changes that are only in the -wal.
	insertGroup(t, conn, "Senioren")
	if !lockedForOthers(t, short) {
		t.Fatal("the test needs a database that SQLite has locked")
	}

	if err := CheckMisplaced(path); !errors.Is(err, ErrMisplacedDatabase) {
		t.Errorf("CheckMisplaced: %v, want ErrMisplacedDatabase", err)
	}
	if !lockedForOthers(t, short) {
		t.Fatal("the lock is gone after CheckMisplaced")
	}
	opened, err := Open(context.Background(), path)
	if err == nil {
		opened.Close()
	}
	if !errors.Is(err, ErrMisplacedDatabase) {
		t.Errorf("Open: %v, want ErrMisplacedDatabase", err)
	}
	if !lockedForOthers(t, short) {
		t.Error("the lock is gone after Open")
	}
	if got := openGroup(t, conn); got != "Senioren" {
		t.Errorf("group %q, want Senioren", got)
	}
}
