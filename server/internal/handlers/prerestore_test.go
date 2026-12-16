package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// createFiles creates the named files in dir.
func createFiles(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func assertExist(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s should still exist: %v", name, err)
		}
	}
}

func assertGone(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s should be deleted: %v", name, err)
		}
	}
}

// otherKindCopy is an expired copy of club.db of another kind than a
// pre-restore copy: a restore must keep it, RemoveExpiredCopies deletes it.
const otherKindCopy = "club.db.restore-old-20200101-000000.000"

// lookAlikes are files next to club.db whose names resemble a pre-restore
// copy without being one; a restore never deletes them, and only
// otherKindCopy expires.
var lookAlikes = []string{
	"club.pre-restore-20200101-000000.000.db.bak",
	"club.pre-restore-20200101-000000.000.zip",
	"club.pre-restore-2020.db",
	"club.pre-restore-20201399-000000.000.db",
	"club.pre-restore-20200101-000000.0000.db",
	"club.pre-restore-20200101-000000.db",
	"other.pre-restore-20200101-000000.000.db",
	"xclub.pre-restore-20200101-000000.000.db",
	"club.db.pre-restore-20200101-000000.000.db",
	otherKindCopy,
	"club.pre-uuid-20200101-000000.000.db",
	"club.db.bak",
}

func TestPreRestoreCopyTime(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 15, 0, 123e6, time.UTC)
	for _, dbPath := range []string{"/data/club.db", "/data/club", "/data/my.club.sqlite"} {
		name := filepath.Base(preRestorePath(dbPath, now))
		got, ok := preRestoreCopyTime(dbPath, name)
		if !ok || !got.Equal(now) {
			t.Errorf("%s: %s parsed as %v %v", dbPath, name, got, ok)
		}
	}
	for _, name := range append([]string{"club.db", "club.pre-restore-20261215-101500.123.db-wal"}, lookAlikes...) {
		if _, ok := preRestoreCopyTime("/data/club.db", name); ok {
			t.Errorf("%s taken for a pre-restore copy", name)
		}
	}
}

// restoreWithResponse restores archive and decodes the success answer.
func (e *restoreEnv) restoreWithResponse(t *testing.T, archive []byte) restoreResponse {
	t.Helper()
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, e.restoreRequest(t, archive))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var resp restoreResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestRestoreKeepsOnlyNewestPreRestoreCopy(t *testing.T) {
	e := newRestoreEnv(t)
	dir := filepath.Dir(e.dbPath)
	older := []string{
		"club.pre-restore-20200101-000000.000.db",
		"club.pre-restore-20200101-000000.000.db-wal",
		"club.pre-restore-20991231-235959.999.db",         // clock was ahead once
		"club.pre-restore-20210101-000000.000.db-journal", // main file already gone
	}
	createFiles(t, dir, older...)
	createFiles(t, dir, lookAlikes...)

	before := time.Now().UTC()
	resp := e.restoreWithResponse(t, zipOf(t, zipEntry{"clubmanager.db", backupDB(t, "restored@example.org")}))
	copies := exactCopies(t, e.dbPath)
	if len(copies) != 1 {
		t.Fatalf("pre-restore copies after restore: %v", copies)
	}
	assertGone(t, dir, older...)
	assertExist(t, dir, lookAlikes...)
	assertExist(t, dir, "club.db")

	if resp.PreRestoreCopy == nil || resp.PreRestoreCopy.Path != copies[0] || !filepath.IsAbs(resp.PreRestoreCopy.Path) {
		t.Fatalf("answer names %+v, copy is %s", resp.PreRestoreCopy, copies[0])
	}
	deleteAfter := resp.PreRestoreCopy.DeleteAfter
	if deleteAfter.Before(before.Add(preRestoreRetention).Add(-time.Second)) || deleteAfter.After(time.Now().Add(preRestoreRetention)) {
		t.Errorf("deleteAfter %v, want about 30 days from now", deleteAfter)
	}

	// A second restore replaces the first copy.
	first := copies[0]
	time.Sleep(2 * time.Millisecond) // a new time stamp in the name
	e.restoreWithResponse(t, zipOf(t, zipEntry{"clubmanager.db", backupDB(t, "again@example.org")}))
	copies = exactCopies(t, e.dbPath)
	if len(copies) != 1 || copies[0] == first {
		t.Fatalf("pre-restore copies after second restore: %v (first %s)", copies, first)
	}
	if got := e.markers(t); len(got) != 1 || got[0] != "again@example.org" {
		t.Errorf("active database: %v", got)
	}
	assertExist(t, dir, lookAlikes...)
}

// exactCopies lists the files next to dbPath named exactly like a
// pre-restore copy, as absolute paths.
func exactCopies(t *testing.T, dbPath string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, entry := range entries {
		if _, ok := preRestoreCopyTime(dbPath, entry.Name()); ok {
			path, err := filepath.Abs(filepath.Join(filepath.Dir(dbPath), entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, path)
		}
	}
	return out
}

func TestRestoreWithoutPreviousDatabaseKeepsOlderCopies(t *testing.T) {
	e := newRestoreEnv(t)
	e.api.dbMu.Lock()
	e.api.conn.Close()
	e.api.conn, e.api.st = nil, nil
	e.api.dbMu.Unlock()
	removeDBFiles(e.dbPath)
	dir := filepath.Dir(e.dbPath)
	createFiles(t, dir, "club.pre-restore-20200101-000000.000.db")

	resp := e.restoreWithResponse(t, zipOf(t, zipEntry{"clubmanager.db", backupDB(t, "restored@example.org")}))
	if resp.PreRestoreCopy != nil {
		t.Errorf("answer names a copy without a previous database: %+v", resp.PreRestoreCopy)
	}
	assertExist(t, dir, "club.pre-restore-20200101-000000.000.db")
}

func TestRestoreSucceedsWhenOlderCopyCannotBeDeleted(t *testing.T) {
	e := newRestoreEnv(t)
	dir := filepath.Dir(e.dbPath)
	stuck := "club.pre-restore-20200101-000000.000.db"
	gone := "club.pre-restore-20200202-000000.000.db"
	createFiles(t, dir, stuck, gone)
	failRemove(t, stuck)

	resp := e.restoreWithResponse(t, zipOf(t, zipEntry{"clubmanager.db", backupDB(t, "restored@example.org")}))
	if resp.PreRestoreCopy == nil {
		t.Fatal("answer names no copy")
	}
	if got := e.markers(t); len(got) != 1 || got[0] != "restored@example.org" {
		t.Errorf("active database: %v", got)
	}
	assertExist(t, dir, stuck, filepath.Base(resp.PreRestoreCopy.Path))
	assertGone(t, dir, gone)
}

// A restore while sync is blocked must not delete the copy made before the
// block: it is the only one whose marks lift the block.
func TestRestoreWhileSyncBlockedKeepsOlderCopies(t *testing.T) {
	e := newRestoreEnv(t)
	createClub(t, e.api.conn, "TSV")
	other, err := dbpkg.Open(context.Background(), filepath.Join(t.TempDir(), "other.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	createClub(t, other, "FC")
	otherBackup := zipOf(t, zipEntry{"clubmanager.db", snapshotOf(t, other)})
	dir := filepath.Dir(e.dbPath)
	blocked := func() string {
		t.Helper()
		st, err := e.api.Collab().Status(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return st.SyncBlocked
	}

	// The first restore blocks sync; its copy holds the club's own database.
	first := e.restoreWithResponse(t, otherBackup).PreRestoreCopy
	if first == nil || blocked() == "" {
		t.Fatalf("first restore: copy %+v, blocked %q", first, blocked())
	}
	time.Sleep(2 * time.Millisecond) // a new time stamp in the name

	// The second restore runs while blocked and keeps the first copy.
	second := e.restoreWithResponse(t, otherBackup).PreRestoreCopy
	if second == nil || second.Path == first.Path {
		t.Fatalf("second restore: copy %+v", second)
	}
	assertExist(t, dir, filepath.Base(first.Path), filepath.Base(second.Path))

	// Restoring the first copy lifts the block.
	data, err := os.ReadFile(first.Path)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	e.restoreWithResponse(t, zipOf(t, zipEntry{"clubmanager.db", data}))
	if reason := blocked(); reason != "" {
		t.Fatalf("sync still blocked after restoring the copy made before the block: %s", reason)
	}
	if copies := exactCopies(t, e.dbPath); len(copies) != 3 {
		t.Errorf("copies after lifting the block: %v", copies)
	}

	// With the block lifted, the next restore keeps only its own copy again.
	time.Sleep(2 * time.Millisecond)
	last := e.restoreWithResponse(t, zipOf(t, zipEntry{"clubmanager.db", data})).PreRestoreCopy
	if copies := exactCopies(t, e.dbPath); len(copies) != 1 || last == nil || copies[0] != last.Path {
		t.Errorf("copies after a restore without block: %v (answer %+v)", copies, last)
	}
}

func TestRestoreKeepsOlderCopiesWhenSyncStateUnreadable(t *testing.T) {
	e := newRestoreEnv(t)
	old := syncBlocked
	syncBlocked = func(context.Context, *sql.DB) (string, error) { return "", errors.New("damaged") }
	t.Cleanup(func() { syncBlocked = old })
	dir := filepath.Dir(e.dbPath)
	older := "club.pre-restore-20200101-000000.000.db"
	createFiles(t, dir, older)

	resp := e.restoreWithResponse(t, zipOf(t, zipEntry{"clubmanager.db", backupDB(t, "restored@example.org")}))
	if resp.PreRestoreCopy == nil {
		t.Fatal("answer names no copy")
	}
	assertExist(t, dir, older, filepath.Base(resp.PreRestoreCopy.Path))
}

// failRemove makes removeFile fail for the file named name.
func failRemove(t *testing.T, name string) {
	t.Helper()
	old := removeFile
	removeFile = func(path string) error {
		if filepath.Base(path) == name {
			return &os.PathError{Op: "remove", Path: path, Err: os.ErrPermission}
		}
		return old(path)
	}
	t.Cleanup(func() { removeFile = old })
}

// expiryEnv opens a new database named club.db in its own directory.
func expiryEnv(t *testing.T) (dir, dbPath string, conn *sql.DB) {
	t.Helper()
	dir = t.TempDir()
	dbPath = filepath.Join(dir, "club.db")
	conn, err := dbpkg.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return dir, dbPath, conn
}

func copyName(dbPath string, created time.Time) string {
	return filepath.Base(preRestorePath(dbPath, created))
}

var expiryNow = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

func daysAgo(n int) time.Time { return expiryNow.Add(-time.Duration(n) * 24 * time.Hour) }

func TestRemoveExpiredCopies(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	old := copyName(dbPath, daysAgo(31))
	exactly := copyName(dbPath, expiryNow.Add(-preRestoreRetention))
	young := copyName(dbPath, daysAgo(29))
	asDir := copyName(dbPath, daysAgo(60))
	createFiles(t, dir, old, old+"-wal", old+"-shm", exactly, young, young+"-wal")
	createFiles(t, dir, lookAlikes...)
	if err := os.Mkdir(filepath.Join(dir, asDir), 0o700); err != nil {
		t.Fatal(err)
	}

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	assertGone(t, dir, old, old+"-wal", old+"-shm", exactly, otherKindCopy)
	assertExist(t, dir, young, young+"-wal", "club.db", asDir)
	for _, name := range lookAlikes {
		if name != otherKindCopy {
			assertExist(t, dir, name)
		}
	}
	insertMarker(t, conn, "still-open@example.org")
}

// The copy made before the block lifts it; later copies hold the blocked
// database. Which one it is cannot be told from the name, so none expires.
func TestRemoveExpiredPreRestoreCopiesKeepsAllWhileSyncBlocked(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	createClub(t, conn, "TSV")
	if _, err := conn.Exec(`UPDATE sync_club SET restore_blocked = 'unverified'`); err != nil {
		t.Fatal(err)
	}
	beforeBlock := copyName(dbPath, daysAgo(90))
	underBlock := copyName(dbPath, daysAgo(40))
	createFiles(t, dir, beforeBlock, beforeBlock+"-wal", underBlock)

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	assertExist(t, dir, beforeBlock, beforeBlock+"-wal", underBlock)

	// Once the block is lifted, the copies expire like any other.
	if _, err := conn.Exec(`UPDATE sync_club SET restore_blocked = NULL`); err != nil {
		t.Fatal(err)
	}
	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
	assertGone(t, dir, beforeBlock, beforeBlock+"-wal", underBlock)
}

// A copy stamped in the future (the clock was ahead once) must not count as
// the newest one and let the copy made before the block expire.
func TestRemoveExpiredPreRestoreCopiesWithFutureStampWhileSyncBlocked(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	createClub(t, conn, "TSV")
	if _, err := conn.Exec(`UPDATE sync_club SET restore_blocked = 'unverified'`); err != nil {
		t.Fatal(err)
	}
	beforeBlock := copyName(dbPath, daysAgo(40))
	future := copyName(dbPath, expiryNow.Add(365*24*time.Hour))
	createFiles(t, dir, beforeBlock, future)

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	assertExist(t, dir, beforeBlock, future)
}

func TestRemoveExpiredPreRestoreCopiesKeepsAllWhenSyncStateUnreadable(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	oldest := copyName(dbPath, daysAgo(90))
	newest := copyName(dbPath, daysAgo(40))
	createFiles(t, dir, oldest, newest)
	conn.Close() // reading the sync state fails

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	assertExist(t, dir, oldest, newest)
}

func TestRemoveExpiredPreRestoreCopiesGoesOnAfterDeleteFails(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	stuck := copyName(dbPath, daysAgo(90))
	gone := copyName(dbPath, daysAgo(60))
	createFiles(t, dir, stuck, stuck+"-wal", gone)
	failRemove(t, stuck+"-wal")
	logged := captureLog(t)

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	// The main file stays with its journal file.
	assertExist(t, dir, stuck, stuck+"-wal")
	assertGone(t, dir, gone)
	out := logged.String()
	if !strings.Contains(out, "could not delete") || !strings.Contains(out, stuck+"-wal") {
		t.Errorf("failure not logged: %q", out)
	}
	if strings.Contains(out, dir) {
		t.Errorf("log names the directory: %q", out)
	}

	// The next start deletes what is left.
	removeFile = os.Remove
	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
	assertGone(t, dir, stuck, stuck+"-wal")
}

func TestRemoveExpiredPreRestoreCopiesWithoutDirectory(t *testing.T) {
	_, _, conn := expiryEnv(t)
	missing := filepath.Join(t.TempDir(), "missing", "club.db")
	logged := captureLog(t)

	RemoveExpiredCopies(context.Background(), conn, missing, expiryNow)

	if out := logged.String(); !strings.Contains(out, "could not look") || strings.Contains(out, missing) {
		t.Errorf("log: %q", out)
	}
}
