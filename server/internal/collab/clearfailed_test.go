package collab

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

// These tests let clearing the local data fail and look at the unencrypted copy
// made before (issue #603): it goes only if certainly nothing was cleared.

func (n *node) exec(t *testing.T, stmt string) {
	t.Helper()
	if _, err := n.conn.Exec(stmt); err != nil {
		t.Fatal(err)
	}
}

// The statements that let clearing the members fail.
const (
	failDelete = `CREATE TRIGGER no_clearing BEFORE DELETE ON members BEGIN SELECT RAISE(ABORT, 'stopped'); END`
	// Checked at the commit only.
	failCommitTable = `CREATE TABLE needs_member (id TEXT REFERENCES members(id) DEFERRABLE INITIALLY DEFERRED)`
	failCommitRow   = `INSERT INTO needs_member SELECT id FROM members`
)

// eachWayToMakeRoom runs test with a device with one member, once for a join and
// once for a recovery with the recovery kit.
func eachWayToMakeRoom(t *testing.T, test func(t *testing.T, n *node, run func() error)) {
	ctx := context.Background()
	t.Run("join", func(t *testing.T) {
		_, dir, inv := invitation(t)
		n := newNode(t)
		n.member(t, 1, "Erika")
		test(t, n, func() error {
			_, err := n.svc.Join(ctx, dir, inv.Code, "Erika", "PC", "pw-b", true)
			return err
		})
	})
	t.Run("recovery", func(t *testing.T) {
		admin, n := newNode(t), newNode(t)
		made, err := admin.newClub(ctx, t.TempDir(), "TSV", "Petra", "Laptop", "pw-a")
		if err != nil {
			t.Fatal(err)
		}
		n.member(t, 1, "Erika")
		test(t, n, func() error {
			return n.svc.Recover(ctx, made.Path, made.RecoveryKit, "Erika", "PC", "pw-b", true, "", nil)
		})
	})
}

func TestCopyGoesIfClearingFailsBeforeCommit(t *testing.T) {
	eachWayToMakeRoom(t, func(t *testing.T, n *node, run func() error) {
		n.exec(t, failDelete)
		if err := run(); err == nil || !strings.Contains(err.Error(), "stopped") {
			t.Fatalf("error %v", err)
		}
		if got := n.count(t, `SELECT COUNT(*) FROM members`); got != 1 {
			t.Errorf("%d members", got)
		}
		n.mustHoldCopies(t)
	})
}

func TestCopyStaysIfCommitFails(t *testing.T) {
	eachWayToMakeRoom(t, func(t *testing.T, n *node, run func() error) {
		n.exec(t, failCommitTable)
		n.exec(t, failCommitRow)
		if err := run(); err == nil || !strings.Contains(err.Error(), "FOREIGN KEY") {
			t.Fatalf("error %v", err)
		}
		backups := n.backups(t)
		if len(backups) != 1 {
			t.Fatalf("copies %q", n.copies(t))
		}
		if members, _ := backupCounts(t, backups[0]); members != 1 {
			t.Errorf("the copy holds %d members", members)
		}
	})
}

func TestCopyGoesIfClearingIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	n := newNode(t)
	n.member(t, 1, "Erika")
	n.status(t) // opens the database for the service
	room, done, err := n.svc.backupToMakeRoom(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := n.copies(t); len(got) != 1 {
		t.Fatalf("copies %q", got)
	}
	cancel()
	if err := room(ctx); !errors.Is(err, context.Canceled) || !errors.Is(err, club.ErrNotCleared) {
		t.Fatalf("error %v", err)
	}
	if err := done(context.Canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v", err)
	}
	if got := n.count(t, `SELECT COUNT(*) FROM members`); got != 1 {
		t.Errorf("%d members", got)
	}
	n.mustHoldCopies(t)
}
