package handlers

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/collab"
)

func changePassword(t *testing.T, h http.Handler, token, body string) (int, string) {
	t.Helper()
	rec := sessionCall(t, h, http.MethodPost, "/api/v2/auth/change-password", token, body)
	code := ""
	if rec.Code != http.StatusOK {
		code = errorCode(t, rec.Body.String())
	}
	return rec.Code, code
}

// TestChangePasswordRequiresCurrentPassword checks that nobody, not even an
// administrator, changes their password without the current one.
func TestChangePasswordRequiresCurrentPassword(t *testing.T) {
	api, h := newSessionTestAPI(t)
	now := time.Now()
	api.logins.now = func() time.Time { return now }
	admin := loginToken(t, h, "admin@example.org", "admin-password")
	for _, u := range []struct{ email, role string }{{"secretary@example.org", "SECRETARY"}, {"second-admin@example.org", "ADMIN"}} {
		rec := sessionCall(t, h, http.MethodPost, "/api/v2/users", admin,
			`{"email":"`+u.email+`","password":"user-password","appRole":"`+u.role+`"}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create %s: %d %s", u.email, rec.Code, rec.Body)
		}
	}

	accounts := []struct{ name, email, password string }{
		{"config admin", "admin@example.org", "admin-password"},
		{"database admin", "second-admin@example.org", "user-password"},
		{"database user", "secretary@example.org", "user-password"},
	}
	for _, acc := range accounts {
		t.Run(acc.name, func(t *testing.T) {
			token := loginToken(t, h, acc.email, acc.password)

			if code, _ := changePassword(t, h, token, `{"newPassword":"new-password"}`); code != http.StatusBadRequest {
				t.Fatalf("without current password: %d, want 400", code)
			}
			if code, _ := changePassword(t, h, token, `{"currentPassword":"","newPassword":"new-password"}`); code != http.StatusBadRequest {
				t.Fatalf("empty current password: %d, want 400", code)
			}
			if code, ec := changePassword(t, h, token, `{"currentPassword":"wrong-password","newPassword":"new-password"}`); code != http.StatusForbidden || ec != "WRONG_PASSWORD" {
				t.Fatalf("wrong current password: %d %q, want 403 WRONG_PASSWORD", code, ec)
			}
			if code, ec := changePassword(t, h, token, `{"currentPassword":"`+acc.password+`","newPassword":"short"}`); code != http.StatusBadRequest || ec != "PASSWORD_TOO_SHORT" {
				t.Fatalf("too short: %d %q, want 400 PASSWORD_TOO_SHORT", code, ec)
			}
			// Nothing changed: the old password still logs in.
			loginToken(t, h, acc.email, acc.password)
			if rec := sessionCall(t, h, http.MethodPost, "/api/v2/auth/login", "",
				`{"email":"`+acc.email+`","password":"new-password"}`); rec.Code != http.StatusUnauthorized {
				t.Fatalf("new password before change: %d, want 401", rec.Code)
			}
		})
	}
}

// TestChangePasswordThrottling checks that guessing the current password is
// throttled like a login, and counts towards the same lockout.
func TestChangePasswordThrottling(t *testing.T) {
	api, h := newSessionTestAPI(t)
	now := time.Now()
	api.logins.now = func() time.Time { return now }
	token := loginToken(t, h, "admin@example.org", "admin-password")

	for i := 0; i < loginAccountThreshold; i++ {
		if code, _ := changePassword(t, h, token, `{"currentPassword":"wrong-password","newPassword":"new-password"}`); code != http.StatusForbidden {
			t.Fatalf("attempt %d: %d, want 403", i+1, code)
		}
	}
	rec := sessionCall(t, h, http.MethodPost, "/api/v2/auth/change-password", token,
		`{"currentPassword":"admin-password","newPassword":"new-password"}`)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "30" {
		t.Fatalf("locked: %d Retry-After=%q, want 429 / 30", rec.Code, rec.Header().Get("Retry-After"))
	}
	if rec := sessionCall(t, h, http.MethodPost, "/api/v2/auth/login", "",
		`{"email":"admin@example.org","password":"admin-password"}`); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("login while locked: %d, want 429", rec.Code)
	}

	now = now.Add(31 * time.Second)
	if code, _ := changePassword(t, h, token, `{"currentPassword":"admin-password","newPassword":"new-password"}`); code != http.StatusOK {
		t.Fatalf("after lockout: %d, want 200", code)
	}
	loginToken(t, h, "admin@example.org", "new-password")
}

// collabTestAPI sets up collaboration with the administrator's password, so
// the device keys on disk are protected with it.
func collabTestAPI(t *testing.T) (*API, http.Handler) {
	t.Helper()
	api, h := newSessionTestAPI(t)
	api.cfg.DatabasePath = filepath.Join(t.TempDir(), "club.db")
	api.Collab().WorkFactor = 10
	if _, err := api.Collab().Create(context.Background(), t.TempDir(), "TSV Beispielstadt e.V.", "Petra Schmidt", "Laptop", "admin-password"); err != nil {
		t.Fatal(err)
	}
	return api, h
}

// lockedAfterRestart reports whether the device keys stay locked when a
// freshly started service unlocks them with password.
func lockedAfterRestart(t *testing.T, api *API, password string) bool {
	t.Helper()
	svc := collab.New(func() *sql.DB { return api.conn }, func() string { return api.cfg.DatabasePath })
	svc.WorkFactor = 10
	if err := svc.Unlock(context.Background(), password); err != nil {
		t.Fatal(err)
	}
	st, err := svc.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return st.Locked
}

// TestChangePasswordKeepsCollaborationUnlocked checks that the device keys,
// which are protected with the login password, follow the password change.
func TestChangePasswordKeepsCollaborationUnlocked(t *testing.T) {
	api, h := collabTestAPI(t)
	token := loginToken(t, h, "admin@example.org", "admin-password")
	if code, _ := changePassword(t, h, token, `{"currentPassword":"admin-password","newPassword":"new-password"}`); code != http.StatusOK {
		t.Fatalf("change password: %d", code)
	}
	if lockedAfterRestart(t, api, "new-password") {
		t.Fatal("device keys locked with the new password")
	}
	if !lockedAfterRestart(t, api, "admin-password") {
		t.Fatal("device keys still open with the old password")
	}
}

// TestChangePasswordSaveFailureKeepsOldPassword checks that a password that
// cannot be stored leaves both the login and the device keys on the old
// password.
func TestChangePasswordSaveFailureKeepsOldPassword(t *testing.T) {
	api, h := collabTestAPI(t)
	token := loginToken(t, h, "admin@example.org", "admin-password")

	// A regular file as parent directory makes saving the config fail.
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	api.cfgFilePath = filepath.Join(blocker, "config.json")

	if code, _ := changePassword(t, h, token, `{"currentPassword":"admin-password","newPassword":"new-password"}`); code != http.StatusInternalServerError {
		t.Fatalf("change password: %d, want 500", code)
	}
	loginToken(t, h, "admin@example.org", "admin-password")
	if lockedAfterRestart(t, api, "admin-password") {
		t.Fatal("device keys no longer open with the old password")
	}
}
