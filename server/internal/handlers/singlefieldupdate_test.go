package handlers

import (
	"net/http"
	"reflect"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// The edit dialogs send only the fields that were changed. So every field must
// be accepted on its own: it is the only one that changes in the row and the
// only one recorded for the sync. Text is cleared with an empty string, optional
// dates and numbers with null.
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
		name, path string
		// body creates the row with a value in every field.
		body    jsonObject
		changes []change
	}{
		{"fee", fees, jsonObject{"amount": 12, "dueDate": day, "paidDate": day, "description": "Fee", "year": 2024}, []change{
			{"amount", 15.5, "amount_cents", 1550.0},
			{"dueDate", later, "due_date", stored},
			{"paidDate", later, "paid_date", stored},
			{"paidDate", nil, "paid_date", nil},
			{"description", "Late", "description", "Late"},
			{"description", "", "description", ""},
			{"year", 2025.0, "year", 2025.0},
		}},
		{"transaction", transactions, jsonObject{"date": day, "description": "Hall", "amount": 12, "type": "expense", "category": "Rent", "notes": "paid"}, []change{
			{"date", later, "date", stored},
			{"description", "Attic", "description", "Attic"},
			{"amount", 15.5, "amount_cents", 1550.0},
			{"type", "income", "type", "income"},
			{"category", "Other", "category", "Other"},
			{"category", "", "category", ""},
			{"notes", "open", "notes", "open"},
			{"notes", "", "notes", ""},
		}},
		{"item", items, jsonObject{"name": "Tent", "description": "Green", "serialNumber": "T1", "category": "Camp", "quantity": 1,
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
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newMemberBankAPI(t, true)
			if tc.path == fees {
				member, _ := b.member(1, "Grace")
				tc.body["memberId"] = member
				other, _ := b.member(2, "Ada")
				tc.changes = append(tc.changes, change{"memberId", other, "member_id", other})
			}
			path := tc.path + "/" + b.must(admin, http.MethodPost, tc.path, tc.body)["id"].(string)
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
			}
		})
	}
}
