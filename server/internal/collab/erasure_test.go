package collab

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/engine"
)

// After a member was erased in local mode, the database holds purge marks.
// The first snapshots of a new club would carry them, and while this app
// version does not apply purges, every joining device would refuse those
// snapshots, so nobody could ever join. Creating a club is refused then, and
// nothing is written: no folder, no club, no device keys. Once the switch
// engine.PurgesApplied is on, this gate and its test go together.
func TestCreateRefusedWhilePurgeMarksCannotBeShared(t *testing.T) {
	if engine.PurgesApplied() {
		t.Fatal("purges are applied: remove the club creation gate and this test")
	}
	ctx := context.Background()
	a := newNode(t)
	if _, err := a.conn.Exec(`INSERT INTO sync_field_clock (tbl, pk, col, hlc, clock_epoch, purged)
		VALUES ('members', '["0190a1b2-0000-7000-8000-000000000001"]', '*', '0000000000ff-0000', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	shared := t.TempDir()
	if _, err := a.svc.Create(ctx, shared, "TSV", "Petra", "Laptop", "pw-a"); !errors.Is(err, ErrClubCreateNotAvailable) {
		t.Fatalf("create: %v, want ErrClubCreateNotAvailable", err)
	}
	entries, err := os.ReadDir(shared)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("the refused create wrote %d entries into the folder", len(entries))
	}
	if st := a.status(t); st.Mode != "local" {
		t.Errorf("mode after the refused create = %q, want local", st.Mode)
	}
	var keys int
	if err := a.conn.QueryRow(`SELECT COUNT(*) FROM sync_device WHERE device_id IS NOT NULL`).Scan(&keys); err != nil {
		t.Fatal(err)
	}
	if keys != 0 {
		t.Error("the refused create set up a device identity")
	}

	// Without purge marks the club is created as before.
	b := newNode(t)
	if _, err := b.svc.Create(ctx, t.TempDir(), "TSV", "Petra", "Laptop", "pw-b"); err != nil {
		t.Fatalf("create without purge marks: %v", err)
	}
}
