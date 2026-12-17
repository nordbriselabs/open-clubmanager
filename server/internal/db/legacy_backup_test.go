package db

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVerifyLegacyBackupFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	writeLegacyDB(t, path)
	ctx := context.Background()

	if err := verifyLegacyBackupFile(ctx, path); err != nil {
		t.Errorf("intact legacy copy: %v", err)
	}

	garbage := filepath.Join(dir, "garbage.db")
	if err := os.WriteFile(garbage, []byte("not a database at all"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyLegacyBackupFile(ctx, garbage); !errors.Is(err, ErrNotSQLite) {
		t.Errorf("garbage: err = %v, want ErrNotSQLite", err)
	}

	// A valid header followed by damaged pages.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 100; i < len(data); i++ {
		data[i] = 0xAB
	}
	damaged := filepath.Join(dir, "damaged.db")
	if err := os.WriteFile(damaged, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyLegacyBackupFile(ctx, damaged); err == nil {
		t.Error("damaged legacy copy passed the check")
	}
}

// legacyState reports whether the database at path still has the legacy
// "Member" table and whether it has a goose version table.
func legacyState(t *testing.T, path string) (legacy, versioned bool) {
	t.Helper()
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := context.Background()
	legacy, err = tableExists(ctx, conn, "Member")
	if err != nil {
		t.Fatal(err)
	}
	versioned, err = tableExists(ctx, conn, "goose_db_version")
	if err != nil {
		t.Fatal(err)
	}
	return legacy, versioned
}

func TestLegacyBackupIsCheckedUnderTemporaryNameBeforeMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	writeLegacyDB(t, path)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))
	backup := filepath.Join(dir, "club.pre-uuid-20261215-101500.db")

	var checked []string
	replaceHook(t, &verifyLegacyBackup, func(ctx context.Context, tmp string) error {
		checked = append(checked, tmp)
		if legacy, versioned := legacyState(t, path); !legacy || versioned {
			t.Errorf("check ran after the migration started (legacy=%v, versioned=%v)", legacy, versioned)
		}
		if _, err := os.Stat(backup); err == nil {
			t.Error("backup name exists before the check passed")
		}
		return verifyLegacyBackupFile(ctx, tmp)
	})

	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	conn.Close()

	if len(checked) != 1 || checked[0] != backup+tempBackupSuffix {
		t.Errorf("checked %v, want [%s]", checked, backup+tempBackupSuffix)
	}
	if _, err := os.Stat(backup); err != nil {
		t.Errorf("legacy backup: %v", err)
	}
	for _, name := range dirNames(t, dir) {
		if strings.HasSuffix(name, tempBackupSuffix) || strings.Contains(name, preMigrationInfix) {
			t.Errorf("unexpected file %s next to the database", name)
		}
	}
}

func TestOpenDoesNotMigrateLegacyDatabaseWhenBackupFailsCheck(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	writeLegacyDB(t, path)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))
	replaceHook(t, &verifyLegacyBackup, func(context.Context, string) error { return ErrCorrupt })

	conn, err := Open(context.Background(), path)
	if conn != nil {
		conn.Close()
	}
	if err == nil {
		t.Fatal("Open succeeded although the legacy backup failed its check")
	}
	if !errors.Is(err, ErrCorrupt) {
		t.Errorf("error %v does not carry the cause", err)
	}
	if legacy, versioned := legacyState(t, path); !legacy || versioned {
		t.Errorf("legacy database was migrated (legacy=%v, versioned=%v)", legacy, versioned)
	}
	for _, name := range dirNames(t, dir) {
		// The database and its own journal files stay.
		if !strings.HasPrefix(name, "club.db") {
			t.Errorf("file %s left behind after a failed check", name)
		}
	}
}
