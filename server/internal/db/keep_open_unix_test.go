//go:build !windows

// Not on Windows: a lock belongs to the handle there, not to the process.

package db

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const tryLockEnv = "OCM_TEST_TRY_LOCK"

// TestTryLockDatabase is the other process of the test below, which starts it;
// by itself it does nothing. It says whether it could lock the database file
// like SQLite does when it closes a database as its last user (the "shared
// bytes" in os.h of SQLite).
func TestTryLockDatabase(t *testing.T) {
	path := os.Getenv(tryLockEnv)
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	lock := syscall.Flock_t{Type: syscall.F_WRLCK, Whence: io.SeekStart, Start: 0x40000002, Len: 510}
	err = syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, &lock)
	switch {
	case err == nil:
		fmt.Println("\nfree")
	case errors.Is(err, syscall.EAGAIN), errors.Is(err, syscall.EACCES):
		fmt.Println("\nlocked")
	default:
		t.Fatal(err)
	}
}

func lockedForOthers(t *testing.T, path string) bool {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestTryLockDatabase$")
	cmd.Env = append(os.Environ(), tryLockEnv+"="+path)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	locked, free := strings.Contains(string(out), "\nlocked"), strings.Contains(string(out), "\nfree")
	if locked == free {
		t.Fatalf("the other process says %q", out)
	}
	return locked
}

// Copying the file of the open database must not drop the lock SQLite holds on
// it, also if the copy fails (#695).
func TestKeepOpenDatabaseKeepsLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "club.db")
	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	if _, err := conn.Exec(addGroup); err != nil {
		t.Fatal(err)
	}
	if !lockedForOthers(t, path) {
		t.Fatal("the test needs a database that SQLite has locked")
	}

	releaseCopy, err := KeepOpenDatabase(path, path+".kept")
	if err != nil {
		t.Fatal(err)
	}
	if !lockedForOthers(t, path) {
		t.Error("the lock is gone after the copy")
	}
	releaseFailed, err := KeepOpenDatabase(path, path+".kept")
	if err == nil {
		t.Error("no error for a name in use")
	}
	if !lockedForOthers(t, path) {
		t.Error("the lock is gone after a copy that failed")
	}

	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	releaseCopy()
	releaseFailed()
}
