package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
)

// Changing the password also protects the key files of earlier entries of this
// computer in the club with the new password (#632).

// earlierEntry is a computer that is in the club twice: with the id current,
// which its open database uses, and with the id earlier. A second club in
// another database next to it uses the id foreign. password protects the keys.
type earlierEntry struct {
	*boardDevice
	board                     *boardDevice
	password                  string
	earlier, current, foreign string
}

// newEarlierEntry sets it up as the account with email, which must be the
// administrator of the setup or keyAccount.
func newEarlierEntry(t *testing.T, email, password string) *earlierEntry {
	t.Helper()
	board := newBoardDevice(t)
	made := board.newClub("admin-password")
	d := &earlierEntry{boardDevice: newBoardDevice(t), board: board, password: password}
	createAccount(t, d.h, d.token, keyAccount, openapi.ADMIN)
	recover := func() string {
		t.Helper()
		d.token = loginToken(t, d.h, email, password)
		d.must(http.StatusOK, http.MethodPost, "collaboration/recover", map[string]any{"folder": made.Path, "recoveryKit": made.RecoveryKit,
			"person": "Max", "deviceName": "PC", "password": password})
		d.sync()
		return d.deviceID()
	}
	// Copies from before the computer was in a club, as an old backup is.
	older, second := d.copyDatabase("older.db"), d.copyDatabase("second.db")
	d.earlier = recover()
	d.switchTo(second)
	d.token = loginToken(t, d.h, email, password)
	d.newClub(password)
	d.foreign = d.deviceID()
	d.switchTo(older)
	d.current = recover()
	if d.earlier == d.current || d.foreign == d.current || len(folderFiles(t, d.keyDir())) < 3 {
		t.Fatal("the computer has no earlier entry")
	}
	return d
}

func (d *earlierEntry) keyFile(id string) string {
	return filepath.Join(d.keyDir(), "device-"+id+".key.age")
}

// opened returns whether password opens the key file of the device id.
func (d *earlierEntry) opened(id, password string) bool {
	d.t.Helper()
	ks := &identity.PassphraseFileStore{Dir: d.keyDir(), Passphrase: password}
	k, err := ks.Load(ks.Ref(id))
	if err != nil {
		if !errors.Is(err, identity.ErrWrongPassphrase) {
			d.t.Errorf("key file of %s: %v", id, err)
		}
		return false
	}
	return identity.NewDevice(k).ID == id
}

// only checks that password opens the key file of id, and other does not.
func (d *earlierEntry) only(what, id, password, other string) {
	d.t.Helper()
	if !d.opened(id, password) {
		d.t.Errorf("%s: %q does not open the key file", what, password)
	}
	if d.opened(id, other) {
		d.t.Errorf("%s: %q still opens the key file", what, other)
	}
}

// changeTo changes the password of the login and returns whether the answer
// says that the key file of an earlier entry was left behind.
func (d *earlierEntry) changeTo(password string) bool {
	d.t.Helper()
	var out map[string]any
	if err := json.Unmarshal(d.must(http.StatusOK, http.MethodPost, "auth/change-password",
		map[string]any{"currentPassword": d.password, "newPassword": password}), &out); err != nil {
		d.t.Fatal(err)
	}
	failed, _ := out["earlierKeysFailed"].(bool)
	return failed
}

func TestChangePasswordTakesEarlierKeysAlong(t *testing.T) {
	d := newEarlierEntry(t, "admin@example.org", "admin-password")
	foreign := folderFiles(t, d.keyDir())[d.keyFile(d.foreign)]
	if d.changeTo(newPassword) {
		t.Error("the answer warns of an earlier entry")
	}
	d.only("current entry", d.current, newPassword, d.password)
	d.only("earlier entry", d.earlier, newPassword, d.password)
	if folderFiles(t, d.keyDir())[d.keyFile(d.foreign)] != foreign {
		t.Error("the key file of another club changed")
	}
	// The computer goes on in the club.
	d.token = loginToken(t, d.h, "admin@example.org", newPassword)
	d.member(1, "Pia")
	d.sync()
	d.board.sync()
	if d.board.count(`SELECT COUNT(*) FROM members WHERE number = 1`) != 1 {
		t.Error("the change did not reach the other device")
	}
}

// If the new password cannot be stored, all key files fit the old one.
func TestChangePasswordNotSavedKeepsEarlierKeys(t *testing.T) {
	for _, email := range []string{"admin@example.org", keyAccount} {
		password := map[string]string{"admin@example.org": "admin-password", keyAccount: keyPassword}[email]
		d := newEarlierEntry(t, email, password)
		if email == keyAccount {
			failPasswordUpdates(t, d.api)
		} else {
			// A regular file as parent directory makes saving the config fail.
			blocker := filepath.Join(t.TempDir(), "file")
			if err := os.WriteFile(blocker, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			d.api.cfgFilePath = filepath.Join(blocker, "config.json")
		}
		d.must(http.StatusInternalServerError, http.MethodPost, "auth/change-password",
			map[string]any{"currentPassword": password, "newPassword": newPassword})
		for what, id := range map[string]string{"current entry": d.current, "earlier entry": d.earlier, "other club": d.foreign} {
			d.only(email+", "+what, id, password, newPassword)
		}
		loginToken(t, d.h, email, password)
	}
}

// If the app ends before the new password is stored, the earlier key files
// still fit the old one, and the same change again brings all together.
func TestChangePasswordInterrupted(t *testing.T) {
	d := newEarlierEntry(t, "admin@example.org", "admin-password")
	if ok, err := d.api.collab.ChangePassphrase(context.Background(), d.password, newPassword); err != nil || !ok {
		t.Fatal(ok, err)
	}
	d.boardDevice = d.restarted()
	d.login()
	d.only("earlier entry", d.earlier, d.password, newPassword)
	if d.changeTo(newPassword) {
		t.Error("the answer warns of an earlier entry")
	}
	d.only("current entry", d.current, newPassword, d.password)
	d.only("earlier entry", d.earlier, newPassword, d.password)
}

// An earlier key file that cannot be replaced does not stop the change. The
// answer says so.
func TestChangePasswordEarlierKeysFail(t *testing.T) {
	d := newEarlierEntry(t, "admin@example.org", "admin-password")
	if err := os.WriteFile(d.keyFile(d.earlier), []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !d.changeTo(newPassword) {
		t.Error("the answer does not warn of the earlier entry")
	}
	d.only("current entry", d.current, newPassword, d.password)
	loginToken(t, d.h, "admin@example.org", newPassword)
}

// After the keys were taken over from a deleted account, its password still
// protects the key files of earlier entries. They stay as they are.
func TestChangePasswordAfterTakeOver(t *testing.T) {
	d := newEarlierEntry(t, keyAccount, keyPassword)
	d.login()
	d.takeOver("admin-password")
	d.must(http.StatusNoContent, http.MethodDelete, "users/"+d.accountID(keyAccount), nil)
	before := folderFiles(t, d.keyDir())
	d.password = "admin-password"
	if d.changeTo(newPassword) {
		t.Error("the answer warns of an earlier entry")
	}
	d.only("current entry", d.current, newPassword, "admin-password")
	d.only("earlier entry", d.earlier, keyPassword, newPassword)
	after := folderFiles(t, d.keyDir())
	delete(before, d.keyFile(d.current))
	delete(after, d.keyFile(d.current))
	if !maps.Equal(before, after) {
		t.Error("the change touched other files than the current key file")
	}
}

// An account whose password does not protect the current keys, but those of an
// earlier entry, takes these along when it changes its password.
func TestChangePasswordOfFormerKeyAccount(t *testing.T) {
	d := newEarlierEntry(t, keyAccount, keyPassword)
	d.login()
	d.takeOver("admin-password")
	d.token = loginToken(t, d.h, keyAccount, keyPassword)
	d.changeTo(newPassword)
	d.only("current entry", d.current, "admin-password", newPassword)
	d.only("earlier entry", d.earlier, newPassword, keyPassword)
}
