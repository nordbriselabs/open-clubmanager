package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestTaskLinkedInventoryMigration checks migration 41: existing tasks, live
// and tombstoned, keep all their values (including the event link) and get no
// linked inventory item; the column then takes an item id without a foreign
// key, and the down migration keeps the tasks as they were.
func TestTaskLinkedInventoryMigration(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 40); err != nil {
		t.Fatal(err)
	}
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	mustExec(`INSERT INTO members (id, number, first_name, last_name) VALUES ('m1', 1, 'Erika', 'Musterfrau')`)
	mustExec(`INSERT INTO events (id, title, starts_at, ends_at) VALUES ('e1', 'Sommerfest', '2025-07-05T14:00:00.000Z', '2025-07-05T22:00:00.000Z')`)
	mustExec(`INSERT INTO inventory_items (id, name, category, quantity, location) VALUES ('i1', 'Zelt', 'Fest', 1, 'Lager')`)
	mustExec(`INSERT INTO tasks (id, title, description, due_date, status, recurrence, assignee_member_id, linked_member_id, linked_event_id, created_at, updated_at)
		VALUES ('t1', 'Zelt prüfen', 'Vor dem Fest', '2025-06-01T00:00:00.000Z', 'in_progress', 'yearly', 'm1', 'm1', 'e1', '2025-01-15T10:00:00.000Z', '2025-02-20T18:30:00.000Z')`)
	mustExec(`INSERT INTO tasks (id, title, status, updated_at, deleted_at)
		VALUES ('t2', 'Alt', 'done', '2025-04-02T12:00:00.000Z', '2025-04-02T12:00:00.000Z')`)
	const cols = `id || '|' || title || '|' || IFNULL(description, '-') || '|' || IFNULL(due_date, '-') || '|' || status || '|' ||
		recurrence || '|' || IFNULL(assignee_member_id, '-') || '|' || IFNULL(linked_member_id, '-') || '|' ||
		IFNULL(linked_event_id, '-') || '|' || created_at || '|' || updated_at || '|' || IFNULL(deleted_at, '-')`
	read := func() []string {
		t.Helper()
		rows, err := conn.Query(`SELECT ` + cols + ` FROM tasks ORDER BY id`)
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

	if _, err := provider.UpTo(ctx, 41); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	after := read()
	if len(after) != 2 || after[0] != before[0] || after[1] != before[1] {
		t.Errorf("tasks changed by the migration:\nbefore %q\nafter  %q", before, after)
	}
	var linked int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM tasks WHERE linked_inventory_id IS NOT NULL`).Scan(&linked); err != nil || linked != 0 {
		t.Errorf("existing tasks with a linked inventory item: %d, %v", linked, err)
	}
	mustExec(`UPDATE tasks SET linked_inventory_id = 'i1' WHERE id = 't1'`)
	// No foreign key: a link to an item this device does not have (another
	// scope, or not synced yet) is stored as it is.
	mustExec(`UPDATE tasks SET linked_inventory_id = 'unknown' WHERE id = 't2'`)
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM tasks WHERE linked_inventory_id = 'i1'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("tasks of item i1: %d, %v", n, err)
	}

	if _, err := provider.DownTo(ctx, 40); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	if got := read(); len(got) != 2 || got[0] != before[0] || got[1] != before[1] {
		t.Errorf("tasks changed by the down migration: %q", got)
	}
}
