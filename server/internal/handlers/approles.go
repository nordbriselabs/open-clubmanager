package handlers

import (
	"net/http"
	"slices"
	"strings"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// Which app roles (of the login) may change which data. The device scopes of
// a club (ScopeGuard) apply on top. The lists name the roles that may write,
// so roles not listed here, such as READONLY or newer restricted roles, stay
// read-only.
var (
	// dataEditors may change club data in general: members, club structure,
	// inventory, events, households and tasks.
	dataEditors = []openapi.AppRole{openapi.ADMIN, openapi.TREASURER, openapi.SECRETARY}
	// financeEditors may change transactions and member fees. Only they see
	// and change the bank data of members (API.mayReadBank).
	financeEditors = []openapi.AppRole{openapi.ADMIN, openapi.TREASURER}
)

// codeBankDataForbidden tells the client that the app role of the login may
// not enter bank data. READ_ONLY_AREA is about the role of the device.
const codeBankDataForbidden = "BANK_DATA_FORBIDDEN"

// roleMayUseBank reports whether an app role may see and change the bank data
// of members; the device needs the right as well.
func roleMayUseBank(role openapi.AppRole) bool { return slices.Contains(financeEditors, role) }

// roleWrites maps the generated write endpoints to the roles that may use them.
var roleWrites = []struct {
	prefix string
	roles  []openapi.AppRole
}{
	{"/api/v2/members", dataEditors},
	{"/api/v2/roles", dataEditors},
	{"/api/v2/groups", dataEditors},
	{"/api/v2/sections", dataEditors},
	{"/api/v2/finance", financeEditors},
	{"/api/v2/inventory", dataEditors},
	{"/api/v2/events", dataEditors},
}

// codeCollabAdminOnly tells the client that only an account with the app role
// ADMIN may do this. NOT_ADMIN is about the role of the device in the club.
const codeCollabAdminOnly = "ADMIN_ACCOUNT_REQUIRED"

const collabPrefix = "/api/v2/collaboration"

// collabOpen lists what every account may do under /collaboration. All other
// requests there, reading ones included, need the app role ADMIN: the device
// keys stay open after a logout, so a request acts with the rights of the
// device, whoever is logged in.
var collabOpen = map[string]bool{
	"GET " + collabPrefix + "/status":    true,
	"POST " + collabPrefix + "/sync":     true,
	"GET " + collabPrefix + "/devices":   true,
	"GET " + collabPrefix + "/roles":     true,
	"GET " + collabPrefix + "/conflicts": true,
}

// roleMayCollaborate reports whether the login behind r may send r, as far as
// it is about the collaboration.
func roleMayCollaborate(r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, collabPrefix) || collabOpen[r.Method+" "+r.URL.Path] {
		return true
	}
	claims, ok := auth.ClaimsFromContext(r.Context())
	return ok && claims.AppRole == openapi.ADMIN
}

// canEditData reports whether an app role may change club data in general.
func canEditData(role openapi.AppRole) bool { return slices.Contains(dataEditors, role) }

// roleMayWrite reports whether the login behind r may write to path. Paths
// without a rule are left to their handlers.
func roleMayWrite(r *http.Request, path string) bool {
	for _, rw := range roleWrites {
		if strings.HasPrefix(path, rw.prefix) {
			claims, ok := auth.ClaimsFromContext(r.Context())
			return ok && slices.Contains(rw.roles, claims.AppRole)
		}
	}
	return true
}
