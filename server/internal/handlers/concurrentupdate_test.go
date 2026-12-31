package handlers

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// putDuring sends an update during a change (sendDuring).
func (b *memberBankAPI) putDuring(change, path string, body any) *httptest.ResponseRecorder {
	b.t.Helper()
	return b.sendDuring(change, http.MethodPut, path, body)
}

// sendDuring sends a request while another connection holds the write lock with
// an uncommitted change, and commits it once the request waits for the lock. So
// the row changes after the request arrived and before it is written.
func (b *memberBankAPI) sendDuring(change, method, path string, body any) *httptest.ResponseRecorder {
	b.t.Helper()
	var file string
	if err := b.conn.QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&file); err != nil {
		b.t.Fatal(err)
	}
	other, err := sql.Open("sqlite", "file:"+file+"?_txlock=immediate&_pragma=busy_timeout(5000)")
	if err != nil {
		b.t.Fatal(err)
	}
	defer other.Close()
	tx, err := other.Begin()
	if err != nil {
		b.t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(change); err != nil {
		b.t.Fatal(err)
	}

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- b.send(openapi.ADMIN, method, path, body) }()
	// Reads do not wait for the lock and are over at once. A connection in use
	// for 200 ms is the one that waits to write.
	giveUp := time.Now().Add(4 * time.Second)
	for busySince := time.Now(); time.Since(busySince) < 200*time.Millisecond; time.Sleep(time.Millisecond) {
		if b.conn.Stats().InUse == 0 {
			busySince = time.Now()
		}
		if time.Now().After(giveUp) {
			b.t.Fatal("the request did not wait for the write lock")
		}
	}
	if err := tx.Commit(); err != nil {
		b.t.Fatal(err)
	}
	return <-done
}

// An update writes only the fields of the request: a row that changes while
// the request runs, by a sync or a direct debit run, keeps the new values.
func TestUpdateKeepsConcurrentChanges(t *testing.T) {
	const admin, day, later = openapi.ADMIN, "2024-05-06T00:00:00Z", "2024-06-07T00:00:00Z"
	const fees, items, loans, transactions = "/api/v2/finance/memberfees", "/api/v2/inventory/items", "/api/v2/inventory/loans", "/api/v2/finance/transactions"
	create := func(b *memberBankAPI, path string, body jsonObject) string {
		b.t.Helper()
		return b.must(admin, http.MethodPost, path, body)["id"].(string)
	}
	for _, tc := range []struct {
		name, path string
		create     func(b *memberBankAPI) string
		// change changes every field the request body leaves out, to want.
		change     string
		body, want jsonObject
	}{
		{"fee", fees, func(b *memberBankAPI) string {
			member, _ := b.member(1, "Grace")
			return create(b, fees, jsonObject{"memberId": member, "amount": 12, "dueDate": day, "year": 2024})
		},
			`UPDATE member_fees SET paid_date = '2024-06-07T00:00:00.000Z', amount_cents = 1500, due_date = '2024-06-07T00:00:00.000Z', year = 2025`,
			jsonObject{"description": "Late"}, jsonObject{"paidDate": later, "amount": 15.0, "dueDate": later, "year": 2025.0}},
		{"transaction", transactions, func(b *memberBankAPI) string {
			return create(b, transactions, jsonObject{"date": day, "description": "Hall", "amount": 12, "type": "expense"})
		},
			`UPDATE finance_transactions SET date = '2024-06-07T00:00:00.000Z', amount_cents = 1500, type = 'income', category = 'Rent', notes = 'paid'`,
			jsonObject{"description": "Late"}, jsonObject{"date": later, "amount": 15.0, "type": "income", "category": "Rent", "notes": "paid"}},
		{"item", items, func(b *memberBankAPI) string {
			return create(b, items, jsonObject{"name": "Tent", "category": "Camp", "quantity": 1, "location": "Shed"})
		},
			`UPDATE inventory_items SET name = 'Big tent', serial_number = 'T1', category = 'Hall', quantity = 2, location = 'Attic',
				purchase_date = '2024-06-07T00:00:00.000Z', purchase_price_cents = 9950`,
			jsonObject{"description": "Late"}, jsonObject{"name": "Big tent", "serialNumber": "T1", "category": "Hall", "quantity": 2.0,
				"location": "Attic", "purchaseDate": later, "purchasePrice": 99.5}},
		{"loan", loans, func(b *memberBankAPI) string {
			member, _ := b.member(1, "Grace")
			item := create(b, items, jsonObject{"name": "Tent", "category": "Camp", "quantity": 1, "location": "Shed"})
			return create(b, loans, jsonObject{"itemId": item, "memberId": member, "loanedAt": day, "notes": ""})
		},
			`UPDATE inventory_loans SET loaned_at = '2024-06-07T00:00:00.000Z', due_date = '2024-06-07T00:00:00.000Z', returned_at = '2024-06-07T00:00:00.000Z'`,
			jsonObject{"notes": "Late"}, jsonObject{"loanedAt": later, "dueDate": later, "returnedAt": later}},
		{"fee model", feeModelsPath, func(b *memberBankAPI) string {
			return create(b, feeModelsPath, jsonObject{"name": "Youth", "amount": 12, "interval": "yearly", "maxAge": 17})
		},
			`UPDATE fee_models SET amount_cents = 1500, interval = 'monthly', min_age = 6, max_age = 18, pro_rata = 1`,
			jsonObject{"name": "Children"}, jsonObject{"amount": 15.0, "interval": "monthly", "minAge": 6.0, "maxAge": 18.0, "proRata": true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newFeeModelAPI(t)
			path := tc.path + "/" + tc.create(b)
			b.clearOutbox()
			if rec := b.putDuring(tc.change, path, tc.body); rec.Code != http.StatusOK {
				t.Fatalf("update: %d %s, want 200", rec.Code, rec.Body)
			}
			got := b.only(tc.path)
			for _, fields := range []jsonObject{tc.want, tc.body} {
				for field, want := range fields {
					if got[field] != want {
						t.Errorf("%s = %v, want %v", field, got[field], want)
					}
				}
			}
			b.wantChanges("update", tc.body)
		})
	}
}

// Whether payments forbid clearing the paid date of a fee is decided by the
// fee as it is when the update is written.
func TestClearPaidDateDuringConcurrentChange(t *testing.T) {
	const admin, day, fees = openapi.ADMIN, "2024-05-06T00:00:00Z", "/api/v2/finance/memberfees"
	// setup creates a paid fee of 12 to which a payment of 5 is assigned.
	setup := func(t *testing.T) (b *memberBankAPI, path string) {
		t.Helper()
		ctx := context.Background()
		b = newMemberBankAPI(t, true)
		member, _ := b.member(1, "Grace")
		id := b.must(admin, http.MethodPost, fees, jsonObject{"memberId": member, "amount": 12, "dueDate": day, "year": 2024})["id"].(string)
		tx, err := b.api.store().ImportTransaction(ctx, store.TransactionInput{Date: time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC),
			Description: "Fee", Amount: 5, Type: "income"}, &store.BankEntry{}, store.ImportKey{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.api.store().ConfirmReconciliation(ctx, tx.ID, []store.Allocation{{FeeID: id, AmountCents: 500}}); err != nil {
			t.Fatal(err)
		}
		b.must(admin, http.MethodPut, fees+"/"+id, jsonObject{"paidDate": day})
		b.clearOutbox()
		return b, fees + "/" + id
	}

	t.Run("amount lowered to the payments", func(t *testing.T) {
		b, path := setup(t)
		rec := b.putDuring(`UPDATE member_fees SET amount_cents = 500`, path, jsonObject{"paidDate": nil})
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"FEE_HAS_PAYMENTS"`) {
			t.Errorf("clearing: %d %s, want 409 FEE_HAS_PAYMENTS", rec.Code, rec.Body)
		}
		if got := b.only(fees); got["paidDate"] != day || got["amount"] != 5.0 {
			t.Errorf("fee = %v, want it paid and with the new amount", got)
		}
		b.wantChanges("refused")
	})
	t.Run("paid meanwhile, date not sent", func(t *testing.T) {
		b, path := setup(t)
		b.exec(`UPDATE member_fees SET paid_date = NULL, amount_cents = 500`)
		rec := b.putDuring(`UPDATE member_fees SET paid_date = '2024-05-06T00:00:00.000Z'`, path, jsonObject{"description": "Late"})
		if rec.Code != http.StatusOK {
			t.Errorf("description: %d %s, want 200", rec.Code, rec.Body)
		}
		if got := b.only(fees); got["paidDate"] != day || got["description"] != "Late" {
			t.Errorf("fee = %v, want it paid and with the description", got)
		}
		b.wantChanges("description", jsonObject{"description": "Late"})
	})
}
