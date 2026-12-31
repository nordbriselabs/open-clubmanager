package handlers

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/db/dbtest"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// restoreEnv is an API with an open club database that holds one marker user.
type restoreEnv struct {
	api    *API
	router chi.Router
	dbPath string
	token  string
}

func newRestoreEnv(t *testing.T) *restoreEnv {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "club.db")
	conn, err := dbtest.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	insertMarker(t, conn, "current@example.org")
	t.Setenv("SERVER_CONFIG_FILE", filepath.Join(t.TempDir(), "config.json"))
	api := New(&config.Config{JWTSecret: publicTestSecret, DatabasePath: dbPath}, conn)
	t.Cleanup(func() {
		api.dbMu.Lock()
		if api.conn != nil {
			api.conn.Close()
		}
		api.dbMu.Unlock()
	})
	router := chi.NewRouter()
	router.Post("/api/v2/system/restore", auth.Middleware(publicTestSecret)(http.HandlerFunc(api.RestoreDatabase)).ServeHTTP)
	return &restoreEnv{api: api, router: router, dbPath: dbPath, token: tokenFor(t, openapi.ADMIN)}
}

func insertMarker(t *testing.T, conn *sql.DB, email string) {
	t.Helper()
	if _, err := conn.Exec(`INSERT INTO users (id, email, password) VALUES (?, ?, 'x')`, email, email); err != nil {
		t.Fatal(err)
	}
}

// markers lists the marker users in the active database.
func (e *restoreEnv) markers(t *testing.T) []string {
	t.Helper()
	e.api.dbMu.RLock()
	conn := e.api.conn
	e.api.dbMu.RUnlock()
	if conn == nil {
		t.Fatal("no active database")
	}
	return markersIn(t, conn)
}

func markersIn(t *testing.T, conn *sql.DB) []string {
	t.Helper()
	rows, err := conn.Query(`SELECT email FROM users ORDER BY email`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// backupDB returns a database file like the one BackupDatabase packs.
func backupDB(t *testing.T, marker string) []byte {
	t.Helper()
	dir := t.TempDir()
	conn, err := dbtest.Open(context.Background(), filepath.Join(dir, "src.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	insertMarker(t, conn, marker)
	out := filepath.Join(dir, "snapshot.db")
	if _, err := conn.Exec(`VACUUM INTO ?`, out); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

type zipEntry struct {
	name string
	data []byte
}

func zipOf(t *testing.T, entries ...zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		w, err := zw.Create(e.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(e.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// restoreRequest returns an admin's restore request uploading archive.
func (e *restoreEnv) restoreRequest(t *testing.T, archive []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("backup", "backup.zip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(archive); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v2/system/restore", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+e.token)
	return req
}

func (e *restoreEnv) restore(t *testing.T, archive []byte) (int, openapi.ErrorResponse) {
	t.Helper()
	req := e.restoreRequest(t, archive)
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	var resp openapi.ErrorResponse
	if rec.Code != http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("status %d, body %q: %v", rec.Code, rec.Body, err)
		}
	}
	return rec.Code, resp
}

// preRestoreCopies lists the copies of the previous database next to dbPath.
func (e *restoreEnv) preRestoreCopies(t *testing.T) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(e.dbPath), "club.pre-restore-*.db"))
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

// assertUntouched checks that a failed restore kept the old database active,
// unchanged, and left no staging files behind.
func (e *restoreEnv) assertUntouched(t *testing.T) {
	t.Helper()
	if got := e.markers(t); len(got) != 1 || got[0] != "current@example.org" {
		t.Errorf("active database changed: %v", got)
	}
	entries, err := os.ReadDir(filepath.Dir(e.dbPath))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".restore") {
			t.Errorf("staging file left behind: %s", entry.Name())
		}
	}
}

func wantCode(t *testing.T, status int, resp openapi.ErrorResponse, wantStatus int, code string) {
	t.Helper()
	if status != wantStatus || resp.Code == nil || *resp.Code != code {
		got := "<nil>"
		if resp.Code != nil {
			got = *resp.Code
		}
		t.Fatalf("status %d code %s (%s), want %d %s", status, got, resp.Error, wantStatus, code)
	}
}

func TestRestoreReplacesDatabaseAndKeepsCopy(t *testing.T) {
	e := newRestoreEnv(t)
	status, resp := e.restore(t, zipOf(t, zipEntry{"clubmanager.db", backupDB(t, "restored@example.org")}))
	if status != http.StatusOK {
		t.Fatalf("status %d: %s", status, resp.Error)
	}
	if got := e.markers(t); len(got) != 1 || got[0] != "restored@example.org" {
		t.Errorf("active database after restore: %v", got)
	}

	copies := e.preRestoreCopies(t)
	if len(copies) != 1 {
		t.Fatalf("pre-restore copies: %v", copies)
	}
	conn, err := sql.Open("sqlite", copies[0])
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if got := markersIn(t, conn); len(got) != 1 || got[0] != "current@example.org" {
		t.Errorf("pre-restore copy holds %v", got)
	}
	if info, err := os.Stat(copies[0]); err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Errorf("pre-restore copy permissions: %v %v", info.Mode(), err)
	}
}

func TestRestoreReadsOnlyTheExpectedEntry(t *testing.T) {
	e := newRestoreEnv(t)
	// A path-traversal name ending in .db must neither be written nor read.
	archive := zipOf(t,
		zipEntry{"../../evil.db", backupDB(t, "evil@example.org")},
		zipEntry{"clubmanager.db", backupDB(t, "restored@example.org")},
	)
	if status, resp := e.restore(t, archive); status != http.StatusOK {
		t.Fatalf("status %d: %s", status, resp.Error)
	}
	if got := e.markers(t); len(got) != 1 || got[0] != "restored@example.org" {
		t.Errorf("active database after restore: %v", got)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(e.dbPath), "..", "..", "evil.db")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("traversal entry written: %v", err)
	}
}

func TestRestoreRejectsArchiveWithoutDatabase(t *testing.T) {
	e := newRestoreEnv(t)
	status, resp := e.restore(t, zipOf(t, zipEntry{"other.db", backupDB(t, "x@example.org")}))
	wantCode(t, status, resp, http.StatusBadRequest, "BACKUP_INVALID")
	e.assertUntouched(t)

	status, resp = e.restore(t, []byte("not a zip file"))
	wantCode(t, status, resp, http.StatusBadRequest, "BACKUP_INVALID")
	e.assertUntouched(t)

	data := backupDB(t, "x@example.org")
	status, resp = e.restore(t, zipOf(t, zipEntry{"clubmanager.db", data}, zipEntry{"clubmanager.db", data}))
	wantCode(t, status, resp, http.StatusBadRequest, "BACKUP_INVALID")
	e.assertUntouched(t)
}

func TestRestoreRejectsTooLargeDatabase(t *testing.T) {
	e := newRestoreEnv(t)
	old := maxRestoreBytes
	maxRestoreBytes = 4096
	t.Cleanup(func() { maxRestoreBytes = old })

	// Highly compressible, like a zip bomb: small archive, large content.
	status, resp := e.restore(t, zipOf(t, zipEntry{"clubmanager.db", make([]byte, 1<<20)}))
	wantCode(t, status, resp, http.StatusRequestEntityTooLarge, "BACKUP_TOO_LARGE")
	e.assertUntouched(t)
}

func TestRestoreLimitsUnpackedSizeDespiteHeader(t *testing.T) {
	e := newRestoreEnv(t)
	old := maxRestoreBytes
	maxRestoreBytes = 4096
	t.Cleanup(func() { maxRestoreBytes = old })

	// Claim a small size in the headers; the copy must still stop at the cap.
	archive := zipOf(t, zipEntry{"clubmanager.db", make([]byte, 1<<20)})
	r, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	f := r.File[0]
	var forged bytes.Buffer
	zw := zip.NewWriter(&forged)
	hdr := f.FileHeader
	hdr.UncompressedSize64 = 100
	w, err := zw.CreateRaw(&hdr)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := f.OpenRaw()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(w, raw); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	status, resp := e.restore(t, forged.Bytes())
	if status == http.StatusOK {
		t.Fatal("forged archive accepted")
	}
	if status != http.StatusRequestEntityTooLarge && status != http.StatusBadRequest {
		t.Fatalf("status %d: %s", status, resp.Error)
	}
	e.assertUntouched(t)
}

func TestRestoreRejectsTooLargeUpload(t *testing.T) {
	e := newRestoreEnv(t)
	old := maxUploadBytes
	maxUploadBytes = 4096
	t.Cleanup(func() { maxUploadBytes = old })

	status, resp := e.restore(t, bytes.Repeat([]byte("x"), 8192))
	wantCode(t, status, resp, http.StatusRequestEntityTooLarge, "BACKUP_TOO_LARGE")
	e.assertUntouched(t)
}

func TestRestoreRejectsNonSQLite(t *testing.T) {
	e := newRestoreEnv(t)
	status, resp := e.restore(t, zipOf(t, zipEntry{"clubmanager.db", []byte("just some text, no database")}))
	wantCode(t, status, resp, http.StatusBadRequest, "BACKUP_NOT_SQLITE")
	e.assertUntouched(t)
}

func TestRestoreRejectsDamagedDatabase(t *testing.T) {
	e := newRestoreEnv(t)
	data := backupDB(t, "x@example.org")
	for i := 100; i < len(data) && i < 64*1024; i++ {
		data[i] = 0xA5
	}
	status, resp := e.restore(t, zipOf(t, zipEntry{"clubmanager.db", data}))
	wantCode(t, status, resp, http.StatusBadRequest, "BACKUP_CORRUPT")
	e.assertUntouched(t)
}

func TestRestoreRejectsNewerSchema(t *testing.T) {
	e := newRestoreEnv(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "newer.db")
	if err := os.WriteFile(path, backupDB(t, "x@example.org"), 0o600); err != nil {
		t.Fatal(err)
	}
	latest, err := dbpkg.LatestVersion()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO goose_db_version (version_id, is_applied) VALUES (?, 1)`, latest+1); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	status, resp := e.restore(t, zipOf(t, zipEntry{"clubmanager.db", data}))
	wantCode(t, status, resp, http.StatusBadRequest, "BACKUP_TOO_NEW")
	e.assertUntouched(t)
}

func TestRestoreAbortsWhenCopyFails(t *testing.T) {
	e := newRestoreEnv(t)
	old := preRestorePath
	preRestorePath = func(string, time.Time) string {
		return filepath.Join(t.TempDir(), "missing-dir", "copy.db")
	}
	t.Cleanup(func() { preRestorePath = old })

	status, resp := e.restore(t, zipOf(t, zipEntry{"clubmanager.db", backupDB(t, "restored@example.org")}))
	wantCode(t, status, resp, http.StatusInternalServerError, "RESTORE_COPY_FAILED")
	e.assertUntouched(t)
}

func TestRestoreRollsBackWhenRestoredDatabaseDoesNotOpen(t *testing.T) {
	e := newRestoreEnv(t)
	// A valid SQLite file at schema version 0 that already has a "users"
	// table: the checks pass, but the first migration fails on open.
	path := filepath.Join(t.TempDir(), "conflict.db")
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`CREATE TABLE goose_db_version (id INTEGER PRIMARY KEY AUTOINCREMENT, version_id INTEGER NOT NULL, is_applied INTEGER NOT NULL, tstamp TIMESTAMP DEFAULT (datetime('now')))`,
		`INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, 1)`,
		`CREATE TABLE users (id TEXT)`,
	} {
		if _, err := conn.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	conn.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	status, resp := e.restore(t, zipOf(t, zipEntry{"clubmanager.db", data}))
	wantCode(t, status, resp, http.StatusInternalServerError, "RESTORE_FAILED")
	e.assertUntouched(t)
	if copies := e.preRestoreCopies(t); len(copies) != 1 {
		t.Errorf("pre-restore copy missing after rollback: %v", copies)
	}
	// The old database keeps working for writes after the rollback.
	insertMarker(t, e.api.conn, "after@example.org")
}

func TestRestoreWithoutOpenDatabaseCopiesFile(t *testing.T) {
	e := newRestoreEnv(t)
	// Simulate a start where the database could not be opened.
	e.api.dbMu.Lock()
	e.api.conn.Close()
	e.api.conn, e.api.st = nil, nil
	e.api.dbMu.Unlock()

	status, resp := e.restore(t, zipOf(t, zipEntry{"clubmanager.db", backupDB(t, "restored@example.org")}))
	if status != http.StatusOK {
		t.Fatalf("status %d: %s", status, resp.Error)
	}
	if got := e.markers(t); len(got) != 1 || got[0] != "restored@example.org" {
		t.Errorf("active database after restore: %v", got)
	}
	copies := e.preRestoreCopies(t)
	if len(copies) != 1 {
		t.Fatalf("pre-restore copies: %v", copies)
	}
	conn, err := sql.Open("sqlite", copies[0])
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if got := markersIn(t, conn); len(got) != 1 || got[0] != "current@example.org" {
		t.Errorf("pre-restore copy holds %v", got)
	}
}
