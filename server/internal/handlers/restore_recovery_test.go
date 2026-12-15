package handlers

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// captureLog collects the standard logger's output for the rest of the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })
	return &buf
}

func TestCopyCurrentDatabaseReportsNoCopyWithoutDatabase(t *testing.T) {
	dir := t.TempDir()
	copyPath := filepath.Join(dir, "copy.db")
	copied, err := copyCurrentDatabase(context.Background(), nil, filepath.Join(dir, "club.db"), copyPath)
	if err != nil || copied {
		t.Fatalf("copied = %v, err = %v; want false, nil", copied, err)
	}
	assertNoCopy(t, copyPath)
}

func TestRestoreWithoutPreviousDatabaseLogsNoCopy(t *testing.T) {
	e := newRestoreEnv(t)
	// The database failed to open at start and its file is gone.
	e.api.dbMu.Lock()
	e.api.conn.Close()
	e.api.conn, e.api.st = nil, nil
	e.api.dbMu.Unlock()
	removeDBFiles(e.dbPath)
	logs := captureLog(t)

	if status, resp := e.restore(t, zipOf(t, zipEntry{"clubmanager.db", backupDB(t, "restored@example.org")})); status != http.StatusOK {
		t.Fatalf("status %d: %s", status, resp.Error)
	}
	if got := e.markers(t); len(got) != 1 || got[0] != "restored@example.org" {
		t.Errorf("active database after restore: %v", got)
	}
	if copies := e.preRestoreCopies(t); len(copies) != 0 {
		t.Errorf("copies: %v", copies)
	}
	if strings.Contains(logs.String(), "previous database kept at") {
		t.Errorf("log claims a copy that was not made: %s", logs)
	}
	if !strings.Contains(logs.String(), "no previous database to keep") {
		t.Errorf("log does not say that no copy was made: %s", logs)
	}
}

func TestRestoreWithPreviousDatabaseLogsCopy(t *testing.T) {
	e := newRestoreEnv(t)
	logs := captureLog(t)
	if status, resp := e.restore(t, zipOf(t, zipEntry{"clubmanager.db", backupDB(t, "restored@example.org")})); status != http.StatusOK {
		t.Fatalf("status %d: %s", status, resp.Error)
	}
	copies := e.preRestoreCopies(t)
	if len(copies) != 1 || !strings.Contains(logs.String(), "previous database kept at "+copies[0]) {
		t.Errorf("copies %v, log: %s", copies, logs)
	}
}

// interruptedRestore leaves the state of a restore that stopped right after
// moving the current database aside: a real database at dbPath.restore-old
// and nothing at dbPath.
func interruptedRestore(t *testing.T) string {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "club.db")
	conn, err := dbpkg.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	insertMarker(t, conn, "previous@example.org")
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := moveDBFiles(dbPath, dbPath+".restore-old"); err != nil {
		t.Fatal(err)
	}
	return dbPath
}

func TestRecoverInterruptedRestoreMovesDatabaseBack(t *testing.T) {
	dbPath := interruptedRestore(t)
	if err := RecoverInterruptedRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range dbFileSuffixes {
		if _, err := os.Stat(dbPath + ".restore-old" + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still there: %v", dbPath+".restore-old"+suffix, err)
		}
	}
	conn, err := dbpkg.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if got := markersIn(t, conn); len(got) != 1 || got[0] != "previous@example.org" {
		t.Errorf("recovered database: %v", got)
	}
}

func TestRecoverInterruptedRestoreMovesBackWhenOnlyMainFileWasMoved(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "club.db")
	if err := os.WriteFile(dbPath+".restore-old", []byte("main"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbPath+"-wal", []byte("wal"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RecoverInterruptedRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{dbPath: "main", dbPath + "-wal": "wal"} {
		if data, err := os.ReadFile(name); err != nil || string(data) != want {
			t.Errorf("%s = %q (%v), want %q", name, data, err, want)
		}
	}
}

func TestRecoverInterruptedRestoreKeepsExistingDatabase(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "club.db")
	for name, data := range map[string]string{dbPath: "restored", dbPath + ".restore-old": "previous"} {
		if err := os.WriteFile(name, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := RecoverInterruptedRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{dbPath: "restored", dbPath + ".restore-old": "previous"} {
		if data, err := os.ReadFile(name); err != nil || string(data) != want {
			t.Errorf("%s = %q (%v), want %q", name, data, err, want)
		}
	}
}

func TestRecoverInterruptedRestoreWithoutLeftoversDoesNothing(t *testing.T) {
	dir := t.TempDir()
	if err := RecoverInterruptedRestore(filepath.Join(dir, "club.db")); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("files created: %v", entries)
	}
}

func TestRecoverInterruptedRestoreNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "club.db")
	files := map[string]string{
		dbPath + ".restore-old":     "previous",
		dbPath + ".restore-old-wal": "previous wal",
		dbPath + "-wal":             "other wal",
	}
	for name, data := range files {
		if err := os.WriteFile(name, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := RecoverInterruptedRestore(dbPath); err == nil {
		t.Fatal("recovery over an existing journal succeeded")
	}
	for name, want := range files {
		if data, err := os.ReadFile(name); err != nil || string(data) != want {
			t.Errorf("%s = %q (%v), want %q", name, data, err, want)
		}
	}
	if _, err := os.Stat(dbPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("main file moved although recovery was refused: %v", err)
	}
}
