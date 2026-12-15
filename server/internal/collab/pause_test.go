package collab

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

const notYet = 100 * time.Millisecond

// Pause waits for a running admin action, and sync runs and admin actions
// started during the pause wait for resume.
func TestPauseWaitsForRunningWork(t *testing.T) {
	ctx := context.Background()
	a := newNode(t)
	if _, err := a.svc.Create(ctx, t.TempDir(), "TSV", "Petra", "Laptop", "pw-a"); err != nil {
		t.Fatal(err)
	}

	// An admin action that is still running.
	_, done, err := a.svc.useClub()
	if err != nil {
		t.Fatal(err)
	}
	paused := make(chan func(), 1)
	go func() {
		resume, err := a.svc.Pause(ctx)
		if err != nil {
			t.Error(err)
		}
		paused <- resume
	}()
	select {
	case resume := <-paused:
		resume()
		t.Fatal("Pause returned while an admin action was running")
	case <-time.After(notYet):
	}
	done()
	var resume func()
	select {
	case resume = <-paused:
	case <-time.After(10 * time.Second):
		t.Fatal("Pause did not return after the admin action ended")
	}

	synced := make(chan error, 1)
	go func() {
		_, err := a.svc.Sync(ctx)
		synced <- err
	}()
	invited := make(chan error, 1)
	go func() {
		_, err := a.svc.CreateInvite(ctx, acl.RoleCoach, "")
		invited <- err
	}()
	select {
	case <-synced:
		t.Fatal("a sync ran during the pause")
	case <-invited:
		t.Fatal("an invite was created during the pause")
	case <-time.After(notYet):
	}
	resume()
	resume() // a second call is harmless
	for name, ch := range map[string]chan error{"sync": synced, "invite": invited} {
		select {
		case err := <-ch:
			if err != nil {
				t.Errorf("%s after the pause: %v", name, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s never ran after the pause", name)
		}
	}
}

// Pause gives up when its context ends while a sync run or admin action is
// still running, and leaves nothing paused.
func TestPauseGivesUpOnTimeout(t *testing.T) {
	ctx := context.Background()
	a := newNode(t)
	if _, err := a.svc.Create(ctx, t.TempDir(), "TSV", "Petra", "Laptop", "pw-a"); err != nil {
		t.Fatal(err)
	}
	_, done, err := a.svc.useClub()
	if err != nil {
		t.Fatal(err)
	}
	pctx, cancel := context.WithTimeout(ctx, notYet)
	defer cancel()
	resume, err := a.svc.Pause(pctx)
	if !errors.Is(err, context.DeadlineExceeded) || resume != nil {
		t.Fatalf("Pause while busy: %v", err)
	}
	done()

	synced := make(chan error, 1)
	go func() {
		_, err := a.svc.Sync(ctx)
		synced <- err
	}()
	select {
	case err := <-synced:
		if err != nil {
			t.Fatalf("sync after the timed-out pause: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("sync blocked after the timed-out pause")
	}
}

// A club blocked after a restore is not reported as a background refresh
// error every RefreshInterval: Sync shows the block in the status, and the
// error itself is not logged either.
func TestBlockedSyncIsNotLoggedByRefresh(t *testing.T) {
	ctx := context.Background()
	a := newNode(t)
	if _, err := a.svc.Create(ctx, t.TempDir(), "TSV", "Petra", "Laptop", "pw-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.conn.Exec(`UPDATE sync_club SET restore_blocked = ?`, club.BlockUnverified); err != nil {
		t.Fatal(err)
	}
	// Reopen the database as after a restore.
	conn, err := db.Open(ctx, a.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	a.conn = conn
	if err := a.svc.Unlock(ctx, "pw-a"); err != nil {
		t.Fatal(err)
	}
	st, err := a.svc.Sync(ctx)
	if worthLogging(err) {
		t.Errorf("sync of a blocked club would be logged: %v", err)
	}
	if err != nil || st.SyncBlocked != club.BlockUnverified {
		t.Fatalf("sync of a blocked club: %+v, %v", st, err)
	}
	if worthLogging(fmt.Errorf("refresh: %w", club.ErrSyncBlocked)) {
		t.Error("ErrSyncBlocked is logged")
	}
	if !worthLogging(errors.New("folder unreachable")) {
		t.Error("other errors are not logged")
	}
}

// A second Pause gives up when its context ends while the first one still
// holds the service.
func TestPauseGivesUpWhilePaused(t *testing.T) {
	a := newNode(t)
	resume, err := a.svc.Pause(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer resume()
	pctx, cancel := context.WithTimeout(context.Background(), notYet)
	defer cancel()
	if r, err := a.svc.Pause(pctx); !errors.Is(err, context.DeadlineExceeded) || r != nil {
		t.Fatalf("second Pause: %v", err)
	}
}
