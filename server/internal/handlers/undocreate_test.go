package handlers

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// Creating, undoing and confirming a club over HTTP (docs/sync-protocol.md §17.1):
// an unconfirmed club has its own mode and code, after undoing it the same request
// works, and once confirmed it is in use.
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
	undo := func(acceptUnchecked bool) (int, string) {
		return call(http.MethodPost, "club/undo", map[string]any{"acceptUncheckedFolder": acceptUnchecked})
	}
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

	if code, body := undo(true); code != http.StatusConflict || errorCode(t, body) != "NO_CLUB" {
		t.Errorf("undo without a club: %d %s", code, body)
	}
	// The answer with the recovery kit is lost.
	if code, body := create(); code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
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
	folder := *status().StoragePath
	if err := os.Rename(folder, folder+" moved"); err != nil {
		t.Fatal(err)
	}
	if code, body := undo(false); code != http.StatusConflict || errorCode(t, body) != "UNFINISHED_FOLDER_UNCHECKED" {
		t.Errorf("undo with the folder gone: %d %s", code, body)
	}
	if err := os.Rename(folder+" moved", folder); err != nil {
		t.Fatal(err)
	}
	request := filepath.Join(folder, filepath.FromSlash(layout.RequestPath(strings.Repeat("a", 26))))
	if err := os.MkdirAll(filepath.Dir(request), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(request, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, body := undo(true); code != http.StatusConflict || errorCode(t, body) != "UNFINISHED_CLUB_IN_USE" {
		t.Errorf("undo of a club of another device: %d %s", code, body)
	}
	if err := os.Remove(request); err != nil {
		t.Fatal(err)
	}
	if code, body := undo(false); code != http.StatusNoContent {
		t.Fatalf("undo: %d %s", code, body)
	}
	if st := status(); st.Mode != openapi.CollaborationStatusModeLocal {
		t.Fatalf("status %+v", st)
	}
	code, body := call(http.MethodPost, "folders/check", map[string]any{"path": shared})
	var info openapi.FolderInfo
	if err := json.Unmarshal([]byte(body), &info); err != nil || code != http.StatusOK || len(info.ClubsInside) != 1 || !info.ClubsInside[0].LeftBehind {
		t.Errorf("folder: %d %s", code, body)
	}
	code, body = create()
	var made openapi.CreateClubResponse
	if err := json.Unmarshal([]byte(body), &made); err != nil || code != http.StatusCreated || made.ClubId == "" {
		t.Fatalf("again: %d %s", code, body)
	}
	confirm := func(clubID string) (int, string) {
		return call(http.MethodPost, "club/confirm", map[string]any{"clubId": clubID})
	}
	if code, body := confirm("another"); code != http.StatusConflict || errorCode(t, body) != "OTHER_CREATION" {
		t.Errorf("confirm another club: %d %s", code, body)
	}
	if rec := serve(h, http.MethodPost, "/api/v2/collaboration/club/confirm", `{"clubId":"`+made.ClubId+`"}`, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("confirm without a login: %d", rec.Code)
	}
	if st := status(); st.Mode != openapi.CollaborationStatusModeCreating {
		t.Fatalf("status %+v", st)
	}
	for range 2 {
		if code, body := confirm(made.ClubId); code != http.StatusNoContent {
			t.Fatalf("confirm: %d %s", code, body)
		}
	}
	if st := status(); st.Mode != openapi.CollaborationStatusModeMember || !st.IsAdmin {
		t.Fatalf("status %+v", st)
	}
	if code, body := undo(true); code != http.StatusConflict || errorCode(t, body) != "ALREADY_IN_CLUB" {
		t.Errorf("undo of a club in use: %d %s", code, body)
	}
}
