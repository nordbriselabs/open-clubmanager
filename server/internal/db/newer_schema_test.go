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

func TestFileURI(t *testing.T) {
	for in, want := range map[string]string{
		"/home/a/club.db":     "file:///home/a/club.db",
		"data/club.db":        "file:data/club.db",
		"/a/#1?x%/club.db":    "file:///a/%231%3Fx%25/club.db",
		"//server/share/c.db": "file:////server/share/c.db",
		"C:/x/club.db":        "file:C:/x/club.db",
	} {
		if got := slashPathURI(in, false); got != want {
			t.Errorf("slashPathURI(%q, false) = %q, want %q", in, got, want)
		}
	}
	// On Unix "//?/" is an ordinary (if odd) path and stays as it is.
	if got, want := slashPathURI("//?/C:/x/club.db", false), "file:////%3F/C:/x/club.db"; got != want {
		t.Errorf("slashPathURI on Unix = %q, want %q", got, want)
	}
}

// On Windows the extended-length prefix (backslash backslash ? backslash,
// "//?/" after ToSlash) is dropped, since SQLite would otherwise pass it
// through its own path handling; a long-path UNC prefix becomes a plain UNC
// path.
func TestFileURIWindowsLongPath(t *testing.T) {
	for in, want := range map[string]string{
		"C:/x/club.db":                  "file:C:/x/club.db",
		"//?/C:/x/club.db":              "file:C:/x/club.db",
		"//?/UNC/server/share/club.db":  "file:////server/share/club.db",
		"//server/share/Verein #1/c.db": "file:////server/share/Verein %231/c.db",
	} {
		if got := slashPathURI(in, true); got != want {
			t.Errorf("slashPathURI(%q, true) = %q, want %q", in, got, want)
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

// copyWithHotJournal switches the database at src to a rollback journal,
// closes conn and returns the path of a copy taken in the middle of a large
// transaction, as after a crash: the copy has a hot -journal.
func copyWithHotJournal(t *testing.T, conn *sql.DB, src string) string {
	t.Helper()
	if _, err := conn.Exec(`PRAGMA journal_mode=DELETE`); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	// A tiny page cache makes the transaction spill pages into the main
	// file before it commits, as a large transaction of the app would.
	writer, err := sql.Open("sqlite", src+"?_pragma=cache_size(2)")
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	writer.SetMaxOpenConns(1)
	tx, err := writer.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	for i := 0; i < 200; i++ {
		if _, err := tx.Exec(`INSERT INTO roles (id, name) VALUES (?, ?)`, NewID(), strings.Repeat("x", 500)+NewID()); err != nil {
			t.Fatal(err)
		}
	}

	path := filepath.Join(t.TempDir(), "club.db")
	for _, suffix := range []string{"", "-journal"} {
		copyFile(t, src+suffix, path+suffix)
	}
	if j, err := os.Stat(path + "-journal"); err != nil || j.Size() == 0 {
		t.Fatalf("no hot journal in the copy (%v)", err)
	}
	return path
}

// A database at the current version with a hot journal still opens: the
// recovery rolls the journal back and Open migrates and switches to WAL as
// before.
func TestOpenRecoversCurrentDatabaseWithHotJournal(t *testing.T) {
	conn, src := openTemp(t)
	path := copyWithHotJournal(t, conn, src)

	again, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer again.Close()
	var mode string
	if err := again.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Errorf("journal_mode = %q (%v), want wal", mode, err)
	}
	var n int
	if err := again.QueryRow(`SELECT COUNT(*) FROM roles WHERE length(name) > 500`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("%d rows of the cut-off transaction survived, want 0", n)
	}
}

// journalModeByte returns the file-format write version from the database
// header: 1 for a rollback journal, 2 for WAL.
func journalModeByte(t *testing.T, path string) byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) < 100 {
		t.Fatalf("%s is too short for an SQLite header", path)
	}
	return b[18]
}

// A newer database in rollback-journal mode with a hot journal (the newer
// version was cut off in the middle of a transaction) cannot be read over a
// read-only connection, because SQLite has to roll the journal back first.
// Open then reads the version over a plain connection without the
// journal_mode pragma: SQLite's normal recovery rolls the journal back into
// the main file and removes it, but the database is refused, stays in
// rollback-journal mode and gets no -wal.
//
// The main file is not byte-identical afterwards: the recovery writes the
// pages of the cut-off transaction back to their committed state. Every
// SQLite connection does that on the next open, the newer app included.
func TestOpenRefusesNewerDatabaseWithHotJournal(t *testing.T) {
	conn, src := openTemp(t)
	markNewer(t, conn)
	path := copyWithHotJournal(t, conn, src)
	if got := journalModeByte(t, path); got != 1 {
		t.Fatalf("journal mode byte before Open = %d, want 1 (rollback journal)", got)
	}

	// The precondition of this test: the read-only check cannot read it.
	if err := readSchemaVersionReadOnly(context.Background(), path, false); err == nil || errors.Is(err, ErrSchemaTooNew) {
		t.Fatalf("read-only check = %v, want an error from the hot journal", err)
	}

	again, err := Open(context.Background(), path)
	if err == nil {
		again.Close()
		t.Fatal("Open succeeded, want ErrSchemaTooNew")
	}
	if !errors.Is(err, ErrSchemaTooNew) {
		t.Fatalf("err = %v, want ErrSchemaTooNew", err)
	}

	if got := journalModeByte(t, path); got != 1 {
		t.Errorf("journal mode byte after Open = %d, want 1: the database was converted to WAL", got)
	}
	if got := dirNames(t, filepath.Dir(path)); !slices.Equal(got, []string{"club.db"}) {
		t.Errorf("files after Open = %v, want only the database (journal rolled back, no -wal or -shm)", got)
	}

	// The rolled-back database holds exactly the committed state.
	check, err := sql.Open("sqlite", fileURI(path)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()
	var n int
	if err := check.QueryRow(`SELECT COUNT(*) FROM roles WHERE length(name) > 500`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("%d rows of the cut-off transaction survived, want 0", n)
	}
	if err := checkSchemaVersion(context.Background(), check); !errors.Is(err, ErrSchemaTooNew) {
		t.Errorf("schema version check after Open = %v, want ErrSchemaTooNew", err)
	}
}
