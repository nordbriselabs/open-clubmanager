package collab

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// These tests let a step fail after the local data was cleared (issue #603): the
// error then says so and names the unencrypted copy, whatever else it is.

// mustNameCopy checks that err says the local data is cleared and names the one
// copy next to the database, without its folder in the text.
func (n *node) mustNameCopy(t *testing.T, err error) {
	t.Helper()
	backups := n.backups(t)
	if len(backups) != 1 {
		t.Fatalf("copies %q", n.copies(t))
	}
	var cleared *LocalDataClearedError
	if !errors.As(err, &cleared) {
		t.Fatalf("error %v does not say that the data is cleared", err)
	}
	if cleared.Copy != backups[0] {
		t.Errorf("copy %q, want %q", cleared.Copy, backups[0])
	}
	if strings.Contains(err.Error(), filepath.Dir(n.path)) {
		t.Errorf("the text names the folder: %v", err)
	}
	if got := n.count(t, `SELECT COUNT(*) FROM members`); got != 0 {
		t.Errorf("%d members", got)
	}
}

func mustNameNoCopy(t *testing.T, err error) {
	t.Helper()
	var cleared *LocalDataClearedError
	if err == nil || errors.As(err, &cleared) {
		t.Fatalf("error %v", err)
	}
}

func TestFailureAfterClearingNamesTheCopy(t *testing.T) {
	ctx := context.Background()
	t.Run("join", func(t *testing.T) {
		_, dir, inv := invitation(t)
		n := newNode(t)
		n.member(t, 1, "Erika")
		blocked := filepath.Join(dir, filepath.Dir(layout.RequestPath("x")))
		if err := os.RemoveAll(blocked); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(blocked, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := n.svc.Join(ctx, dir, inv.Code, "Erika", "PC", "pw-b", true)
		n.mustNameCopy(t, err)
		// The next attempt has nothing to clear and says nothing of a copy.
		_, err = n.svc.Join(ctx, dir, inv.Code, "Erika", "PC", "pw-b", true)
		mustNameNoCopy(t, err)
		if got := n.backups(t); len(got) != 1 {
			t.Errorf("copies %q", got)
		}
	})
	t.Run("recovery", func(t *testing.T) {
		admin, n := newNode(t), newNode(t)
		made, err := admin.newClub(ctx, t.TempDir(), "TSV", "Petra", "Laptop", "pw-a")
		if err != nil {
			t.Fatal(err)
		}
		n.member(t, 1, "Erika")
		n.interrupt(t, interruptions[1], false, func() error {
			err = n.svc.Recover(ctx, made.Path, made.RecoveryKit, "Erika", "PC", "pw-b", true, "", nil)
			return err
		})
		if !errors.Is(err, errGone) {
			t.Errorf("the cause is lost: %v", err)
		}
		n.mustNameCopy(t, err)
	})
}

func TestFailureWithoutClearingNamesNoCopy(t *testing.T) {
	t.Run("before the commit", func(t *testing.T) {
		eachWayToMakeRoom(t, func(t *testing.T, n *node, run func() error) {
			n.exec(t, failDelete)
			mustNameNoCopy(t, run())
		})
	})
	// The commit failed, and the data is still there.
	t.Run("commit", func(t *testing.T) {
		eachWayToMakeRoom(t, func(t *testing.T, n *node, run func() error) {
			n.exec(t, failCommitTable)
			n.exec(t, failCommitRow)
			mustNameNoCopy(t, run())
			if got := n.count(t, `SELECT COUNT(*) FROM members`); got != 1 {
				t.Errorf("%d members", got)
			}
		})
	})
	t.Run("before the copy", func(t *testing.T) {
		n := newNode(t)
		n.member(t, 1, "Erika")
		_, err := n.svc.Join(context.Background(), t.TempDir(), "", "Erika", "PC", "pw-b", true)
		mustNameNoCopy(t, err)
	})
}

// A commit that reports an error may have cleared the data all the same.
func TestCommitErrorAfterClearingNamesTheCopy(t *testing.T) {
	errCommit := errors.New("commit failed")
	clear := clearSyncedData
	clearSyncedData = func(ctx context.Context, conn *sql.DB, mark int64) error {
		if err := clear(ctx, conn, mark); err != nil {
			return err
		}
		return errCommit
	}
	t.Cleanup(func() { clearSyncedData = clear })
	eachWayToMakeRoom(t, func(t *testing.T, n *node, run func() error) {
		err := run()
		if !errors.Is(err, errCommit) {
			t.Fatalf("error %v", err)
		}
		n.mustNameCopy(t, err)
	})
}

// If the commit reported an error and the tables cannot be read afterwards, it is
// not known whether the data is still there: the copy is named all the same.
func TestCommitErrorNamesTheCopyIfTablesCannotBeRead(t *testing.T) {
	errCommit, errRead := errors.New("commit failed"), errors.New("cannot read")
	clear, empty := clearSyncedData, tablesEmpty
	unreadable := false
	clearSyncedData = func(ctx context.Context, conn *sql.DB, mark int64) error {
		if err := clear(ctx, conn, mark); err != nil {
			return err
		}
		unreadable = true
		return errCommit
	}
	tablesEmpty = func(ctx context.Context, conn *sql.DB) (bool, error) {
		if unreadable {
			return false, errRead
		}
		return empty(ctx, conn)
	}
	t.Cleanup(func() { clearSyncedData, tablesEmpty = clear, empty })
	eachWayToMakeRoom(t, func(t *testing.T, n *node, run func() error) {
		unreadable = false
		err := run()
		unreadable = false
		if !errors.Is(err, errCommit) {
			t.Fatalf("error %v", err)
		}
		n.mustNameCopy(t, err)
	})
}

// Once the data is cleared, or may be, the copy stays, whatever a later call
// reports.
func TestCopyStaysOnceCleared(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	n := newNode(t)
	n.member(t, 1, "Erika")
	n.status(t) // opens the database for the service
	room, done, err := n.svc.backupToMakeRoom(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := room(ctx); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := room(ctx); !errors.Is(err, club.ErrNotCleared) {
		t.Fatalf("error %v", err)
	}
	if err := done(nil); err != nil {
		t.Fatal(err)
	}
	if got := n.backups(t); len(got) != 1 {
		t.Fatalf("copies %q", n.copies(t))
	}
	n.mustNameCopy(t, done(context.Canceled))
}

// If it is not known whether the unfinished club was removed, the copy stays.
func TestCopyStaysIfUndoingMayHaveWorked(t *testing.T) {
	errCommit := errors.New("commit failed")
	n, _ := halfCreated(t, t.TempDir(), creations[0], false)
	undo := undoCreate
	undoCreate = func(ctx context.Context, conn *sql.DB) error {
		if err := undo(ctx, conn); err != nil {
			return err
		}
		return errCommit
	}
	t.Cleanup(func() { undoCreate = undo })
	err := n.svc.UndoCreate(context.Background(), false)
	if !errors.Is(err, errCommit) {
		t.Fatalf("error %v", err)
	}
	got := n.undoBackups(t)
	if len(got) != 1 {
		t.Fatalf("copies %q", n.copies(t))
	}
	// The copy is unencrypted, so the error names it: nobody would know of it.
	var kept *UndoCopyKeptError
	if !errors.As(err, &kept) {
		t.Fatalf("error %v does not name the copy", err)
	}
	if kept.Copy != got[0] {
		t.Errorf("copy %q, want %q", kept.Copy, got[0])
	}
	if strings.Contains(err.Error(), filepath.Dir(n.path)) {
		t.Errorf("the text names the folder: %v", err)
	}
	// It does not say that data was cleared: undoing clears none.
	var cleared *LocalDataClearedError
	if errors.As(err, &cleared) {
		t.Errorf("error %v says that data was cleared", err)
	}
}

// If certainly nothing was undone, the copy is gone, and the error names none.
func TestUndoThatChangedNothingNamesNoCopy(t *testing.T) {
	n, _ := halfCreated(t, t.TempDir(), creations[0], false)
	undo := undoCreate
	undoCreate = func(context.Context, *sql.DB) error { return fmt.Errorf("%w: stopped", club.ErrNotUndone) }
	t.Cleanup(func() { undoCreate = undo })
	err := n.svc.UndoCreate(context.Background(), false)
	var kept *UndoCopyKeptError
	if !errors.Is(err, club.ErrNotUndone) || errors.As(err, &kept) {
		t.Fatalf("error %v", err)
	}
	if got := n.undoBackups(t); len(got) != 0 {
		t.Errorf("copies %q", got)
	}
}
