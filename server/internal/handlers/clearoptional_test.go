package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

// changes returns the changed columns of every recorded change.
func (b *memberBankAPI) changes() []map[string]any {
	b.t.Helper()
	rows, err := b.conn.Query(`SELECT op FROM sync_outbox ORDER BY seq`)
	if err != nil {
		b.t.Fatal(err)
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			b.t.Fatal(err)
		}
		var o op.Op
		if err := json.Unmarshal([]byte(text), &o); err != nil {
			b.t.Fatal(err)
		}
		out = append(out, o.Set)
	}
	if err := rows.Err(); err != nil {
		b.t.Fatal(err)
	}
	return out
}

func (b *memberBankAPI) wantChanges(what string, want ...map[string]any) {
	b.t.Helper()
	if got := b.changes(); len(got) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got, want)) {
		b.t.Errorf("%s: recorded changes = %v, want %v", what, got, want)
	}
}

// only returns the single row the API lists at path.
func (b *memberBankAPI) only(path string) jsonObject {
	b.t.Helper()
	var rows []jsonObject
	if err := json.Unmarshal(b.send(openapi.ADMIN, http.MethodGet, path, nil).Body.Bytes(), &rows); err != nil {
		b.t.Fatal(err)
	}
	if len(rows) != 1 {
		b.t.Fatalf("%d rows at %s, want 1", len(rows), path)
	}
	return rows[0]
}

// An update clears an optional value with null and keeps it when the field is
// missing. null does not clear a mandatory date, nor a stored date that cannot
// be read. A row sent back as it was loaded changes nothing.
func TestUpdateClearsOptionalValues(t *testing.T) {
	const admin, day = openapi.ADMIN, "2024-05-06T00:00:00Z"
	const fees, items, loans, transactions = "/api/v2/finance/memberfees", "/api/v2/inventory/items", "/api/v2/inventory/loans", "/api/v2/finance/transactions"
	for _, tc := range []struct {
		name, path, table string
		// optional and mandatory map the JSON fields to their columns.
		optional, mandatory map[string]string
		// change is an update without any of the optional fields, changed
		// what it records.
		change, changed jsonObject
	}{
		{"fee", fees, "member_fees", map[string]string{"paidDate": "paid_date"}, map[string]string{"dueDate": "due_date"},
			jsonObject{"description": "Late"}, jsonObject{"description": "Late"}},
		{"item", items, "inventory_items", map[string]string{"purchaseDate": "purchase_date", "purchasePrice": "purchase_price_cents"}, nil,
			jsonObject{"name": "Big tent"}, jsonObject{"name": "Big tent"}},
		{"loan", loans, "inventory_loans", map[string]string{"dueDate": "due_date", "returnedAt": "returned_at"}, map[string]string{"loanedAt": "loaned_at"},
			jsonObject{"notes": "wet"}, jsonObject{"notes": "wet"}},
		{"transaction", transactions, "finance_transactions", nil, map[string]string{"date": "date"},
			jsonObject{"description": "Rent"}, jsonObject{"description": "Rent"}},
	} {
		// setup creates the row with a value in every field.
		setup := func(t *testing.T) (b *memberBankAPI, path string) {
			t.Helper()
			b = newMemberBankAPI(t, true)
			create := func(path string, body jsonObject) string {
				t.Helper()
				return b.must(admin, http.MethodPost, path, body)["id"].(string)
			}
			var id string
			switch tc.path {
			case transactions:
				id = create(transactions, jsonObject{"date": day, "description": "Hall", "amount": 12, "type": "expense"})
			case fees:
				member, _ := b.member(1, "Grace")
				id = create(fees, jsonObject{"memberId": member, "amount": 12, "dueDate": day, "paidDate": day, "description": "Fee", "year": 2024})
			default:
				id = create(items, jsonObject{"name": "Tent", "category": "Camp", "quantity": 1, "location": "Shed", "purchaseDate": day, "purchasePrice": 99.5})
			}
			if tc.path == loans {
				member, _ := b.member(1, "Grace")
				id = create(loans, jsonObject{"itemId": id, "memberId": member, "loanedAt": day, "dueDate": day, "notes": ""})
				b.clearOutbox()
				b.must(admin, http.MethodPut, loans+"/"+id, jsonObject{"returnedAt": day})
				b.wantChanges("return with nothing but the date", jsonObject{"returned_at": "2024-05-06T00:00:00.000Z"})
			}
			b.clearOutbox()
			return b, tc.path + "/" + id
		}

		t.Run(tc.name+" without the fields", func(t *testing.T) {
			b, path := setup(t)
			before := b.only(tc.path)
			saved := b.must(admin, http.MethodPut, path, tc.change)
			for field := range tc.optional {
				if before[field] == nil || saved[field] != before[field] {
					t.Errorf("%s = %v, want %v as before", field, saved[field], before[field])
				}
			}
			b.wantChanges("update", tc.changed)

			b.clearOutbox()
			b.must(admin, http.MethodPut, path, b.only(tc.path))
			b.wantChanges("sent back as loaded")
		})

		for field, column := range tc.optional {
			t.Run(tc.name+" "+field, func(t *testing.T) {
				b, path := setup(t)
				before := b.only(tc.path)
				saved := b.must(admin, http.MethodPut, path, jsonObject{field: nil})
				loaded := b.only(tc.path)
				for f := range tc.optional {
					want := before[f]
					if f == field {
						want = nil
					}
					if saved[f] != want || loaded[f] != want {
						t.Errorf("%s = %v, loaded again %v, want %v", f, saved[f], loaded[f], want)
					}
				}
				b.wantChanges("null", jsonObject{column: nil})

				b.clearOutbox()
				b.must(admin, http.MethodPut, path, loaded)
				b.must(admin, http.MethodPut, path, jsonObject{field: nil})
				b.wantChanges("sent back as loaded, then null again")

				b.must(admin, http.MethodPut, path, jsonObject{field: before[field]})
				if got := b.only(tc.path)[field]; got != before[field] {
					t.Errorf("%s = %v after entering it again, want %v", field, got, before[field])
				}

				b.clearOutbox()
				body := jsonObject{field: "soon"}
				for k, v := range tc.change {
					body[k] = v
				}
				if rec := b.send(admin, http.MethodPut, path, body); rec.Code != http.StatusBadRequest {
					t.Errorf("%s = soon: %d %s, want 400", field, rec.Code, rec.Body)
				}
				b.wantChanges("refused")
			})
			if column == "purchase_price_cents" {
				continue
			}
			t.Run(tc.name+" unreadable "+field, func(t *testing.T) {
				for _, text := range []string{"31.12.2020", "9999-12-31T23:59:59-05:00"} {
					b, path := setup(t)
					b.exec(`UPDATE `+tc.table+` SET `+column+` = ?`, text)
					for _, body := range []jsonObject{{field: nil}, {}} {
						if saved := b.must(admin, http.MethodPut, path, body); saved[field] != nil {
							t.Errorf("%v: %s = %v, want none", body, field, saved[field])
						}
						var stored string
						if err := b.conn.QueryRow(`SELECT COALESCE(` + column + `, '') FROM ` + tc.table).Scan(&stored); err != nil {
							t.Fatal(err)
						}
						if stored != text {
							t.Errorf("%v: stored %s = %q, want %q", body, field, stored, text)
						}
					}
					b.wantChanges(text)
				}
			})
		}

		for field := range tc.mandatory {
			t.Run(tc.name+" mandatory "+field, func(t *testing.T) {
				b, path := setup(t)
				before := b.only(tc.path)
				if saved := b.must(admin, http.MethodPut, path, jsonObject{field: nil}); before[field] != day || saved[field] != day {
					t.Errorf("%s = %v, then %v, want %v", field, before[field], saved[field], day)
				}
				b.wantChanges("null")
			})
		}
	}
}

// While the payments since the last returned debit cover a paid fee in full, its
// paid date cannot be cleared, and nothing else of the request is saved. What
// counts is the amount the fee would be saved with.
func TestClearPaidDateOfFeeWithPayments(t *testing.T) {
	const admin, day, fees = openapi.ADMIN, "2024-05-06T00:00:00Z", "/api/v2/finance/memberfees"
	ctx := context.Background()
	setup := func(t *testing.T, paid any) (b *memberBankAPI, id string, assign func(cents int64) string) {
		t.Helper()
		b = newMemberBankAPI(t, true)
		member, _ := b.member(1, "Grace")
		id = b.must(admin, http.MethodPost, fees, jsonObject{"memberId": member, "amount": 12, "dueDate": day, "paidDate": paid, "year": 2024})["id"].(string)
		return b, id, func(cents int64) string {
			t.Helper()
			st, kind := b.api.store(), "income"
			if cents < 0 {
				kind = "expense"
			}
			tx, err := st.ImportTransaction(ctx, store.TransactionInput{Date: time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC),
				Description: "Fee", Amount: 12, Type: kind}, &store.BankEntry{IsReturn: cents < 0}, store.ImportKey{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.ConfirmReconciliation(ctx, tx.ID, []store.Allocation{{FeeID: id, AmountCents: max(cents, -cents)}}); err != nil {
				t.Fatal(err)
			}
			b.clearOutbox()
			return tx.ID
		}
	}
	clearing := jsonObject{"paidDate": nil, "description": "Late"}
	refused := func(t *testing.T, b *memberBankAPI, id string, body jsonObject) {
		t.Helper()
		before := b.only(fees)
		rec := b.send(admin, http.MethodPut, fees+"/"+id, body)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"FEE_HAS_PAYMENTS"`) {
			t.Errorf("clearing: %d %s, want 409 FEE_HAS_PAYMENTS", rec.Code, rec.Body)
		}
		if after := b.only(fees); before["paidDate"] == nil || !reflect.DeepEqual(after, before) {
			t.Errorf("fee = %v, want %v unchanged", after, before)
		}
		b.wantChanges("refused")
	}
	saves := func(t *testing.T, b *memberBankAPI, id string, want jsonObject) {
		t.Helper()
		saved := b.must(admin, http.MethodPut, fees+"/"+id, clearing)
		if saved["paidDate"] != nil || saved["description"] != "Late" {
			t.Errorf("saved = %v, want no paid date and the description", saved)
		}
		b.wantChanges("saved", want)
	}

	t.Run("paid by the payment", func(t *testing.T) {
		b, id, assign := setup(t, nil)
		tx := assign(1200)
		refused(t, b, id, clearing)
		// Other fields can still be changed.
		b.must(admin, http.MethodPut, fees+"/"+id, jsonObject{"description": "Late"})
		b.wantChanges("description", jsonObject{"description": "Late"})

		// Taking the assignment back opens the fee.
		if _, err := b.api.store().ReopenReconciliation(ctx, tx); err != nil {
			t.Fatal(err)
		}
		if got := b.only(fees)["paidDate"]; got != nil {
			t.Errorf("paid date = %v after taking the payment back, want none", got)
		}
	})
	t.Run("rest paid by hand", func(t *testing.T) {
		b, id, assign := setup(t, nil)
		assign(500)
		saves(t, b, id, jsonObject{"description": "Late"}) // still open
		b.must(admin, http.MethodPut, fees+"/"+id, jsonObject{"paidDate": day})
		b.clearOutbox()
		saves(t, b, id, jsonObject{"paid_date": nil})

		// Only the rest is open for a direct debit and for a payment.
		debits, err := b.api.store().SEPACandidates(ctx)
		if err != nil || len(debits) != 1 || debits[0].FeeID != id || debits[0].AmountCents != 700 {
			t.Errorf("direct debits = %+v, %v, want one of 700", debits, err)
		}
		open, err := b.api.store().ReconcileFees(ctx)
		if err != nil || len(open) != 1 || !open[0].Open() || open[0].AmountCents-open[0].PaidCents != 700 {
			t.Errorf("fees to reconcile = %+v, %v, want one with 700 open", open, err)
		}
		assign(700)
		if b.only(fees)["paidDate"] == nil {
			t.Error("fee is open after the rest was paid")
		}
	})
	t.Run("amount raised above the payments", func(t *testing.T) {
		b, id, assign := setup(t, nil)
		assign(1200)
		saved := b.must(admin, http.MethodPut, fees+"/"+id, jsonObject{"paidDate": nil, "amount": 12.5})
		if saved["paidDate"] != nil || saved["amount"] != 12.5 {
			t.Errorf("saved = %v, want no paid date and the new amount", saved)
		}
		b.wantChanges("saved", jsonObject{"paid_date": nil, "amount_cents": float64(1250)})
	})
	t.Run("amount lowered to the payments", func(t *testing.T) {
		b, id, assign := setup(t, nil)
		assign(500)
		b.must(admin, http.MethodPut, fees+"/"+id, jsonObject{"paidDate": day})
		b.clearOutbox()
		refused(t, b, id, jsonObject{"paidDate": nil, "amount": 5})
	})
	t.Run("already open", func(t *testing.T) {
		b, id, assign := setup(t, nil)
		assign(500)
		saved := b.must(admin, http.MethodPut, fees+"/"+id, jsonObject{"paidDate": nil, "amount": 5})
		if saved["paidDate"] != nil || saved["amount"] != 5.0 {
			t.Errorf("saved = %v, want no paid date and the new amount", saved)
		}
	})
	t.Run("fee of 0 without payments", func(t *testing.T) {
		b, id, _ := setup(t, day)
		b.must(admin, http.MethodPut, fees+"/"+id, jsonObject{"amount": 0})
		b.clearOutbox()
		saves(t, b, id, jsonObject{"paid_date": nil, "description": "Late"})
	})
	t.Run("payment returned", func(t *testing.T) {
		b, id, assign := setup(t, nil)
		assign(1200)
		assign(-1200)
		b.must(admin, http.MethodPut, fees+"/"+id, jsonObject{"paidDate": day})
		b.clearOutbox()
		saves(t, b, id, jsonObject{"paid_date": nil, "description": "Late"})
	})
	t.Run("payment deleted", func(t *testing.T) {
		b, id, assign := setup(t, nil)
		tx := assign(1200)
		if err := b.api.store().DeleteTransaction(ctx, tx); err != nil {
			t.Fatal(err)
		}
		b.must(admin, http.MethodPut, fees+"/"+id, jsonObject{"paidDate": day})
		b.clearOutbox()
		saves(t, b, id, jsonObject{"paid_date": nil, "description": "Late"})
	})
	t.Run("unreadable date", func(t *testing.T) {
		b, id, assign := setup(t, nil)
		assign(1200)
		b.exec(`UPDATE member_fees SET paid_date = '31.12.2020'`)
		if saved := b.must(admin, http.MethodPut, fees+"/"+id, clearing); saved["paidDateUnreadable"] != true {
			t.Errorf("saved = %v, want the unreadable date kept", saved)
		}
		b.wantChanges("saved", jsonObject{"description": "Late"})
	})
	t.Run("unknown fee", func(t *testing.T) {
		b, _, assign := setup(t, nil)
		assign(1200)
		if rec := b.send(admin, http.MethodPut, fees+"/unknown", clearing); rec.Code != http.StatusNotFound {
			t.Errorf("unknown fee: %d %s, want 404", rec.Code, rec.Body)
		}
	})
}
