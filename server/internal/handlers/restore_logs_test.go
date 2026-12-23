package handlers

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// assertNoDirInLog fails if the log names the directory dir, in either slash
// form: log lines may be passed on with a support request, and a user's home
// directory usually holds their name.
func assertNoDirInLog(t *testing.T, logs, dir string) {
	t.Helper()
	if logs == "" {
		t.Fatal("nothing was logged")
	}
	for _, d := range []string{dir, filepath.ToSlash(dir)} {
		if strings.Contains(logs, d) {
			t.Errorf("log names the directory %s:\n%s", d, logs)
		}
	}
}

func TestRestoreLogsNoDirectory(t *testing.T) {
	e := newRestoreEnv(t)
	dir := filepath.Dir(e.dbPath)
	// Leftovers of an interrupted restore are kept under a new name and
	// logged by keepLeftovers.
	if err := os.WriteFile(e.dbPath+".restore-old", []byte("previous database"), 0o600); err != nil {
		t.Fatal(err)
	}
	logs := captureLog(t)

	if status, resp := e.restore(t, zipOf(t, zipEntry{"clubmanager.db", backupDB(t, "restored@example.org")})); status != http.StatusOK {
		t.Fatalf("status %d: %s", status, resp.Error)
	}
	copies := e.preRestoreCopies(t)
	if len(copies) != 1 || !strings.Contains(logs.String(), "previous database kept as "+filepath.Base(copies[0])) {
		t.Errorf("copies %v, log does not name the copy: %s", copies, logs)
	}
	if !strings.Contains(logs.String(), "club.db.restore-old") {
		t.Errorf("log does not name the kept leftovers: %s", logs)
	}
	assertNoDirInLog(t, logs.String(), dir)
}

func TestRecoverInterruptedRestoreLogsNoDirectory(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "club.db")
	writeFiles(t, map[string]string{
		dbPath + ".restore-old":     "previous",
		dbPath + ".restore-old-wal": "previous wal",
		dbPath + "-wal":             "restored wal",
		dbPath + ".restore-12345":   "staging",
	})
	logs := captureLog(t)

	RemoveRestoreStaging(dbPath)
	if err := RecoverInterruptedRestore(dbPath, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"club.db.restore-12345", "club.db-wal", "club.db.restore-old"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log does not name %s: %s", want, logs)
		}
	}
	assertNoDirInLog(t, logs.String(), dir)
}

func TestRecoverJournalAfterRollbackLogsNoDirectory(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "club.db")
	writeFiles(t, map[string]string{
		dbPath:                      "previous",
		dbPath + ".restore-old-wal": "previous wal",
	})
	setModTime(t, dbPath, time.Now().Add(-time.Hour))
	logs := captureLog(t)

	if err := RecoverInterruptedRestore(dbPath, time.Now()); err != nil {
		t.Fatal(err)
	}
	assertNoDirInLog(t, logs.String(), dir)
}

func TestConsolidateCopyLogsNoDirectory(t *testing.T) {
	dir := t.TempDir()
	// A directory where the copy should be cannot be opened as a database.
	copyPath := filepath.Join(dir, "copy.db")
	if err := os.Mkdir(copyPath, 0o700); err != nil {
		t.Fatal(err)
	}
	logs := captureLog(t)

	consolidateCopy(t.Context(), copyPath)
	assertNoDirInLog(t, logs.String(), dir)
}

func TestLogSyncDirLogsNoDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	logs := captureLog(t)

	logSyncDir(dir)
	if runtime.GOOS == "windows" {
		// Windows cannot sync directories, so nothing is opened or logged.
		if logs.Len() != 0 {
			t.Errorf("unexpected log: %s", logs)
		}
		return
	}
	assertNoDirInLog(t, logs.String(), filepath.Dir(dir))
}
