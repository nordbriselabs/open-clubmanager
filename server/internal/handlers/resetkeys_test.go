package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/collab"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// Resetting the password of the account that protects the device keys (#653).

const newPassword = "new-password"

// resetToken stores a reset token of the account and returns it.
func (d *boardDevice) resetToken(id string) string {
	d.t.Helper()
	token := "token-of-" + id
	if err := d.api.store().CreatePasswordResetToken(context.Background(), id, token, time.Now().Add(time.Minute)); err != nil {
		d.t.Fatal(err)
	}
	return token
}

// reset sets newPassword for the account and returns what the answer says
// about the device keys, "" for nothing.
func (d *boardDevice) reset(id string) string {
	d.t.Helper()
	var out openapi.ResetPasswordResponse
	if err := json.Unmarshal(d.must(http.StatusOK, http.MethodPost, "auth/reset-password", resetBody(d.resetToken(id), newPassword)), &out); err != nil {
		d.t.Fatal(err)
	}
	if out.DeviceKeys == nil {
		return ""
	}
	return *out.DeviceKeys
}

func (d *boardDevice) keyDir() string { return filepath.Join(filepath.Dir(d.dbPath), "keys") }

func (d *boardDevice) keyRecord() string {
	d.t.Helper()
	return filepath.Join(d.keyDir(), "device-"+d.deviceID()+".account")
}

// opens reports whether password opens the device keys after a restart.
func (d *boardDevice) opens(password string) bool {
	d.t.Helper()
	svc := collab.New(func() *sql.DB { return activeConn(d.api) }, func() string { return d.dbPath })
	svc.WorkFactor = 10
	if err := svc.Unlock(context.Background(), password); err != nil {
		d.t.Logf("unlock: %v", err)
	}
	st, err := svc.Status(context.Background())
	if err != nil {
		d.t.Fatal(err)
	}
	return !st.Locked
}

// resetPair is keyAccountPair, with the account whose password protects the
// keys of the device: one of the database or the administrator of the setup.
func resetPair(t *testing.T, admin bool) (p *boardPair, id, email, password string) {
	t.Helper()
	p = keyAccountPair(t)
	if admin {
		p.other.takeOver("admin-password")
		return p, dbpkg.AdminUserID, "admin@example.org", "admin-password"
	}
	return p, p.other.accountID(keyAccount), keyAccount, keyPassword
}

func bothAccounts(t *testing.T, test func(t *testing.T, admin bool)) {
	t.Run("database", func(t *testing.T) { test(t, false) })
	t.Run("setup administrator", func(t *testing.T) { test(t, true) })
}

// Open keys follow the reset. A change not sent yet reaches the other device
// after a restart.
func TestResetPasswordTakesKeysAlong(t *testing.T) {
	bothAccounts(t, func(t *testing.T, admin bool) {
		p, id, email, old := resetPair(t, admin)
		d := p.other
		d.member(1, "Pia")
		device, pending := d.deviceID(), d.status().PendingChanges
		if got := d.reset(id); got != "" {
			t.Errorf("deviceKeys %q, want none", got)
		}
		if d.opens(old) || !d.opens(newPassword) {
			t.Error("the new password alone has to open the keys")
		}

		d = d.restarted()
		d.token = loginToken(t, d.h, email, newPassword)
		if st := d.status(); st.Locked || st.PendingChanges != pending || pending == 0 || d.deviceID() != device {
			t.Fatalf("after the restart: %+v, want %d changes", st, pending)
		}
		d.sync()
		p.admin.sync()
		if n := p.admin.count(`SELECT COUNT(*) FROM members WHERE number = 1`); n != 1 {
			t.Error("the change did not reach the other device")
		}
	})
}

// If the new password cannot be stored, everything stays as it was, also
// before the next start.
func TestResetPasswordNotSavedKeepsKeys(t *testing.T) {
	bothAccounts(t, func(t *testing.T, admin bool) {
		p, id, email, old := resetPair(t, admin)
		d := p.other
		before := folderFiles(t, d.keyDir())
		if admin {
			// A regular file as parent directory makes saving the config fail.
			blocker := filepath.Join(t.TempDir(), "file")
			if err := os.WriteFile(blocker, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			d.api.cfgFilePath = filepath.Join(blocker, "config.json")
		} else {
			failPasswordUpdates(t, d.api)
		}
		session := d.token
		d.must(http.StatusInternalServerError, http.MethodPost, "auth/reset-password", resetBody(d.resetToken(id), newPassword))
		if !maps.Equal(before, folderFiles(t, d.keyDir())) {
			t.Error("the key folder changed")
		}
		if rec := serve(d.h, http.MethodPost, "/api/v2/auth/login", `{"email":"`+email+`","password":"`+newPassword+`"}`, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("login with the password that was not stored: %d", rec.Code)
		}
		loginToken(t, d.h, email, old)
		if rec := serve(d.h, http.MethodGet, "/api/v2/collaboration/status", "", session); rec.Code != http.StatusOK {
			t.Errorf("the session of before ended: %d", rec.Code)
		}
	})
}

// If the keys cannot be taken over, the new password is valid, and the old
// one still opens them. Another reset takes them over.
func TestResetPasswordTakeOverFails(t *testing.T) {
	bothAccounts(t, func(t *testing.T, admin bool) {
		p, id, email, old := resetPair(t, admin)
		d := p.other
		before := folderFiles(t, d.keyDir())
		d.api.takeOverKeys = func(context.Context, string) error { return errors.New("test: not taken over") }
		if got := d.reset(id); got != resetKeysFailed {
			t.Errorf("deviceKeys %q, want %q", got, resetKeysFailed)
		}
		if !maps.Equal(before, folderFiles(t, d.keyDir())) {
			t.Error("the key folder changed")
		}
		loginToken(t, d.h, email, newPassword)
		if !d.opens(old) || d.opens(newPassword) {
			t.Error("the old password alone has to open the keys")
		}

		d.api.takeOverKeys = nil
		if got := d.reset(id); got != "" || !d.opens(newPassword) {
			t.Errorf("second reset: deviceKeys %q", got)
		}
	})
}

// The answer tells apart that the keys may be lost once the app is closed.
func TestResetPasswordKeysUnsaved(t *testing.T) {
	d := newBoardDevice(t)
	d.newClub("admin-password")
	d.api.takeOverKeys = func(context.Context, string) error {
		return fmt.Errorf("%w: test", collab.ErrKeysPassphraseUnknown)
	}
	if got := d.reset(dbpkg.AdminUserID); got != resetKeysUnsaved {
		t.Errorf("deviceKeys %q, want %q", got, resetKeysUnsaved)
	}
	loginToken(t, d.h, "admin@example.org", newPassword)
}

// Locked keys do not hinder the reset, but the answer says so.
func TestResetPasswordWithLockedKeys(t *testing.T) {
	bothAccounts(t, func(t *testing.T, admin bool) {
		p, id, email, old := resetPair(t, admin)
		d := p.other.restarted()
		before := folderFiles(t, d.keyDir())
		if got := d.reset(id); got != resetKeysLocked {
			t.Errorf("deviceKeys %q, want %q", got, resetKeysLocked)
		}
		if !maps.Equal(before, folderFiles(t, d.keyDir())) {
			t.Error("the key folder changed")
		}
		d.token = loginToken(t, d.h, email, newPassword)
		if !d.status().Locked || !d.opens(old) {
			t.Error("the old password alone has to open the keys")
		}
	})
}

// Keys that are not known to belong to the account are never touched.
func TestResetPasswordLeavesOtherKeys(t *testing.T) {
	d := newBoardDevice(t)
	createAccount(t, d.h, d.token, keyAccount, openapi.ADMIN)
	id := d.accountID(keyAccount)
	if got := d.reset(id); got != "" {
		t.Errorf("without a club: deviceKeys %q", got)
	}
	d.newClub("admin-password")
	d.login()

	for _, c := range []struct{ name, record, want string }{
		{"another account", dbpkg.AdminUserID, ""},
		{"no record", "", resetKeysUnknown},
		{"an account that is gone", "gone", resetKeysUnknown},
	} {
		if err := os.Remove(d.keyRecord()); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if c.record != "" {
			if err := os.WriteFile(d.keyRecord(), []byte(c.record+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		before := folderFiles(t, d.keyDir())
		if got := d.reset(id); got != c.want {
			t.Errorf("%s: deviceKeys %q, want %q", c.name, got, c.want)
		}
		if !maps.Equal(before, folderFiles(t, d.keyDir())) {
			t.Errorf("%s: the key folder changed", c.name)
		}
	}
	if !d.opens("admin-password") {
		t.Error("the password of the other account does not open the keys any more")
	}
}

// Without a valid link the answer is the same whatever the state of the keys.
func TestResetPasswordRefusalSaysNothingAboutKeys(t *testing.T) {
	d := newBoardDevice(t)
	ask := func() string {
		t.Helper()
		code, body := d.call(http.MethodPost, "auth/reset-password", resetBody("wrong", newPassword))
		if code != http.StatusBadRequest || strings.Contains(string(body), "eviceKeys") {
			t.Errorf("wrong token: %d %s", code, body)
		}
		return string(body)
	}
	without := ask()
	d.newClub("admin-password")
	open := ask()
	d = d.restarted()
	if locked := ask(); locked != without || open != without {
		t.Errorf("answers differ: %s, %s, %s", without, open, locked)
	}
}

// Once the password is stored, the keys are taken over even if the page that
// asked for the reset is closed.
func TestResetPasswordTakesKeysAlongWithoutClient(t *testing.T) {
	d := newBoardDevice(t)
	d.newClub("admin-password")
	raw, err := json.Marshal(resetBody(d.resetToken(dbpkg.AdminUserID), newPassword))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.api.takeOverKeys = func(ctx context.Context, password string) error {
		cancel()
		if err := ctx.Err(); err != nil {
			return err
		}
		return d.api.collab.TakeOverKeys(ctx, password)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v2/auth/reset-password", strings.NewReader(string(raw))).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	d.h.ServeHTTP(httptest.NewRecorder(), req)
	if d.opens("admin-password") || !d.opens(newPassword) {
		t.Error("the keys did not follow the reset")
	}
}
