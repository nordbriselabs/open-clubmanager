package club

import (
	"database/sql"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// setPending stores a pending rebuild of scope s in conn.
func setPending(t *testing.T, conn *sql.DB, s db.Scope, device, reason string, cutoff any) {
	t.Helper()
	if _, err := conn.Exec(`INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, cutoff_seq, cutoff_hash, reason, security_warning)
		VALUES (?, ?, 'members.core', ?, 'sha256:cut', ?, 1)
		ON CONFLICT (scope) DO UPDATE SET device_id = excluded.device_id, reason = excluded.reason`,
		s, device, cutoff, reason); err != nil {
		t.Fatal(err)
	}
}

// pendingOf returns the pending rebuilds of conn as scope -> device|reason|cutoff.
func pendingOf(t *testing.T, conn *sql.DB) map[string]string {
	t.Helper()
	rows, err := conn.Query(`SELECT scope, device_id || '|' || reason || '|' || COALESCE(cutoff_seq, 'none') || '|' || security_warning FROM sync_rebuild_pending`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var s, v string
		if err := rows.Scan(&s, &v); err != nil {
			t.Fatal(err)
		}
		out[s] = v
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// If a pending rebuild cannot be carried over, the whole carry-over fails
// and leaves the restored database as it was.
func TestRestorePendingRebuildFailureChangesNothing(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	backup := backupOf(t, a.conn)
	setPending(t, a.conn, db.ScopeMembersCore, "dev-b", "no_base", 1)
	prev, err := ReadPreviousSyncState(ctx, a.conn)
	if err != nil {
		t.Fatal(err)
	}
	restored, _ := restoreOver(t, nil, backup)
	if _, err := restored.Exec(`CREATE TRIGGER pending_fails BEFORE INSERT ON sync_rebuild_pending BEGIN SELECT RAISE(ABORT, 'pending broken'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := CarryOverSyncState(ctx, restored, prev); err == nil {
		t.Fatal("carry-over succeeded although the pending rebuild was not written")
	}
	if r, _ := SyncBlocked(ctx, restored); r != BlockUnverified {
		t.Errorf("block reason changed: %q", r)
	}
	if got := pendingOf(t, restored); len(got) != 0 {
		t.Errorf("pending %v", got)
	}
}

// A pending rebuild after a revocation is high-water state (§8.4, §17.4): a
// backup from before it does not lift it, the replaced database's state wins
// for a scope both hold, and a backup's own pending scopes stay. This also
// holds when the marks were remembered by an earlier restore.
func TestRestoreKeepsPendingRebuild(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	setPending(t, a.conn, db.ScopeInventory, "dev-old", "no_base", nil)
	older := backupOf(t, a.conn)
	if _, err := a.conn.Exec(`DELETE FROM sync_rebuild_pending`); err != nil {
		t.Fatal(err)
	}
	clean := backupOf(t, a.conn)
	setPending(t, a.conn, db.ScopeMembersCore, "dev-b", "rebuild_behind", 2)
	setPending(t, a.conn, db.ScopeInventory, "dev-b", "rebuild_behind", 2)
	want := pendingOf(t, a.conn)

	for name, backup := range map[string]string{"backup without": clean, "backup with older state": older} {
		t.Run(name, func(t *testing.T) {
			restored, reason := restoreOver(t, a.conn, backup)
			if reason != "" {
				t.Fatalf("restore blocked: %s", reason)
			}
			if got := pendingOf(t, restored); len(got) != len(want) || got[string(db.ScopeMembersCore)] != want[string(db.ScopeMembersCore)] ||
				got[string(db.ScopeInventory)] != want[string(db.ScopeInventory)] {
				t.Errorf("pending %v, want %v", got, want)
			}
		})
	}

	// The restored database's own pending scope stays.
	setPending(t, a.conn, db.ScopeFinance, "dev-x", "no_base", nil)
	backup := backupOf(t, a.conn)
	if _, err := a.conn.Exec(`DELETE FROM sync_rebuild_pending WHERE scope = ?`, db.ScopeFinance); err != nil {
		t.Fatal(err)
	}
	restored, _ := restoreOver(t, a.conn, backup)
	if got := pendingOf(t, restored); got[string(db.ScopeFinance)] != "dev-x|no_base|none|1" || len(got) != 3 {
		t.Errorf("pending %v, want the backup's finance as well", got)
	}

	// Remembered marks: a backup without a club keeps them, and restoring
	// the clean club backup over it still brings the pending state back.
	plainNode := newNode(t, "p", transport.NewMemory())
	plain, reason := restoreOver(t, a.conn, backupOf(t, plainNode.conn))
	if reason != "" {
		t.Fatalf("restore without club: %s", reason)
	}
	back, reason := restoreOver(t, plain, clean)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if got := pendingOf(t, back); len(got) != len(want) || got[string(db.ScopeMembersCore)] != want[string(db.ScopeMembersCore)] {
		t.Errorf("pending after remembered marks %v, want %v", got, want)
	}
}
