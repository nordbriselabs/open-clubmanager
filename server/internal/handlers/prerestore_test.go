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

// lookAlikes are files next to club.db whose names resemble a pre-restore
// copy without being one; they must never be deleted.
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
	"club.db.restore-old-20200101-000000.000",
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

func TestRemoveExpiredPreRestoreCopies(t *testing.T) {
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

	RemoveExpiredPreRestoreCopies(context.Background(), conn, dbPath, expiryNow)

	assertGone(t, dir, old, old+"-wal", old+"-shm", exactly)
	assertExist(t, dir, young, young+"-wal", "club.db", asDir)
	assertExist(t, dir, lookAlikes...)
	insertMarker(t, conn, "still-open@example.org")
}

func TestRemoveExpiredPreRestoreCopiesKeepsNewestWhileSyncBlocked(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	createClub(t, conn, "TSV")
	if _, err := conn.Exec(`UPDATE sync_club SET restore_blocked = 'unverified'`); err != nil {
		t.Fatal(err)
	}
	oldest := copyName(dbPath, daysAgo(90))
	newest := copyName(dbPath, daysAgo(40))
	createFiles(t, dir, oldest, newest)

	RemoveExpiredPreRestoreCopies(context.Background(), conn, dbPath, expiryNow)

	assertGone(t, dir, oldest)
	assertExist(t, dir, newest)

	// Once the block is lifted, the copy expires like any other.
	if _, err := conn.Exec(`UPDATE sync_club SET restore_blocked = NULL`); err != nil {
		t.Fatal(err)
	}
	RemoveExpiredPreRestoreCopies(context.Background(), conn, dbPath, expiryNow)
	assertGone(t, dir, newest)
}

func TestRemoveExpiredPreRestoreCopiesKeepsNewestWhenSyncStateUnreadable(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	oldest := copyName(dbPath, daysAgo(90))
	newest := copyName(dbPath, daysAgo(40))
	createFiles(t, dir, oldest, newest)
	conn.Close() // reading the sync state fails

	RemoveExpiredPreRestoreCopies(context.Background(), conn, dbPath, expiryNow)

	assertGone(t, dir, oldest)
	assertExist(t, dir, newest)
}

func TestRemoveExpiredPreRestoreCopiesGoesOnAfterDeleteFails(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	stuck := copyName(dbPath, daysAgo(90))
	gone := copyName(dbPath, daysAgo(60))
	createFiles(t, dir, stuck, stuck+"-wal", gone)
	failRemove(t, stuck+"-wal")
	logged := captureLog(t)

	RemoveExpiredPreRestoreCopies(context.Background(), conn, dbPath, expiryNow)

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
	RemoveExpiredPreRestoreCopies(context.Background(), conn, dbPath, expiryNow)
	assertGone(t, dir, stuck, stuck+"-wal")
}

func TestRemoveExpiredPreRestoreCopiesWithoutDirectory(t *testing.T) {
	_, _, conn := expiryEnv(t)
	missing := filepath.Join(t.TempDir(), "missing", "club.db")
	logged := captureLog(t)

	RemoveExpiredPreRestoreCopies(context.Background(), conn, missing, expiryNow)

	if out := logged.String(); !strings.Contains(out, "could not look") || strings.Contains(out, missing) {
		t.Errorf("log: %q", out)
	}
}
