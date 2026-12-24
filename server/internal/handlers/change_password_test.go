package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/collab"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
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

// TestChangePasswordRequestSpecRequiresCurrentPassword checks that the API
// description matches the handler: currentPassword is a required field of
// ChangePasswordRequest, so the generated model has a plain, non-optional
// string for it.
func TestChangePasswordRequestSpecRequiresCurrentPassword(t *testing.T) {
	field, ok := reflect.TypeOf(openapi.ChangePasswordRequest{}).FieldByName("CurrentPassword")
	if !ok {
		t.Fatal("ChangePasswordRequest has no CurrentPassword field")
	}
	if field.Type.Kind() != reflect.String {
		t.Errorf("CurrentPassword has type %s, want string (required in openapi.yaml)", field.Type)
	}
	if tag := field.Tag.Get("json"); tag != "currentPassword" {
		t.Errorf("CurrentPassword json tag %q, want %q (required, no omitempty)", tag, "currentPassword")
	}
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
	made, err := api.Collab().Create(context.Background(), t.TempDir(), "TSV Beispielstadt e.V.", "Petra Schmidt", "Laptop", "admin-password")
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Collab().ConfirmCreate(context.Background(), made.ClubID); err != nil {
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

// collabUserTestAPI creates a database user and sets up collaboration with
// that user's password, so the device keys on disk are protected with it.
func collabUserTestAPI(t *testing.T) (*API, http.Handler) {
	t.Helper()
	api, h := newSessionTestAPI(t)
	admin := loginToken(t, h, "admin@example.org", "admin-password")
	rec := sessionCall(t, h, http.MethodPost, "/api/v2/users", admin,
		`{"email":"secretary@example.org","password":"user-password","appRole":"SECRETARY"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create user: %d %s", rec.Code, rec.Body)
	}
	api.cfg.DatabasePath = filepath.Join(t.TempDir(), "club.db")
	api.Collab().WorkFactor = 10
	made, err := api.Collab().Create(context.Background(), t.TempDir(), "TSV Beispielstadt e.V.", "Petra Schmidt", "Laptop", "user-password")
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Collab().ConfirmCreate(context.Background(), made.ClubID); err != nil {
		t.Fatal(err)
	}
	return api, h
}

// failPasswordUpdates makes storing a user's password fail in the database.
func failPasswordUpdates(t *testing.T, api *API) {
	t.Helper()
	if _, err := api.conn.Exec(`CREATE TRIGGER fail_password BEFORE UPDATE OF password ON users
		BEGIN SELECT RAISE(ABORT, 'test: password not stored'); END`); err != nil {
		t.Fatal(err)
	}
}

// TestChangePasswordUserStoreFailureKeepsOldPassword checks the database
// user path: if the new password cannot be stored, the device keys go back
// to the old password.
func TestChangePasswordUserStoreFailureKeepsOldPassword(t *testing.T) {
	api, h := collabUserTestAPI(t)
	token := loginToken(t, h, "secretary@example.org", "user-password")
	failPasswordUpdates(t, api)

	if code, _ := changePassword(t, h, token, `{"currentPassword":"user-password","newPassword":"new-password"}`); code != http.StatusInternalServerError {
		t.Fatalf("change password: %d, want 500", code)
	}
	loginToken(t, h, "secretary@example.org", "user-password")
	if lockedAfterRestart(t, api, "user-password") {
		t.Fatal("device keys no longer open with the old password")
	}
	if !lockedAfterRestart(t, api, "new-password") {
		t.Fatal("device keys open with the password that was not stored")
	}
}

// TestChangePasswordRestoreFailureIsReported checks that a failed restore of
// the device keys is not hidden: the answer says that the keys now need the
// new password.
func TestChangePasswordRestoreFailureIsReported(t *testing.T) {
	api, h := collabUserTestAPI(t)
	token := loginToken(t, h, "secretary@example.org", "user-password")
	failPasswordUpdates(t, api)
	calls := 0
	api.rewrapKeys = func(ctx context.Context, oldPassphrase, newPassphrase string) (bool, error) {
		calls++
		if calls > 1 {
			return false, errors.New("test: restore fails")
		}
		return api.Collab().ChangePassphrase(ctx, oldPassphrase, newPassphrase)
	}

	code, ec := changePassword(t, h, token, `{"currentPassword":"user-password","newPassword":"new-password"}`)
	if code != http.StatusInternalServerError || ec != "KEYS_PASSWORD_MISMATCH" {
		t.Fatalf("change password: %d %q, want 500 KEYS_PASSWORD_MISMATCH", code, ec)
	}
	// The login stays on the old password, the keys are on the new one.
	loginToken(t, h, "secretary@example.org", "user-password")
	if lockedAfterRestart(t, api, "new-password") {
		t.Fatal("device keys not open with the new password")
	}
}

// TestChangePasswordConcurrent checks that two changes of the same account
// at the same time cannot leave the login password and the password of the
// device keys apart.
func TestChangePasswordConcurrent(t *testing.T) {
	api, h := collabUserTestAPI(t)
	token := loginToken(t, h, "secretary@example.org", "user-password")

	passwords := []string{"first-new-password", "second-new-password"}
	// The goroutines only record the answers (serve takes no *testing.T);
	// the test goroutine checks them.
	codes := make([]int, len(passwords))
	var wg sync.WaitGroup
	for i, pw := range passwords {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i] = serve(h, http.MethodPost, "/api/v2/auth/change-password",
				`{"currentPassword":"user-password","newPassword":"`+pw+`"}`, token).Code
		}()
	}
	wg.Wait()

	winner := ""
	for i, code := range codes {
		if code == http.StatusOK {
			if winner != "" {
				t.Fatalf("both changes succeeded: %v", codes)
			}
			winner = passwords[i]
		}
	}
	if winner == "" {
		t.Fatalf("no change succeeded: %v", codes)
	}
	loginToken(t, h, "secretary@example.org", winner)
	if lockedAfterRestart(t, api, winner) {
		t.Fatalf("device keys not open with the login password %q", winner)
	}
}

// TestChangePasswordUnknownKeyStateIsReported checks that keys which could
// neither be read back nor restored are reported as KEYS_PASSWORD_MISMATCH,
// not as a plain failure.
func TestChangePasswordUnknownKeyStateIsReported(t *testing.T) {
	api, h := collabUserTestAPI(t)
	token := loginToken(t, h, "secretary@example.org", "user-password")
	api.rewrapKeys = func(context.Context, string, string) (bool, error) {
		return false, fmt.Errorf("%w: test", collab.ErrKeysPassphraseUnknown)
	}

	code, ec := changePassword(t, h, token, `{"currentPassword":"user-password","newPassword":"new-password"}`)
	if code != http.StatusInternalServerError || ec != "KEYS_PASSWORD_MISMATCH" {
		t.Fatalf("change password: %d %q, want 500 KEYS_PASSWORD_MISMATCH", code, ec)
	}
	loginToken(t, h, "secretary@example.org", "user-password")
}

// TestCollaborationSetupWaitsForPasswordChange checks that creating, joining
// and recovering a club check the password under the same lock as a password
// change, so the device keys cannot end up on a password that was just
// replaced.
func TestCollaborationSetupWaitsForPasswordChange(t *testing.T) {
	api, h := newSessionTestAPI(t)
	token := loginToken(t, h, "admin@example.org", "admin-password")
	requests := []struct{ name, path, body string }{
		{"create", "/api/v2/collaboration/club",
			`{"folder":"x","clubName":"TSV Beispielstadt e.V.","person":"Petra Schmidt","deviceName":"Laptop","password":"wrong-password"}`},
		{"join", "/api/v2/collaboration/join",
			`{"folder":"x","code":"x","person":"Petra Schmidt","deviceName":"Laptop","password":"wrong-password"}`},
		{"recover", "/api/v2/collaboration/recover",
			`{"recoveryKit":"x","person":"Petra Schmidt","deviceName":"Laptop","password":"wrong-password"}`},
	}
	for _, req := range requests {
		t.Run(req.name, func(t *testing.T) {
			api.passwordMu.Lock()
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- serve(h, http.MethodPost, req.path, req.body, token) }()
			select {
			case rec := <-done:
				api.passwordMu.Unlock()
				t.Fatalf("answered while a password change holds the lock: %d %s", rec.Code, rec.Body)
			case <-time.After(100 * time.Millisecond):
			}
			api.passwordMu.Unlock()
			rec := <-done
			if rec.Code != http.StatusForbidden || errorCode(t, rec.Body.String()) != "WRONG_PASSWORD" {
				t.Fatalf("after the lock: %d %s, want 403 WRONG_PASSWORD", rec.Code, rec.Body)
			}
		})
	}
}

// TestPasswordResetAndSetupWaitForPasswordChange checks that a password reset
// and the first-run setup set the password under the same lock as a password
// change. Otherwise a change that rolls back after a failed config save could
// overwrite a reset that already reported success.
func TestPasswordResetAndSetupWaitForPasswordChange(t *testing.T) {
	waitsForLock := func(t *testing.T, api *API, h http.Handler, path, body string, want int) {
		t.Helper()
		api.passwordMu.Lock()
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() { done <- serve(h, http.MethodPost, path, body, "") }()
		select {
		case rec := <-done:
			api.passwordMu.Unlock()
			t.Fatalf("answered while a password change holds the lock: %d %s", rec.Code, rec.Body)
		case <-time.After(100 * time.Millisecond):
		}
		api.passwordMu.Unlock()
		if rec := <-done; rec.Code != want {
			t.Fatalf("after the lock: %d %s, want %d", rec.Code, rec.Body, want)
		}
	}
	t.Run("reset", func(t *testing.T) {
		api, router, _, _ := newResetTestAPI(t)
		if err := api.store().CreatePasswordResetToken(context.Background(), dbpkg.AdminUserID, "reset-token", time.Now().Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		waitsForLock(t, api, router, "/api/v2/auth/reset-password",
			`{"token":"reset-token","newPassword":"new-secret-123"}`, http.StatusOK)
	})
	t.Run("setup", func(t *testing.T) {
		api, router := newPublicTestRouter(t, "")
		waitsForLock(t, api, router, "/api/v2/setup/initialize",
			`{"email":"admin@example.org","password":"admin-password"}`, http.StatusCreated)
	})
}

// TestCreateClubConcurrentWithPasswordChange runs a password change and the
// creation of a club at the same time: the device keys always end up on the
// login password.
func TestCreateClubConcurrentWithPasswordChange(t *testing.T) {
	for i := 0; i < 5; i++ {
		api, h := newSessionTestAPI(t)
		admin := loginToken(t, h, "admin@example.org", "admin-password")
		// A database user: the session check of the configured administrator
		// reads the config without a lock.
		if rec := sessionCall(t, h, http.MethodPost, "/api/v2/users", admin,
			`{"email":"second-admin@example.org","password":"admin-password","appRole":"ADMIN"}`); rec.Code != http.StatusCreated {
			t.Fatalf("create user: %d %s", rec.Code, rec.Body)
		}
		api.cfg.DatabasePath = filepath.Join(t.TempDir(), "club.db")
		api.Collab().WorkFactor = 10
		token := loginToken(t, h, "second-admin@example.org", "admin-password")
		folder := t.TempDir()

		var change int
		var create *httptest.ResponseRecorder
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			change = serve(h, http.MethodPost, "/api/v2/auth/change-password",
				`{"currentPassword":"admin-password","newPassword":"new-password"}`, token).Code
		}()
		go func() {
			defer wg.Done()
			create = serve(h, http.MethodPost, "/api/v2/collaboration/club",
				`{"folder":"`+folder+`","clubName":"TSV Beispielstadt e.V.","person":"Petra Schmidt","deviceName":"Laptop","password":"admin-password"}`, token)
		}()
		wg.Wait()

		if change != http.StatusOK {
			t.Fatalf("run %d: change password: %d, want 200", i, change)
		}
		switch create.Code {
		case http.StatusCreated:
			// Only a club in use tells whether its keys are locked.
			var created openapi.CreateClubResponse
			if err := json.Unmarshal(create.Body.Bytes(), &created); err != nil {
				t.Fatal(err)
			}
			if err := api.Collab().ConfirmCreate(context.Background(), created.ClubId); err != nil {
				t.Fatalf("run %d: confirm: %v", i, err)
			}
			if lockedAfterRestart(t, api, "new-password") {
				t.Fatalf("run %d: device keys not open with the login password", i)
			}
		case http.StatusForbidden, http.StatusUnauthorized:
			// The change came first: the old password no longer counts, or
			// the session was revoked with it.
		default:
			t.Fatalf("run %d: create club: %d, want 201 or 403", i, create.Code)
		}
	}
}
