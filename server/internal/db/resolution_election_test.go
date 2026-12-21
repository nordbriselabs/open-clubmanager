package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestResolutionElectionMigration checks migration 42: existing resolutions,
// live and tombstoned, keep all their values and are no election; the
// columns then take a role and a member id without foreign keys, and the
// down migration keeps the resolutions as they were.
func TestResolutionElectionMigration(t *testing.T) {
	ctx := context.Background()
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "club.db")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { conn.Close() })
	migrations, _ := fs.Sub(embedMigrations, "migrations")
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrations)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 41); err != nil {
		t.Fatal(err)
	}
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	mustExec(`INSERT INTO members (id, number, first_name, last_name) VALUES ('m1', 1, 'Erika', 'Musterfrau')`)
	mustExec(`INSERT INTO roles (id, name) VALUES ('r1', 'Kassenwart')`)
	mustExec(`INSERT INTO events (id, title, starts_at, ends_at, category) VALUES ('e1', 'JHV', '2025-03-05T18:00:00.000Z', '2025-03-05T21:00:00.000Z', 'assembly')`)
	mustExec(`INSERT INTO assemblies (event_id) VALUES ('e1')`)
	mustExec(`INSERT INTO assembly_agenda_items (id, event_id, position, title) VALUES ('i1', 'e1', 1, 'Wahlen')`)
	mustExec(`INSERT INTO assembly_resolutions (id, agenda_item_id, text, votes_yes, votes_no, votes_abstain, outcome, created_at, updated_at)
		VALUES ('a1', 'i1', 'Erika wird Kassenwartin.', 30, 2, 1, 'adopted', '2025-03-05T19:00:00.000Z', '2025-03-05T19:05:00.000Z')`)
	mustExec(`INSERT INTO assembly_resolutions (id, agenda_item_id, text, outcome, updated_at, deleted_at)
		VALUES ('a2', 'i1', 'Alt', 'rejected', '2025-03-05T19:10:00.000Z', '2025-03-05T19:10:00.000Z')`)
	const cols = `id || '|' || agenda_item_id || '|' || text || '|' || votes_yes || '|' || votes_no || '|' || votes_abstain || '|' ||
		outcome || '|' || created_at || '|' || updated_at || '|' || IFNULL(deleted_at, '-')`
	read := func() []string {
		t.Helper()
		rows, err := conn.Query(`SELECT ` + cols + ` FROM assembly_resolutions ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return out
	}
	before := read()

	if _, err := provider.UpTo(ctx, 42); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	after := read()
	if len(after) != 2 || after[0] != before[0] || after[1] != before[1] {
		t.Errorf("resolutions changed by the migration:\nbefore %q\nafter  %q", before, after)
	}
	var elections int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM assembly_resolutions WHERE election_role_id IS NOT NULL OR election_member_id IS NOT NULL`).Scan(&elections); err != nil || elections != 0 {
		t.Errorf("existing resolutions marked as election: %d, %v", elections, err)
	}
	mustExec(`UPDATE assembly_resolutions SET election_role_id = 'r1', election_member_id = 'm1' WHERE id = 'a1'`)
	// No foreign keys: a role or member this device does not have (not
	// synced yet) is stored as it is.
	mustExec(`UPDATE assembly_resolutions SET election_role_id = 'unknown', election_member_id = 'unknown' WHERE id = 'a2'`)
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM assembly_resolutions WHERE election_role_id = 'r1' AND election_member_id = 'm1'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("elections of r1: %d, %v", n, err)
	}

	if _, err := provider.DownTo(ctx, 41); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	if got := read(); len(got) != 2 || got[0] != before[0] || got[1] != before[1] {
		t.Errorf("resolutions changed by the down migration: %q", got)
	}
}
