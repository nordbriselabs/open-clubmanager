package club

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The tests of this file cover the noted final erasures (sync_undone_purges) and the
// changes they took values from before they were sent (sync_erased_changes).

// noteErasure notes an own erasure of a row: sent as in sync_undone_purges.
func noteErasure(t *testing.T, conn *sql.DB, pk, erasure string, sent any, changes ...string) {
	t.Helper()
	if _, err := conn.Exec(`INSERT INTO sync_undone_purges (tbl, pk, hlc, scope, own, sent, noted_at) VALUES ('members', ?, ?, 'members.core', 1, ?, '2026-12-01')`,
		pk, erasure, sent); err != nil {
		t.Fatal(err)
	}
	for _, c := range changes {
		if _, err := conn.Exec(`INSERT INTO sync_erased_changes (tbl, pk, purge_hlc, hlc) VALUES ('members', ?, ?, ?)`, pk, erasure, c); err != nil {
			t.Fatal(err)
		}
	}
}

func notesOf(t *testing.T, conn *sql.DB) string {
	t.Helper()
	return queryString(t, conn, `SELECT group_concat(line, '; ') FROM (SELECT pk || ' ' || hlc || ' ' || COALESCE(sent, 'open') || COALESCE(
		(SELECT ' ' || group_concat(c.hlc, ' ') FROM sync_erased_changes c WHERE c.tbl = u.tbl AND c.pk = u.pk AND c.purge_hlc = u.hlc), '') AS line
		FROM sync_undone_purges u ORDER BY pk, hlc)`)
}

// A restore keeps what both databases noted, also by way of a database without a club
// that only remembers it. Marks of an app version without these details stay readable.
func TestRestoreKeepsErasedChanges(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	plain := backupOf(t, newNode(t, "p", transport.NewMemory()).conn)
	empty := backupOf(t, a.conn)
	noteErasure(t, a.conn, "both", "e1", 0, "c1", "c2")
	noteErasure(t, a.conn, "only the backup", "e1", 0, "c1")
	noteErasure(t, a.conn, "seen in a segment", "e1", 0)
	noteErasure(t, a.conn, "old in the backup", "e1", nil)
	older := backupOf(t, a.conn)
	for _, q := range []string{`DELETE FROM sync_undone_purges`, `DELETE FROM sync_erased_changes`} {
		if _, err := a.conn.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	noteErasure(t, a.conn, "both", "e1", 0, "c2", "c3")
	noteErasure(t, a.conn, "both", "e2", 1)
	noteErasure(t, a.conn, "seen in a segment", "e1", 1)
	noteErasure(t, a.conn, "old in the backup", "e1", 0)
	own := notesOf(t, a.conn)
	const merged = "both e1 0 c1 c2 c3; both e2 1; old in the backup e1 open; only the backup e1 0 c1; seen in a segment e1 1"

	for name, c := range map[string]struct{ backup, want string }{
		"backup without notes": {empty, own},
		"backup with others":   {older, merged},
	} {
		t.Run(name, func(t *testing.T) {
			restored, reason := restoreOver(t, a.conn, c.backup)
			if got := notesOf(t, restored); reason != "" || got != c.want {
				t.Errorf("%q, %q, want %q", reason, got, c.want)
			}
			between, _ := restoreOver(t, a.conn, plain)
			restored, reason = restoreOver(t, between, c.backup)
			if got := notesOf(t, restored); reason != "" || got != c.want {
				t.Errorf("remembered: %q, %q, want %q", reason, got, c.want)
			}
		})
	}
	t.Run("marks of an older app version", func(t *testing.T) {
		between, _ := restoreOver(t, a.conn, plain)
		if _, err := between.Exec(`UPDATE sync_restore_marks SET marks = json_set(marks, '$.undone_purges',
			json('[{"t":"members","pk":"m","hlc":"e","scope":"members.core","own":true,"noted_at":"2026-12-01"}]'))`); err != nil {
			t.Fatal(err)
		}
		restored, reason := restoreOver(t, between, empty)
		if got := notesOf(t, restored); reason != "" || got != "m e open" {
			t.Errorf("%q, %q", reason, got)
		}
	})
}

// A switch to a blocked database that stays blocked, as the marks it remembers are ahead,
// loses no note of the database in use so far: it goes into those marks too.
func TestSwitchToBlockedKeepsNotes(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	blocked, reason := restoreOver(t, nil, backupOf(t, a.conn))
	if reason != BlockUnverified {
		t.Fatalf("reason %q", reason)
	}
	fresh := backupOf(t, a.conn)
	setOwnStream(t, a.conn, a.dev.ID, "finance", 4, "sha256:seg4")
	noteErasure(t, a.conn, "m", "kept", 1)
	insertOwnMarks(t, blocked, a.conn)

	current, reason := restoreOver(t, a.conn, fresh)
	if reason != "" {
		t.Fatalf("reason %q", reason)
	}
	for _, q := range []string{`UPDATE sync_streams SET seq = 3, hash = 'sha256:seg3' WHERE scope = 'finance'`, `DELETE FROM sync_undone_purges`} {
		if _, err := current.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	noteErasure(t, current, "m", "unsent", 0, "c")
	for range 2 {
		prev, err := ReadPreviousSyncState(ctx, current)
		if err != nil {
			t.Fatal(err)
		}
		if reason, err := CarryOverSwitched(ctx, blocked, prev); err != nil || reason != BlockUnverified {
			t.Fatalf("switch: %q, %v", reason, err)
		}
	}
	if got := notesOf(t, blocked); got != "m unsent 0 c" {
		t.Errorf("notes of the blocked database: %q", got)
	}
	if marks := queryString(t, blocked, `SELECT marks FROM sync_restore_marks`); strings.Count(marks, `"hlc":"unsent"`) != 1 {
		t.Errorf("marks: %s", marks)
	}
	restored, reason := restoreOver(t, blocked, fresh)
	if got := notesOf(t, restored); reason != "" || got != "m kept 1; m unsent 0 c" {
		t.Errorf("%q, %q", reason, got)
	}
}
