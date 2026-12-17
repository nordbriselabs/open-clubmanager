package handlers

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// appPrefs reads all app preferences through the API.
func appPrefs(t *testing.T, router http.Handler, token string) map[string]any {
	t.Helper()
	rec := serve(router, http.MethodGet, "/api/v2/preferences/app", "", token)
	if rec.Code != http.StatusOK {
		t.Fatalf("get app preferences: %d %s", rec.Code, rec.Body)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func savedConfig(t *testing.T, path string) config.Config {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cfg config.Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// TestPrintClubNameSaveAndRead checks that the club name for printouts is
// stored trimmed in the local config file and read back from there.
func TestPrintClubNameSaveAndRead(t *testing.T) {
	api, router := newPublicTestRouter(t, "$2a$10$configured")
	token := tokenFor(t, openapi.SECRETARY)

	rec := serve(router, http.MethodPut, "/api/v2/preferences/app/printClubName", `{"value":"  TV Musterstadt e.V. "}`, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if got := appPrefs(t, router, token)[PrintClubNameKey]; got != "TV Musterstadt e.V." {
		t.Fatalf("read back %q", got)
	}
	if got := api.printClubName(); got != "TV Musterstadt e.V." {
		t.Fatalf("printClubName() = %q", got)
	}
	if got := savedConfig(t, api.cfgFilePath).AppPreferences[PrintClubNameKey]; got != "TV Musterstadt e.V." {
		t.Fatalf("config file holds %q", got)
	}

	// Clearing the field stores an empty name: no header any more.
	if rec := serve(router, http.MethodPut, "/api/v2/preferences/app/printClubName", `{"value":""}`, token); rec.Code != http.StatusOK {
		t.Fatalf("clear: %d %s", rec.Code, rec.Body)
	}
	if got := api.printClubName(); got != "" {
		t.Fatalf("after clearing: %q", got)
	}
}

// TestPrintClubNameRejectsBadValues checks the validation and the roles:
// nothing invalid reaches the config file or the PDFs.
func TestPrintClubNameRejectsBadValues(t *testing.T) {
	api, router := newPublicTestRouter(t, "$2a$10$configured")
	admin := tokenFor(t, openapi.ADMIN)
	if rec := serve(router, http.MethodPut, "/api/v2/preferences/app/printClubName", `{"value":"Verein"}`, admin); rec.Code != http.StatusOK {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}

	for name, body := range map[string]string{
		"too long":     `{"value":"` + strings.Repeat("x", maxPrintClubNameLen+1) + `"}`,
		"not a string": `{"value":42}`,
		"line break":   `{"value":"Verein\nZeile"}`,
		"null":         `{"value":null}`,
	} {
		if rec := serve(router, http.MethodPut, "/api/v2/preferences/app/printClubName", body, admin); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", name, rec.Code)
		}
	}
	for _, role := range []openapi.AppRole{openapi.TRAINER, openapi.READONLY} {
		rec := serve(router, http.MethodPut, "/api/v2/preferences/app/printClubName", `{"value":"Fremd"}`, tokenFor(t, role))
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: %d, want 403", role, rec.Code)
		}
	}
	if got := api.printClubName(); got != "Verein" {
		t.Fatalf("name changed to %q", got)
	}
	// A name of exactly the maximum length is fine.
	ok := strings.Repeat("ä", maxPrintClubNameLen)
	if rec := serve(router, http.MethodPut, "/api/v2/preferences/app/printClubName", `{"value":"`+ok+`"}`, admin); rec.Code != http.StatusOK {
		t.Fatalf("maximum length: %d %s", rec.Code, rec.Body)
	}
}

// TestAppPreferenceSaveFailureKeepsOldValue checks that a preference that
// cannot be written to the config file is reported and not kept in memory,
// so the app does not print a name that is gone after a restart.
func TestAppPreferenceSaveFailureKeepsOldValue(t *testing.T) {
	api, router := newPublicTestRouter(t, "$2a$10$configured")
	token := tokenFor(t, openapi.ADMIN)
	if rec := serve(router, http.MethodPut, "/api/v2/preferences/app/printClubName", `{"value":"Alt"}`, token); rec.Code != http.StatusOK {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}

	// A regular file as parent directory makes saving the config fail.
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	api.cfgFilePath = filepath.Join(blocker, "config.json")

	if rec := serve(router, http.MethodPut, "/api/v2/preferences/app/printClubName", `{"value":"Neu"}`, token); rec.Code != http.StatusInternalServerError {
		t.Fatalf("save to a broken path: %d, want 500", rec.Code)
	}
	if got := appPrefs(t, router, token)[PrintClubNameKey]; got != "Alt" {
		t.Fatalf("value after failed save: %q, want the old one", got)
	}
}

// TestPrintClubNameIgnoresOddStoredValues: a hand-edited config file with a
// non-string value must not break the reports.
func TestPrintClubNameIgnoresOddStoredValues(t *testing.T) {
	api, _ := newPublicTestRouter(t, "$2a$10$configured")
	api.cfg.AppPreferences = map[string]any{PrintClubNameKey: 42.0}
	if got := api.printClubName(); got != "" {
		t.Fatalf("printClubName() = %q", got)
	}
	api.cfg.AppPreferences = map[string]any{PrintClubNameKey: "  Verein  "}
	if got := api.printClubName(); got != "Verein" {
		t.Fatalf("printClubName() = %q", got)
	}
}
