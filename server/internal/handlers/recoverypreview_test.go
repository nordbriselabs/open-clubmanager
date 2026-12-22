package handlers

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// The preview and the confirmation over HTTP, on a member and on a new device.
// Neither the kit nor the password gets into a log, an answer or the files of
// the installation.
func TestRecoveryPreviewAndConfirmation(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)

	type client struct {
		dir  string
		call func(path string, body map[string]any) (int, string)
	}
	newClient := func() client {
		api, h := newSessionTestAPI(t)
		dir := t.TempDir()
		api.cfg.DatabasePath = filepath.Join(dir, "club.db")
		api.Collab().WorkFactor = 10
		token := loginToken(t, h, "admin@example.org", "admin-password")
		return client{dir, func(path string, body map[string]any) (int, string) {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			rec := serve(h, http.MethodPost, "/api/v2/collaboration/"+path, string(raw), token)
			return rec.Code, rec.Body.String()
		}}
	}
	member, fresh := newClient(), newClient()
	shared := t.TempDir()
	code, body := member.call("club", map[string]any{"folder": shared, "clubName": "TSV", "person": "Petra", "deviceName": "Laptop", "password": "admin-password"})
	var created openapi.CreateClubResponse
	if err := json.Unmarshal([]byte(body), &created); err != nil || code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}
	kit := created.RecoveryKit
	var secrets []string
	for _, line := range strings.Split(kit, "\n") {
		if key, value, ok := strings.Cut(line, ": "); ok && (key == "root-sign-key" || key == "root-age-key") {
			secrets = append(secrets, value)
		}
	}
	if len(secrets) != 2 {
		t.Fatal("setup: no keys in the kit")
	}
	secrets = append(secrets, "admin-password")

	answers := ""
	preview := func(c client, body map[string]any) openapi.RecoveryPreview {
		t.Helper()
		code, text := c.call("recover/preview", body)
		answers += text
		var p openapi.RecoveryPreview
		if err := json.Unmarshal([]byte(text), &p); err != nil || code != http.StatusOK {
			t.Fatalf("preview: %d %s", code, text)
		}
		return p
	}
	refused := func(c client, path string, body map[string]any, status int, want string) {
		t.Helper()
		code, text := c.call(path, body)
		answers += text
		if code != status || errorCode(t, text) != want {
			t.Errorf("%s: %d %s, want %d %s", path, code, text, status, want)
		}
	}

	own := preview(member, map[string]any{"recoveryKit": kit})
	first := preview(fresh, map[string]any{"recoveryKit": kit, "folder": shared})
	if own.StateId != first.StateId || first.ClubName != "TSV" || first.Version != 1 || first.AclFork != nil ||
		len(first.Devices) != 1 || first.Devices[0].Person != "Petra" || !first.Devices[0].Active {
		t.Errorf("previews %+v and %+v", own, first)
	}
	if first.NonDefaultRoles == nil || len(*first.NonDefaultRoles) != 0 || own.NonDefaultRoles == nil || len(*own.NonDefaultRoles) != 0 {
		t.Errorf("roles %v and %v", own.NonDefaultRoles, first.NonDefaultRoles)
	}
	refused(fresh, "recover/preview", map[string]any{"recoveryKit": "x" + kit[:len(kit)-12], "folder": shared}, http.StatusBadRequest, "BAD_RECOVERY_KIT")
	refused(fresh, "recover/preview", map[string]any{"recoveryKit": kit, "folder": filepath.Join(shared, "gone")}, http.StatusNotFound, "FOLDER_MISSING")

	recover := func(state any) map[string]any {
		out := map[string]any{"recoveryKit": kit, "folder": shared, "person": "Erika", "deviceName": "PC", "password": "admin-password"}
		if state != nil {
			out["confirmedState"] = state
		}
		return out
	}
	// Without a confirmation the recovery works as before; the access list the
	// new device saw is then outdated.
	if code, text := member.call("recover", recover(nil)); code != http.StatusOK {
		t.Fatalf("recover on the member: %d %s", code, text)
	}
	refused(fresh, "recover", recover(first.StateId), http.StatusConflict, "RECOVERY_STATE_CHANGED")
	refused(fresh, "recover", recover(""), http.StatusConflict, "RECOVERY_STATE_CHANGED")
	code, text := fresh.call("recover", recover(preview(fresh, map[string]any{"recoveryKit": kit, "folder": shared}).StateId))
	answers += text
	if code != http.StatusOK || !strings.Contains(text, `"isAdmin":true`) {
		t.Fatalf("recover on the new device: %d %s", code, text)
	}
	if err := os.RemoveAll(created.Path); err != nil {
		t.Fatal(err)
	}
	refused(member, "recover/preview", map[string]any{"recoveryKit": kit}, http.StatusConflict, "STORAGE_MISSING")

	for _, s := range secrets {
		if strings.Contains(logged.String(), s) || strings.Contains(answers, s) {
			t.Error("a secret is in a log or an answer")
		}
		for _, c := range []client{member, fresh} {
			files, err := os.ReadDir(c.dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range files {
				if f.IsDir() {
					continue
				}
				data, err := os.ReadFile(filepath.Join(c.dir, f.Name()))
				if err != nil {
					t.Fatal(err)
				}
				if bytes.Contains(data, []byte(s)) {
					t.Errorf("a secret is in %s", f.Name())
				}
			}
		}
	}
}
