package handlers

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// afterYear9999 is a valid clock in a year no JSON date can hold.
const afterYear9999 = "ffffffffffff-ffff"

// A branch of a fork whose clock names a year after 9999 is listed without
// its time in the status, in both previews and in ACL_FORK. Before, all of
// them answered 500, and nobody could choose a branch.
func TestForkWithUnusableTime(t *testing.T) {
	newClient := func() func(method, path string, body map[string]any) (int, string) {
		api, h := newSessionTestAPI(t)
		api.cfg.DatabasePath = filepath.Join(t.TempDir(), "club.db")
		api.Collab().WorkFactor = 10
		token := loginToken(t, h, "admin@example.org", "admin-password")
		return func(method, path string, body map[string]any) (int, string) {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			rec := serve(h, method, "/api/v2/collaboration/"+path, string(raw), token)
			return rec.Code, rec.Body.String()
		}
	}
	member, fresh := newClient(), newClient()
	shared := t.TempDir()
	code, body := member(http.MethodPost, "club", map[string]any{"folder": shared, "clubName": "TSV", "person": "Petra", "deviceName": "Laptop", "password": "admin-password"})
	var created openapi.CreateClubResponse
	if err := json.Unmarshal([]byte(body), &created); err != nil || code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}
	if code, body := member(http.MethodPost, "club/confirm", map[string]any{"clubId": created.ClubId}); code != http.StatusNoContent {
		t.Fatalf("confirm: %d %s", code, body)
	}

	normal := hlc.Timestamp{MS: 1_800_000_000_000}.String()
	ids := competingVersions(t, created.Path, created.RecoveryKit, normal, afterYear9999)

	check := func(name string, code, wantCode int, text string, fork func() *openapi.AccessListFork, into any) {
		t.Helper()
		if code != wantCode {
			t.Errorf("%s: %d %s", name, code, text)
			return
		}
		if err := json.Unmarshal([]byte(text), into); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		f := fork()
		if f == nil || len(f.Branches) != 2 {
			t.Errorf("%s: fork %+v", name, f)
			return
		}
		for _, b := range f.Branches {
			switch b.Id {
			case ids[normal]:
				if b.CreatedAt == nil || b.CreatedAt.UnixMilli() != 1_800_000_000_000 {
					t.Errorf("%s: usable time %v", name, b.CreatedAt)
				}
			case ids[afterYear9999]:
				if b.CreatedAt != nil {
					t.Errorf("%s: unusable time %v", name, b.CreatedAt)
				}
			default:
				t.Errorf("%s: unknown branch %s", name, b.Id)
			}
		}
	}

	var synced, status openapi.CollaborationStatus
	code, body = member(http.MethodPost, "sync", nil)
	check("sync", code, http.StatusOK, body, func() *openapi.AccessListFork { return synced.AclFork }, &synced)
	code, body = member(http.MethodGet, "status", nil)
	check("status", code, http.StatusOK, body, func() *openapi.AccessListFork { return status.AclFork }, &status)

	var own, other openapi.RecoveryPreview
	code, body = member(http.MethodPost, "recover/preview", map[string]any{"recoveryKit": created.RecoveryKit})
	check("preview", code, http.StatusOK, body, func() *openapi.AccessListFork { return own.AclFork }, &own)
	code, body = fresh(http.MethodPost, "recover/preview", map[string]any{"recoveryKit": created.RecoveryKit, "folder": shared})
	check("preview on a new device", code, http.StatusOK, body, func() *openapi.AccessListFork { return other.AclFork }, &other)

	recover := map[string]any{"recoveryKit": created.RecoveryKit, "folder": shared, "person": "Erika", "deviceName": "PC", "password": "admin-password"}
	var refused openapi.ErrorResponse
	code, body = fresh(http.MethodPost, "recover", recover)
	check("ACL_FORK", code, http.StatusConflict, body, func() *openapi.AccessListFork { return refused.AclFork }, &refused)
	if refused.Code == nil || *refused.Code != "ACL_FORK" {
		t.Errorf("code %v", refused.Code)
	}

	// The branch without a time can be decided against.
	recover["aclBranch"] = ids[normal]
	if code, body = fresh(http.MethodPost, "recover", recover); code != http.StatusOK {
		t.Errorf("decision: %d %s", code, body)
	}
}

// competingVersions writes one version 2 of the access list per clock, signed
// with the recovery kit, and returns their hashes by clock.
func competingVersions(t *testing.T, dir, kitText string, clocks ...string) map[string]string {
	t.Helper()
	kit, err := identity.ParseRecoveryKit(kitText)
	if err != nil {
		t.Fatal(err)
	}
	signed := func(path string) (raw, sig []byte) {
		t.Helper()
		if raw, err = os.ReadFile(path); err != nil {
			t.Fatal(err)
		}
		if sig, err = os.ReadFile(layout.SigPath(path)); err != nil {
			t.Fatal(err)
		}
		return raw, sig
	}
	genesis, err := acl.ParseGenesis(signed(filepath.Join(dir, layout.Genesis)))
	if err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(filepath.Join(dir, "acl"))
	if err != nil {
		t.Fatal(err)
	}
	var first *acl.Version
	for _, f := range files {
		if strings.HasPrefix(f.Name(), "00000001-") && !layout.IsSig(f.Name()) {
			raw, sig := signed(filepath.Join(dir, "acl", f.Name()))
			if first, err = acl.Verify(genesis, nil, raw, sig); err != nil {
				t.Fatal(err)
			}
		}
	}
	if first == nil {
		t.Fatal("setup: no first version")
	}
	out := map[string]string{}
	for _, clock := range clocks {
		next := first.Next(acl.AuthorRoot, hlc.Timestamp{})
		next.CreatedHLC = clock
		raw, sig, err := acl.Sign(next, kit.Root.Sign)
		if err != nil {
			t.Fatal(err)
		}
		v, err := acl.Verify(genesis, first, raw, sig)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, filepath.FromSlash(v.Path()))
		if err := os.WriteFile(layout.SigPath(path), sig, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		out[clock] = v.Hash()
	}
	return out
}

// A purge whose clock names a year after 9999 is listed without its time and
// does not make the status fail.
func TestStatusPurgeWithUnusableTime(t *testing.T) {
	api, h := newSessionTestAPI(t)
	api.cfg.DatabasePath = filepath.Join(t.TempDir(), "club.db")
	api.Collab().WorkFactor = 10
	token := loginToken(t, h, "admin@example.org", "admin-password")
	raw, err := json.Marshal(map[string]any{"folder": t.TempDir(), "clubName": "TSV", "person": "Petra", "deviceName": "Laptop", "password": "admin-password"})
	if err != nil {
		t.Fatal(err)
	}
	made := serve(h, http.MethodPost, "/api/v2/collaboration/club", string(raw), token)
	var created openapi.CreateClubResponse
	if err := json.Unmarshal(made.Body.Bytes(), &created); err != nil || made.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", made.Code, made.Body)
	}
	if rec := serve(h, http.MethodPost, "/api/v2/collaboration/club/confirm", `{"clubId":"`+created.ClubId+`"}`, token); rec.Code != http.StatusNoContent {
		t.Fatalf("confirm: %d %s", rec.Code, rec.Body)
	}
	for _, clock := range []string{afterYear9999, "01a28ed96b65-0001"} {
		if _, err := api.conn.Exec(`INSERT INTO sync_purge_list (source, tbl, pk, scope, author, hlc, purge_device, row_known, members, suspicious)
			VALUES ('op', 'members', '{"id":"m1"}', 'members.core', 'dev-x', ?, 'dev-x', 1, '[]', 1)`, clock); err != nil {
			t.Fatal(err)
		}
	}
	rec := serve(h, http.MethodGet, "/api/v2/collaboration/status", "", token)
	var st openapi.CollaborationStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("status: %d %s", rec.Code, rec.Body)
	}
	if len(st.Purges) != 2 || st.Purges[0].Hlc != afterYear9999 || st.Purges[0].PurgedAt != nil || !st.Purges[0].Warning || st.Purges[1].PurgedAt == nil {
		t.Errorf("purges %s", rec.Body)
	}
}
