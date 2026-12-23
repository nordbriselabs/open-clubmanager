package handlers

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

// Tests of a previous database that stays aside as club.db.restore-old after a
// restore (#586).

const asideName = "club.db.restore-old"

// failRename makes every rename fail for which match reports true.
func failRename(t *testing.T, match func(from, to string) bool) {
	t.Helper()
	old := renameFile
	renameFile = func(from, to string) error {
		if match(filepath.Base(from), filepath.Base(to)) {
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: os.ErrPermission}
		}
		return old(from, to)
	}
	t.Cleanup(func() { renameFile = old })
}

// oneOldCopy returns the only copy of the previous database that got a time
// stamp, and checks that no file is left without one.
func oneOldCopy(t *testing.T, dbPath string) dbCopy {
	t.Helper()
	copies, err := listCopies(dbPath, &restoreOldKind)
	if err != nil || len(copies) != 1 {
		t.Fatalf("copies of the previous database: %+v, %v; want one", copies, err)
	}
	assertNoAside(t, dbPath)
	return copies[0]
}

func assertNoAside(t *testing.T, dbPath string) {
	t.Helper()
	for _, suffix := range dbFileSuffixes {
		assertGone(t, filepath.Dir(dbPath), asideName+suffix)
	}
}

// assertExpires checks that the previous database, which got its time stamp at
// about now, is deleted by a start after 30 days and not before.
func assertExpires(t *testing.T, dbPath string, now time.Time) {
	t.Helper()
	kept := oneOldCopy(t, dbPath)
	if d := kept.created.Sub(now); d < -time.Minute || d > time.Minute {
		t.Errorf("time stamp %v, want about %v", kept.created, now)
	}
	if got := markersInFile(t, filepath.Join(filepath.Dir(dbPath), kept.name)); len(got) != 1 || got[0] != "current@example.org" {
		t.Errorf("%s holds %v", kept.name, got)
	}
	_ = startApp(t, dbPath, now.Add(preRestoreRetention-time.Hour)).Close()
	assertExist(t, filepath.Dir(dbPath), kept.name)
	_ = startApp(t, dbPath, now.Add(preRestoreRetention+time.Hour)).Close()
	assertGone(t, filepath.Dir(dbPath), kept.name)
}

// First way: the app crashes after the switch and before the previous database
// is deleted.
func TestCrashBeforeDeletingPreviousDatabaseLetsItExpire(t *testing.T) {
	e := newCrashEnv(t)
	_, images := e.crashPoints(t, e.backup)
	for _, step := range []string{"swapped", "backup adopted", "aside stamped"} {
		t.Run(step, func(t *testing.T) {
			dbPath, now := images[step], time.Now()
			conn := startApp(t, dbPath, now)
			if !e.assertStarted(t, conn, "") {
				t.Error("the restored database is not in use")
			}
			conn.Close()
			assertExpires(t, dbPath, now)
		})
	}
}

// Second way: the previous database cannot be deleted at the end of a restore.
func TestFailedDeleteOfPreviousDatabaseLetsItExpire(t *testing.T) {
	e := newRestoreEnv(t)
	oldRemove := removeFile
	removeFile = func(path string) error {
		if strings.HasPrefix(filepath.Base(path), asideName) {
			return &os.PathError{Op: "remove", Path: path, Err: os.ErrPermission}
		}
		return oldRemove(path)
	}
	t.Cleanup(func() { removeFile = oldRemove })
	logged := captureLog(t)

	if status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, backupDB(t, "restored@example.org")})); status != http.StatusOK {
		t.Fatalf("status %d: %s", status, resp.Error)
	}

	removeFile = oldRemove
	kept := oneOldCopy(t, e.dbPath)
	if out := logged.String(); !strings.Contains(out, "could not delete") || !strings.Contains(out, kept.name) || strings.Contains(out, filepath.Dir(e.dbPath)) {
		t.Errorf("log: %q", out)
	}
	e.api.conn.Close()
	assertExpires(t, e.dbPath, time.Now())
}

// A restore without trouble leaves nothing aside, with or without time stamp.
func TestRestoreDeletesPreviousDatabase(t *testing.T) {
	e := newRestoreEnv(t)
	if status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, backupDB(t, "restored@example.org")})); status != http.StatusOK {
		t.Fatalf("status %d: %s", status, resp.Error)
	}
	assertNoAside(t, e.dbPath)
	if copies, err := listCopies(e.dbPath, &restoreOldKind); err != nil || len(copies) != 0 {
		t.Errorf("copies: %+v, %v", copies, err)
	}
}

// Once a start found both files, the old one never comes back as the database.
func TestStampedLeftoverIsNeverMovedBack(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "club.db")
	writeFiles(t, map[string]string{dbPath: "restored", dbPath + ".restore-old": "previous", dbPath + ".restore-old-wal": "previous wal"})
	if err := RecoverInterruptedRestore(dbPath, expiryNow); err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(dir, restoreOldName(expiryNow))
	assertFiles(t, map[string]string{dbPath: "restored", kept: "previous", kept + "-wal": "previous wal"})
	assertNoAside(t, dbPath)

	if err := os.Remove(dbPath); err != nil {
		t.Fatal(err)
	}
	if err := RecoverInterruptedRestore(dbPath, expiryNow.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	assertMissing(t, dbPath, dbPath+"-wal")
	assertFiles(t, map[string]string{kept: "previous", kept + "-wal": "previous wal"})
}

// The previous database cannot be renamed at the end of a restore, nor by the
// next start. Both go on, and a later start gives it its time stamp.
func TestFailedRenameOfPreviousDatabaseIsTriedAgain(t *testing.T) {
	e := newRestoreEnv(t)
	works := renameFile
	failRename(t, func(from, _ string) bool { return from == asideName })
	logged := captureLog(t)
	if status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, backupDB(t, "restored@example.org")})); status != http.StatusOK {
		t.Fatalf("status %d: %s", status, resp.Error)
	}
	if got := e.markers(t); len(got) != 1 || got[0] != "restored@example.org" {
		t.Errorf("active database: %v", got)
	}
	dir := filepath.Dir(e.dbPath)
	assertExist(t, dir, asideName)
	if out := logged.String(); !strings.Contains(out, asideName) || strings.Contains(out, dir) {
		t.Errorf("log: %q", out)
	}
	e.api.conn.Close()

	err := RecoverInterruptedRestore(e.dbPath, time.Now())
	if err == nil || !strings.Contains(err.Error(), asideName) || strings.Contains(err.Error(), dir) {
		t.Errorf("error %v, want one with the file name only", err)
	}
	if errors.Is(err, ErrPreviousDatabaseAside) {
		t.Error("the start would not open the restored database")
	}
	assertExist(t, dir, asideName, "club.db")

	renameFile = works
	now := time.Now()
	_ = startApp(t, e.dbPath, now).Close()
	assertExpires(t, e.dbPath, now)
}

// If only some of the files can be renamed, all stay together.
func TestKeepLeftoversKeepsFilesTogether(t *testing.T) {
	setup := func(t *testing.T) (dbPath string, files map[string]string) {
		dbPath = filepath.Join(t.TempDir(), "club.db")
		aside := dbPath + ".restore-old"
		writeFiles(t, map[string]string{dbPath: "restored", aside: "previous", aside + "-wal": "wal", aside + "-shm": "shm"})
		old := expiryNow.Add(-24 * time.Hour)
		if err := os.Chtimes(aside, old, old); err != nil {
			t.Fatal(err)
		}
		kept := filepath.Join(filepath.Dir(dbPath), restoreOldName(expiryNow))
		return dbPath, map[string]string{dbPath: "restored", kept: "previous", kept + "-wal": "wal", kept + "-shm": "shm"}
	}
	later := expiryNow.Add(time.Hour)

	t.Run("rename fails", func(t *testing.T) {
		dbPath, _ := setup(t)
		works := renameFile
		failRename(t, func(from, _ string) bool { return from == asideName })
		if err := RecoverInterruptedRestore(dbPath, expiryNow); err == nil {
			t.Fatal("no error")
		}
		aside := dbPath + ".restore-old"
		assertFiles(t, map[string]string{aside: "previous", aside + "-wal": "wal", aside + "-shm": "shm"})
		renameFile = works
		if err := RecoverInterruptedRestore(dbPath, later); err != nil {
			t.Fatal(err)
		}
		kept := filepath.Join(filepath.Dir(dbPath), restoreOldName(later))
		assertFiles(t, map[string]string{kept: "previous", kept + "-wal": "wal", kept + "-shm": "shm"})
		oneOldCopy(t, dbPath)
	})

	// Cut off by a crash after the first file, or going back failed too.
	for name, moved := range map[string][]string{"cut off after one file": {"-wal"}, "cut off before the main file": {"-wal", "-shm"}} {
		t.Run(name, func(t *testing.T) {
			dbPath, want := setup(t)
			for _, suffix := range moved {
				if err := os.Rename(dbPath+".restore-old"+suffix, filepath.Join(filepath.Dir(dbPath), restoreOldName(expiryNow))+suffix); err != nil {
					t.Fatal(err)
				}
			}
			if err := RecoverInterruptedRestore(dbPath, later); err != nil {
				t.Fatal(err)
			}
			assertFiles(t, want)
			oneOldCopy(t, dbPath)
		})
	}
}

// Journal files that belong to another database are never put next to the
// previous one.
func TestKeepLeftoversLeavesForeignJournalAlone(t *testing.T) {
	stamp := expiryNow.Add(-48 * time.Hour)
	for name, tc := range map[string]struct {
		extra    map[string]string // next to the previous database
		lastUsed time.Time
	}{
		"database used after the time stamp": {nil, expiryNow.Add(-24 * time.Hour)},
		"journal of the same kind aside":     {map[string]string{"-wal": "own wal"}, expiryNow.Add(-72 * time.Hour)},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			dbPath := filepath.Join(dir, "club.db")
			aside, foreign := dbPath+".restore-old", filepath.Join(dir, restoreOldName(stamp))
			writeFiles(t, map[string]string{dbPath: "restored", aside: "previous", foreign + "-wal": "foreign"})
			for suffix, data := range tc.extra {
				writeFiles(t, map[string]string{aside + suffix: data})
			}
			if err := os.Chtimes(aside, tc.lastUsed, tc.lastUsed); err != nil {
				t.Fatal(err)
			}
			if err := RecoverInterruptedRestore(dbPath, expiryNow); err != nil {
				t.Fatal(err)
			}
			kept := filepath.Join(dir, restoreOldName(expiryNow))
			assertFiles(t, map[string]string{kept: "previous", foreign + "-wal": "foreign"})
			assertMissing(t, foreign, aside)
			for suffix, data := range tc.extra {
				assertFiles(t, map[string]string{kept + suffix: data})
			}
		})
	}
}

// Journal files left aside without their database get a name of their own, so
// that no later previous database is taken for theirs.
func TestKeepLeftoversOfJournalOnly(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "club.db")
	createFiles(t, dir, asideName+"-wal")
	if _, err := keepLeftovers(dbPath, expiryNow); err != nil {
		t.Fatal(err)
	}
	assertExist(t, dir, restoreFailedName(expiryNow)+"-wal")
	assertNoAside(t, dbPath)
}

// A taken name is never overwritten.
func TestKeepLeftoversSkipsTakenName(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "club.db")
	taken := filepath.Join(dir, restoreOldName(expiryNow))
	writeFiles(t, map[string]string{dbPath + ".restore-old": "new", taken: "old"})
	if _, err := keepLeftovers(dbPath, expiryNow); err != nil {
		t.Fatal(err)
	}
	assertFiles(t, map[string]string{taken: "old", filepath.Join(dir, restoreOldName(expiryNow.Add(time.Millisecond))): "new"})
}

// stuckEnv is an app that started while the previous database could not be
// moved back after an interrupted restore: no database is open, there is none
// at its path, and the previous one is aside. fix ends the trouble.
func stuckEnv(t *testing.T) (e *restoreEnv, fix func()) {
	t.Helper()
	e = newRestoreEnv(t)
	e.api.conn.Close()
	e.api.conn, e.api.st = nil, nil
	if _, err := moveDBFiles(e.dbPath, e.dbPath+".restore-old"); err != nil {
		t.Fatal(err)
	}
	works := renameFile
	failRename(t, func(from, _ string) bool { return from == asideName })
	if err := RecoverInterruptedRestore(e.dbPath, time.Now()); !errors.Is(err, ErrPreviousDatabaseAside) {
		t.Fatalf("error %v, want ErrPreviousDatabaseAside", err)
	}
	return e, func() { renameFile = works }
}

// assertStuck checks that the previous database is still aside, without a time
// stamp, and that nothing else took its place.
func (e *restoreEnv) assertStuck(t *testing.T) {
	t.Helper()
	assertMissing(t, e.dbPath, e.dbPath+"-wal")
	if got := markersInFile(t, e.dbPath+".restore-old"); len(got) != 1 || got[0] != "current@example.org" {
		t.Errorf("previous database aside holds %v", got)
	}
	if copies, err := listCopies(e.dbPath, expiringKinds...); err != nil || len(copies) != 0 {
		t.Errorf("copies that expire: %+v, %v", copies, err)
	}
}

// If only some files of the previous database can be moved back, all of them
// stay aside, and nothing opens the main file without its journal.
func TestMovingPreviousDatabaseBackKeepsFilesTogether(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "club.db")
	aside := dbPath + ".restore-old"
	files := map[string]string{aside: "previous", aside + "-wal": "previous wal"}
	writeFiles(t, files)
	works := renameFile
	failRename(t, func(from, _ string) bool { return from == asideName+"-wal" })
	if err := RecoverInterruptedRestore(dbPath, expiryNow); !errors.Is(err, ErrPreviousDatabaseAside) {
		t.Errorf("error %v, want ErrPreviousDatabaseAside", err)
	}
	assertFiles(t, files)
	assertMissing(t, dbPath, dbPath+"-wal")

	renameFile = works
	if err := RecoverInterruptedRestore(dbPath, expiryNow); err != nil {
		t.Fatal(err)
	}
	assertFiles(t, map[string]string{dbPath: "previous", dbPath + "-wal": "previous wal"})
}

// The setup and a switch use the same code (switchDatabase). As long as the
// previous database cannot be moved back, neither creates an empty one.
func TestSwitchNeverCreatesDatabaseNextToPreviousOne(t *testing.T) {
	for _, prefix := range []string{"", "file:"} {
		t.Run("path "+prefix, func(t *testing.T) {
			e, fix := stuckEnv(t)
			rec := e.switchTo(t, prefix+e.dbPath)
			if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "failed to open database") {
				t.Errorf("switch: %d %s", rec.Code, rec.Body)
			}
			e.assertStuck(t)
			if e.api.conn != nil {
				t.Error("a database is open")
			}

			fix()
			if got := markersIn(t, e.mustSwitch(t, prefix+e.dbPath)); len(got) != 1 || got[0] != "current@example.org" {
				t.Errorf("database after the switch: %v", got)
			}
			assertNoAside(t, e.dbPath)
		})
	}
}

// The path check runs when the field for the path loses focus. It must not
// leave an empty file there: the next start would take it for the database.
func TestValidatePathCreatesNoFile(t *testing.T) {
	e, fix := stuckEnv(t)
	if resp := validateSQLitePath(e.dbPath); !resp.Valid {
		t.Errorf("path refused: %v", *resp.I18nToken)
	}
	e.assertStuck(t)
	fix()
	if err := RecoverInterruptedRestore(e.dbPath, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := markersInFile(t, e.dbPath); len(got) != 1 || got[0] != "current@example.org" {
		t.Errorf("database after the start: %v", got)
	}

	dir := t.TempDir()
	if resp := validateSQLitePath(filepath.Join(dir, "new.db")); !resp.Valid {
		t.Errorf("new path refused: %v", *resp.I18nToken)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("files left: %v, %v", entries, err)
	}
	if resp := validateSQLitePath(dir); resp.Valid {
		t.Error("a folder was accepted")
	}
}

// Earlier versions left an empty file at the path (the path check). It holds
// no data, so the previous database aside still counts as the only one.
func TestRecoverInterruptedRestoreReplacesEmptyFile(t *testing.T) {
	e, fix := stuckEnv(t)
	writeFiles(t, map[string]string{e.dbPath: ""})
	if err := RecoverInterruptedRestore(e.dbPath, time.Now()); !errors.Is(err, ErrPreviousDatabaseAside) {
		t.Errorf("error %v, want ErrPreviousDatabaseAside: the start must not open the empty file", err)
	}
	if rec := e.switchTo(t, e.dbPath); rec.Code != http.StatusInternalServerError {
		t.Errorf("switch: %d %s", rec.Code, rec.Body)
	}
	// The empty file made room first; the previous database is still aside.
	e.assertStuck(t)

	fix()
	conn := startApp(t, e.dbPath, time.Now())
	if got := markersIn(t, conn); len(got) != 1 || got[0] != "current@example.org" {
		t.Errorf("database after the start: %v", got)
	}
	assertNoAside(t, e.dbPath)
}

// The journal of an empty file could belong to either database. Nothing is
// moved then, and the previous database gets no time stamp.
func TestRecoverInterruptedRestoreLeavesEmptyFileWithJournal(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "club.db")
	files := map[string]string{dbPath: "", dbPath + "-journal": "journal", dbPath + ".restore-old": "previous"}
	writeFiles(t, files)
	if err := RecoverInterruptedRestore(dbPath, expiryNow); !errors.Is(err, ErrPreviousDatabaseAside) {
		t.Errorf("error %v, want ErrPreviousDatabaseAside", err)
	}
	assertFiles(t, files)
}

// Restoring a backup in that state first brings the previous database back, so
// that a copy of it is kept like in every restore, or changes nothing.
func TestRestoreBringsPreviousDatabaseBackFirst(t *testing.T) {
	e, fix := stuckEnv(t)
	backup := zipOf(t, zipEntry{backupEntry, backupDB(t, "restored@example.org")})
	status, resp := e.restore(t, backup)
	wantCode(t, status, resp, http.StatusInternalServerError, "RESTORE_FAILED")
	e.assertStuck(t)

	fix()
	if status, resp := e.restore(t, backup); status != http.StatusOK {
		t.Fatalf("status %d: %s", status, resp.Error)
	}
	if got := e.markers(t); len(got) != 1 || got[0] != "restored@example.org" {
		t.Errorf("active database: %v", got)
	}
	copies := e.preRestoreCopies(t)
	if len(copies) != 1 {
		t.Fatalf("pre-restore copies: %v", copies)
	}
	if got := markersInFile(t, copies[0]); len(got) != 1 || got[0] != "current@example.org" {
		t.Errorf("pre-restore copy holds %v", got)
	}
}

// While sync is blocked, a start stamps the previous database but deletes no
// copy.
func TestStampedLeftoverIsKeptWhileSyncBlocked(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	createClub(t, conn, "TSV")
	execAll(t, conn, `UPDATE sync_club SET restore_blocked = '`+club.BlockUnverified+`'`)
	conn.Close()
	createFiles(t, dir, asideName)

	_ = startApp(t, dbPath, expiryNow).Close()
	kept := restoreOldName(expiryNow)
	assertExist(t, dir, kept)
	_ = startApp(t, dbPath, expiryNow.Add(2*preRestoreRetention)).Close()
	assertExist(t, dir, kept)

	conn, err := dbpkg.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	execAll(t, conn, `UPDATE sync_club SET restore_blocked = NULL`)
	conn.Close()
	_ = startApp(t, dbPath, expiryNow.Add(2*preRestoreRetention)).Close()
	assertGone(t, dir, kept)
}
