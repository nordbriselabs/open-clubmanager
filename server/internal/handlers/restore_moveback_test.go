package handlers

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Tests of moving the previous database back with its journal files (#586).
// Its last changes may be only in the -wal, so it must never be opened without
// it: they would be lost without a word.

// previousMarkers are the users of the database writePrevious writes.
// journal@example.org is only in its -wal.
var previousMarkers = []string{"current@example.org", "journal@example.org"}

// writePrevious writes a database whose last change is only in its -wal: the
// main file at main and its journal files at journals+"-wal" and "-shm".
func writePrevious(t *testing.T, main, journals string) {
	t.Helper()
	src := filepath.Join(t.TempDir(), "src.db")
	conn, err := dbpkg.Open(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	insertMarker(t, conn, previousMarkers[0])
	execAll(t, conn, `PRAGMA wal_checkpoint(TRUNCATE)`)
	insertMarker(t, conn, previousMarkers[1])
	writeFiles(t, map[string]string{
		main:              string(readFile(t, src)),
		journals + "-wal": string(readFile(t, src+"-wal")),
		journals + "-shm": "an index that SQLite builds again",
	})
	setModTime(t, main, time.Now().Add(-time.Hour))
}

func setModTime(t *testing.T, path string, at time.Time) {
	t.Helper()
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// copyFolder copies the files next to dbPath, times included, and returns the
// path of the database in the copy.
func copyFolder(t *testing.T, dbPath string) string {
	t.Helper()
	dir := t.TempDir()
	entries, err := os.ReadDir(filepath.Dir(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		to := filepath.Join(dir, entry.Name())
		writeFiles(t, map[string]string{to: string(readFile(t, filepath.Join(filepath.Dir(dbPath), entry.Name())))})
		setModTime(t, to, info.ModTime())
	}
	return filepath.Join(dir, filepath.Base(dbPath))
}

// closedEnv is an app without an open database.
func closedEnv(t *testing.T) *restoreEnv {
	t.Helper()
	e := newRestoreEnv(t)
	if err := e.api.conn.Close(); err != nil {
		t.Fatal(err)
	}
	e.api.conn, e.api.st = nil, nil
	return e
}

// assertComesBack checks that a start and a switch, each on a copy of the
// files next to dbPath, open the previous database with all its changes.
func assertComesBack(t *testing.T, dbPath string) {
	t.Helper()
	for name, open := range map[string]func(t *testing.T, dbPath string) *sql.DB{
		"start":  func(t *testing.T, dbPath string) *sql.DB { return startApp(t, dbPath, time.Now()) },
		"switch": func(t *testing.T, dbPath string) *sql.DB { return closedEnv(t).mustSwitch(t, dbPath) },
	} {
		image := copyFolder(t, dbPath)
		t.Run(name, func(t *testing.T) {
			if got := markersIn(t, open(t, image)); !slices.Equal(got, previousMarkers) {
				t.Errorf("users %v, want %v", got, previousMarkers)
			}
			assertNoAside(t, image)
		})
	}
}

// assertNothingOpens checks that neither a start nor a switch opens or creates
// a database at dbPath, that a restore changes nothing, and that no file got a
// name under which it expires.
func assertNothingOpens(t *testing.T, dbPath string) {
	t.Helper()
	if err := RecoverInterruptedRestore(dbPath, time.Now()); !errors.Is(err, ErrPreviousDatabaseAside) {
		t.Errorf("start: error %v, want ErrPreviousDatabaseAside", err)
	}
	e := closedEnv(t)
	if rec := e.switchTo(t, dbPath); rec.Code != http.StatusInternalServerError {
		t.Errorf("switch: %d %s", rec.Code, rec.Body)
	}
	e.api.cfg.DatabasePath = dbPath
	status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, backupDB(t, "restored@example.org")}))
	wantCode(t, status, resp, http.StatusInternalServerError, "RESTORE_FAILED")
	if e.api.conn != nil {
		t.Error("a database is open")
	}
	if copies, err := listCopies(dbPath, expiringKinds...); err != nil || len(copies) != 0 {
		t.Errorf("copies that expire: %+v, %v", copies, err)
	}
}

// failingSwap is a restore into a database with a -wal that cannot open the
// restored database at its final place, so that it rolls back.
func failingSwap(t *testing.T, failed func(e *restoreEnv)) (e *restoreEnv, restore func()) {
	t.Helper()
	e = closedEnv(t)
	writePrevious(t, e.dbPath, e.dbPath)
	old := openSwapped
	openSwapped = func(context.Context, string) (*sql.DB, error) {
		failed(e)
		return nil, errors.New("cannot open")
	}
	t.Cleanup(func() { openSwapped = old })
	return e, func() {
		t.Helper()
		status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, backupDB(t, "restored@example.org")}))
		wantCode(t, status, resp, http.StatusInternalServerError, "RESTORE_FAILED")
	}
}

// The app crashes after any of the files was moved back, on a start or while a
// failed restore is rolled back.
func TestMovingBackCutOffAfterEachFile(t *testing.T) {
	// images records the files after each rename from now on.
	images := func(t *testing.T, dbPath string) *[]string {
		var list []string
		old := renameFile
		renameFile = func(from, to string) error {
			if err := old(from, to); err != nil {
				return err
			}
			list = append(list, copyFolder(t, dbPath))
			return nil
		}
		t.Cleanup(func() { renameFile = old })
		return &list
	}
	check := func(t *testing.T, list []string) {
		if len(list) != 3 {
			t.Fatalf("%d files moved back, want 3", len(list))
		}
		for i, image := range list {
			t.Run([]string{"first", "second", "third"}[i], func(t *testing.T) { assertComesBack(t, image) })
		}
	}
	for name, empty := range map[string]bool{"start": false, "start with an empty file in place": true} {
		t.Run(name, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "club.db")
			writePrevious(t, dbPath+asideSuffix, dbPath+asideSuffix)
			if empty {
				writeFiles(t, map[string]string{dbPath: ""})
			}
			works := renameFile
			list := images(t, dbPath)
			if err := RecoverInterruptedRestore(dbPath, time.Now()); err != nil {
				t.Fatal(err)
			}
			renameFile = works
			check(t, *list)
		})
	}
	t.Run("rollback", func(t *testing.T) {
		works := renameFile
		var list *[]string
		_, restore := failingSwap(t, func(e *restoreEnv) { list = images(t, e.dbPath) })
		restore()
		renameFile = works
		check(t, *list)
	})
}

// One file cannot be moved back, and neither can those already moved be put
// aside again. Nothing opens a part of the database, and once the trouble is
// over it is complete.
func TestMovingBackFailsAtEachFile(t *testing.T) {
	for _, suffix := range []string{"-wal", "-shm", ""} {
		fails := func(from, to string) bool { return from == asideName+suffix || strings.HasPrefix(to, asideName) }
		t.Run("start "+suffix, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "club.db")
			writePrevious(t, dbPath+asideSuffix, dbPath+asideSuffix)
			works := renameFile
			failRename(t, fails)
			assertNothingOpens(t, dbPath)
			renameFile = works
			assertComesBack(t, dbPath)
		})
		t.Run("rollback "+suffix, func(t *testing.T) {
			works := renameFile
			e, restore := failingSwap(t, func(*restoreEnv) { failRename(t, fails) })
			restore()
			assertMissing(t, e.dbPath)
			renameFile = works
			assertComesBack(t, e.dbPath)
		})
	}
}

// Earlier versions moved the main file back first. If the -wal stayed aside
// then, the database is not opened until it is back.
func TestDatabaseStaysClosedWhileItsJournalIsAside(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "club.db")
	writePrevious(t, dbPath, dbPath+asideSuffix)
	before := readFile(t, dbPath)
	works := renameFile
	failRename(t, func(from, _ string) bool { return from == asideName+"-wal" })
	assertNothingOpens(t, dbPath)
	assertFiles(t, map[string]string{dbPath: string(before)})
	renameFile = works
	assertComesBack(t, dbPath)
}

// The -shm holds no data: SQLite builds it again. It keeps nothing closed.
func TestIndexLeftAsideKeepsNothingClosed(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "club.db")
	writePrevious(t, dbPath, dbPath+asideSuffix)
	failRename(t, func(from, _ string) bool { return from == asideName+"-shm" })
	if err := RecoverInterruptedRestore(dbPath, time.Now()); err == nil || errors.Is(err, ErrPreviousDatabaseAside) {
		t.Errorf("error %v, want one that does not keep the database closed", err)
	}
	if got := markersIn(t, closedEnv(t).mustSwitch(t, dbPath)); !slices.Equal(got, previousMarkers) {
		t.Errorf("users %v, want %v", got, previousMarkers)
	}
}

// If the database has a journal of its own by now, the one aside cannot come
// back. The database must still open, or the user would be stuck for good. The
// journal aside is kept under a name that expires
// (TestJournalAsideGetsStampNextToOwnJournal).
func TestJournalInTheWayKeepsNothingClosed(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "club.db")
	writePrevious(t, dbPath, dbPath)
	writeFiles(t, map[string]string{dbPath + ".restore-old-wal": "old wal"})
	if got := markersIn(t, closedEnv(t).mustSwitch(t, dbPath)); !slices.Equal(got, previousMarkers) {
		t.Errorf("users %v, want %v", got, previousMarkers)
	}
	assertNoAside(t, dbPath)
	if copies, err := listCopies(dbPath, &restoreAsideKind); err != nil || len(copies) != 1 {
		t.Fatalf("kept journals: %+v, %v; want one", copies, err)
	} else if got := string(readFile(t, filepath.Join(filepath.Dir(dbPath), copies[0].name+"-wal"))); got != "old wal" {
		t.Errorf("the kept journal holds %q", got)
	}
}

// A journal aside is not put next to a database that was written to since: it
// would overwrite newer data. It is kept under a name of its own.
func TestForeignJournalAsideIsNotMovedBack(t *testing.T) {
	for _, suffix := range []string{"-wal", "-journal"} {
		t.Run(suffix, func(t *testing.T) {
			dir := t.TempDir()
			dbPath := filepath.Join(dir, "club.db")
			writeFiles(t, map[string]string{dbPath + ".restore-old" + suffix: "old"})
			setModTime(t, dbPath+".restore-old"+suffix, expiryNow.Add(-time.Hour))
			conn, err := dbpkg.Open(context.Background(), dbPath)
			if err != nil {
				t.Fatal(err)
			}
			insertMarker(t, conn, "current@example.org")
			if err := conn.Close(); err != nil {
				t.Fatal(err)
			}
			if err := RecoverInterruptedRestore(dbPath, expiryNow); err != nil {
				t.Fatal(err)
			}
			assertMissing(t, dbPath+suffix)
			assertNoAside(t, dbPath)
			assertFiles(t, map[string]string{filepath.Join(dir, restoreAsideName(expiryNow)) + suffix: "old"})
			if got := markersInFile(t, dbPath); len(got) != 1 || got[0] != "current@example.org" {
				t.Errorf("users %v", got)
			}
		})
	}
}

// Something else took the previous database away while a restore was rolled
// back. No empty database is created in its place.
func TestRollbackWithoutPreviousDatabaseCreatesNone(t *testing.T) {
	e := newRestoreEnv(t)
	away := filepath.Join(t.TempDir(), "away.db")
	old := openSwapped
	openSwapped = func(context.Context, string) (*sql.DB, error) {
		if err := os.Rename(e.dbPath+asideSuffix, away); err != nil {
			t.Fatal(err)
		}
		return nil, errors.New("cannot open")
	}
	t.Cleanup(func() { openSwapped = old })
	status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, backupDB(t, "restored@example.org")}))
	wantCode(t, status, resp, http.StatusInternalServerError, "RESTORE_FAILED")
	if !strings.Contains(resp.Error, "moving the previous database back failed") {
		t.Errorf("error: %s", resp.Error)
	}
	assertMissing(t, e.dbPath)
	if e.api.conn != nil {
		t.Error("a database is open")
	}
}

// The same if the current database vanished before it could be moved aside.
func TestReopenCreatesNoDatabase(t *testing.T) {
	e := closedEnv(t)
	removeDBFiles(e.dbPath)
	cause := errors.New("cause")
	if err := e.api.reopen(context.Background(), e.dbPath, true, cause); !errors.Is(err, cause) {
		t.Errorf("error %v", err)
	}
	assertMissing(t, e.dbPath)
	if e.api.conn != nil {
		t.Error("a database is open")
	}
}

// Only a file that is still empty makes room for the previous database.
func TestRemoveEmptyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "club.db")
	if err := removeEmptyFile(path); err != nil {
		t.Errorf("missing file: %v", err)
	}
	writeFiles(t, map[string]string{path: "data"})
	if err := removeEmptyFile(path); !errors.Is(err, errNotEmpty) {
		t.Errorf("file with content: %v, want errNotEmpty", err)
	}
	assertFiles(t, map[string]string{path: "data"})
	writeFiles(t, map[string]string{path: ""})
	if err := removeEmptyFile(path); err != nil {
		t.Error(err)
	}
	assertMissing(t, path)
}
