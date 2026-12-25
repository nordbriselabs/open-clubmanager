package collab

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// These tests look at the unencrypted copies next to the database that are made
// before a join, a recovery or undoing a half-created club (issue #603).

var copyTime = time.Date(2026, 12, 25, 23, 30, 5, 123e6, time.FixedZone("CET", 3600))

// copies returns the names of the files next to the database, except for those of
// the database itself.
func (n *node) copies(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(n.path))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		base := filepath.Base(n.path)
		if !e.IsDir() && !slices.Contains([]string{base, base + "-wal", base + "-shm"}, e.Name()) {
			out = append(out, e.Name())
		}
	}
	return out
}

// mustHoldCopies checks the names of the copies and that only the owner can read
// them. Windows has no such file modes.
func (n *node) mustHoldCopies(t *testing.T, want ...string) {
	t.Helper()
	got := n.copies(t)
	if !slices.Equal(got, want) {
		t.Errorf("copies %q, want %q", got, want)
	}
	for _, name := range got {
		info, err := os.Stat(filepath.Join(filepath.Dir(n.path), name))
		if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
			t.Errorf("%s: %v, %v", name, info, err)
		}
	}
}

// The name tells handlers.RemoveExpiredCopies when the copy was made, in UTC.
func TestCopyBeforeJoinIsPrivateAndExpires(t *testing.T) {
	_, dir, inv := invitation(t)
	b := newNode(t)
	b.member(t, 1, "Erika")
	b.svc.Now = func() time.Time { return copyTime }
	if _, err := b.svc.Join(context.Background(), dir, inv.Code, "Erika", "PC", "pw-b", true); err != nil {
		t.Fatal(err)
	}
	b.mustHoldCopies(t, "clubmanager-vor-beitritt-20261225-223005.123.db")
}

func TestCopyBeforeCreatingAgainIsPrivateAndExpires(t *testing.T) {
	n, _ := halfCreated(t, t.TempDir(), creations[0], false)
	n.svc.Now = func() time.Time { return copyTime }
	if err := n.svc.UndoCreate(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	n.mustHoldCopies(t, "clubmanager-vor-neuanlegen-20261225-223005.123.db")
}

// With a clock far behind, a time stamp would say that the copy is long due. So it
// has no deadline yet.
func TestCopiesMadeWithSlowClockHaveNoDeadline(t *testing.T) {
	slow := func() time.Time { return time.Date(2020, 1, 2, 3, 4, 5, 6e6, time.UTC) }
	_, dir, inv := invitation(t)
	b := newNode(t)
	b.member(t, 1, "Erika")
	b.svc.Now = slow
	if _, err := b.svc.Join(context.Background(), dir, inv.Code, "Erika", "PC", "pw-b", true); err != nil {
		t.Fatal(err)
	}
	b.mustHoldCopies(t, "clubmanager-vor-beitritt-20200102-030405.db")

	n, _ := halfCreated(t, t.TempDir(), creations[0], false)
	n.svc.Now = slow
	if err := n.svc.UndoCreate(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	n.mustHoldCopies(t, "clubmanager-vor-neuanlegen-20200102-030405.db")
}

// The copies of a recovery have no deadline yet: their data must stay until the
// recovery ended. The first start after that gives them one. This holds for the
// copy of every attempt.
func TestCopiesOfEveryRecoveryAttempt(t *testing.T) {
	ctx := context.Background()
	admin, b := newNode(t), newNode(t)
	made, err := admin.newClub(ctx, t.TempDir(), "TSV", "Petra", "Laptop", "pw-a")
	if err != nil {
		t.Fatal(err)
	}
	b.member(t, 1, "Erika")
	b.svc.Now = func() time.Time { return copyTime }
	recoverClub := func() error {
		return b.svc.Recover(ctx, made.Path, made.RecoveryKit, "Erika", "PC", "pw-b", true, "", nil)
	}
	b.interrupt(t, interruptions[1], true, recoverClub)
	b.mustHoldCopies(t, "clubmanager-vor-beitritt-20261225-223005.db")

	b.member(t, 2, "Max")
	if err := recoverClub(); err != nil {
		t.Fatal(err)
	}
	b.mustHoldCopies(t, "clubmanager-vor-beitritt-20261225-223005.db", "clubmanager-vor-beitritt-20261225-223006.db")
}

// A crash between the copy and clearing leaves the copy; the next attempt makes
// another one and overwrites nothing.
func TestCopyOverwritesNothing(t *testing.T) {
	ctx := context.Background()
	n := newNode(t)
	n.member(t, 1, "Erika")
	n.status(t) // opens the database for the service
	n.svc.Now = func() time.Time { return copyTime }
	for _, name := range []string{"clubmanager-vor-beitritt-20261225-223005.123.db", "clubmanager-vor-beitritt-20261225-223005.124.db-journal"} {
		if err := os.WriteFile(filepath.Join(filepath.Dir(n.path), name), []byte("something else"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if _, _, err := n.svc.backupLocalData(ctx, false); err != nil {
			t.Fatal(err)
		}
	}
	n.mustHoldCopies(t,
		"clubmanager-vor-beitritt-20261225-223005.123.db", "clubmanager-vor-beitritt-20261225-223005.124.db-journal",
		"clubmanager-vor-beitritt-20261225-223005.125.db", "clubmanager-vor-beitritt-20261225-223005.126.db")
	b, err := os.ReadFile(filepath.Join(filepath.Dir(n.path), "clubmanager-vor-beitritt-20261225-223005.123.db"))
	if err != nil || string(b) != "something else" {
		t.Errorf("the file was changed: %v", err)
	}
}

// If the copy cannot be put on disk, nothing is cleared and no part of it stays.
func TestNothingClearedWithoutCopyOnDisk(t *testing.T) {
	flushed := flushCopy
	flushCopy = func(path string) error {
		if err := os.WriteFile(path+"-journal", nil, 0o600); err != nil {
			t.Fatal(err)
		}
		return os.ErrInvalid
	}
	t.Cleanup(func() { flushCopy = flushed })

	_, dir, inv := invitation(t)
	b := newNode(t)
	b.member(t, 1, "Erika")
	b.status(t) // opens the database for the service
	b.mustRefuseJoin(t, dir, inv.Code, "pw-b", os.ErrInvalid)
	b.mustHoldCopies(t)

	n, left := halfCreated(t, t.TempDir(), creations[0], false)
	n.mustNotUndo(t, left, os.ErrInvalid)
	n.mustHoldCopies(t)
}

// If the link at the database path was turned while the app runs, the copy goes
// next to the database that is open, not next to the other one.
func TestCopyGoesNextToTheOpenDatabase(t *testing.T) {
	ctx := context.Background()
	n := newNode(t)
	n.member(t, 1, "Erika")
	other := filepath.Join(t.TempDir(), "other.db")
	conn, err := db.Open(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	open, link := n.path, filepath.Join(t.TempDir(), "link.db")
	if err := os.Symlink(other, link); err != nil {
		t.Logf("no symbolic links here: %v", err)
		return
	}
	n.status(t) // opens the database for the service
	n.path = link
	n.svc.Now = func() time.Time { return copyTime }
	path, _, err := n.svc.backupLocalData(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	n.path = open
	n.mustHoldCopies(t, "clubmanager-vor-beitritt-20261225-223005.123.db")
	if !db.SameFile(path, filepath.Join(filepath.Dir(open), "clubmanager-vor-beitritt-20261225-223005.123.db")) {
		t.Errorf("copy at %s", path)
	}
}
