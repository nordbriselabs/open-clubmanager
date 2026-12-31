package handlers

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

const feeModelsPath = "/api/v2/fee-models"

// newFeeModelAPI also serves the fee models, which are not part of the
// generated routes.
func newFeeModelAPI(t *testing.T) *memberBankAPI {
	t.Helper()
	b := newMemberBankAPI(t, true)
	router := b.router.(chi.Router)
	wrap := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			auth.Middleware(testJWTSecret)(h).ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), openapi.BearerAuthScopes, []string{})))
		}
	}
	router.Get(feeModelsPath, wrap(b.api.ListFeeModels))
	router.Post(feeModelsPath, wrap(b.api.CreateFeeModel))
	router.Put(feeModelsPath+"/{id}", wrap(b.api.UpdateFeeModel))
	return b
}

// storedRow returns every column of the row with the id, as stored.
func (b *memberBankAPI) storedRow(table, id string) string {
	b.t.Helper()
	rows, err := b.conn.Query(`SELECT * FROM `+table+` WHERE id = ?`, id)
	if err != nil {
		b.t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		b.t.Fatal(err)
	}
	if !rows.Next() {
		b.t.Fatalf("no row %s in %s: %v", id, table, rows.Err())
	}
	values, targets := make([]any, len(columns)), make([]any, len(columns))
	for i := range values {
		targets[i] = &values[i]
	}
	if err := rows.Scan(targets...); err != nil {
		b.t.Fatal(err)
	}
	return fmt.Sprintf("%v %#v", columns, values)
}

// emptyUpdateChangesNothing sends {}, as the dialogs do when nothing was
// changed: the row keeps every column, updated_at included, and nothing is
// recorded for the sync.
func (b *memberBankAPI) emptyUpdateChangesNothing(what, table, path, id string) {
	b.t.Helper()
	// An old time, so that a write in the same millisecond shows.
	b.exec(`UPDATE `+table+` SET updated_at = '2020-01-01T00:00:00.000Z' WHERE id = ?`, id)
	b.clearOutbox()
	before := b.storedRow(table, id)
	if rec := b.send(openapi.ADMIN, http.MethodPut, path+"/"+id, jsonObject{}); rec.Code != http.StatusOK {
		b.t.Errorf("%s, then {}: %d %s, want 200", what, rec.Code, rec.Body)
	}
	if after := b.storedRow(table, id); after != before {
		b.t.Errorf("%s, then {}: row is %s, want %s", what, after, before)
	}
	b.wantChanges(what + ", then {}")
}

// The edit dialogs send only the fields that were changed. So every field must
// be accepted on its own: it is the only one that changes in the row and the
// only one recorded for the sync. Text is cleared with an empty string, optional
// dates and numbers with null. An update without any field changes nothing,
// whether the optional fields have a value or not.
func TestUpdateOfASingleField(t *testing.T) {
	const admin, day, later, stored = openapi.ADMIN, "2024-05-06T00:00:00Z", "2024-06-07T00:00:00Z", "2024-06-07T00:00:00.000Z"
	const fees, items, transactions = "/api/v2/finance/memberfees", "/api/v2/inventory/items", "/api/v2/finance/transactions"
	type change struct {
		field string
		value any
		// column and recorded are the expected change in sync_outbox.
		column   string
		recorded any
	}
	for _, tc := range []struct {
		name, path, table string
		// body creates the row with a value in every field.
		body    jsonObject
		changes []change
	}{
		{"fee", fees, "member_fees", jsonObject{"amount": 12, "dueDate": day, "paidDate": day, "description": "Fee", "year": 2024}, []change{
			{"amount", 15.5, "amount_cents", 1550.0},
			{"dueDate", later, "due_date", stored},
			{"paidDate", later, "paid_date", stored},
			{"paidDate", nil, "paid_date", nil},
			{"description", "Late", "description", "Late"},
			{"description", "", "description", ""},
			{"year", 2025.0, "year", 2025.0},
		}},
		{"transaction", transactions, "finance_transactions", jsonObject{"date": day, "description": "Hall", "amount": 12, "type": "expense", "category": "Rent", "notes": "paid"}, []change{
			{"date", later, "date", stored},
			{"description", "Attic", "description", "Attic"},
			{"amount", 15.5, "amount_cents", 1550.0},
			{"type", "income", "type", "income"},
			{"category", "Other", "category", "Other"},
			{"category", "", "category", ""},
			{"notes", "open", "notes", "open"},
			{"notes", "", "notes", ""},
		}},
		{"item", items, "inventory_items", jsonObject{"name": "Tent", "description": "Green", "serialNumber": "T1", "category": "Camp", "quantity": 1,
			"location": "Shed", "purchaseDate": day, "purchasePrice": 99.5}, []change{
			{"name", "Big tent", "name", "Big tent"},
			{"description", "Blue", "description", "Blue"},
			{"description", "", "description", ""},
			{"serialNumber", "T2", "serial_number", "T2"},
			{"serialNumber", "", "serial_number", ""},
			{"category", "Hall", "category", "Hall"},
			{"quantity", 2.0, "quantity", 2.0},
			{"location", "Attic", "location", "Attic"},
			{"purchaseDate", later, "purchase_date", stored},
			{"purchaseDate", nil, "purchase_date", nil},
			{"purchasePrice", 15.5, "purchase_price_cents", 1550.0},
			{"purchasePrice", nil, "purchase_price_cents", nil},
		}},
		{"fee model", feeModelsPath, "fee_models", jsonObject{"name": "Youth", "amount": 12, "interval": "yearly", "minAge": 6, "maxAge": 17, "proRata": true}, []change{
			{"name", "Children", "name", "Children"},
			{"amount", 15.5, "amount_cents", 1550.0},
			{"interval", "monthly", "interval", "monthly"},
			{"minAge", 0.0, "min_age", 0.0},
			{"minAge", nil, "min_age", nil},
			{"maxAge", 18.0, "max_age", 18.0},
			{"maxAge", nil, "max_age", nil},
			{"proRata", false, "pro_rata", 0.0},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newFeeModelAPI(t)
			if tc.path == fees {
				member, _ := b.member(1, "Grace")
				tc.body["memberId"] = member
				other, _ := b.member(2, "Ada")
				tc.changes = append(tc.changes, change{"memberId", other, "member_id", other})
			}
			id := b.must(admin, http.MethodPost, tc.path, tc.body)["id"].(string)
			path := tc.path + "/" + id
			b.emptyUpdateChangesNothing("every field set", tc.table, tc.path, id)
			for _, c := range tc.changes {
				b.must(admin, http.MethodPut, path, tc.body)
				want := b.only(tc.path)
				b.clearOutbox()
				b.must(admin, http.MethodPut, path, jsonObject{c.field: c.value})

				got := b.only(tc.path)
				if got[c.field] != c.value {
					t.Errorf("%s = %v, want %v", c.field, got[c.field], c.value)
				}
				for _, row := range []jsonObject{got, want} {
					// The member's name follows memberId.
					for _, field := range []string{c.field, "updatedAt", "member"} {
						delete(row, field)
					}
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s = %v: the other fields are %v, want %v", c.field, c.value, got, want)
				}
				b.wantChanges(c.field, jsonObject{c.column: c.recorded})
				b.emptyUpdateChangesNothing(fmt.Sprintf("%s = %v", c.field, c.value), tc.table, tc.path, id)
			}
		})
	}
}
