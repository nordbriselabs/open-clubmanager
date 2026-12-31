package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// The API marks a payment whose booking date cannot be read and refuses to
// assign it with a code of its own. Confirming all certain suggestions leaves
// it out and does the others, also a return with such a date. Once the date of
// the transaction is corrected, the payment can be assigned.
func TestAssignPaymentWithUnreadableBookingDate(t *testing.T) {
	const admin, day = openapi.ADMIN, "2024-05-06T00:00:00Z"
	ctx := context.Background()
	b := newMemberBankAPI(t, true)
	mount := b.router.(chi.Router)
	mount.Method(http.MethodGet, "/api/v2/reconciliation", asAdmin(t)(http.HandlerFunc(b.api.GetReconciliation)))
	mount.Method(http.MethodPost, "/api/v2/reconciliation/confirm-certain", asAdmin(t)(http.HandlerFunc(b.api.ConfirmCertainReconciliations)))
	mount.Method(http.MethodPost, "/api/v2/reconciliation/{id}/confirm", asAdmin(t)(http.HandlerFunc(b.api.ConfirmReconciliation)))

	st := b.api.store()
	// Each entry gets a suggestion rated certain by its reference to the fee
	// (the return) or the number of the member. The spoilt payment sorts
	// before the others, so it is the first to be confirmed.
	fees, entries := map[string]string{}, map[string]string{}
	for i, e := range []struct{ name, stored, paid, kind string }{
		{"spoilt", "0abc", "", "income"},
		{"return", "31.12.2020", day, "expense"},
		{"fine", "2024-06-02T00:00:00.000Z", "", "income"},
	} {
		body := jsonObject{"amount": 12, "dueDate": day, "year": 2024}
		number := []string{"4711", "4712", "4713"}[i]
		body["memberId"], _ = b.member(4711+i, "Grace"+number)
		if e.paid != "" {
			body["paidDate"] = e.paid
		}
		fees[e.name] = b.must(admin, http.MethodPost, "/api/v2/finance/memberfees", body)["id"].(string)
		bank := &store.BankEntry{IsReturn: e.kind == "expense"}
		if bank.IsReturn {
			id := fees[e.name]
			bank.EndToEndID = &id
		}
		tx, err := st.ImportTransaction(ctx, store.TransactionInput{Date: time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC),
			Description: "Mitglied " + number, Amount: 12, Type: e.kind}, bank, store.ImportKey{})
		if err != nil {
			t.Fatal(err)
		}
		entries[e.name] = tx.ID
		if _, err := b.conn.Exec(`UPDATE finance_transactions SET date = ? WHERE id = ?`, e.stored, tx.ID); err != nil {
			t.Fatal(err)
		}
	}

	load := func() map[string]reconEntryJSON {
		t.Helper()
		var res reconResponse
		if err := json.Unmarshal(b.send(admin, http.MethodGet, "/api/v2/reconciliation", nil).Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		byID := map[string]reconEntryJSON{}
		for _, e := range res.Entries {
			byID[e.TransactionID] = e
		}
		return byID
	}
	want := func(name, status string, unreadable bool) {
		t.Helper()
		if e := load()[entries[name]]; e.Status != status || e.DateUnreadable != unreadable {
			t.Errorf("%s: status %q, date unreadable %v, want %q, %v", name, e.Status, e.DateUnreadable, status, unreadable)
		}
	}
	for name := range entries {
		if s := load()[entries[name]].Suggestion; s == nil || s.Confidence != "certain" {
			t.Fatalf("suggestion for %s = %+v, want a certain one", name, s)
		}
	}
	want("spoilt", "open", true)
	want("fine", "open", false)

	assign := jsonObject{"allocations": []jsonObject{{"feeId": fees["spoilt"], "amount": 12}}}
	b.clearOutbox()
	rec := b.send(admin, http.MethodPost, "/api/v2/reconciliation/"+entries["spoilt"]+"/confirm", assign)
	var refused openapi.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &refused); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusUnprocessableEntity || refused.Code == nil || *refused.Code != "BOOKING_DATE_UNREADABLE" {
		t.Errorf("confirm = %d %s, want 422 BOOKING_DATE_UNREADABLE", rec.Code, rec.Body)
	}
	if n := b.ops(""); n != 0 {
		t.Errorf("%d changes recorded, want none", n)
	}

	if got := b.must(admin, http.MethodPost, "/api/v2/reconciliation/confirm-certain", nil)["confirmed"]; got != 2.0 {
		t.Errorf("confirmed = %v, want 2", got)
	}
	want("spoilt", "open", true)
	want("return", "reconciled", true)
	want("fine", "reconciled", false)

	b.must(admin, http.MethodPut, "/api/v2/finance/transactions/"+entries["spoilt"], jsonObject{"date": day})
	b.must(admin, http.MethodPost, "/api/v2/reconciliation/"+entries["spoilt"]+"/confirm", assign)
	want("spoilt", "reconciled", false)
	fee, err := st.GetFee(ctx, fees["spoilt"])
	if err != nil {
		t.Fatal(err)
	}
	if fee.PaidDate == nil || fee.PaidDate.Format(time.RFC3339) != day {
		t.Errorf("paid date = %v, want %s", fee.PaidDate, day)
	}
}
