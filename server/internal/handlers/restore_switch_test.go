package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// assertCollabFree checks that nothing holds the pause of the
// collaboration service any more.
func assertCollabFree(t *testing.T, api *API) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resume, err := api.Collab().Pause(ctx)
	if err != nil {
		t.Fatalf("collaboration service is still paused: %v", err)
	}
	resume()
}

// activeConn returns the open database connection.
func activeConn(api *API) *sql.DB {
	api.dbMu.RLock()
	defer api.dbMu.RUnlock()
	return api.conn
}

// A database switch in the window between the checks of a restore and the
// swap makes the restore give up with RESTORE_DATABASE_SWITCHED: it must
// neither overwrite the previous file nor touch the new one, and config.json
// keeps pointing at the new file (#304).
func TestRestoreRefusesWhenDatabaseWasSwitched(t *testing.T) {
	e := newRestoreEnv(t)
	dir := filepath.Dir(e.dbPath)
	other := filepath.Join(dir, "other.db")
	conn, err := dbpkg.Open(context.Background(), other)
	if err != nil {
		t.Fatal(err)
	}
	insertMarker(t, conn, "other@example.org")
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	var oldBytes, otherBytes []byte
	beforeRestorePause = func() {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v2/settings/set-db-path", nil)
		if !e.api.switchDatabase(rec, req, other, false) {
			t.Errorf("switch in the restore window: %d %s", rec.Code, rec.Body)
		}
		oldBytes = readFile(t, e.dbPath)
		otherBytes = readFile(t, other)
	}
	t.Cleanup(func() { beforeRestorePause = nil })

	status, resp := e.restore(t, zipOf(t, zipEntry{"clubmanager.db", backupDB(t, "restored@example.org")}))
	wantCode(t, status, resp, http.StatusConflict, "RESTORE_DATABASE_SWITCHED")

	if !bytes.Equal(readFile(t, e.dbPath), oldBytes) {
		t.Error("the previous database file was changed")
	}
	if !bytes.Equal(readFile(t, other), otherBytes) {
		t.Error("the new database file was changed")
	}
	if got := e.markers(t); len(got) != 1 || got[0] != "other@example.org" {
		t.Errorf("active database: %v, want the new one", got)
	}
	if got := savedConfig(t, e.api.cfgFilePath).DatabasePath; got != other {
		t.Errorf("config.json holds %q, want %q", got, other)
	}
	if got := e.api.databasePath(); got != other {
		t.Errorf("database path in memory %q, want %q", got, other)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".restore") || strings.Contains(entry.Name(), ".pre-restore-") {
			t.Errorf("file left behind: %s", entry.Name())
		}
	}
	assertCollabFree(t, e.api)
}

// A database switch waits for a running sync (here: the pause held by the
// test, as a sync run holds the service) before it changes anything, and
// goes ahead once the sync is done.
func TestSwitchDatabaseWaitsForSync(t *testing.T) {
	api, router := newPublicTestRouter(t, "$2a$10$configured")
	closeActiveDatabase(t, api)
	token := tokenFor(t, openapi.ADMIN)
	before, beforeConn := api.databasePath(), activeConn(api)
	path := filepath.Join(t.TempDir(), "next.db")

	resume, err := api.Collab().Pause(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		done <- serve(router, http.MethodPost, "/api/v2/settings/set-db-path", `{"dbPath":"`+path+`"}`, token).Code
	}()
	select {
	case code := <-done:
		resume()
		t.Fatalf("switch finished (%d) while a sync was running", code)
	case <-time.After(200 * time.Millisecond):
	}
	if got := api.databasePath(); got != before {
		resume()
		t.Fatalf("database path changed to %q while a sync was running", got)
	}
	if activeConn(api) != beforeConn {
		resume()
		t.Fatal("connection changed while a sync was running")
	}
	resume()
	select {
	case code := <-done:
		if code != http.StatusOK {
			t.Fatalf("switch after the sync: %d, want 200", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the switch never finished")
	}
	if got := savedConfig(t, api.cfgFilePath).DatabasePath; got != path {
		t.Fatalf("config.json holds %q, want %q", got, path)
	}
	assertCollabFree(t, api)
}

// A database switch gives up with 503 DATABASE_SWITCH_SYNC_BUSY when the
// sync stays busy, without changing path, connection or config.json.
func TestSwitchDatabaseGivesUpWhenSyncStaysBusy(t *testing.T) {
	api, router := newPublicTestRouter(t, "$2a$10$configured")
	closeActiveDatabase(t, api)
	token := tokenFor(t, openapi.ADMIN)
	old := switchPauseTimeout
	switchPauseTimeout = 100 * time.Millisecond
	t.Cleanup(func() { switchPauseTimeout = old })
	before, beforeConn := api.databasePath(), activeConn(api)
	path := filepath.Join(t.TempDir(), "next.db")

	resume, err := api.Collab().Pause(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range []struct{ path, body string }{
		{"/api/v2/settings/set-db-path", `{"dbPath":"` + path + `"}`},
		{"/api/v2/settings/database", `{"mode":"sqlite-local","databaseUrl":"` + path + `"}`},
		{"/api/v2/setup/configure-database", `{"mode":"sqlite-local","databaseUrl":"` + path + `"}`},
	} {
		rec := serve(router, http.MethodPost, call.path, call.body, token)
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"DATABASE_SWITCH_SYNC_BUSY"`) {
			resume()
			t.Fatalf("%s while sync is busy: %d %s, want 503 DATABASE_SWITCH_SYNC_BUSY", call.path, rec.Code, rec.Body)
		}
	}
	resume()
	if got := api.databasePath(); got != before {
		t.Errorf("database path changed to %q", got)
	}
	if activeConn(api) != beforeConn {
		t.Error("connection changed")
	}
	if _, err := os.Stat(api.cfgFilePath); !os.IsNotExist(err) {
		t.Errorf("config.json was written: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the new database file was created: %v", err)
	}
	if !api.passwordMu.TryLock() {
		t.Fatal("passwordMu left locked")
	}
	api.passwordMu.Unlock()
	assertCollabFree(t, api)
}

// A switch whose database cannot be opened answers 500 and gives the pause
// of the collaboration service back.
func TestSwitchDatabaseOpenFailureResumesSync(t *testing.T) {
	api, router := newPublicTestRouter(t, "$2a$10$configured")
	closeActiveDatabase(t, api)
	token := tokenFor(t, openapi.ADMIN)
	before := api.databasePath()

	// A regular file as parent directory makes opening the database fail.
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(blocker, "next.db")
	rec := serve(router, http.MethodPost, "/api/v2/settings/set-db-path", `{"dbPath":"`+path+`"}`, token)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("switch to an unopenable database: %d, want 500: %s", rec.Code, rec.Body)
	}
	if got := api.databasePath(); got != before {
		t.Errorf("database path changed to %q", got)
	}
	assertCollabFree(t, api)
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
