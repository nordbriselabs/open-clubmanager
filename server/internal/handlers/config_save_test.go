package handlers

import (
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/atomicfile"
)

// TestSetupDirSyncFailureStillSucceeds: when only the directory sync after
// the config file rename fails, the config is written, so the handler must
// not answer 500.
func TestSetupDirSyncFailureStillSucceeds(t *testing.T) {
	api, router := newPublicTestRouter(t, "")
	t.Cleanup(atomicfile.SetDirSyncForTest(func(string) error { return errors.New("injected dir sync failure") }))

	admin := `{"email":"admin@example.org","password":"first-password"}`
	if rec := serve(router, http.MethodPost, "/api/v2/setup/initialize", admin, ""); rec.Code != http.StatusCreated {
		t.Fatalf("initialize: status %d, want 201: %s", rec.Code, rec.Body)
	}
	data, err := os.ReadFile(api.cfgFilePath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if !strings.Contains(string(data), "admin@example.org") {
		t.Fatalf("config file lacks the admin: %s", data)
	}
}
