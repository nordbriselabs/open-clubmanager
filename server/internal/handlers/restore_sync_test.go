package handlers

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// createClub makes conn the database of a club admin device.
func createClub(t *testing.T, conn *sql.DB, name string) *club.Club {
	t.Helper()
	ks := &identity.PassphraseFileStore{Dir: filepath.Join(t.TempDir(), "keys"), Passphrase: "pw", WorkFactor: 10}
	dev, err := identity.Ensure(context.Background(), conn, ks)
	if err != nil {
		t.Fatal(err)
	}
	c, kit, err := club.Create(context.Background(), conn, dev, transport.NewMemory(), name, "Erika", "Laptop")
	if err != nil {
		t.Fatal(err)
	}
	kit.Wipe()
	return c
}

// snapshotOf returns the bytes of a consistent copy of conn.
func snapshotOf(t *testing.T, conn *sql.DB) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "snapshot.db")
	if _, err := conn.Exec(`VACUUM INTO ?`, path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func (e *restoreEnv) active(t *testing.T) *sql.DB {
	t.Helper()
	e.api.dbMu.RLock()
	defer e.api.dbMu.RUnlock()
	if e.api.conn == nil {
		t.Fatal("no active database")
	}
	return e.api.conn
}

func TestRestoreKeepsSyncHighWaterMarks(t *testing.T) {
	e := newRestoreEnv(t)
	c := createClub(t, e.api.conn, "TSV")
	backup := snapshotOf(t, e.api.conn)

	// After the backup: an invite is created and used, and this device
	// writes its fourth segment.
	inv, err := c.CreateInvite(context.Background(), acl.RoleCoach, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.api.conn.Exec(`UPDATE sync_invites SET used_at = '2026-12-01T00:00:00Z', used_by = 'x'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.api.conn.Exec(`INSERT INTO sync_streams (device_id, scope, seq, hash) VALUES (?, 'finance', 4, 'sha256:four')`,
		c.Device().ID); err != nil {
		t.Fatal(err)
	}

	status, resp := e.restore(t, zipOf(t, zipEntry{"clubmanager.db", backup}))
	if status != http.StatusOK {
		t.Fatalf("status %d: %s", status, resp.Error)
	}
	conn := e.active(t)
	var seq int
	if err := conn.QueryRow(`SELECT seq FROM sync_streams WHERE device_id = ? AND scope = 'finance'`, c.Device().ID).Scan(&seq); err != nil || seq != 4 {
		t.Errorf("own seq after restore: %d, %v", seq, err)
	}
	var usedAt sql.NullString
	if err := conn.QueryRow(`SELECT used_at FROM sync_invites`).Scan(&usedAt); err != nil || !usedAt.Valid {
		t.Errorf("used invite %x after restore: %v, %v", inv.ID, usedAt, err)
	}
	if st, err := e.api.Collab().Status(context.Background()); err != nil || st.SyncBlocked != "" {
		t.Errorf("status after restore: %+v, %v", st, err)
	}
}

func TestRestoreOfOtherClubBlocksSync(t *testing.T) {
	e := newRestoreEnv(t)
	createClub(t, e.api.conn, "TSV")

	otherPath := filepath.Join(t.TempDir(), "other.db")
	other, err := dbpkg.Open(context.Background(), otherPath)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	createClub(t, other, "FC")

	status, resp := e.restore(t, zipOf(t, zipEntry{"clubmanager.db", snapshotOf(t, other)}))
	if status != http.StatusOK {
		t.Fatalf("status %d: %s", status, resp.Error)
	}
	st, err := e.api.Collab().Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.SyncBlocked != club.BlockOtherClub {
		t.Errorf("sync blocked %q, want %s", st.SyncBlocked, club.BlockOtherClub)
	}
	if out := toStatus(st); out.SyncBlocked == nil || string(*out.SyncBlocked) != club.BlockOtherClub {
		t.Errorf("API status: %v", out.SyncBlocked)
	}
}

func TestRestoreKeepsOldDatabaseWhenCarryOverFails(t *testing.T) {
	e := newRestoreEnv(t)
	old := carryOverSyncState
	carryOverSyncState = func(context.Context, *sql.DB, *club.PreviousSyncState) (string, error) {
		return "", errors.New("disk full")
	}
	t.Cleanup(func() { carryOverSyncState = old })

	status, resp := e.restore(t, zipOf(t, zipEntry{"clubmanager.db", backupDB(t, "restored@example.org")}))
	wantCode(t, status, resp, http.StatusInternalServerError, "RESTORE_FAILED")
	e.assertUntouched(t)
	if copies := e.preRestoreCopies(t); len(copies) != 1 {
		t.Errorf("pre-restore copy missing after rollback: %v", copies)
	}
	insertMarker(t, e.api.conn, "after@example.org")
}

func TestRestoreAbortsWhenSyncStateIsUnreadable(t *testing.T) {
	e := newRestoreEnv(t)
	if _, err := e.api.conn.Exec(`INSERT INTO sync_restore_marks (id, marks) VALUES (1, 'not json')`); err != nil {
		t.Fatal(err)
	}
	status, resp := e.restore(t, zipOf(t, zipEntry{"clubmanager.db", backupDB(t, "restored@example.org")}))
	wantCode(t, status, resp, http.StatusInternalServerError, "RESTORE_FAILED")
	e.assertUntouched(t)
	if copies := e.preRestoreCopies(t); len(copies) != 0 {
		t.Errorf("copy written although nothing was changed: %v", copies)
	}
}
