package handlers

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// TestAdminCredentialsConcurrentAccess changes the password of the config
// administrator while sessions are validated and logins run. Run with -race:
// the admin fields of the config must only be read and written under a lock.
func TestAdminCredentialsConcurrentAccess(t *testing.T) {
	api, h := newSessionTestAPI(t)
	now := time.Now()
	api.logins.now = func() time.Time { return now }

	stop := make(chan struct{})
	var wg sync.WaitGroup
	readers := []func(){
		func() {
			claims := &auth.Claims{Email: "admin@example.org", AppRole: openapi.ADMIN,
				RegisteredClaims: jwt.RegisteredClaims{IssuedAt: jwt.NewNumericDate(time.Now())}}
			_ = api.ValidateSession(context.Background(), claims)
		},
		func() {
			// Either password may be current; only the access matters here.
			sessionCall(t, h, http.MethodPost, "/api/v2/auth/login", "",
				`{"email":"admin@example.org","password":"admin-password"}`)
		},
		func() { _ = api.setupPending() },
		func() { _ = api.isAdminEmail("admin@example.org") },
	}
	for _, read := range readers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					read()
				}
			}
		}()
	}

	passwords := []string{"admin-password", "other-password", "admin-password"}
	for i := 1; i < len(passwords); i++ {
		token := loginToken(t, h, "admin@example.org", passwords[i-1])
		code, ec := changePassword(t, h, token,
			`{"currentPassword":"`+passwords[i-1]+`","newPassword":"`+passwords[i]+`"}`)
		if code != http.StatusOK {
			close(stop)
			wg.Wait()
			t.Fatalf("change password %d: %d %q", i, code, ec)
		}
	}
	close(stop)
	wg.Wait()
	loginToken(t, h, "admin@example.org", "admin-password")
}

// TestLoginUnlocksKeysUnderPasswordLock checks that the login unlocks the
// device keys while holding the lock of password changes, so it cannot unlock
// them with a password that a concurrent change is just replacing.
func TestLoginUnlocksKeysUnderPasswordLock(t *testing.T) {
	api, h := newSessionTestAPI(t)
	var held bool
	var got string
	api.unlockKeys = func(_ context.Context, password string) error {
		got = password
		if api.passwordMu.TryLock() {
			api.passwordMu.Unlock()
			return nil
		}
		held = true
		return nil
	}
	loginToken(t, h, "admin@example.org", "admin-password")
	if got != "admin-password" {
		t.Fatalf("unlock got password %q, want the login password", got)
	}
	if !held {
		t.Fatal("login unlocked the device keys without holding passwordMu")
	}

	// A failed login does not try to unlock.
	got = ""
	if rec := sessionCall(t, h, http.MethodPost, "/api/v2/auth/login", "",
		`{"email":"admin@example.org","password":"wrong-password"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password: %d, want 401", rec.Code)
	}
	if got != "" {
		t.Fatal("failed login tried to unlock the device keys")
	}
}
