package db

import (
	"context"
	"testing"
)

// A scratch database lives in memory only: no file behind it, temporary
// storage in memory, foreign keys off and the full schema (ADR 0004 section
// 8, condition 2).
func TestOpenScratch(t *testing.T) {
	ctx := context.Background()
	conn, err := OpenScratch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	rows, err := conn.QueryContext(ctx, `SELECT name, file FROM pragma_database_list`)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for rows.Next() {
		var name, file string
		if err := rows.Scan(&name, &file); err != nil {
			t.Fatal(err)
		}
		if file != "" {
			t.Errorf("database %s is backed by file %q", name, file)
		}
		n++
	}
	rows.Close()
	if n == 0 {
		t.Fatal("no database listed")
	}
	for q, want := range map[string]int{
		`PRAGMA temp_store`:     2, // MEMORY
		`PRAGMA foreign_keys`:   0,
		`PRAGMA trusted_schema`: 0,
	} {
		var got int
		if err := conn.QueryRowContext(ctx, q).Scan(&got); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		if got != want {
			t.Errorf("%s = %d, want %d", q, got, want)
		}
	}
	// The schema is the current one: every synced table exists and is empty.
	for _, tb := range SyncedTables {
		var c int
		if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+tb.Name).Scan(&c); err != nil {
			t.Fatalf("%s: %v", tb.Name, err)
		}
		if c != 0 {
			t.Errorf("%s holds %d rows", tb.Name, c)
		}
	}
	// Two scratch databases are independent.
	other, err := OpenScratch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := conn.ExecContext(ctx, `CREATE TABLE only_here (x)`); err != nil {
		t.Fatal(err)
	}
	if _, err := other.ExecContext(ctx, `SELECT * FROM only_here`); err == nil {
		t.Error("scratch databases share state")
	}
}
