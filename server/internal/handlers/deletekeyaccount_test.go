package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// Deleting the account whose password protects the device keys (#652).

const (
	keyAccount  = "vorstand@example.org"
	keyPassword = "user-password"
)

// accountID returns the id of the account with email.
func (d *boardDevice) accountID(email string) string {
	d.t.Helper()
	var id string
	if err := activeConn(d.api).QueryRow(`SELECT id FROM users WHERE email = ? AND deleted_at IS NULL`, email).Scan(&id); err != nil {
		d.t.Fatal(err)
	}
	return id
}

// deleteAccepted deletes the account and accepts that the keys stay locked.
func (d *boardDevice) deleteAccepted(id string) {
	d.t.Helper()
	d.must(http.StatusNoContent, http.MethodDelete, "users/"+id+"?acceptLockedKeys=true", nil)
}

// keepsAccount checks that deleting the account is refused, that it still
// exists, and returns what the answer says about the keys.
func (d *boardDevice) keepsAccount(id string) openapi.AccountDeviceKeys {
	d.t.Helper()
	code, body := d.call(http.MethodDelete, "users/"+id, nil)
	var out openapi.ErrorResponse
	if err := json.Unmarshal(body, &out); err != nil {
		d.t.Fatal(err)
	}
	if code != http.StatusConflict || out.Code == nil || *out.Code != codeAccountOpensKeys || out.DeviceKeys == nil {
		d.t.Fatalf("delete: %d %s, want 409 %s", code, body, codeAccountOpensKeys)
	}
	if n := d.count(`SELECT COUNT(*) FROM users WHERE id = ? AND deleted_at IS NULL`, id); n != 1 {
		d.t.Fatal("the refused request deleted the account")
	}
	return *out.DeviceKeys
}

// cashReport asks for a report; main mounts these routes by hand.
func (d *boardDevice) cashReport() int {
	d.t.Helper()
	h := auth.Middleware(d.api.cfg.JWTSecret)(http.HandlerFunc(d.api.CashReport))
	return serve(h, http.MethodGet, "/api/v2/reports/cash?from=2026-01-01&to=2026-12-31&format=csv", "", d.token).Code
}

func (d *boardDevice) takeOver(password string) {
	d.t.Helper()
	d.must(http.StatusNoContent, http.MethodPost, "collaboration/keys/take-over", map[string]any{"password": password})
}

// keyAccountPair is a club of two devices in sync. The keys of other are
// protected with the password of keyAccount; its administrator is logged in.
func keyAccountPair(t *testing.T) *boardPair {
	t.Helper()
	p := &boardPair{admin: newBoardDevice(t), other: newBoardDevice(t)}
	created := p.admin.newClub("admin-password")
	p.folder, p.kit = created.Path, created.RecoveryKit
	createAccount(t, p.other.h, p.other.token, keyAccount, openapi.ADMIN)
	p.other.token = loginToken(t, p.other.h, keyAccount, keyPassword)
	p.other.must(http.StatusOK, http.MethodPost, "collaboration/recover", map[string]any{"folder": p.folder, "recoveryKit": p.kit,
		"person": "Max", "deviceName": "PC", "password": keyPassword})
	p.other.login()
	p.sync()
	return p
}

// joiningDevice is a device whose keyAccount asked to join the club of board.
func joiningDevice(t *testing.T, board *boardDevice, folder string) *boardDevice {
	t.Helper()
	var inv openapi.ClubInvite
	if err := json.Unmarshal(board.must(http.StatusCreated, http.MethodPost, "collaboration/invites", map[string]any{"person": "Kim", "role": "treasurer"}), &inv); err != nil || inv.Code == nil {
		t.Fatalf("invite %+v, %v", inv, err)
	}
	d := newBoardDevice(t)
	createAccount(t, d.h, d.token, keyAccount, openapi.ADMIN)
	d.token = loginToken(t, d.h, keyAccount, keyPassword)
	d.must(http.StatusCreated, http.MethodPost, "collaboration/join", map[string]any{"folder": folder, "code": *inv.Code,
		"person": "Kim", "deviceName": "PC", "password": keyPassword})
	d.login()
	return d
}

// interruptedRecovery is a device on which a recovery by keyAccount stopped.
func interruptedRecovery(t *testing.T, folder, kit string) *boardDevice {
	t.Helper()
	d := newBoardDevice(t)
	createAccount(t, d.h, d.token, keyAccount, openapi.ADMIN)
	d.token = loginToken(t, d.h, keyAccount, keyPassword)
	if _, err := activeConn(d.api).Exec(`CREATE TRIGGER stop_here BEFORE UPDATE OF transport ON sync_club BEGIN SELECT RAISE(ABORT, 'stopped'); END`); err != nil {
		t.Fatal(err)
	}
	if code, body := d.call(http.MethodPost, "collaboration/recover", map[string]any{"folder": folder, "recoveryKit": kit,
		"person": "Kim", "deviceName": "PC", "password": keyPassword}); code < 400 {
		t.Fatalf("the recovery was not interrupted: %d %s", code, body)
	}
	if _, err := activeConn(d.api).Exec(`DROP TRIGGER stop_here`); err != nil {
		t.Fatal(err)
	}
	d.login()
	if st := d.status(); st.Mode != openapi.CollaborationStatusModeRecovering {
		t.Fatalf("status %+v", st)
	}
	return d
}

// What happens to a member device once the account that protects its keys is
// gone: nothing at first, and after a restart it can neither be changed nor
// does it exchange anything. A change not sent yet never reaches the others.
func TestDeletedKeyAccountStopsMember(t *testing.T) {
	p := keyAccountPair(t)
	d := p.other
	d.must(http.StatusCreated, http.MethodPost, "members", map[string]any{"number": 1, "firstName": "Pia", "lastName": "Test",
		"iban": "DE02120300000000202051"})
	d.deleteAccepted(d.accountID(keyAccount))
	var before openapi.MembersListResponse
	if err := json.Unmarshal(d.must(http.StatusOK, http.MethodGet, "members", nil), &before); err != nil {
		t.Fatal(err)
	}
	if len(before.Items) != 1 || before.Items[0].Iban == nil {
		t.Fatalf("members before the restart: %+v", before.Items)
	}
	if code := d.cashReport(); code != http.StatusOK {
		t.Fatalf("cash report before the restart: %d", code)
	}
	if st := d.status(); st.Locked || st.PendingChanges == 0 {
		t.Fatalf("before the restart: %+v", st)
	}

	d = d.restarted()
	d.login()
	st := d.status()
	if !st.Locked || st.PendingChanges == 0 {
		t.Fatalf("after the restart: %+v", st)
	}
	pending := st.PendingChanges
	for _, c := range []struct {
		path string
		body map[string]any
	}{
		{"members", map[string]any{"number": 2, "firstName": "Bert", "lastName": "Test"}},
		{"finance/transactions", map[string]any{"title": "x", "amount": 1, "type": "INCOME", "date": "2026-01-01T00:00:00Z"}},
		{"inventory/items", map[string]any{"name": "Ball", "quantity": 1}},
		{"events", map[string]any{"title": "Training", "start": "2026-01-01T10:00:00Z", "end": "2026-01-01T11:00:00Z"}},
	} {
		d.refused("READ_ONLY_AREA", http.MethodPost, c.path, c.body)
	}
	var list openapi.MembersListResponse
	if err := json.Unmarshal(d.must(http.StatusOK, http.MethodGet, "members", nil), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].Iban != nil {
		t.Errorf("members %+v, want one without bank data", list.Items)
	}
	if code := d.cashReport(); code != http.StatusForbidden {
		t.Errorf("cash report: %d", code)
	}
	if code, body := d.call(http.MethodPost, "collaboration/recover", map[string]any{"folder": p.folder, "recoveryKit": p.kit,
		"person": "Max", "deviceName": "PC", "password": "admin-password"}); code != http.StatusConflict || errorCode(t, string(body)) != "ALREADY_IN_CLUB" {
		t.Errorf("recovery: %d %s", code, body)
	}

	d.sync()
	p.admin.sync()
	if st := d.status(); st.PendingChanges != pending {
		t.Errorf("%d changes left, want %d", st.PendingChanges, pending)
	}
	if n := p.admin.count(`SELECT COUNT(*) FROM members`); n != 0 {
		t.Errorf("%d members on the other device", n)
	}
}

// The same with a join and with an interrupted recovery: neither can be gone
// on with or given up.
func TestDeletedKeyAccountStopsJoinAndRecovery(t *testing.T) {
	board := newBoardDevice(t)
	created := board.newClub("admin-password")

	d := joiningDevice(t, board, created.Path)
	d.deleteAccepted(d.accountID(keyAccount))
	d = d.restarted()
	d.login()
	d.refused("LOCKED", http.MethodGet, "collaboration/join/safety-code", nil)
	d.refused("LOCKED", http.MethodPost, "collaboration/join/cancel", nil)

	d = interruptedRecovery(t, created.Path, created.RecoveryKit)
	d.deleteAccepted(d.accountID(keyAccount))
	d = d.restarted()
	d.login()
	d.refused("LOCKED", http.MethodPost, "collaboration/recover", map[string]any{"folder": created.Path, "recoveryKit": created.RecoveryKit,
		"person": "Petra", "deviceName": "PC", "password": "admin-password"})
	if code, body := d.call(http.MethodPost, "collaboration/join/cancel", nil); code < 400 {
		t.Errorf("the recovery was given up as a join: %d %s", code, body)
	}
	if st := d.status(); st.Mode != openapi.CollaborationStatusModeRecovering {
		t.Errorf("status %+v", st)
	}
}

// With the keys taken over first, the account can be deleted: the change not
// sent yet reaches the other device after a restart.
func TestTakeOverKeysBeforeDeletingAccount(t *testing.T) {
	p := keyAccountPair(t)
	d := p.other
	id, device := d.accountID(keyAccount), d.deviceID()
	d.member(1, "Pia")
	pending := d.status().PendingChanges
	if keys := d.keepsAccount(id); keys.Locked || !keys.AccountKnown || keys.Mode != "member" || keys.UnsentChanges != pending || pending == 0 {
		t.Errorf("open keys: %+v, want %d unsent changes", keys, pending)
	}

	// Locked keys cannot be taken over, and nothing changes.
	locked := d.restarted()
	locked.login()
	keyDir := filepath.Join(filepath.Dir(d.dbPath), "keys")
	before := folderFiles(t, keyDir)
	locked.refused("LOCKED", http.MethodPost, "collaboration/keys/take-over", map[string]any{"password": "admin-password"})
	if keys := locked.keepsAccount(id); !keys.Locked || !keys.AccountKnown || keys.Mode != "member" || keys.UnsentChanges != pending {
		t.Errorf("locked keys: %+v", keys)
	}
	// Neither does it work with a password of somebody else.
	d.refused("WRONG_PASSWORD", http.MethodPost, "collaboration/keys/take-over", map[string]any{"password": keyPassword})
	d.refused("WRONG_PASSWORD", http.MethodPost, "collaboration/keys/take-over", map[string]any{"password": ""})
	for path, data := range folderFiles(t, keyDir) {
		if before[path] != data {
			t.Errorf("%s changed", filepath.Base(path))
		}
	}

	d.takeOver("admin-password")
	d = d.restarted()
	d.token = loginToken(t, d.h, keyAccount, keyPassword)
	if st := d.status(); !st.Locked {
		t.Fatal("the old password still opens the keys")
	}
	d.login()
	if st := d.status(); st.Locked || st.PendingChanges != pending || d.deviceID() != device {
		t.Fatalf("after taking over: %+v", st)
	}
	d.must(http.StatusNoContent, http.MethodDelete, "users/"+id, nil)

	d = d.restarted()
	d.lockedByAdmin()
	d.login()
	d.sync()
	p.admin.sync()
	if n := p.admin.count(`SELECT COUNT(*) FROM members WHERE number = 1`); n != 1 {
		t.Error("the change did not reach the other device")
	}
	if st := d.status(); st.PendingChanges != 0 || st.LastError != nil {
		t.Errorf("after the sync: %+v", st)
	}
}

// lockedByAdmin checks who is named while the keys are locked, with the login
// of before the restart.
func (d *boardDevice) lockedByAdmin() {
	d.t.Helper()
	token := loginToken(d.t, d.h, "admin@example.org", "admin-password")
	other := d.restarted()
	other.token = token
	other.lockedBy("admin@example.org")
}

// A join is given up, and an interrupted recovery finished, by the
// administrator who took over the keys.
func TestTakeOverKeysOfJoinAndRecovery(t *testing.T) {
	board := newBoardDevice(t)
	created := board.newClub("admin-password")

	d := joiningDevice(t, board, created.Path)
	id := d.accountID(keyAccount)
	if keys := d.keepsAccount(id); keys.Locked || !keys.AccountKnown || keys.Mode != "joining" {
		t.Errorf("join: %+v", keys)
	}
	d.takeOver("admin-password")
	d.must(http.StatusNoContent, http.MethodDelete, "users/"+id, nil)
	d = d.restarted()
	d.login()
	d.must(http.StatusNoContent, http.MethodPost, "collaboration/join/cancel", nil)
	if st := d.status(); st.Mode != openapi.CollaborationStatusModeLocal {
		t.Errorf("after cancelling: %+v", st)
	}

	d = interruptedRecovery(t, created.Path, created.RecoveryKit)
	id = d.accountID(keyAccount)
	if keys := d.keepsAccount(id); keys.Locked || !keys.AccountKnown || keys.Mode != "recovering" {
		t.Errorf("recovery: %+v", keys)
	}
	d.takeOver("admin-password")
	d.must(http.StatusNoContent, http.MethodDelete, "users/"+id, nil)
	d = d.restarted()
	d.login()
	d.must(http.StatusOK, http.MethodPost, "collaboration/recover", map[string]any{"folder": created.Path, "recoveryKit": created.RecoveryKit,
		"person": "Petra", "deviceName": "PC", "password": "admin-password"})
	if st := d.status(); st.Mode != openapi.CollaborationStatusModeMember || !st.IsAdmin {
		t.Errorf("after the recovery: %+v", st)
	}
}

// Accounts are deleted without a question where nothing can be lost: no club,
// or another account that still exists opens the keys. An unknown account
// counts as one that may open them.
func TestDeleteAccountChecksKeys(t *testing.T) {
	d := newBoardDevice(t)
	const trainer = "trainer@example.org"
	add := func() string {
		t.Helper()
		d.must(http.StatusCreated, http.MethodPost, "users", map[string]any{"email": trainer, "password": "trainer-password", "appRole": "TRAINER"})
		return d.accountID(trainer)
	}
	d.must(http.StatusNoContent, http.MethodDelete, "users/"+add(), nil)
	if code, body := d.call(http.MethodPost, "collaboration/keys/take-over", map[string]any{"password": "admin-password"}); code != http.StatusConflict || errorCode(t, string(body)) != "NO_CLUB" {
		t.Errorf("take over without a club: %d %s", code, body)
	}

	createAccount(t, d.h, d.token, keyAccount, openapi.ADMIN)
	d.token = loginToken(t, d.h, keyAccount, keyPassword)
	d.newClub(keyPassword)
	d.login()
	d.must(http.StatusNoContent, http.MethodDelete, "users/"+add(), nil)
	d.must(http.StatusNotFound, http.MethodDelete, "users/missing", nil)

	// The record is missing.
	id := add()
	record := filepath.Join(filepath.Dir(d.dbPath), "keys", "device-"+d.deviceID()+".account")
	saved, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	if keys := d.keepsAccount(id); keys.AccountKnown || keys.Locked {
		t.Errorf("without the record: %+v", keys)
	}
	// It names an account that is not there, e.g. from another database.
	if err := os.WriteFile(record, []byte("gone\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if keys := d.keepsAccount(id); keys.AccountKnown {
		t.Errorf("with a foreign record: %+v", keys)
	}
	if err := os.WriteFile(record, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	d.must(http.StatusNoContent, http.MethodDelete, "users/"+id, nil)

	// The administrator of the setup is not in the list of accounts, but counts.
	d.takeOver("admin-password")
	d.must(http.StatusNoContent, http.MethodDelete, "users/"+d.accountID(keyAccount), nil)
	d.must(http.StatusNoContent, http.MethodDelete, "users/"+add(), nil)
}

// Changes already packed but not uploaded, since the folder is not reachable,
// are not sent either.
func TestDeleteAccountCountsPackedChanges(t *testing.T) {
	p := keyAccountPair(t)
	d := p.other
	if n := d.keepsAccount(d.accountID(keyAccount)).UnsentChanges; n != 0 {
		t.Errorf("%d unsent changes after the sync", n)
	}
	d.member(1, "Pia")
	pending := d.status().PendingChanges
	// A file in the place of the folder: nothing can be uploaded.
	if err := os.WriteFile(filepath.Join(p.folder, "segments"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d.sync()
	if st := d.status(); st.PendingChanges != 0 {
		t.Fatalf("the changes were not packed: %+v", st)
	}
	if n := d.keepsAccount(d.accountID(keyAccount)).UnsentChanges; n != pending || n == 0 {
		t.Errorf("%d unsent changes, want %d", n, pending)
	}
}

// The way out described in the manual once the account is deleted: an account
// with the old password opens the keys, an administrator takes them over, and
// the account is deleted again.
func TestOldPasswordOpensKeysOfDeletedAccount(t *testing.T) {
	p := keyAccountPair(t)
	d := p.other
	d.member(1, "Pia")
	d.deleteAccepted(d.accountID(keyAccount))
	d = d.restarted()
	d.login()
	const helper = "helper@example.org"
	createAccount(t, d.h, d.token, helper, openapi.READONLY)
	loginToken(t, d.h, helper, keyPassword)
	if st := d.status(); st.Locked {
		t.Fatal("the old password does not open the keys")
	}
	if keys := d.keepsAccount(d.accountID(helper)); !keys.AccountKnown || keys.Locked {
		t.Errorf("helper: %+v", keys)
	}
	d.takeOver("admin-password")
	d.must(http.StatusNoContent, http.MethodDelete, "users/"+d.accountID(helper), nil)

	d = d.restarted()
	d.login()
	d.sync()
	p.admin.sync()
	if n := p.admin.count(`SELECT COUNT(*) FROM members WHERE number = 1`); n != 1 {
		t.Error("the change did not reach the other device")
	}
}

// Taking over the keys and deleting an account wait for a password change, so
// the check cannot be outdated.
func TestKeyAccountRequestsWaitForPasswordChange(t *testing.T) {
	d := newBoardDevice(t)
	createAccount(t, d.h, d.token, keyAccount, openapi.ADMIN)
	d.newClub("admin-password")
	id := d.accountID(keyAccount)
	for _, c := range [][3]string{
		{http.MethodPost, "/api/v2/collaboration/keys/take-over", `{"password":"admin-password"}`},
		{http.MethodDelete, "/api/v2/users/" + id, ""},
	} {
		d.api.passwordMu.Lock()
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() { done <- serve(d.h, c[0], c[1], c[2], d.token) }()
		select {
		case rec := <-done:
			t.Errorf("%s did not wait: %d", c[1], rec.Code)
			d.api.passwordMu.Unlock()
			continue
		case <-time.After(100 * time.Millisecond):
		}
		d.api.passwordMu.Unlock()
		if rec := <-done; rec.Code != http.StatusNoContent {
			t.Errorf("%s: %d %s", c[1], rec.Code, rec.Body)
		}
	}
}

// Without a usable key folder nothing is said to be taken over.
func TestTakeOverKeysFailure(t *testing.T) {
	d := newBoardDevice(t)
	createAccount(t, d.h, d.token, keyAccount, openapi.ADMIN)
	d.token = loginToken(t, d.h, keyAccount, keyPassword)
	d.newClub(keyPassword)
	d.login()
	keyDir := filepath.Join(filepath.Dir(d.dbPath), "keys")
	if err := os.Rename(keyDir, keyDir+"-away"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	code, body := d.call(http.MethodPost, "collaboration/keys/take-over", map[string]any{"password": "admin-password"})
	if code != http.StatusInternalServerError || errorCode(t, string(body)) != "KEYS_TAKE_OVER_FAILED" {
		t.Errorf("take over: %d %s", code, body)
	}
	if err := os.Remove(keyDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(keyDir+"-away", keyDir); err != nil {
		t.Fatal(err)
	}
	d = d.restarted()
	d.token = loginToken(t, d.h, keyAccount, keyPassword)
	if d.status().Locked {
		t.Error("the old password does not open the keys any more")
	}
}
