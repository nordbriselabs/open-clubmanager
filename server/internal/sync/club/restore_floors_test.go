package club

import (
	"database/sql"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// setFloor stores a floor of the pinned checkpoint in conn, reached or not.
func setFloor(t *testing.T, conn *sql.DB, s db.Scope, device string, seq int, reached bool) {
	t.Helper()
	var at any
	if reached {
		at = "2025-03-01T08:15:00.000Z"
	}
	if _, err := conn.Exec(`INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash, reached_at) VALUES (?, ?, ?, 'sha256:floor', ?)
		ON CONFLICT (scope, device_id) DO UPDATE SET seq = excluded.seq, reached_at = excluded.reached_at`,
		s, device, seq, at); err != nil {
		t.Fatal(err)
	}
}

// floorsOf returns the floors of conn as scope|device -> seq|reached.
func floorsOf(t *testing.T, conn *sql.DB) map[string]string {
	t.Helper()
	rows, err := conn.Query(`SELECT scope || '|' || device_id, seq || '|' || (reached_at IS NOT NULL) FROM sync_checkpoint_floors`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			t.Fatal(err)
		}
		out[k] = v
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// A floor not reached is high-water state (ADR 0005, section 8): a backup
// from before the join, or one that had reached it, does not lift it; a
// floor the replaced database reached is not carried over; the backup's own
// unreached floors stay. This also holds for remembered marks.
func TestRestoreKeepsUnreachedFloors(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	clean := backupOf(t, a.conn)
	setFloor(t, a.conn, db.ScopeMembersCore, "dev-b", 3, true)
	setFloor(t, a.conn, db.ScopeInventory, "dev-c", 2, true)
	reached := backupOf(t, a.conn)
	setFloor(t, a.conn, db.ScopeMembersCore, "dev-b", 3, false)

	t.Run("backup from before the join", func(t *testing.T) {
		restored, reason := restoreOver(t, a.conn, clean)
		if reason != "" {
			t.Fatalf("restore blocked: %s", reason)
		}
		want := map[string]string{"members.core|dev-b": "3|0"}
		if got := floorsOf(t, restored); len(got) != len(want) || got["members.core|dev-b"] != want["members.core|dev-b"] {
			t.Errorf("floors %v, want %v", got, want)
		}
	})
	t.Run("backup that reached the floor", func(t *testing.T) {
		restored, reason := restoreOver(t, a.conn, reached)
		if reason != "" {
			t.Fatalf("restore blocked: %s", reason)
		}
		got := floorsOf(t, restored)
		if got["members.core|dev-b"] != "3|0" || got["inventory|dev-c"] != "2|1" || len(got) != 2 {
			t.Errorf("floors %v, want members.core unreached and inventory reached", got)
		}
	})

	// The backup's own unreached floor stays, although the replaced
	// database reached it.
	setFloor(t, a.conn, db.ScopeInventory, "dev-c", 2, false)
	own := backupOf(t, a.conn)
	setFloor(t, a.conn, db.ScopeInventory, "dev-c", 2, true)
	restored, _ := restoreOver(t, a.conn, own)
	if got := floorsOf(t, restored); got["inventory|dev-c"] != "2|0" || got["members.core|dev-b"] != "3|0" {
		t.Errorf("floors %v, want both unreached", got)
	}

	// Remembered marks: a backup without a club keeps them, and restoring
	// the clean club backup over it still brings the unreached floor back.
	plainNode := newNode(t, "p", transport.NewMemory())
	plain, reason := restoreOver(t, a.conn, backupOf(t, plainNode.conn))
	if reason != "" {
		t.Fatalf("restore without club: %s", reason)
	}
	back, reason := restoreOver(t, plain, clean)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if got := floorsOf(t, back); got["members.core|dev-b"] != "3|0" || len(got) != 1 {
		t.Errorf("floors after remembered marks %v, want members.core unreached", got)
	}
}

// forksOf returns the floors of conn with a stored fork as scope|device ->
// seq|hash.
func forksOf(t *testing.T, conn *sql.DB) map[string]string {
	t.Helper()
	rows, err := conn.Query(`SELECT scope || '|' || device_id, seq || '|' || hash FROM sync_checkpoint_floors WHERE fork_seen_at IS NOT NULL`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			t.Fatal(err)
		}
		out[k] = v
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// A fork seen at a floor is high-water state too: a backup from before the
// finding, or one that had reached the floor, gets the fork with the floor
// it was seen at, also when the backup holds that floor lower or higher. A
// fork the backup saw at a floor the replaced database holds differently
// (lowered to a cutoff since) does not count.
func TestRestoreKeepsFloorForks(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	clean := backupOf(t, a.conn)
	setFloor(t, a.conn, db.ScopeMembersCore, "dev-b", 3, true)
	reached := backupOf(t, a.conn)
	setFloor(t, a.conn, db.ScopeMembersCore, "dev-b", 5, false)
	other := backupOf(t, a.conn)
	setFloor(t, a.conn, db.ScopeMembersCore, "dev-b", 3, false)
	if _, err := a.conn.Exec(`UPDATE sync_checkpoint_floors SET fork_seen_at = '2025-03-02T08:15:00.000Z'`); err != nil {
		t.Fatal(err)
	}
	for name, backup := range map[string]string{"before the join": clean, "reached": reached, "other floor": other} {
		t.Run(name, func(t *testing.T) {
			restored, reason := restoreOver(t, a.conn, backup)
			if reason != "" {
				t.Fatalf("restore blocked: %s", reason)
			}
			if got := forksOf(t, restored); len(got) != 1 || got["members.core|dev-b"] != "3|sha256:floor" {
				t.Errorf("forks %v, want members.core at 3", got)
			}
			if got := floorsOf(t, restored); got["members.core|dev-b"] != "3|0" {
				t.Errorf("floors %v, want members.core unreached at 3", got)
			}
		})
	}

	// The backup's fork at seq 5; the replaced database holds the floor at
	// 3 without a fork.
	setFloor(t, a.conn, db.ScopeMembersCore, "dev-b", 5, false)
	forked := backupOf(t, a.conn)
	if _, err := a.conn.Exec(`UPDATE sync_checkpoint_floors SET fork_seen_at = NULL`); err != nil {
		t.Fatal(err)
	}
	setFloor(t, a.conn, db.ScopeMembersCore, "dev-b", 3, false)
	restored, reason := restoreOver(t, a.conn, forked)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if got := forksOf(t, restored); len(got) != 0 {
		t.Errorf("forks %v, want none at the lowered floor", got)
	}
	if got := floorsOf(t, restored); got["members.core|dev-b"] != "3|0" {
		t.Errorf("floors %v, want members.core unreached at 3", got)
	}
}

// baseForksOf returns the floors of conn with a stored base fork as
// scope|device -> seq|base_fork_seq|base_fork_author.
func baseForksOf(t *testing.T, conn *sql.DB) map[string]string {
	t.Helper()
	rows, err := conn.Query(`SELECT scope || '|' || device_id, seq || '|' || base_fork_seq || '|' || base_fork_author
		FROM sync_checkpoint_floors WHERE base_fork_seq IS NOT NULL`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			t.Fatal(err)
		}
		out[k] = v
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// A base fork (the segment after the pinned snapshot's frontier forks from
// its header) is high-water state as well: a backup from before the join or
// the finding, or one that had reached the floor, gets it back with its
// author; the backup's own base fork stays while it lies at or below the
// floor taken over, and is dropped above it.
func TestRestoreKeepsBaseForks(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	clean := backupOf(t, a.conn)
	setFloor(t, a.conn, db.ScopeMembersCore, "dev-b", 4, true)
	reached := backupOf(t, a.conn)
	setFloor(t, a.conn, db.ScopeMembersCore, "dev-b", 4, false)
	if _, err := a.conn.Exec(`UPDATE sync_checkpoint_floors SET base_fork_seq = 4, base_fork_author = 'dev-x'`); err != nil {
		t.Fatal(err)
	}
	for name, backup := range map[string]string{"before the join": clean, "reached": reached} {
		t.Run(name, func(t *testing.T) {
			restored, reason := restoreOver(t, a.conn, backup)
			if reason != "" {
				t.Fatalf("restore blocked: %s", reason)
			}
			if got := baseForksOf(t, restored); len(got) != 1 || got["members.core|dev-b"] != "4|4|dev-x" {
				t.Errorf("base forks %v, want members.core at 4 by dev-x", got)
			}
			if got := floorsOf(t, restored); got["members.core|dev-b"] != "4|0" {
				t.Errorf("floors %v, want members.core unreached at 4", got)
			}
		})
	}

	// The backup holds a base fork at 4; the replaced database holds the
	// floor without one, at 5 (kept) or lowered to 3 (dropped).
	forked := backupOf(t, a.conn)
	if _, err := a.conn.Exec(`UPDATE sync_checkpoint_floors SET base_fork_seq = NULL, base_fork_author = NULL`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		seq  int
		want map[string]string
	}{
		{5, map[string]string{"members.core|dev-b": "5|4|dev-x"}},
		{3, map[string]string{}},
	} {
		setFloor(t, a.conn, db.ScopeMembersCore, "dev-b", tc.seq, false)
		restored, reason := restoreOver(t, a.conn, forked)
		if reason != "" {
			t.Fatalf("restore blocked: %s", reason)
		}
		if got := baseForksOf(t, restored); len(got) != len(tc.want) || got["members.core|dev-b"] != tc.want["members.core|dev-b"] {
			t.Errorf("floor at %d: base forks %v, want %v", tc.seq, got, tc.want)
		}
	}
}

// If an unreached floor cannot be carried over, the whole carry-over fails
// and leaves the restored database as it was.
func TestRestoreFloorFailureChangesNothing(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	backup := backupOf(t, a.conn)
	setFloor(t, a.conn, db.ScopeMembersCore, "dev-b", 3, false)
	prev, err := ReadPreviousSyncState(ctx, a.conn)
	if err != nil {
		t.Fatal(err)
	}
	restored, _ := restoreOver(t, nil, backup)
	if _, err := restored.Exec(`CREATE TRIGGER floors_fail BEFORE INSERT ON sync_checkpoint_floors BEGIN SELECT RAISE(ABORT, 'floors broken'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := CarryOverSyncState(ctx, restored, prev); err == nil {
		t.Fatal("carry-over succeeded although the floor was not written")
	}
	if r, _ := SyncBlocked(ctx, restored); r != BlockUnverified {
		t.Errorf("block reason changed: %q", r)
	}
	if got := floorsOf(t, restored); len(got) != 0 {
		t.Errorf("floors %v", got)
	}
}
