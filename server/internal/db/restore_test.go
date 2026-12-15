package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// vacuumCopy writes a standalone copy of a migrated database, like a backup.
func vacuumCopy(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	conn, err := Open(context.Background(), filepath.Join(dir, "src.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	out := filepath.Join(dir, "copy.db")
	if _, err := conn.Exec(`VACUUM INTO ?`, out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestLatestVersionMatchesMigrations(t *testing.T) {
	v, err := LatestVersion()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := embedMigrations.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	last := entries[len(entries)-1].Name()
	if !strings.HasPrefix(last, fmt.Sprintf("%05d_", v)) {
		t.Errorf("LatestVersion = %d, last migration %s", v, last)
	}
}

func TestCheckRestorableAcceptsBackup(t *testing.T) {
	if err := CheckRestorable(context.Background(), vacuumCopy(t)); err != nil {
		t.Fatalf("valid backup rejected: %v", err)
	}
}

func TestCheckRestorableAcceptsUnversionedDatabase(t *testing.T) {
	// A pre-goose (legacy) database has no version table; Open imports it.
	path := filepath.Join(t.TempDir(), "legacy.db")
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`CREATE TABLE "Member" (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if err := CheckRestorable(context.Background(), path); err != nil {
		t.Fatalf("legacy database rejected: %v", err)
	}
}

func TestCheckRestorableRejectsNonSQLite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.db")
	if err := os.WriteFile(path, []byte("this is not a database, just some text"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckRestorable(context.Background(), path); !errors.Is(err, ErrNotSQLite) {
		t.Fatalf("err = %v, want ErrNotSQLite", err)
	}
	empty := filepath.Join(t.TempDir(), "empty.db")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckRestorable(context.Background(), empty); !errors.Is(err, ErrNotSQLite) {
		t.Fatalf("empty file: err = %v, want ErrNotSQLite", err)
	}
}

func TestCheckRestorableRejectsDamagedDatabase(t *testing.T) {
	path := vacuumCopy(t)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Keep the 100-byte header so the file still looks like SQLite, but
	// overwrite the rest of the first pages (schema and table b-trees).
	for i := 100; i < len(data) && i < 64*1024; i++ {
		data[i] = 0xA5
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckRestorable(context.Background(), path); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("err = %v, want ErrCorrupt", err)
	}
}

func TestCheckRestorableRejectsNewerSchema(t *testing.T) {
	path := vacuumCopy(t)
	latest, err := LatestVersion()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO goose_db_version (version_id, is_applied) VALUES (?, 1)`, latest+1); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if err := CheckRestorable(context.Background(), path); !errors.Is(err, ErrSchemaTooNew) {
		t.Fatalf("err = %v, want ErrSchemaTooNew", err)
	}
}

func TestCheckRestorableRejectsTriggersAndViews(t *testing.T) {
	for name, stmt := range map[string]string{
		"trigger": `CREATE TRIGGER evil AFTER INSERT ON users BEGIN DELETE FROM users; END`,
		"view":    `CREATE VIEW evil AS SELECT * FROM users`,
	} {
		t.Run(name, func(t *testing.T) {
			path := vacuumCopy(t)
			conn, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := conn.Exec(stmt); err != nil {
				t.Fatal(err)
			}
			conn.Close()
			err = CheckRestorable(context.Background(), path)
			if !errors.Is(err, ErrUnexpectedSchema) {
				t.Fatalf("err = %v, want ErrUnexpectedSchema", err)
			}
			if !strings.Contains(err.Error(), "evil") {
				t.Errorf("error does not name the object: %v", err)
			}
		})
	}
}

func TestOpenForCheckHardensConnection(t *testing.T) {
	conn, err := openForCheck(vacuumCopy(t))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for pragma, want := range map[string]int{"trusted_schema": 0, "cell_size_check": 1, "query_only": 1} {
		var got int
		if err := conn.QueryRow(`PRAGMA ` + pragma).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s = %d, want %d", pragma, got, want)
		}
	}
}

func TestCheckRestorableLeavesNoSideFiles(t *testing.T) {
	path := vacuumCopy(t)
	if err := CheckRestorable(context.Background(), path); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Stat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s left behind: %v", suffix, err)
		}
	}
}
