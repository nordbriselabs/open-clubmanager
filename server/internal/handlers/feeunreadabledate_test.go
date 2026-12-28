package handlers

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// The API marks a fee whose paid date cannot be read as paid without a date.
// The report and the reconciliation do not ask for it again, and a new date
// replaces the text.
func TestFeeWithUnreadablePaidDate(t *testing.T) {
	const admin, day = openapi.ADMIN, "2024-05-06T00:00:00Z"
	for _, text := range []string{"31.12.2020", "9999-12-31T23:59:59-05:00"} {
		t.Run(text, func(t *testing.T) {
			b := newMemberBankAPI(t, true)
			mount := b.router.(chi.Router)
			mount.Method(http.MethodGet, "/api/v2/reports/outstanding-fees", asAdmin(t)(http.HandlerFunc(b.api.OutstandingFeesReport)))
			mount.Method(http.MethodGet, "/api/v2/reconciliation", asAdmin(t)(http.HandlerFunc(b.api.GetReconciliation)))
			member, _ := b.member(1, "Grace")
			created := b.must(admin, http.MethodPost, "/api/v2/finance/memberfees",
				jsonObject{"memberId": member, "amount": 12, "dueDate": day, "year": 2024})
			if created["paidDateUnreadable"] != false {
				t.Errorf("new fee: %v, want paidDateUnreadable false", created)
			}
			report := func() string {
				t.Helper()
				rec := b.send(admin, http.MethodGet, "/api/v2/reports/outstanding-fees?from=2024-01-01&to=2024-12-31&format=csv&lang=de", nil)
				if rec.Code != http.StatusOK {
					t.Fatalf("report: %d %s", rec.Code, rec.Body)
				}
				return rec.Body.String()
			}
			if got := report(); !strings.Contains(got, "Grace") {
				t.Errorf("report without a paid date = %q, want the fee", got)
			}
			if _, err := b.conn.Exec(`UPDATE member_fees SET paid_date = ?`, text); err != nil {
				t.Fatal(err)
			}

			var fees []jsonObject
			if err := json.Unmarshal(b.send(admin, http.MethodGet, "/api/v2/finance/memberfees", nil).Body.Bytes(), &fees); err != nil {
				t.Fatal(err)
			}
			if len(fees) != 1 || fees[0]["paidDateUnreadable"] != true || fees[0]["paidDate"] != nil {
				t.Errorf("fees = %v, want one with paidDateUnreadable and no paidDate", fees)
			}
			if got := report(); strings.Contains(got, "Grace") {
				t.Errorf("report = %q, want the fee missing", got)
			}
			recon, _ := b.must(admin, http.MethodGet, "/api/v2/reconciliation", nil)["fees"].([]any)
			if len(recon) != 1 {
				t.Fatalf("reconciliation fees = %v, want one", recon)
			}
			f, _ := recon[0].(jsonObject)
			if f["open"] != false || f["paid"] != 12.0 || f["paidDateUnreadable"] != true || f["paidDate"] != nil {
				t.Errorf("reconciliation: %v, want the fee paid", f)
			}

			saved := b.must(admin, http.MethodPut, "/api/v2/finance/memberfees/"+created["id"].(string), jsonObject{"paidDate": day})
			if saved["paidDateUnreadable"] != false || saved["paidDate"] != day {
				t.Errorf("saved with a date: %v", saved)
			}
		})
	}
}
