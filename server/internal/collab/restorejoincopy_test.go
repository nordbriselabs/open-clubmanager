package collab

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

// restoreJoinCopy replaces the database of n with the copy made before its
// join, as restoring a backup does: the sync state of the replaced database is
// carried over to the copy (club.CarryOverSyncState), and the app starts on it.
func restoreJoinCopy(t *testing.T, n *node) *node {
	t.Helper()
	ctx := context.Background()
	backups := n.backups(t)
	if len(backups) != 1 {
		t.Fatalf("backups %v", backups)
	}
	data, err := os.ReadFile(backups[0])
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(n.path), "restored.db")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	prev, err := club.ReadPreviousSyncState(ctx, n.conn)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	reason, err := club.CarryOverSyncState(ctx, conn, prev)
	if err != nil || reason != "" {
		t.Fatalf("carry over: %q, %v", reason, err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	return open(t, path, "pw-b")
}

// The copy made before a join holds no club. Restoring it takes the device out
// of the club locally only: the club still lists it, or still holds its join
// request, until someone removes that there. The user guide says so
// (docs/user/zusammenarbeit/beitreten.md, "Frühere Daten zurückholen").
func TestRestoredJoinCopyLeavesTheClubOnlyLocally(t *testing.T) {
	ctx := context.Background()

	t.Run("join confirmed", func(t *testing.T) {
		admin, dir, inv := invitation(t)
		b := newNode(t)
		b.member(t, 1, "Erika")
		b.join(t, dir, inv.Code)
		admitted(t, admin, b)
		joined := b.svc.dev.ID

		n := restoreJoinCopy(t, b)
		if st := n.status(t); st.Mode != "local" {
			t.Errorf("mode %q after restoring the copy, want local", st.Mode)
		}
		if n.count(t, `SELECT COUNT(*) FROM sync_club`) != 0 || n.count(t, `SELECT COUNT(*) FROM members`) != 1 {
			t.Error("the restored copy holds a club or lacks the earlier data")
		}
		admin.sync(t)
		devices, err := admin.svc.Devices(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(devices, func(d DeviceInfo) bool { return d.DeviceID == joined }) {
			t.Errorf("the club no longer lists the device: %+v", devices)
		}
	})

	t.Run("request still open", func(t *testing.T) {
		admin, dir, inv := invitation(t)
		b := newNode(t)
		b.member(t, 1, "Erika")
		b.join(t, dir, inv.Code)
		joining := b.svc.dev.ID

		n := restoreJoinCopy(t, b)
		if st := n.status(t); st.Mode != "local" {
			t.Errorf("mode %q after restoring the copy, want local", st.Mode)
		}
		if err := n.svc.CancelJoin(ctx); err == nil {
			t.Error("the join can still be cancelled after the restore")
		}
		admin.sync(t)
		reqs := admin.svc.Requests()
		if len(reqs) != 1 || reqs[0].DeviceID != joining {
			t.Errorf("requests in the club after the restore: %+v", reqs)
		}
	})
}
