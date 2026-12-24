package handlers

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// An interrupted recovery over HTTP (docs/sync-protocol.md §17.5): it has its
// own mode and code, and the same request finishes it.
func TestInterruptedRecovery(t *testing.T) {
	type client func(method, path string, body map[string]any) (int, string)
	device := func() (*API, client) {
		api, h := newSessionTestAPI(t)
		api.cfg.DatabasePath = filepath.Join(t.TempDir(), "club.db")
		api.Collab().WorkFactor = 10
		token := loginToken(t, h, "admin@example.org", "admin-password")
		return api, func(method, path string, body map[string]any) (int, string) {
			t.Helper()
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			rec := serve(h, method, "/api/v2/collaboration/"+path, string(raw), token)
			return rec.Code, rec.Body.String()
		}
	}
	create := func(call client) openapi.CreateClubResponse {
		t.Helper()
		code, body := call(http.MethodPost, "club", map[string]any{"folder": t.TempDir(), "clubName": "TSV", "person": "Petra", "deviceName": "Laptop", "password": "admin-password"})
		var out openapi.CreateClubResponse
		if err := json.Unmarshal([]byte(body), &out); err != nil || code != http.StatusCreated {
			t.Fatalf("create: %d %s", code, body)
		}
		if code, body := call(http.MethodPost, "club/confirm", map[string]any{"clubId": out.ClubId}); code != http.StatusNoContent {
			t.Fatalf("confirm: %d %s", code, body)
		}
		return out
	}
	_, first := device()
	_, second := device()
	made, other := create(first), create(second)
	api, call := device()
	mode := func() openapi.CollaborationStatus {
		t.Helper()
		code, body := call(http.MethodGet, "status", nil)
		var st openapi.CollaborationStatus
		if err := json.Unmarshal([]byte(body), &st); err != nil || code != http.StatusOK || !st.Mode.Valid() {
			t.Fatalf("status: %d %s", code, body)
		}
		return st
	}
	recoverIn := func(club openapi.CreateClubResponse) (int, string) {
		return call(http.MethodPost, "recover", map[string]any{"folder": club.Path, "recoveryKit": club.RecoveryKit, "person": "Erika", "deviceName": "PC", "password": "admin-password"})
	}

	if _, err := api.conn.Exec(`CREATE TRIGGER stop_here BEFORE UPDATE OF transport ON sync_club BEGIN SELECT RAISE(ABORT, 'stopped'); END`); err != nil {
		t.Fatal(err)
	}
	if code, body := recoverIn(made); code != http.StatusInternalServerError {
		t.Fatalf("interrupted: %d %s", code, body)
	}
	if _, err := api.conn.Exec(`DROP TRIGGER stop_here`); err != nil {
		t.Fatal(err)
	}
	if st := mode(); st.Mode != openapi.CollaborationStatusModeRecovering || st.StorageError != nil && *st.StorageError {
		t.Fatalf("status %+v", st)
	}
	if code, body := call(http.MethodPost, "club", map[string]any{"folder": t.TempDir(), "clubName": "TSV 2", "person": "Erika", "deviceName": "PC", "password": "admin-password"}); code != http.StatusConflict || errorCode(t, body) != "RECOVERY_PENDING" {
		t.Errorf("create: %d %s", code, body)
	}
	if code, body := recoverIn(other); code != http.StatusConflict || errorCode(t, body) != "RECOVERY_OTHER_CLUB" {
		t.Errorf("another club: %d %s", code, body)
	}
	if code, body := recoverIn(made); code != http.StatusOK {
		t.Fatalf("again: %d %s", code, body)
	}
	if st := mode(); st.Mode != openapi.CollaborationStatusModeMember || !st.IsAdmin {
		t.Fatalf("status %+v", st)
	}
}
