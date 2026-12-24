package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// signChange writes the version after version 1 of the club in dir, signed with
// the key of the recovery kit.
func signChange(t *testing.T, dir, kitText string, fn func(next *acl.ACL)) {
	t.Helper()
	read := func(p string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	g, err := acl.ParseGenesis(read(layout.Genesis), read(layout.GenesisSig))
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(dir, "acl", "00000001-*.json"))
	if err != nil || len(files) != 1 {
		t.Fatalf("version 1: %v, %v", files, err)
	}
	path := layout.ACLDir + filepath.Base(files[0])
	first, err := acl.Verify(g, nil, read(path), read(layout.SigPath(path)))
	if err != nil {
		t.Fatal(err)
	}
	kit, err := identity.ParseRecoveryKit(kitText)
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Wipe()
	next := first.Next(acl.AuthorRoot, hlc.Timestamp{MS: 1 << 40})
	fn(next)
	raw, sig, err := acl.Sign(next, kit.Root.Sign)
	if err != nil {
		t.Fatal(err)
	}
	v, err := acl.Verify(g, first, raw, sig)
	if err != nil {
		t.Fatal(err)
	}
	for p, b := range map[string][]byte{layout.SigPath(v.Path()): sig, v.Path(): raw} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(p)), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// The reset of the roles over HTTP: only when asked for and confirmed, with a
// role for every device that needs one, and with the losses in the answer.
func TestRecoverWithRoleReset(t *testing.T) {
	api, h := newSessionTestAPI(t)
	api.cfg.DatabasePath = filepath.Join(t.TempDir(), "club.db")
	api.Collab().WorkFactor = 10
	token := loginToken(t, h, "admin@example.org", "admin-password")
	call := func(path string, body map[string]any) (int, string) {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rec := serve(h, http.MethodPost, "/api/v2/collaboration/"+path, string(raw), token)
		return rec.Code, rec.Body.String()
	}
	code, body := call("club", map[string]any{"folder": t.TempDir(), "clubName": "TSV", "person": "Petra", "deviceName": "Laptop", "password": "admin-password"})
	var created openapi.CreateClubResponse
	if err := json.Unmarshal([]byte(body), &created); err != nil || code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}
	if code, body := call("club/confirm", map[string]any{"clubId": created.ClubId}); code != http.StatusNoContent {
		t.Fatalf("confirm: %d %s", code, body)
	}
	keys, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	other := identity.DeviceID(keys.SignPub())
	signChange(t, created.Path, created.RecoveryKit, func(next *acl.ACL) {
		next.Roles["guest"] = acl.Role{db.ScopeMembersCore: acl.Read, db.ScopeInventory: acl.ReadWrite}
		next.Devices = append(next.Devices, acl.Device{
			DeviceID: other, SignPub: keys.SignPubB64(), AgeRecipient: keys.AgeRecipient(),
			Person: "Max", DeviceName: "PC", Role: "guest", Status: acl.StatusActive, AddedIn: next.Version,
		})
	})
	state := func() (string, int) {
		t.Helper()
		code, text := call("recover/preview", map[string]any{"recoveryKit": created.RecoveryKit})
		var p openapi.RecoveryPreview
		if err := json.Unmarshal([]byte(text), &p); err != nil || code != http.StatusOK || p.NonDefaultRoles == nil {
			t.Fatalf("preview: %d %s", code, text)
		}
		return p.StateId, len(*p.NonDefaultRoles)
	}
	recover := func(state string, reset any) (int, string) {
		t.Helper()
		body := map[string]any{"recoveryKit": created.RecoveryKit, "person": "", "deviceName": "", "password": "admin-password"}
		if state != "" {
			body["confirmedState"] = state
		}
		if reset != nil {
			body["resetRoles"] = reset
		}
		return call("recover", body)
	}
	assign := func(roles map[string]string) any { return map[string]any{"deviceRoles": roles} }

	confirmed, _ := state()
	for _, tc := range []struct {
		state  string
		reset  any
		status int
		want   string
	}{
		{"", assign(map[string]string{other: acl.RoleCoach}), http.StatusBadRequest, "RESET_UNCONFIRMED"},
		{"old", assign(map[string]string{other: acl.RoleCoach}), http.StatusConflict, "RECOVERY_STATE_CHANGED"},
		{confirmed, map[string]any{}, http.StatusConflict, "ROLES_NEEDED"},
		{confirmed, assign(map[string]string{other: "guest"}), http.StatusBadRequest, "UNKNOWN_ROLE"},
		{confirmed, assign(map[string]string{other: acl.RoleCoach, "gone": acl.RoleCoach}), http.StatusNotFound, "UNKNOWN_DEVICE"},
	} {
		code, text := recover(tc.state, tc.reset)
		if code != tc.status || errorCode(t, text) != tc.want || strings.Contains(text, "writeLosses") {
			t.Errorf("%d %s, want %d %s", code, text, tc.status, tc.want)
		}
		if tc.want != "ROLES_NEEDED" {
			continue
		}
		var e openapi.ErrorResponse
		if err := json.Unmarshal([]byte(text), &e); err != nil || e.DevicesWithoutRole == nil || len(*e.DevicesWithoutRole) != 1 {
			t.Fatalf("devices: %s", text)
		}
		if d := (*e.DevicesWithoutRole)[0]; d.DeviceId != other || d.Person != "Max" || d.Role != "guest" || !d.Active || d.Me {
			t.Errorf("device %+v", d)
		}
	}
	if now, _ := state(); now != confirmed {
		t.Fatal("a refused request changed the access list")
	}

	if code, text := recover(confirmed, nil); code != http.StatusOK || strings.Contains(text, "writeLosses") {
		t.Fatalf("without a reset: %d %s", code, text)
	}
	confirmed, differ := state()
	if differ != 1 {
		t.Fatalf("the recovery alone changed the roles: %d differ", differ)
	}
	var st openapi.CollaborationStatus
	code, text := recover(confirmed, assign(map[string]string{other: acl.RoleCoach}))
	if err := json.Unmarshal([]byte(text), &st); err != nil || code != http.StatusOK || !st.IsAdmin || st.WriteLosses == nil || len(*st.WriteLosses) != 1 {
		t.Fatalf("reset: %d %s", code, text)
	}
	if l := (*st.WriteLosses)[0]; l.DeviceId != other || l.Person != "Max" || l.Role != acl.RoleCoach || len(l.Scopes) != 1 || l.Scopes[0] != string(db.ScopeInventory) {
		t.Errorf("loss %+v", l)
	}
	if confirmed, differ = state(); differ != 0 {
		t.Errorf("%d roles still differ", differ)
	}
	// The device is named until it is removed: it can still use the old version.
	if code, text := recover(confirmed, map[string]any{}); code != http.StatusOK || !strings.Contains(text, `"writeLosses":[{"deviceId":"`+other) {
		t.Errorf("second reset: %d %s", code, text)
	}
	if text, err := json.Marshal(openapi.CollaborationStatus{WriteLosses: writeLosses(nil)}); err != nil || !strings.Contains(string(text), `"writeLosses":[]`) {
		t.Errorf("without a loss: %s, %v", text, err)
	}
}

// An error after the reset still names the devices that lost rights.
func TestErrorAfterRoleResetNamesLosses(t *testing.T) {
	losses := []club.WriteLoss{{Device: acl.Device{DeviceID: "dev", Person: "Max", Role: acl.RoleCoach}, Scopes: []db.Scope{db.ScopeFinance}}}
	for _, err := range []error{club.ErrFolderUnreadable, errors.New("disk full")} {
		rec := httptest.NewRecorder()
		recoverError(rec, err, losses)
		if want := `"writeLosses":[{"deviceId":"dev","person":"Max","role":"coach","scopes":["finance"]}]`; rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%v: %d %s", err, rec.Code, rec.Body)
		}
	}
}
