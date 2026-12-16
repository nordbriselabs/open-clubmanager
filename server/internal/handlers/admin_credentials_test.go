package handlers

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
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
	// The limiter is not under test here. Readers log in with a password that
	// may be outdated; let its clock jump past every lockout and failure
	// window on each call, so their failures never lock the account.
	var ticks atomic.Int64
	start := time.Now()
	api.logins.now = func() time.Time { return start.Add(time.Duration(ticks.Add(1)) * time.Hour) }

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

// TestSetupRevokesEarlierAdminTokens checks that redoing the setup (after the
// admin password was cleared by hand in config.json) does not bring back
// access tokens that an earlier cutoff had revoked, nor accepts any token
// issued before the setup.
func TestSetupRevokesEarlierAdminTokens(t *testing.T) {
	api, h := newSessionTestAPI(t)
	now := time.Now()
	claimsAt := func(issued time.Time) *auth.Claims {
		return &auth.Claims{Email: "admin@example.org", AppRole: openapi.ADMIN,
			RegisteredClaims: jwt.RegisteredClaims{IssuedAt: jwt.NewNumericDate(issued)}}
	}
	revoked := claimsAt(now.Add(-2 * time.Hour))
	beforeSetup := claimsAt(now.Add(-time.Minute))

	// The password was cleared by hand; the cutoff in the config remains.
	api.passwordMu.Lock()
	api.setAdmin(adminCredentials{Email: "admin@example.org", TokensValidAfter: now.Add(-time.Hour).Unix()})
	api.passwordMu.Unlock()
	if err := api.ValidateSession(context.Background(), revoked); err == nil {
		t.Fatal("revoked token accepted before setup")
	}

	if rec := sessionCall(t, h, http.MethodPost, "/api/v2/setup/initialize", "",
		`{"email":"admin@example.org","password":"admin-password"}`); rec.Code != http.StatusCreated {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body)
	}
	if err := api.ValidateSession(context.Background(), revoked); err == nil {
		t.Error("setup brought back a revoked admin token")
	}
	if err := api.ValidateSession(context.Background(), beforeSetup); err == nil {
		t.Error("admin token issued before the setup accepted after it")
	}
	if code := sessionCall(t, h, http.MethodGet, "/api/v2/auth/profile",
		loginToken(t, h, "admin@example.org", "admin-password"), "").Code; code != http.StatusOK {
		t.Fatalf("login after setup: %d", code)
	}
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
