package handlers

import (
	"context"
	"encoding/json"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// createAccount adds an app user as the admin.
func createAccount(t *testing.T, h http.Handler, admin, email string, role openapi.AppRole) {
	t.Helper()
	rec := serve(h, http.MethodPost, "/api/v2/users", `{"email":"`+email+`","password":"user-password","appRole":"`+string(role)+`"}`, admin)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create user: %d %s", rec.Code, rec.Body)
	}
}

// folderFiles returns the content of every file below dir by path.
func folderFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		out[path] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The device keys stay open after a logout. An account that logs in next must
// not manage the club with the rights of the device (#640).
func TestCollaborationManagedByAdminsOnly(t *testing.T) {
	admin := newBoardDevice(t)
	shared := t.TempDir()
	var created openapi.CreateClubResponse
	if err := json.Unmarshal(admin.must(http.StatusCreated, http.MethodPost, "collaboration/club", map[string]any{"folder": shared,
		"clubName": "TSV", "person": "Petra", "deviceName": "Laptop", "password": "admin-password"}), &created); err != nil {
		t.Fatal(err)
	}
	admin.must(http.StatusNoContent, http.MethodPost, "collaboration/club/confirm", map[string]any{"clubId": created.ClubId})
	admin.sync()
	createAccount(t, admin.h, admin.token, "reader@example.org", openapi.READONLY)
	if rec := serve(admin.h, http.MethodPost, "/api/v2/auth/logout", "", admin.token); rec.Code >= 300 {
		t.Fatalf("logout: %d %s", rec.Code, rec.Body)
	}
	reader := loginToken(t, admin.h, "reader@example.org", "user-password")
	call := func(method, path string, body any) (int, string) {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rec := serve(admin.h, method, "/api/v2/collaboration/"+path, string(raw), reader)
		return rec.Code, rec.Body.String()
	}

	before := folderFiles(t, shared)
	other := t.TempDir()
	own := admin.deviceID()
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "invites", map[string]any{"person": "Eve", "role": "board"}},
		{http.MethodPut, "devices/" + own + "/role", map[string]any{"role": "coach"}},
		{http.MethodPost, "devices/" + own + "/revoke", nil},
		// Refused before the password, the kit, the code or the folder is looked at.
		{http.MethodPost, "club", map[string]any{"folder": other, "clubName": "Eve", "person": "Eve", "password": "wrong"}},
		{http.MethodPost, "club", map[string]any{"folder": other, "clubName": "Eve", "person": "Eve", "password": "user-password"}},
		{http.MethodPost, "join", map[string]any{"folder": other, "code": "x", "person": "Eve", "password": "wrong", "replaceLocalData": true}},
		{http.MethodPost, "recover", map[string]any{"recoveryKit": "x", "person": "Eve", "password": "wrong"}},
		{http.MethodPost, "recover/preview", map[string]any{"recoveryKit": "x"}},
		{http.MethodPost, "folders/check", map[string]any{"path": filepath.Join(other, "missing")}},
	} {
		if code, body := call(c.method, c.path, c.body); code != http.StatusForbidden || errorCode(t, body) != codeCollabAdminOnly {
			t.Errorf("%s %s: %d %s", c.method, c.path, code, body)
		}
	}
	if !maps.Equal(before, folderFiles(t, shared)) || len(folderFiles(t, other)) != 0 {
		t.Error("a refused request changed a folder")
	}
	if n := admin.count(`SELECT COUNT(*) FROM sync_invites`); n != 0 {
		t.Errorf("%d invites", n)
	}

	// The state stays visible and the account can sync.
	for _, c := range [][2]string{{http.MethodGet, "status"}, {http.MethodPost, "sync"}, {http.MethodGet, "devices"}, {http.MethodGet, "roles"}, {http.MethodGet, "conflicts"}} {
		if code, body := call(c[0], c[1], nil); code != http.StatusOK {
			t.Errorf("%s: %d %s", c[1], code, body)
		}
	}
}

// Every route under /collaboration is either open to all accounts or for
// administrators. A new route fails here until it is listed; the server refuses
// it to other accounts either way.
func TestCollaborationRouteRoles(t *testing.T) {
	open := map[string]bool{
		"GET /status": true, "POST /sync": true, "GET /devices": true, "GET /roles": true, "GET /conflicts": true,
	}
	adminOnly := map[string]bool{
		"GET /folders": true, "POST /folders/check": true,
		"POST /club": true, "POST /club/confirm": true, "POST /club/undo": true,
		"POST /join": true, "POST /join/cancel": true, "GET /join/safety-code": true,
		"POST /recover": true, "POST /recover/preview": true, "GET /local-data": true,
		"GET /invites": true, "POST /invites": true, "DELETE /invites/{inviteId}": true,
		"GET /requests": true, "POST /requests/{deviceId}/approve": true, "POST /requests/{deviceId}/reject": true,
		"PUT /devices/{deviceId}/role": true, "POST /devices/{deviceId}/revoke": true,
	}
	_, router := newPublicTestRouter(t, "$2a$10$configured")
	param := regexp.MustCompile(`\{[^}]+\}`)
	const prefix = "/api/v2/collaboration"
	seen := map[string]bool{}
	err := chi.Walk(router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !strings.HasPrefix(route, prefix) {
			return nil
		}
		name := method + " " + strings.TrimPrefix(route, prefix)
		seen[name] = true
		if open[name] == adminOnly[name] {
			t.Errorf("%s is not in exactly one of the lists", name)
			return nil
		}
		for _, role := range []openapi.AppRole{openapi.ADMIN, openapi.TREASURER, openapi.SECRETARY, openapi.TRAINER, openapi.READONLY, "GUEST", ""} {
			rec := serve(router, method, param.ReplaceAllString(route, "x"), `{}`, tokenFor(t, role))
			refused := rec.Code == http.StatusForbidden && errorCode(t, rec.Body.String()) == codeCollabAdminOnly
			if want := adminOnly[name] && role != openapi.ADMIN; refused != want {
				t.Errorf("%s as %q: %d %s, want refused = %v", name, role, rec.Code, rec.Body, want)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != len(open)+len(adminOnly) {
		t.Errorf("%d routes, want %d", len(seen), len(open)+len(adminOnly))
	}
}

// A path that has no route yet is for administrators as well.
func TestCollaborationDefaultDeny(t *testing.T) {
	api, _ := newPublicTestRouter(t, "$2a$10$configured")
	h := auth.Middleware(publicTestSecret)(api.ScopeGuard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})))
	for _, c := range [][2]string{
		{http.MethodGet, "/api/v2/collaboration"}, {http.MethodGet, "/api/v2/collaboration/new"},
		{http.MethodPost, "/api/v2/collaboration/status"}, {http.MethodGet, "/api/v2/collaboration/status/new"},
		{http.MethodDelete, "/api/v2/collaboration/devices"},
	} {
		if rec := serve(h, c[0], c[1], "", tokenFor(t, openapi.TREASURER)); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s as TREASURER: %d", c[0], c[1], rec.Code)
		}
		if rec := serve(h, c[0], c[1], "", tokenFor(t, openapi.ADMIN)); rec.Code != http.StatusNoContent {
			t.Errorf("%s %s as ADMIN: %d", c[0], c[1], rec.Code)
		}
	}
}

// restarted is the app of d after a restart: the device keys are locked.
func (d *boardDevice) restarted() *boardDevice {
	d.t.Helper()
	api := New(d.api.cfg, d.api.conn)
	api.Collab().WorkFactor = 10
	router := chi.NewRouter()
	api.MountAPI(router, auth.MiddlewareAllowing(api.cfg.JWTSecret, api.AllowAnonymous, api.ValidateSession))
	return &boardDevice{t: d.t, api: api, h: router, dbPath: d.dbPath}
}

// Earlier versions let any account set up the collaboration. Its login keeps
// opening the device keys, the sync goes on, and an admin who logs in
// afterwards can manage the club.
func TestCollaborationSetUpByAnotherAccount(t *testing.T) {
	ctx := context.Background()
	before := newBoardDevice(t)
	createAccount(t, before.h, before.token, "kasse@example.org", openapi.TREASURER)
	made, err := before.api.Collab().Create(ctx, t.TempDir(), "TSV", "Kim", "PC", "user-password")
	if err != nil {
		t.Fatal(err)
	}
	if err := before.api.Collab().ConfirmCreate(ctx, made.ClubID); err != nil {
		t.Fatal(err)
	}

	d := before.restarted()
	status := func() openapi.CollaborationStatus {
		t.Helper()
		var st openapi.CollaborationStatus
		if err := json.Unmarshal(d.must(http.StatusOK, http.MethodGet, "collaboration/status", nil), &st); err != nil {
			t.Fatal(err)
		}
		return st
	}
	invite := map[string]any{"person": "Max", "role": "board"}

	// The password of the admin does not open the keys. The answer tells the
	// UI to name the account that does.
	d.login()
	if st := status(); !st.Locked {
		t.Fatalf("status %+v", st)
	}
	if code, body := d.call(http.MethodPost, "collaboration/invites", invite); code != http.StatusForbidden || errorCode(t, string(body)) != "LOCKED" {
		t.Errorf("invite while locked: %d %s", code, body)
	}

	d.token = loginToken(t, d.h, "kasse@example.org", "user-password")
	d.member(1, "Pia")
	if st := status(); st.Locked || st.PendingChanges == 0 {
		t.Fatalf("status %+v", st)
	}
	d.sync()
	if st := status(); st.PendingChanges != 0 || st.LastError != nil || st.LastSync == nil {
		t.Errorf("after the sync: %+v", st)
	}
	if code, body := d.call(http.MethodPost, "collaboration/invites", invite); code != http.StatusForbidden || errorCode(t, string(body)) != codeCollabAdminOnly {
		t.Errorf("invite as treasurer: %d %s", code, body)
	}

	d.login()
	d.must(http.StatusCreated, http.MethodPost, "collaboration/invites", invite)
}

// status returns the collaboration status as the current login gets it.
func (d *boardDevice) status() openapi.CollaborationStatus {
	d.t.Helper()
	var st openapi.CollaborationStatus
	if err := json.Unmarshal(d.must(http.StatusOK, http.MethodGet, "collaboration/status", nil), &st); err != nil {
		d.t.Fatal(err)
	}
	return st
}

// newClub creates and confirms a club as the current login.
func (d *boardDevice) newClub(password string) openapi.CreateClubResponse {
	d.t.Helper()
	var created openapi.CreateClubResponse
	if err := json.Unmarshal(d.must(http.StatusCreated, http.MethodPost, "collaboration/club", map[string]any{"folder": d.t.TempDir(),
		"clubName": "TSV", "person": "Petra", "deviceName": "Laptop", "password": password}), &created); err != nil {
		d.t.Fatal(err)
	}
	d.must(http.StatusNoContent, http.MethodPost, "collaboration/club/confirm", map[string]any{"clubId": created.ClubId})
	return created
}

// refused checks that the request is answered with 403 and code.
func (d *boardDevice) refused(code, method, path string, body any) {
	d.t.Helper()
	if status, out := d.call(method, path, body); status != http.StatusForbidden || errorCode(d.t, string(out)) != code {
		d.t.Errorf("%s %s: %d %s, want 403 %s", method, path, status, out, code)
	}
}

// lockedBy checks that the device keys are locked and which account is named;
// "" for none.
func (d *boardDevice) lockedBy(want string) {
	d.t.Helper()
	st := d.status()
	got := ""
	if st.LockedAccount != nil {
		got = *st.LockedAccount
	}
	if !st.Locked || got != want {
		d.t.Errorf("locked %v by %q, want by %q", st.Locked, got, want)
	}
}

// While the device keys are locked, an admin learns which account opens them.
// Other accounts do not: only admins may see the list of accounts.
func TestLockedKeysNameTheAccount(t *testing.T) {
	ctx := context.Background()
	d := newBoardDevice(t)
	const kasse = "kasse@example.org"
	createAccount(t, d.h, d.token, kasse, openapi.TREASURER)
	d.must(http.StatusCreated, http.MethodPost, "users", map[string]any{"email": "schrift@example.org", "password": "secretary-password", "appRole": "SECRETARY"})
	made, err := d.api.Collab().Create(ctx, t.TempDir(), "TSV", "Kim", "PC", "user-password")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.api.Collab().ConfirmCreate(ctx, made.ClubID); err != nil {
		t.Fatal(err)
	}

	// Set up by an earlier version, which did not record the account.
	d = d.restarted()
	d.login()
	d.lockedBy("")
	d.token = loginToken(t, d.h, kasse, "user-password")
	if st := d.status(); st.Locked || st.LockedAccount != nil {
		t.Fatalf("unlocked: %+v", st)
	}

	d = d.restarted()
	d.login()
	d.lockedBy(kasse)
	d.refused("LOCKED", http.MethodPost, "collaboration/invites", map[string]any{"person": "Max", "role": "board"})
	admin := d.token
	d.token = loginToken(t, d.h, "schrift@example.org", "secretary-password")
	d.lockedBy("")
	if body := d.must(http.StatusOK, http.MethodPost, "collaboration/sync", nil); strings.Contains(string(body), kasse) {
		t.Errorf("the sync names the account: %s", body)
	}
	d.token = admin
	d.lockedBy(kasse)

	// The account is kept by its id, so a new address is named at once.
	var id string
	if err := activeConn(d.api).QueryRow(`SELECT id FROM users WHERE email = ?`, kasse).Scan(&id); err != nil {
		t.Fatal(err)
	}
	d.must(http.StatusOK, http.MethodPut, "users/"+id, map[string]any{"email": "kim@example.org"})
	d.lockedBy("kim@example.org")

	// A changed password goes on opening the keys, a reset one does not: then
	// it would be wrong to send the person to this account.
	d.token = loginToken(t, d.h, "kim@example.org", "user-password")
	d.must(http.StatusOK, http.MethodPost, "auth/change-password", map[string]any{"currentPassword": "user-password", "newPassword": "other-password"})
	d = d.restarted()
	d.login()
	d.lockedBy("kim@example.org")
	token := d.token
	if err := d.api.store().CreatePasswordResetToken(ctx, id, "reset-token", time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	d.must(http.StatusOK, http.MethodPost, "auth/reset-password", resetBody("reset-token", "third-password"))
	d.token = loginToken(t, d.h, "kim@example.org", "third-password")
	d.token = token
	d.lockedBy("")
}

// The account is not named any more once it is deleted.
func TestLockedKeysOfDeletedAccount(t *testing.T) {
	d := newBoardDevice(t)
	createAccount(t, d.h, d.token, "vorstand@example.org", openapi.ADMIN)
	d.token = loginToken(t, d.h, "vorstand@example.org", "user-password")
	d.newClub("user-password")
	d = d.restarted()
	d.login()
	d.lockedBy("vorstand@example.org")
	var id string
	if err := activeConn(d.api).QueryRow(`SELECT id FROM users WHERE email = 'vorstand@example.org'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	d.must(http.StatusNoContent, http.MethodDelete, "users/"+id, nil)
	d.lockedBy("")
}

// An admin takes over a join another account began: cancels it, or reads out
// the safety code so that the board approves it. After a restart the keys are
// locked until that account logs in.
func TestCollaborationTakeOverJoin(t *testing.T) {
	ctx := context.Background()
	board := newBoardDevice(t)
	created := board.newClub("admin-password")
	code := func() string {
		t.Helper()
		var inv openapi.ClubInvite
		if err := json.Unmarshal(board.must(http.StatusCreated, http.MethodPost, "collaboration/invites", map[string]any{"person": "Kim", "role": "treasurer"}), &inv); err != nil || inv.Code == nil {
			t.Fatalf("invite %+v, %v", inv, err)
		}
		return *inv.Code
	}

	d := newBoardDevice(t)
	createAccount(t, d.h, d.token, "kasse@example.org", openapi.TREASURER)
	if _, err := d.api.Collab().Join(ctx, created.Path, code(), "Kim", "PC", "user-password", false); err != nil {
		t.Fatal(err)
	}
	d.token = loginToken(t, d.h, "kasse@example.org", "user-password")
	d.refused(codeCollabAdminOnly, http.MethodPost, "collaboration/join/cancel", nil)
	d.refused(codeCollabAdminOnly, http.MethodGet, "collaboration/join/safety-code", nil)

	d = d.restarted()
	d.token = loginToken(t, d.h, "kasse@example.org", "user-password")
	d = d.restarted()
	d.login()
	d.lockedBy("kasse@example.org")
	d.refused("LOCKED", http.MethodPost, "collaboration/join/cancel", nil)
	d.refused("LOCKED", http.MethodGet, "collaboration/join/safety-code", nil)
	if st := d.status(); st.Mode != openapi.CollaborationStatusModeJoining {
		t.Fatalf("status %+v", st)
	}

	d.token = loginToken(t, d.h, "kasse@example.org", "user-password")
	d.login()
	d.must(http.StatusOK, http.MethodGet, "collaboration/join/safety-code", nil)
	d.must(http.StatusNoContent, http.MethodPost, "collaboration/join/cancel", nil)
	if st := d.status(); st.Mode != openapi.CollaborationStatusModeLocal {
		t.Fatalf("after cancelling: %+v", st)
	}

	// Again, and now the admin finishes it.
	if _, err := d.api.Collab().Join(ctx, created.Path, code(), "Kim", "PC", "user-password", false); err != nil {
		t.Fatal(err)
	}
	board.sync()
	d.sync()
	var join openapi.SafetyCodeResponse
	if err := json.Unmarshal(d.must(http.StatusOK, http.MethodGet, "collaboration/join/safety-code", nil), &join); err != nil || join.State != openapi.Ready {
		t.Fatalf("join %+v, %v", join, err)
	}
	board.sync()
	board.must(http.StatusNoContent, http.MethodPost, "collaboration/requests/"+d.deviceID()+"/approve", map[string]any{"safetyCode": join.SafetyCode})
	board.sync()
	d.sync()
	// The enrollment checkpoint that ends the join has no endpoint yet.
	if st := d.status(); st.Role == nil || *st.Role != "treasurer" || st.LastError != nil {
		t.Errorf("after the approval: %+v", st)
	}
}

// An admin finishes a recovery another account began. After a restart the
// keys are locked until that account logs in; the kit alone does not help.
func TestCollaborationTakeOverRecovery(t *testing.T) {
	ctx := context.Background()
	created := newBoardDevice(t).newClub("admin-password")

	d := newBoardDevice(t)
	createAccount(t, d.h, d.token, "kasse@example.org", openapi.TREASURER)
	if _, err := activeConn(d.api).Exec(`CREATE TRIGGER stop_here BEFORE UPDATE OF transport ON sync_club BEGIN SELECT RAISE(ABORT, 'stopped'); END`); err != nil {
		t.Fatal(err)
	}
	if err := d.api.Collab().Recover(ctx, created.Path, created.RecoveryKit, "Kim", "PC", "user-password", false, "", nil); err == nil {
		t.Fatal("the recovery was not interrupted")
	}
	if _, err := activeConn(d.api).Exec(`DROP TRIGGER stop_here`); err != nil {
		t.Fatal(err)
	}
	again := map[string]any{"folder": created.Path, "recoveryKit": created.RecoveryKit, "person": "Petra", "deviceName": "PC", "password": "admin-password"}

	d = d.restarted()
	d.token = loginToken(t, d.h, "kasse@example.org", "user-password")
	d.refused(codeCollabAdminOnly, http.MethodPost, "collaboration/recover", again)
	d = d.restarted()
	d.login()
	d.lockedBy("kasse@example.org")
	before := folderFiles(t, created.Path)
	d.refused("LOCKED", http.MethodPost, "collaboration/recover", again)
	if st := d.status(); st.Mode != openapi.CollaborationStatusModeRecovering || !maps.Equal(before, folderFiles(t, created.Path)) {
		t.Errorf("the refused recovery changed something: %+v", st)
	}

	d.token = loginToken(t, d.h, "kasse@example.org", "user-password")
	d.login()
	d.must(http.StatusOK, http.MethodPost, "collaboration/recover", again)
	if st := d.status(); st.Mode != openapi.CollaborationStatusModeMember || !st.IsAdmin {
		t.Errorf("after the recovery: %+v", st)
	}

	// The keys are still those of the account that began.
	d = d.restarted()
	d.login()
	d.lockedBy("kasse@example.org")
}

// An admin gives up a club another account began to create, also after a
// restart, when the device keys of that account are locked.
func TestCollaborationUndoCreationOfAnotherAccount(t *testing.T) {
	before := newBoardDevice(t)
	createAccount(t, before.h, before.token, "kasse@example.org", openapi.TREASURER)
	if _, err := before.api.Collab().Create(context.Background(), t.TempDir(), "TSV", "Kim", "PC", "user-password"); err != nil {
		t.Fatal(err)
	}
	d := before.restarted()
	d.token = loginToken(t, d.h, "kasse@example.org", "user-password")
	if code, body := d.call(http.MethodPost, "collaboration/club/undo", map[string]any{}); code != http.StatusForbidden || errorCode(t, string(body)) != codeCollabAdminOnly {
		t.Errorf("undo as treasurer: %d %s", code, body)
	}
	d = before.restarted()
	d.login()
	d.must(http.StatusNoContent, http.MethodPost, "collaboration/club/undo", map[string]any{})
}
