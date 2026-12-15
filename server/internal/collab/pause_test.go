package collab

import (
	"context"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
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
	go func() { paused <- a.svc.Pause() }()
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
