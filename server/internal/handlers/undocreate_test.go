package handlers

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// An interrupted creation of a club over HTTP (docs/sync-protocol.md §17.1): it
// has its own mode and code, and after undoing it the same request works.
func TestInterruptedCreation(t *testing.T) {
	api, h := newSessionTestAPI(t)
	api.cfg.DatabasePath = filepath.Join(t.TempDir(), "club.db")
	api.Collab().WorkFactor = 10
	token := loginToken(t, h, "admin@example.org", "admin-password")
	call := func(method, path string, body map[string]any) (int, string) {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rec := serve(h, method, "/api/v2/collaboration/"+path, string(raw), token)
		return rec.Code, rec.Body.String()
	}
	shared := t.TempDir()
	create := func() (int, string) {
		return call(http.MethodPost, "club", map[string]any{"folder": shared, "clubName": "TSV", "person": "Erika", "deviceName": "PC", "password": "admin-password"})
	}
	status := func() openapi.CollaborationStatus {
		t.Helper()
		code, body := call(http.MethodGet, "status", nil)
		var st openapi.CollaborationStatus
		if err := json.Unmarshal([]byte(body), &st); err != nil || code != http.StatusOK || !st.Mode.Valid() {
			t.Fatalf("status: %d %s", code, body)
		}
		return st
	}

	if code, body := call(http.MethodPost, "club/undo", nil); code != http.StatusConflict || errorCode(t, body) != "NO_CLUB" {
		t.Errorf("undo without a club: %d %s", code, body)
	}
	if _, err := api.conn.Exec(`CREATE TRIGGER stop_here BEFORE UPDATE OF transport ON sync_club BEGIN SELECT RAISE(ABORT, 'stopped'); END`); err != nil {
		t.Fatal(err)
	}
	if code, body := create(); code != http.StatusInternalServerError {
		t.Fatalf("interrupted: %d %s", code, body)
	}
	if _, err := api.conn.Exec(`DROP TRIGGER stop_here`); err != nil {
		t.Fatal(err)
	}
	if st := status(); st.Mode != openapi.CollaborationStatusModeCreating || st.StorageError != nil || st.StoragePath == nil || filepath.Dir(*st.StoragePath) != shared {
		t.Fatalf("status %+v", st)
	}
	if code, body := create(); code != http.StatusConflict || errorCode(t, body) != "CREATION_PENDING" {
		t.Errorf("create: %d %s", code, body)
	}
	if rec := serve(h, http.MethodPost, "/api/v2/collaboration/club/undo", "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("undo without a login: %d", rec.Code)
	}
	if code, body := call(http.MethodPost, "club/undo", nil); code != http.StatusNoContent {
		t.Fatalf("undo: %d %s", code, body)
	}
	if st := status(); st.Mode != openapi.CollaborationStatusModeLocal {
		t.Fatalf("status %+v", st)
	}
	if code, body := create(); code != http.StatusCreated {
		t.Fatalf("again: %d %s", code, body)
	}
	if code, body := call(http.MethodPost, "club/undo", nil); code != http.StatusConflict || errorCode(t, body) != "ALREADY_IN_CLUB" {
		t.Errorf("undo of a club in use: %d %s", code, body)
	}
}
