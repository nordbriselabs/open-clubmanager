package handlers

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// Loading a row, changing one field and sending everything back, as the
// dialogs do, keeps dates the app cannot read, although a mandatory one is
// loaded as the year 1. A date outside the years 0 to 9999 in UTC is refused
// for its field, and nothing is saved.
func TestSaveKeepsUnreadableDates(t *testing.T) {
	const admin, day = openapi.ADMIN, "2024-05-06T00:00:00Z"
	b := newMemberBankAPI(t, true)
	member, _ := b.member(1, "Grace")
	create := func(path string, body jsonObject) string {
		t.Helper()
		return b.must(admin, http.MethodPost, path, body)["id"].(string)
	}
	item := create("/api/v2/inventory/items", jsonObject{"name": "Tent", "category": "Camp", "quantity": 1, "location": "Shed", "purchaseDate": day})

	for _, tc := range []struct {
		name, path, id, table string
		columns, fields       []string
		change                jsonObject
	}{
		{"transaction", "/api/v2/finance/transactions",
			create("/api/v2/finance/transactions", jsonObject{"date": day, "description": "Hall", "amount": 12, "type": "expense"}),
			"finance_transactions", []string{"date"}, []string{"date"}, jsonObject{"description": "Rent"}},
		{"fee", "/api/v2/finance/memberfees",
			create("/api/v2/finance/memberfees", jsonObject{"memberId": member, "amount": 12, "dueDate": day, "paidDate": day, "year": 2024}),
			"member_fees", []string{"due_date", "paid_date"}, []string{"dueDate", "paidDate"}, jsonObject{"description": "Late"}},
		{"item", "/api/v2/inventory/items", item,
			"inventory_items", []string{"purchase_date"}, []string{"purchaseDate"}, jsonObject{"name": "Big tent"}},
		{"loan", "/api/v2/inventory/loans",
			create("/api/v2/inventory/loans", jsonObject{"itemId": item, "memberId": member, "loanedAt": day, "dueDate": day, "notes": ""}),
			"inventory_loans", []string{"loaned_at", "due_date", "returned_at"}, []string{"loanedAt", "dueDate", "returnedAt"}, jsonObject{"notes": "wet"}},
	} {
		for _, text := range []string{"31.12.2020", "9999-12-31T23:59:59-05:00"} {
			t.Run(tc.name+" "+text, func(t *testing.T) {
				b.t = t
				for _, c := range tc.columns {
					if _, err := b.conn.Exec(`UPDATE `+tc.table+` SET `+c+` = ? WHERE id = ?`, text, tc.id); err != nil {
						t.Fatal(err)
					}
				}
				check := func(step string, changes int) {
					t.Helper()
					for _, c := range tc.columns {
						var stored string
						if err := b.conn.QueryRow(`SELECT COALESCE(`+c+`, '') FROM `+tc.table+` WHERE id = ?`, tc.id).Scan(&stored); err != nil {
							t.Fatal(err)
						}
						if stored != text {
							t.Errorf("%s: %s = %q, want %q", step, c, stored, text)
						}
					}
					if n := b.ops(""); n != changes {
						t.Errorf("%s: %d changes recorded, want %d", step, n, changes)
					}
				}

				b.clearOutbox()
				for _, field := range tc.fields {
					rec := b.send(admin, http.MethodPut, tc.path+"/"+tc.id, jsonObject{field: "0000-01-01T00:00:00+05:00"})
					var resp openapi.ErrorResponse
					if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
						t.Fatal(err)
					}
					if rec.Code != http.StatusBadRequest || resp.Fields == nil || len(*resp.Fields) != 1 ||
						(*resp.Fields)[0].Field != field || (*resp.Fields)[0].Code != "invalid" {
						t.Errorf("%s: %d %s, want 400 with the field invalid", field, rec.Code, rec.Body)
					}
				}
				check("refused", 0)

				var rows []jsonObject
				if err := json.Unmarshal(b.send(admin, http.MethodGet, tc.path, nil).Body.Bytes(), &rows); err != nil {
					t.Fatal(err)
				}
				if len(rows) != 1 {
					t.Fatalf("%d rows, want 1", len(rows))
				}
				for k, v := range tc.change {
					rows[0][k] = v.(string) + " " + text
				}
				b.must(admin, http.MethodPut, tc.path+"/"+tc.id, rows[0])
				check("saved", 1)
			})
		}
	}
}
