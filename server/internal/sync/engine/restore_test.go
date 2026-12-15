package engine

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// restoreBackup replaces n's database by a copy of backup and carries the
// sync state of the replaced database over, as a restore does.
func (n *node) restoreBackup(backup string) string {
	n.t.Helper()
	prev, err := club.ReadPreviousSyncState(ctx, n.conn)
	if err != nil {
		n.t.Fatal(err)
	}
	conn, err := db.Open(ctx, backup)
	if err != nil {
		n.t.Fatal(err)
	}
	n.t.Cleanup(func() { conn.Close() })
	reason, err := club.CarryOverSyncState(ctx, conn, prev)
	if err != nil {
		n.t.Fatal(err)
	}
	n.conn = conn
	n.store = store.New(conn)
	c, err := club.Open(ctx, conn, n.dev, n.tr)
	if err != nil {
		n.t.Fatal(err)
	}
	n.attach(c)
	return reason
}

// A device restored from an older backup continues its streams after the
// last segment it published instead of writing a used seq again (§11.3).
func TestRestoredDeviceDoesNotForkItsStream(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	a.member(1, "Anna", "A")
	syncAll(a, b)

	backup := filepath.Join(t.TempDir(), "backup.db")
	a.exec(`VACUUM INTO ?`, backup)
	a.member(2, "Bert", "B")
	syncAll(a, b)
	_, seqBefore := a.stream(a.dev.ID, db.ScopeMembersCore)

	if reason := a.restoreBackup(backup); reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if _, seq := a.stream(a.dev.ID, db.ScopeMembersCore); seq != seqBefore {
		t.Fatalf("own seq after restore %d, want %d", seq, seqBefore)
	}
	a.member(3, "Cleo", "C")
	syncAll(a, b)
	if _, seq := a.stream(a.dev.ID, db.ScopeMembersCore); seq != seqBefore+1 {
		t.Errorf("own seq after the next write %d, want %d", seq, seqBefore+1)
	}
	if status, seq := b.stream(a.dev.ID, db.ScopeMembersCore); status != StatusOK || seq != seqBefore+1 {
		t.Errorf("b sees a's stream as %s at seq %d after the restore", status, seq)
	}
	if n := b.count(`SELECT COUNT(*) FROM members WHERE number = 3`); n != 1 {
		t.Error("the change written after the restore did not reach b")
	}
}

func TestBlockedClubDoesNotSync(t *testing.T) {
	mem := transport.NewMemory()
	a := newNode(t, "a", mem)
	a.create()
	backup := filepath.Join(t.TempDir(), "backup.db")
	a.exec(`VACUUM INTO ?`, backup)
	a.exec(`UPDATE sync_device SET device_id = 'other'`)
	if reason := a.restoreBackup(backup); reason != club.BlockOtherDevice {
		t.Fatalf("reason %q", reason)
	}
	files, _ := mem.List(ctx, "")
	if _, err := a.eng.Sync(ctx); !errors.Is(err, club.ErrSyncBlocked) {
		t.Errorf("sync of a blocked club: %v", err)
	}
	if after, _ := mem.List(ctx, ""); len(after) != len(files) {
		t.Error("a blocked club wrote to the storage location")
	}
}
