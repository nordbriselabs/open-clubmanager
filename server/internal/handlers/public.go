package handlers

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// MountAPI registers the generated OpenAPI routes on router under /api/v2.
// authenticate and the ScopeGuard run as router middleware, before the
// generated wrappers bind parameters: a caller without a token gets 401 on
// every non-public route, never a 400 that reveals which parameters it has
// (#179). As openapi middlewares they would run only after the binding.
func (a *API) MountAPI(router chi.Router, authenticate openapi.MiddlewareFunc) {
	openapi.HandlerWithOptions(a, openapi.ChiServerOptions{
		BaseURL:    "/api/v2",
		BaseRouter: router.With(authenticate, a.ScopeGuard),
	})
}

// publicOperations may be called without a token at any time: signing in,
// recovering a password and checking whether the server is up.
var publicOperations = map[string]bool{
	"POST /api/v2/auth/login":           true,
	"POST /api/v2/auth/logout":          true,
	"POST /api/v2/auth/refresh-token":   true,
	"POST /api/v2/auth/forgot-password": true,
	"POST /api/v2/auth/reset-password":  true,
	"GET /api/v2/setup/status":          true,
	"GET /api/v2/system/health":         true,
	"GET /api/v2/system/meta":           true,
}

// setupOperations may be called without a token only until the first-run
// setup has created the admin. Afterwards they need a token like any other.
var setupOperations = map[string]bool{
	"POST /api/v2/setup/configure-database": true,
	"POST /api/v2/setup/initialize":         true,
	"GET /api/v2/settings/database":         true,
	"POST /api/v2/validation/check-db-path": true,
	"POST /api/v2/validation/check-db-url":  true,
}

// AllowAnonymous reports whether r may pass the auth middleware without a
// token. Every operation not listed here requires one.
func (a *API) AllowAnonymous(r *http.Request) bool {
	op := r.Method + " " + r.URL.Path
	if publicOperations[op] {
		return true
	}
	return setupOperations[op] && a.setupPending()
}

// setupPending reports whether the first-run setup has not created the admin
// yet.
func (a *API) setupPending() bool {
	a.setupMu.Lock()
	defer a.setupMu.Unlock()
	return a.admin().PasswordHash == ""
}
