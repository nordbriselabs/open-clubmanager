package handlers

import (
	"net/http"
	"strings"
	"testing"
)

// The dialogs send a picked day as UTC midnight. It is saved on create and on
// update and loaded as the same day. The bare day is refused and saves nothing.
func TestDatesPickedInDialogs(t *testing.T) {
	const day, otherDay = "2025-01-02", "2024-02-29"
	utcMidnight := func(day string) string { return day + "T00:00:00.000Z" }

	h := newTestRouter(t)
	create := func(path string, body jsonObject) string {
		t.Helper()
		var row jsonObject
		if code := doJSON(t, h, http.MethodPost, path, body, &row); code != http.StatusCreated {
			t.Fatalf("POST %s: status %d", path, code)
		}
		return row["id"].(string)
	}
	member := create("/api/v2/members", jsonObject{"number": 1, "firstName": "Ada", "lastName": "Example", "email": "ada@example.org"})
	item := create("/api/v2/inventory/items", jsonObject{"name": "Tent", "category": "Camp", "quantity": 1, "location": "Shed"})

	fee := jsonObject{"memberId": member, "amount": 12, "year": 2025, "dueDate": utcMidnight(otherDay), "paidDate": nil}
	for _, tc := range []struct {
		name, path, field string
		body              jsonObject
		createOnly        bool
	}{
		{"transaction date", "/api/v2/finance/transactions", "date",
			jsonObject{"description": "Hall", "amount": 12, "type": "expense"}, false},
		{"fee due date", "/api/v2/finance/memberfees", "dueDate", fee, false},
		{"fee paid date", "/api/v2/finance/memberfees", "paidDate", fee, false},
		{"item purchase date", "/api/v2/inventory/items", "purchaseDate",
			jsonObject{"name": "Boat", "category": "Water", "quantity": 1, "location": "Pier"}, false},
		{"loan due date", "/api/v2/inventory/loans", "dueDate",
			jsonObject{"itemId": item, "memberId": member, "loanedAt": "2024-01-01T10:20:30.456Z", "notes": ""}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			list := func() map[string]jsonObject {
				t.Helper()
				var rows []jsonObject
				if code := doJSON(t, h, http.MethodGet, tc.path, nil, &rows); code != http.StatusOK {
					t.Fatalf("GET %s: status %d", tc.path, code)
				}
				byID := map[string]jsonObject{}
				for _, row := range rows {
					byID[row["id"].(string)] = row
				}
				return byID
			}
			// The dialogs send the whole form.
			with := func(form jsonObject, date string) jsonObject {
				body := jsonObject{}
				for k, v := range form {
					body[k] = v
				}
				body[tc.field] = date
				return body
			}
			checkDay := func(id, want string) {
				t.Helper()
				if got, _ := list()[id][tc.field].(string); !strings.HasPrefix(got, want+"T00:00:00") {
					t.Errorf("loaded %s = %q, want the day %s", tc.field, got, want)
				}
			}

			before := len(list())
			if code := doJSON(t, h, http.MethodPost, tc.path, with(tc.body, day), nil); code != http.StatusBadRequest {
				t.Errorf("create with the bare day: status %d, want 400", code)
			}
			if n := len(list()); n != before {
				t.Errorf("%d rows after the refused create, want %d", n, before)
			}

			var created jsonObject
			if code := doJSON(t, h, http.MethodPost, tc.path, with(tc.body, utcMidnight(day)), &created); code != http.StatusCreated {
				t.Fatalf("create: status %d, want 201", code)
			}
			id := created["id"].(string)
			checkDay(id, day)
			if tc.createOnly {
				return
			}

			row := list()[id]
			if code := doJSON(t, h, http.MethodPut, tc.path+"/"+id, with(row, otherDay), nil); code != http.StatusBadRequest {
				t.Errorf("update with the bare day: status %d, want 400", code)
			}
			checkDay(id, day)
			if code := doJSON(t, h, http.MethodPut, tc.path+"/"+id, with(row, utcMidnight(otherDay)), nil); code != http.StatusOK {
				t.Fatalf("update: status %d, want 200", code)
			}
			checkDay(id, otherDay)
		})
	}
}
