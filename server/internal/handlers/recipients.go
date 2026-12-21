package handlers

import (
	"encoding/csv"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/csvsafe"
	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// mailRecipientJSON is a selected member. Email is set in withEmail; the
// postal address only in withoutEmail (for a letter list), so the e-mail list
// carries no more contact data than it needs.
type mailRecipientJSON struct {
	honorMemberJSON
	Email      string  `json:"email,omitempty"`
	Street     *string `json:"street,omitempty"`
	PostalCode *string `json:"postalCode,omitempty"`
	City       *string `json:"city,omitempty"`
}

type mailRecipientsJSON struct {
	WithEmail    []mailRecipientJSON `json:"withEmail"`
	WithoutEmail []mailRecipientJSON `json:"withoutEmail"`
}

// splitIDs reads a comma separated id list; blanks are dropped.
func splitIDs(s string) []string {
	out := []string{}
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ListMailRecipients selects members to write to:
// GET /api/v2/mail-recipients?groupIds=&sectionIds=&roleIds=&status=active|former|all&feeOpen=true
// &format=json|csv&list=email|letter.
// The app sends nothing: the desktop UI copies the addresses (BCC), opens
// mailto: or downloads the CSV. Reading needs the member core and contact
// scopes; the fee filter also needs a role and device that may see finances.
func (a *API) ListMailRecipients(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.scopeAccess(w, r, false, "member contact data", db.ScopeMembersCore, db.ScopeMembersContact) {
		return
	}
	// Contact data must not stay in any cache, whatever the format.
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	f := store.RecipientFilter{
		GroupIDs: splitIDs(q.Get("groupIds")), SectionIDs: splitIDs(q.Get("sectionIds")), RoleIDs: splitIDs(q.Get("roleIds")),
		Status: q.Get("status"),
	}
	if f.Status != "" && f.Status != store.StatusActive && f.Status != store.StatusFormer && f.Status != store.StatusAll {
		badRequest(w, "status must be active, former or all")
		return
	}
	switch q.Get("feeOpen") {
	case "", "false":
	case "true":
		f.FeeOpen = true
	default:
		badRequest(w, "feeOpen must be true or false")
		return
	}
	format, list := q.Get("format"), q.Get("list")
	if format != "" && format != "json" && format != "csv" {
		badRequest(w, "format must be json or csv")
		return
	}
	if format == "csv" && list != "email" && list != "letter" {
		badRequest(w, "list must be email or letter")
		return
	}
	if f.FeeOpen && !a.feeFilterAllowed(w, r) {
		return
	}

	recipients, err := st.MailRecipients(r.Context(), f)
	if err != nil {
		writeStoreError(w, err, "", "failed to select recipients")
		return
	}
	out := mailRecipientsJSON{WithEmail: []mailRecipientJSON{}, WithoutEmail: []mailRecipientJSON{}}
	for _, rc := range recipients {
		j := mailRecipientJSON{honorMemberJSON: honorMemberJSON{ID: rc.ID, Number: rc.Number,
			FirstName: rc.FirstName, LastName: rc.LastName}}
		if rc.Email != nil {
			j.Email = *rc.Email
			out.WithEmail = append(out.WithEmail, j)
		} else {
			j.Street, j.PostalCode, j.City = rc.Street, rc.PostalCode, rc.City
			out.WithoutEmail = append(out.WithoutEmail, j)
		}
	}
	if format == "csv" {
		writeRecipientsCSV(w, out, list)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// feeFilterAllowed checks the "fee open" filter, which reveals finance data:
// only roles that see finances, on a device that may read them.
func (a *API) feeFilterAllowed(w http.ResponseWriter, r *http.Request) bool {
	claims, ok := auth.ClaimsFromContext(r.Context())
	if ok && slices.Contains(financeEditors, claims.AppRole) && a.collab.CanRead(r.Context(), db.ScopeFinance) {
		return true
	}
	code := "FORBIDDEN"
	writeJSON(w, http.StatusForbidden, openapi.ErrorResponse{Code: &code, Error: "your role may not filter by open fees"})
	return false
}

func writeRecipientsCSV(w http.ResponseWriter, out mailRecipientsJSON, list string) {
	deref := func(s *string) string {
		if s == nil {
			return ""
		}
		return csvsafe.Cell(*s)
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+list+`-list.csv"`)
	cw := csv.NewWriter(w)
	if list == "email" {
		_ = cw.Write([]string{"number", "firstName", "lastName", "email"})
		for _, m := range out.WithEmail {
			_ = cw.Write([]string{strconv.Itoa(m.Number), csvsafe.Cell(m.FirstName), csvsafe.Cell(m.LastName), csvsafe.Cell(m.Email)})
		}
	} else {
		_ = cw.Write([]string{"number", "firstName", "lastName", "street", "postalCode", "city"})
		for _, m := range out.WithoutEmail {
			_ = cw.Write([]string{strconv.Itoa(m.Number), csvsafe.Cell(m.FirstName), csvsafe.Cell(m.LastName),
				deref(m.Street), deref(m.PostalCode), deref(m.City)})
		}
	}
	cw.Flush()
}
