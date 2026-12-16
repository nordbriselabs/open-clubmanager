package db

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

// markNewer adds a migration only a newer app version knows.
func markNewer(t *testing.T, conn *sql.DB) {
	t.Helper()
	latest, err := LatestVersion()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO goose_db_version (version_id, is_applied) VALUES (?, 1)`, latest+1); err != nil {
		t.Fatal(err)
	}
}

// readFiles returns the content of every file in dir by name.
func readFiles(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	for _, name := range dirNames(t, dir) {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		files[name] = b
	}
	return files
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func wantRefusedUnchanged(t *testing.T, path string, check func(name string) bool) {
	t.Helper()
	dir := filepath.Dir(path)
	before := readFiles(t, dir)

	again, err := Open(context.Background(), path)
	if err == nil {
		again.Close()
		t.Fatal("Open succeeded, want ErrSchemaTooNew")
	}
	if !errors.Is(err, ErrSchemaTooNew) {
		t.Fatalf("err = %v, want ErrSchemaTooNew", err)
	}

	after := readFiles(t, dir)
	if !slices.Equal(slices.Sorted(maps.Keys(before)), slices.Sorted(maps.Keys(after))) {
		t.Errorf("files = %v, want %v", slices.Sorted(maps.Keys(after)), slices.Sorted(maps.Keys(before)))
	}
	for name, b := range before {
		if check(name) && !bytes.Equal(b, after[name]) {
			t.Errorf("%s changed although the database is from a newer version", name)
		}
	}
}

// A newer database in rollback-journal mode is not converted to WAL: the
// refused Open leaves its bytes and the files next to it as they were.
func TestOpenRefusesNewerDatabaseWithoutConvertingJournalMode(t *testing.T) {
	conn, path := openTemp(t)
	markNewer(t, conn)
	if _, err := conn.Exec(`PRAGMA journal_mode=DELETE`); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if got := dirNames(t, filepath.Dir(path)); !slices.Equal(got, []string{filepath.Base(path)}) {
		t.Fatalf("files before Open = %v, want only the database", got)
	}

	wantRefusedUnchanged(t, path, func(string) bool { return true })
}

// A newer database whose last changes are still only in its -wal (the newer
// version was cut off before a checkpoint) is refused without checkpointing:
// the main file and the -wal stay as they were.
func TestOpenRefusesNewerDatabaseWithoutCheckpointingWAL(t *testing.T) {
	conn, src := openTemp(t)
	if _, err := conn.Exec(`PRAGMA wal_autocheckpoint=0`); err != nil {
		t.Fatal(err)
	}
	markNewer(t, conn)
	if _, err := conn.Exec(`INSERT INTO roles (id, name) VALUES (?, 'Trainer')`, NewID()); err != nil {
		t.Fatal(err)
	}
	wal, err := os.Stat(src + "-wal")
	if err != nil || wal.Size() == 0 {
		t.Fatalf("no frames in the -wal (%v)", err)
	}

	// Copy the files while the connection still holds them, as after a crash.
	path := filepath.Join(t.TempDir(), "club.db")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		copyFile(t, src+suffix, path+suffix)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	// The -shm is only an index SQLite may rebuild; the data is in the
	// main file and the -wal.
	wantRefusedUnchanged(t, path, func(name string) bool { return !strings.HasSuffix(name, "-shm") })
}

// A newer database whose -wal has frames but whose -shm is gone is refused
// as well, and the -wal is neither checkpointed nor deleted.
func TestOpenRefusesNewerDatabaseWithWALButNoSHM(t *testing.T) {
	conn, src := openTemp(t)
	if _, err := conn.Exec(`PRAGMA wal_autocheckpoint=0`); err != nil {
		t.Fatal(err)
	}
	markNewer(t, conn)

	path := filepath.Join(t.TempDir(), "club.db")
	for _, suffix := range []string{"", "-wal"} {
		copyFile(t, src+suffix, path+suffix)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Dir(path)
	mainBefore, walBefore := readFiles(t, dir)["club.db"], readFiles(t, dir)["club.db-wal"]
	again, err := Open(context.Background(), path)
	if err == nil {
		again.Close()
		t.Fatal("Open succeeded, want ErrSchemaTooNew")
	}
	if !errors.Is(err, ErrSchemaTooNew) {
		t.Fatalf("err = %v, want ErrSchemaTooNew", err)
	}
	after := readFiles(t, dir)
	if !bytes.Equal(mainBefore, after["club.db"]) {
		t.Error("main file changed")
	}
	if !bytes.Equal(walBefore, after["club.db-wal"]) {
		t.Error("-wal changed or was deleted")
	}
}

// The read-only check also finds databases whose path contains characters
// that have a meaning in an SQLite URI.
func TestOpenRefusesNewerDatabaseAtPathWithURICharacters(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Verein #1 100% ")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "club.db")
	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	markNewer(t, conn)
	if _, err := conn.Exec(`PRAGMA journal_mode=DELETE`); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	wantRefusedUnchanged(t, path, func(string) bool { return true })
}

func TestReadOnlyURI(t *testing.T) {
	for in, want := range map[string]string{
		"/home/a/club.db":     "file:///home/a/club.db",
		"data/club.db":        "file:data/club.db",
		"/a/#1?x%/club.db":    "file:///a/%231%3Fx%25/club.db",
		"//server/share/c.db": "file:////server/share/c.db",
	} {
		if got := readOnlyURI(in); got != want {
			t.Errorf("readOnlyURI(%q) = %q, want %q", in, got, want)
		}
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
