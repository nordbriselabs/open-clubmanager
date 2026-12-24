package handlers

import (
	"net/http"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// testJWTSecret signs the tokens of the tests in this package.
const testJWTSecret = "test-secret"

// asAdmin runs the routes as an administrator, for tests that are not about
// the login. A request that carries its own token keeps it.
func asAdmin(t *testing.T) openapi.MiddlewareFunc {
	t.Helper()
	token, err := auth.NewToken("admin@example.org", openapi.ADMIN, testJWTSecret)
	if err != nil {
		t.Fatal(err)
	}
	return func(next http.Handler) http.Handler {
		authenticated := auth.Middleware(testJWTSecret)(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") == "" {
				r.Header.Set("Authorization", "Bearer "+token)
			}
			authenticated.ServeHTTP(w, r)
		})
	}
}
