package db

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// dirNames lists the file names in dir, sorted.
func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	return names
}

// A database a newer app version has migrated is neither migrated nor
// written: Open refuses it and leaves the file as it was.
func TestOpenRefusesDatabaseFromNewerVersion(t *testing.T) {
	conn, path := openTemp(t)
	latest, err := LatestVersion()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO roles (id, name) VALUES (?, 'Trainer')`, NewID()); err != nil {
		t.Fatal(err)
	}
	// A migration only the newer version knows.
	if _, err := conn.Exec(`INSERT INTO goose_db_version (version_id, is_applied) VALUES (?, 1)`, latest+1); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	filesBefore := dirNames(t, filepath.Dir(path))

	again, err := Open(context.Background(), path)
	if err == nil {
		again.Close()
		t.Fatal("Open succeeded, want ErrSchemaTooNew")
	}
	if !errors.Is(err, ErrSchemaTooNew) {
		t.Fatalf("err = %v, want ErrSchemaTooNew", err)
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("database file changed although the database is from a newer version")
	}
	if filesAfter := dirNames(t, filepath.Dir(path)); !slices.Equal(filesBefore, filesAfter) {
		t.Errorf("files next to the database = %v, want %v (no backup or side files left)", filesAfter, filesBefore)
	}
}

// A database at the version this build knows opens as before.
func TestOpenAcceptsDatabaseAtLatestVersion(t *testing.T) {
	conn, path := openTemp(t)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer again.Close()
	latest, err := LatestVersion()
	if err != nil {
		t.Fatal(err)
	}
	var version int64
	if err := again.QueryRow(`SELECT MAX(version_id) FROM goose_db_version WHERE is_applied`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != latest {
		t.Errorf("schema version = %d, want %d", version, latest)
	}
}
