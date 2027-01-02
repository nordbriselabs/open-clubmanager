package handlers

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// allRows returns every row of the table with every column, as stored.
func (b *memberBankAPI) allRows(table string) string {
	b.t.Helper()
	rows, err := b.conn.Query(`SELECT * FROM ` + table + ` ORDER BY rowid`)
	if err != nil {
		b.t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		b.t.Fatal(err)
	}
	out := []string{}
	for rows.Next() {
		values, targets := make([]any, len(columns)), make([]any, len(columns))
		for i := range values {
			targets[i] = &values[i]
		}
		if err := rows.Scan(targets...); err != nil {
			b.t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%#v", values))
	}
	if err := rows.Err(); err != nil {
		b.t.Fatal(err)
	}
	return strings.Join(out, "\n")
}

// A misspelled field must not look saved: a missing field means "unchanged", so
// the server refuses a request with a field it does not know and saves nothing
// of it. The same request without that field is saved.
func TestUnknownFieldsAreRefused(t *testing.T) {
	const admin = openapi.ADMIN
	type server struct {
		*memberBankAPI
		// path is the one of the stored row.
		path string
	}
	created := func(b *memberBankAPI, path string, body jsonObject) server {
		b.t.Helper()
		return server{b, path + "/" + b.must(admin, http.MethodPost, path, body)["id"].(string)}
	}
	setting := func(t *testing.T, s clubSetting) server {
		t.Helper()
		b := newClubSettingsAPI(t)
		b.must(admin, http.MethodPut, s.path, s.body)
		return server{b, s.path}
	}
	for _, tc := range []struct {
		table string
		// setup stores a row with a value in every field.
		setup func(t *testing.T) server
		// edit is a valid update of the row.
		edit jsonObject
		// create is where the valid new row full is posted, "" for the
		// settings and the item status, which are only ever updated.
		create string
		full   jsonObject
	}{
		{"events", func(t *testing.T) server {
			b := newEventAPI(t)
			return server{b.memberBankAPI, b.path}
		}, jsonObject{"title": "Party"}, eventsPath,
			jsonObject{"title": "Party", "category": "festival", "start": "2026-07-04T14:00:00Z", "end": "2026-07-04T22:00:00Z"}},
		{"tasks", func(t *testing.T) server {
			b := newTaskAPI(t)
			return server{b.memberBankAPI, b.path}
		}, jsonObject{"title": "Rake"}, tasksPath, jsonObject{"title": "Rake"}},
		{"fee_models", func(t *testing.T) server {
			return created(newFeeModelAPI(t), feeModelsPath,
				jsonObject{"name": "Adults", "amount": 120, "interval": "yearly", "minAge": 18, "maxAge": 99, "proRata": true})
		}, jsonObject{"amount": 130}, feeModelsPath, jsonObject{"name": "Youth", "amount": 60, "interval": "yearly"}},
		{"donors", func(t *testing.T) server {
			return created(newDonorTypeAPI(t), donorsPath, fullDonor())
		}, jsonObject{"city": "Husum"}, donorsPath, jsonObject{"name": "Dock Ltd"}},
		{"qualification_types", func(t *testing.T) server {
			return created(newDonorTypeAPI(t), qualTypesPath, fullQualType())
		}, jsonObject{"validityMonths": 24}, qualTypesPath, jsonObject{"name": "First aid"}},
		{"sepa_creditor", func(t *testing.T) server { return setting(t, clubSettings()[0]) }, jsonObject{"name": "New club"}, "", nil},
		{"donation_settings", func(t *testing.T) server { return setting(t, clubSettings()[1]) }, jsonObject{"place": "Kiel"}, "", nil},
		{"inventory_item_status", func(t *testing.T) server {
			b := newItemStatusAPI(t)
			b.must(admin, http.MethodPut, b.path, jsonObject{"condition": "damaged", "intervalMonths": 12, "nextDue": "2024-05-06"})
			return server{b.memberBankAPI, b.path}
		}, jsonObject{"condition": "ready"}, "", nil},
	} {
		check := func(t *testing.T, b server, method, path string, body jsonObject) {
			b.clearOutbox()
			before := b.allRows(tc.table)
			if before == "" {
				t.Fatalf("no row in %s", tc.table)
			}
			unknown := with(body, "titel", "Typo")
			if rec := b.send(admin, method, path, unknown); rec.Code != http.StatusBadRequest {
				t.Errorf("%v: %d %s, want 400", unknown, rec.Code, rec.Body)
			}
			if after := b.allRows(tc.table); after != before {
				t.Errorf("%v: rows are %s, want %s", unknown, after, before)
			}
			b.wantChanges("refused")

			b.must(admin, method, path, body)
			if b.allRows(tc.table) == before || len(b.changes()) == 0 {
				t.Errorf("%v: nothing was saved without the unknown field", body)
			}
		}
		t.Run("PUT "+tc.table, func(t *testing.T) {
			b := tc.setup(t)
			check(t, b, http.MethodPut, b.path, tc.edit)
		})
		if tc.create != "" {
			t.Run("POST "+tc.table, func(t *testing.T) {
				check(t, tc.setup(t), http.MethodPost, tc.create, tc.full)
			})
		}
	}
}
