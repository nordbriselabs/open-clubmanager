package handlers

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// assertNoCopy checks that no file of the copy at path exists.
func assertNoCopy(t *testing.T, path string) {
	t.Helper()
	for _, suffix := range dbFileSuffixes {
		if _, err := os.Stat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s left behind: %v", path+suffix, err)
		}
	}
}

func TestCopyCurrentDatabaseRemovesCopyWhenSnapshotFails(t *testing.T) {
	dir := t.TempDir()
	conn, err := dbpkg.Open(context.Background(), filepath.Join(dir, "club.db"))
	if err != nil {
		t.Fatal(err)
	}
	conn.Close() // VACUUM INTO fails after the empty copy was created
	copyPath := filepath.Join(dir, "copy.db")
	if _, err := copyCurrentDatabase(context.Background(), conn, filepath.Join(dir, "club.db"), copyPath); err == nil {
		t.Fatal("copy with a closed connection succeeded")
	}
	assertNoCopy(t, copyPath)
}

func TestCopyCurrentDatabaseRemovesRawCopyWhenCopyFails(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "club.db")
	if err := os.WriteFile(dbPath, []byte("SQLite format 3\x00 and more"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A directory where the journal should be: the main file is copied, then
	// copying the journal fails.
	if err := os.Mkdir(dbPath+"-wal", 0o700); err != nil {
		t.Fatal(err)
	}
	copyPath := filepath.Join(dir, "copy.db")
	if _, err := copyCurrentDatabase(context.Background(), nil, dbPath, copyPath); err == nil {
		t.Fatal("raw copy with an unreadable journal succeeded")
	}
	assertNoCopy(t, copyPath)
}

func TestCopyCurrentDatabaseNeverOverwrites(t *testing.T) {
	e := newRestoreEnv(t)
	copyPath := filepath.Join(filepath.Dir(e.dbPath), "copy.db")
	if err := os.WriteFile(copyPath, []byte("someone else's file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := copyCurrentDatabase(context.Background(), e.api.conn, e.dbPath, copyPath); err == nil {
		t.Fatal("copy over an existing file succeeded")
	}
	if data, err := os.ReadFile(copyPath); err != nil || string(data) != "someone else's file" {
		t.Errorf("existing file changed: %q %v", data, err)
	}
}

func TestCopyCurrentDatabaseRawCopyIsStandalone(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "club.db")
	conn, err := dbpkg.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	insertMarker(t, conn, "in-wal@example.org")
	if info, err := os.Stat(dbPath + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("precondition: no WAL with data: %v", err)
	}

	copyPath := filepath.Join(dir, "copy.db")
	if copied, err := copyCurrentDatabase(context.Background(), nil, dbPath, copyPath); err != nil || !copied {
		t.Fatalf("copied = %v, err = %v", copied, err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Stat(copyPath + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("copy is not standalone, %s exists: %v", suffix, err)
		}
	}
	if info, err := os.Stat(copyPath); err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Errorf("copy permissions: %v %v", info, err)
	}

	// The copy alone, moved elsewhere, still holds the row from the WAL.
	moved := filepath.Join(t.TempDir(), "moved.db")
	if err := os.Rename(copyPath, moved); err != nil {
		t.Fatal(err)
	}
	c, err := sql.Open("sqlite", moved)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if got := markersIn(t, c); !slices.Contains(got, "in-wal@example.org") {
		t.Errorf("copy misses the row from the WAL: %v", got)
	}
}

func TestRestoreDoesNotSpillUploadIntoTempDir(t *testing.T) {
	e := newRestoreEnv(t)
	// Larger than the 32 MiB that ParseMultipartForm keeps in memory; stored
	// uncompressed so the upload itself is that large.
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(backupEntry)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(backupDB(t, "restored@example.org")); err != nil {
		t.Fatal(err)
	}
	pad, err := zw.CreateHeader(&zip.FileHeader{Name: "padding.bin", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pad.Write(make([]byte, 33<<20)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	// Look into the temp directory while the request is still being handled:
	// a spilled multipart file would be removed again at its end.
	var during []os.DirEntry
	old := preRestorePath
	preRestorePath = func(dbPath string, now time.Time) string {
		during, _ = os.ReadDir(tmp)
		return old(dbPath, now)
	}
	t.Cleanup(func() { preRestorePath = old })

	if status, resp := e.restore(t, buf.Bytes()); status != http.StatusOK {
		t.Fatalf("status %d: %s", status, resp.Error)
	}
	if got := e.markers(t); len(got) != 1 || got[0] != "restored@example.org" {
		t.Errorf("active database after restore: %v", got)
	}
	if len(during) != 0 {
		t.Errorf("upload written to the temp directory: %v", during)
	}
	e.assertNoStaging(t)
}

// assertNoStaging checks that no staging file is left next to the database.
func (e *restoreEnv) assertNoStaging(t *testing.T) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(e.dbPath))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".restore-") {
			t.Errorf("staging file left behind: %s", entry.Name())
		}
	}
}

func TestRestoreRejectsRequestWithoutBackupPart(t *testing.T) {
	e := newRestoreEnv(t)

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("other", "value"); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	for name, req := range map[string]*http.Request{
		"no backup part": func() *http.Request {
			r := httptest.NewRequest(http.MethodPost, "/api/v2/system/restore", &body)
			r.Header.Set("Content-Type", mw.FormDataContentType())
			return r
		}(),
		"not multipart": func() *http.Request {
			r := httptest.NewRequest(http.MethodPost, "/api/v2/system/restore", strings.NewReader("{}"))
			r.Header.Set("Content-Type", "application/json")
			return r
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			req.Header.Set("Authorization", "Bearer "+e.token)
			rec := httptest.NewRecorder()
			e.router.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "BACKUP_INVALID") {
				t.Fatalf("status %d body %s", rec.Code, rec.Body)
			}
			e.assertUntouched(t)
		})
	}
}

func TestRestoreRejectsBackupWithTrigger(t *testing.T) {
	e := newRestoreEnv(t)
	path := filepath.Join(t.TempDir(), "trigger.db")
	if err := os.WriteFile(path, backupDB(t, "x@example.org"), 0o600); err != nil {
		t.Fatal(err)
	}
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`CREATE TRIGGER wipe AFTER INSERT ON users BEGIN DELETE FROM users; END`); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	status, resp := e.restore(t, zipOf(t, zipEntry{"clubmanager.db", data}))
	wantCode(t, status, resp, http.StatusBadRequest, "BACKUP_INVALID")
	e.assertUntouched(t)
}

func TestRestoreKeepsFilesOfInterruptedRestore(t *testing.T) {
	e := newRestoreEnv(t)
	aside := e.dbPath + ".restore-old"
	if err := os.WriteFile(aside, []byte("previous database"), 0o600); err != nil {
		t.Fatal(err)
	}

	if status, resp := e.restore(t, zipOf(t, zipEntry{"clubmanager.db", backupDB(t, "restored@example.org")})); status != http.StatusOK {
		t.Fatalf("status %d: %s", status, resp.Error)
	}
	kept, err := filepath.Glob(aside + "-*")
	if err != nil {
		t.Fatal(err)
	}
	if len(kept) != 1 {
		t.Fatalf("leftover not kept: %v", kept)
	}
	if data, err := os.ReadFile(kept[0]); err != nil || string(data) != "previous database" {
		t.Errorf("kept leftover: %q %v", data, err)
	}
	if _, err := os.Stat(aside); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s still there: %v", aside, err)
	}
}

func TestKeepLeftoversWithoutFilesDoesNothing(t *testing.T) {
	dir := t.TempDir()
	if err := keepLeftovers(filepath.Join(dir, "club.db.restore-old"), time.Now()); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("files created: %v", entries)
	}
}

func TestRemoveRestoreStaging(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "club.db")
	removed := []string{
		"club.db.restore-123456", "club.db.restore-123456-journal", "club.db.restore-987",
		"club.db.restore-55", "club.db.restore-55-wal", "club.db.restore-55-shm", "club.db.restore-66-wal",
		"club.db.discarded-restore-20261215-101500.123.tmp", "club.db.discarded-restore-20261215-101500.123.tmp-journal",
	}
	kept := []string{
		"club.db.discarded-restore-20261215-101500.123", "club.db.discarded-restore-20261215-101500.123-wal",
		"club.db.discarded-restore-2026.tmp", "other.db.discarded-restore-20261215-101500.123.tmp",
		"club.pre-migration-v00017-20261215-101500.123.db.tmp",
		"club.db", "club.db-wal", "club.db.restore-old", "club.db.restore-old-wal",
		"club.db.restore-old-20261215-101500.123", "club.pre-restore-20261215-101500.123.db",
		"other.db.restore-123", "club.db.restore-",
	}
	for _, name := range append(slices.Clone(removed), kept...) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "club.db.restore-1dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	kept = append(kept, "club.db.restore-1dir")

	RemoveRestoreStaging(dbPath)

	for _, name := range removed {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s not removed: %v", name, err)
		}
	}
	for _, name := range kept {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s removed: %v", name, err)
		}
	}
}
