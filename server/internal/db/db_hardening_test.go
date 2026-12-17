package db

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// writeLegacyDB creates a minimal database with the pre-UUID schema at path.
func writeLegacyDB(t *testing.T, path string) {
	t.Helper()
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	for _, s := range legacySchema {
		if _, err := legacy.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if _, err := legacy.Exec(`INSERT INTO "Member" ("id","number","firstName","lastName","email","iban")
		VALUES (1,1,'Erika','Muster','erika@example.org','DE02120300000000202051')`); err != nil {
		t.Fatal(err)
	}
}

func fixNow(t *testing.T, at time.Time) {
	t.Helper()
	prev := now
	now = func() time.Time { return at }
	t.Cleanup(func() { now = prev })
}

func TestOpenDisablesTrustedSchema(t *testing.T) {
	conn, _ := openTemp(t)
	var v int
	if err := conn.QueryRow(`PRAGMA trusted_schema`).Scan(&v); err != nil || v != 0 {
		t.Errorf("trusted_schema = %d (%v), want 0", v, err)
	}
}

func TestLegacyBackupIsOwnerOnly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	writeLegacyDB(t, path)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))

	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()

	backup := filepath.Join(dir, "club.pre-uuid-20261215-101500.db")
	fi, err := os.Stat(backup)
	if err != nil {
		t.Fatalf("backup missing: %v", err)
	}
	if fi.Size() == 0 {
		t.Error("backup is empty")
	}
	// Windows has no Unix permission bits; the file inherits the folder ACL.
	if runtime.GOOS != "windows" {
		if perm := fi.Mode().Perm(); perm != 0o600 {
			t.Errorf("backup permissions = %o, want 600", perm)
		}
	}

	b, err := sql.Open("sqlite", backup)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	var iban string
	if err := b.QueryRow(`SELECT "iban" FROM "Member" WHERE "id" = 1`).Scan(&iban); err != nil || iban != "DE02120300000000202051" {
		t.Errorf("backup member iban = %q (%v)", iban, err)
	}
}

func TestLegacyBackupNeverOverwritesExistingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	writeLegacyDB(t, path)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))

	backup := filepath.Join(dir, "club.pre-uuid-20261215-101500.db")
	if err := os.WriteFile(backup, []byte("older backup"), 0o600); err != nil {
		t.Fatal(err)
	}

	conn, err := Open(context.Background(), path)
	if err == nil {
		conn.Close()
		t.Fatal("Open succeeded although the backup could not be written")
	}
	got, err := os.ReadFile(backup)
	if err != nil || string(got) != "older backup" {
		t.Errorf("existing file changed: %q (%v)", got, err)
	}

	// The legacy database itself is left as it was.
	l, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if ok, _ := tableExists(context.Background(), l, "Member"); !ok {
		t.Error("legacy table Member is gone after a failed backup")
	}
}

func TestLegacyBackupRemovedWhenVacuumFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	writeLegacyDB(t, path)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))

	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	// VACUUM cannot run inside a transaction, so the backup step fails after
	// the file was created.
	ctx := context.Background()
	if _, err := conn.ExecContext(ctx, `BEGIN`); err != nil {
		t.Fatal(err)
	}
	if err := backupLegacy(ctx, conn, path); err == nil {
		t.Fatal("backupLegacy succeeded inside a transaction")
	}
	backup := filepath.Join(dir, "club.pre-uuid-20261215-101500.db")
	for _, name := range []string{backup, backup + tempBackupSuffix} {
		if _, err := os.Stat(name); !os.IsNotExist(err) {
			t.Errorf("partial backup %s left behind: %v", filepath.Base(name), err)
		}
	}
}
