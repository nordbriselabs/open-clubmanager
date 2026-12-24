package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club/clubtest"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The list of devices names what a removal would lose, and the removal is
// refused with the same areas until the request accepts all of them.
func TestRevokeLossOverHTTP(t *testing.T) {
	ctx := context.Background()
	type client struct {
		api  *API
		dir  string
		call func(method, path, body string) (int, string)
	}
	newClient := func() client {
		api, h := newSessionTestAPI(t)
		dir := t.TempDir()
		api.cfg.DatabasePath = filepath.Join(dir, "club.db")
		api.Collab().WorkFactor = 10
		token := loginToken(t, h, "admin@example.org", "admin-password")
		return client{api, dir, func(method, path, body string) (int, string) {
			rec := serve(h, method, "/api/v2/collaboration/"+path, body, token)
			return rec.Code, rec.Body.String()
		}}
	}
	encode := func(v any) string {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	admin, other := newClient(), newClient()
	shared := t.TempDir()
	code, text := admin.call(http.MethodPost, "club", encode(map[string]any{"folder": shared, "clubName": "TSV", "person": "Petra", "deviceName": "Laptop", "password": "admin-password"}))
	var created openapi.CreateClubResponse
	if err := json.Unmarshal([]byte(text), &created); err != nil || code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, text)
	}
	if code, text := admin.call(http.MethodPost, "club/confirm", encode(map[string]any{"clubId": created.ClubId})); code != http.StatusNoContent {
		t.Fatalf("confirm: %d %s", code, text)
	}
	if code, text := other.call(http.MethodPost, "recover", encode(map[string]any{"folder": shared, "recoveryKit": created.RecoveryKit,
		"person": "Max", "deviceName": "PC", "password": "admin-password"})); code != http.StatusOK {
		t.Fatalf("recover: %d %s", code, text)
	}

	// An earlier app version made the second board device a treasurer.
	tr, err := transport.OpenLocalFolder(created.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	dev, err := identity.Ensure(ctx, admin.api.conn, &identity.PassphraseFileStore{Dir: filepath.Join(admin.dir, "keys"), Passphrase: "admin-password", WorkFactor: 10})
	if err != nil {
		t.Fatal(err)
	}
	c, err := club.Open(ctx, admin.api.conn, dev, tr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	var id string
	for _, d := range c.Head().Devices {
		if d.DeviceID != dev.ID {
			id = d.DeviceID
		}
	}
	if _, err := clubtest.LowerRole(ctx, c, tr, id, acl.RoleTreasurer); err != nil {
		t.Fatal(err)
	}
	if code, text := admin.call(http.MethodPost, "sync", ""); code != http.StatusOK {
		t.Fatalf("sync: %d %s", code, text)
	}

	lost := []string{"members.core", "members.contact", "inventory", "admin"}
	list := func() (own, target openapi.ClubDevice) {
		t.Helper()
		code, text := admin.call(http.MethodGet, "devices", "")
		var devs []openapi.ClubDevice
		if err := json.Unmarshal([]byte(text), &devs); err != nil || code != http.StatusOK || len(devs) != 2 {
			t.Fatalf("devices: %d %s", code, text)
		}
		for _, d := range devs {
			if d.FormerWriteScopes == nil {
				t.Fatalf("no areas for %s: %s", d.Person, text)
			}
			if d.Me {
				own = d
			} else {
				target = d
			}
		}
		return own, target
	}
	own, target := list()
	if len(*own.FormerWriteScopes) != 0 || !slices.Equal(*target.FormerWriteScopes, lost) {
		t.Fatalf("own %v, target %v", *own.FormerWriteScopes, *target.FormerWriteScopes)
	}
	// The preview of a recovery uses the same type, but does not answer this.
	if code, text := admin.call(http.MethodPost, "recover/preview", encode(map[string]any{"recoveryKit": created.RecoveryKit})); code != http.StatusOK || strings.Contains(text, "formerWriteScopes") {
		t.Errorf("preview: %d %s", code, text)
	}

	path := "devices/" + id + "/revoke"
	for _, body := range []string{"", "{}", `{"acceptedLostScopes":[]}`, `{"acceptedLostScopes":["members.core","inventory","admin"]}`, `{"acceptedLostScopes":["unknown"]}`} {
		code, text := admin.call(http.MethodPost, path, body)
		var e openapi.ErrorResponse
		if err := json.Unmarshal([]byte(text), &e); err != nil {
			t.Fatal(err)
		}
		if code != http.StatusConflict || e.Code == nil || *e.Code != "REVOKE_LOSES_CHANGES" || e.LostScopes == nil || !slices.Equal(*e.LostScopes, lost) {
			t.Errorf("%s: %d %s", body, code, text)
		}
	}
	if code, text := admin.call(http.MethodPost, path, `{"acceptedLostScopes":`); code != http.StatusBadRequest {
		t.Errorf("broken body: %d %s", code, text)
	}
	if _, target := list(); !target.Active || target.UnknownScopes == nil || len(*target.UnknownScopes) != 0 || target.UnreadableScopes == nil {
		t.Fatalf("the device is removed without consent, or a position is unknown: %+v", target)
	}

	// Not knowing the position in another area is named in fields of its own,
	// in the same answer, and needs its own consent (issue #566).
	if _, err := admin.api.conn.Exec(`INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, reason) VALUES ('finance', 'dev-x', 'finance', 'no_base')`); err != nil {
		t.Fatal(err)
	}
	unknown := []string{"finance"}
	if own, target := list(); len(*own.UnknownScopes) != 0 || !slices.Equal(*target.UnknownScopes, unknown) || len(*target.UnreadableScopes) != 0 {
		t.Fatalf("own %v, target %v", *own.UnknownScopes, *target.UnknownScopes)
	}
	for _, body := range []map[string]any{{}, {"acceptedLostScopes": lost}, {"acceptedUnknownScopes": unknown},
		{"acceptedLostScopes": append([]string{"finance"}, lost...)}} {
		code, text := admin.call(http.MethodPost, path, encode(body))
		var e openapi.ErrorResponse
		if err := json.Unmarshal([]byte(text), &e); err != nil {
			t.Fatal(err)
		}
		if code != http.StatusConflict || e.Code == nil || *e.Code != "REVOKE_LOSES_CHANGES" || e.LostScopes == nil || !slices.Equal(*e.LostScopes, lost) ||
			e.UnknownScopes == nil || !slices.Equal(*e.UnknownScopes, unknown) || e.UnreadableScopes != nil {
			t.Errorf("%v: %d %s", body, code, text)
		}
	}
	// A stopped stream is named apart: syncing does not help there.
	if _, err := admin.api.conn.Exec(`INSERT INTO sync_streams (device_id, scope, status, failures) VALUES (?, 'finance', 'quarantined', 3)
		ON CONFLICT (device_id, scope) DO UPDATE SET status = 'quarantined', failures = 3`, id); err != nil {
		t.Fatal(err)
	}
	if _, target := list(); target.StoppedScopes == nil || !slices.Equal(*target.StoppedScopes, unknown) {
		t.Errorf("stopped: %+v", target.StoppedScopes)
	}
	if code, text := admin.call(http.MethodPost, path, "{}"); code != http.StatusConflict || !strings.Contains(text, `"stoppedScopes":["finance"]`) {
		t.Errorf("stopped: %d %s", code, text)
	}
	if code, text := admin.call(http.MethodPost, path, encode(map[string]any{"acceptedLostScopes": lost, "acceptedUnknownScopes": unknown})); code != http.StatusNoContent {
		t.Fatalf("with consent: %d %s", code, text)
	}
	if _, target := list(); target.Active || len(*target.FormerWriteScopes) != 0 {
		t.Errorf("after the removal: %+v", target)
	}
}
