package handlers

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// itemStatusAPI serves the status of one item, which has none stored yet.
type itemStatusAPI struct {
	*memberBankAPI
	item, path string
}

func newItemStatusAPI(t *testing.T) itemStatusAPI {
	t.Helper()
	b := newMemberBankAPI(t, true)
	b.router.(chi.Router).Put("/api/v2/inventory/items/{id}/status", func(w http.ResponseWriter, r *http.Request) {
		auth.Middleware(testJWTSecret)(http.HandlerFunc(b.api.SetItemStatus)).
			ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), openapi.BearerAuthScopes, []string{})))
	})
	item := b.must(openapi.ADMIN, http.MethodPost, "/api/v2/inventory/items",
		jsonObject{"name": "Boat", "category": "Water", "quantity": 1, "location": "Shed"})["id"].(string)
	b.clearOutbox()
	return itemStatusAPI{memberBankAPI: b, item: item, path: "/api/v2/inventory/items/" + item + "/status"}
}

// row returns the stored status, "none" without one.
func (b itemStatusAPI) row() string {
	b.t.Helper()
	var condition, updated string
	var months sql.NullInt64
	var next, deleted sql.NullString
	err := b.conn.QueryRow(`SELECT condition, interval_months, next_due_date, updated_at, deleted_at FROM inventory_item_status
		WHERE item_id = ?`, b.item).Scan(&condition, &months, &next, &updated, &deleted)
	if err == sql.ErrNoRows {
		return "none"
	}
	if err != nil {
		b.t.Fatal(err)
	}
	return fmt.Sprintf("%q %v %q %q %v", condition, months, next.String, updated, deleted)
}

// put sends an update that has to answer want and to record changes.
func (b itemStatusAPI) put(body, want jsonObject, changes ...map[string]any) {
	b.t.Helper()
	b.clearOutbox()
	if got := b.must(openapi.ADMIN, http.MethodPut, b.path, body); !reflect.DeepEqual(got, want) {
		b.t.Errorf("%v: answer is %v, want %v", body, got, want)
	}
	b.wantChanges(fmt.Sprint(body), changes...)
}

// Every field is accepted on its own and is the only one that changes and that
// is recorded for the sync. An update without any field changes nothing.
func TestItemStatusUpdateOfASingleField(t *testing.T) {
	b := newItemStatusAPI(t)
	all := jsonObject{"condition": "damaged", "intervalMonths": 12.0, "nextDue": "2024-05-06"}
	b.put(all, all, map[string]any{"item_id": b.item, "condition": "damaged", "interval_months": 12.0, "next_due_date": "2024-05-06T00:00:00.000Z"})
	for _, tc := range []struct {
		field string
		value any
		// column and recorded are the change recorded for the sync.
		column   string
		recorded any
	}{
		{"condition", "in_repair", "condition", "in_repair"},
		{"intervalMonths", 6.0, "interval_months", 6.0},
		{"intervalMonths", nil, "interval_months", nil},
		{"nextDue", "2024-06-07", "next_due_date", "2024-06-07T00:00:00.000Z"},
		{"nextDue", nil, "next_due_date", nil},
	} {
		b.must(openapi.ADMIN, http.MethodPut, b.path, all)
		want := maps.Clone(all)
		want[tc.field] = tc.value
		if tc.value == nil {
			delete(want, tc.field)
		}
		b.put(jsonObject{tc.field: tc.value}, want, map[string]any{tc.column: tc.recorded})
		before := b.row()
		b.put(jsonObject{}, want)
		if after := b.row(); after != before {
			t.Errorf("%s = %v, then {}: row is %s, want %s", tc.field, tc.value, after, before)
		}
	}
}

// Without a stored status an item is ready and has no schedule. A status
// deleted together with the item does not come back with it.
func TestItemStatusUpdateWithoutStoredStatus(t *testing.T) {
	b := newItemStatusAPI(t)
	b.put(jsonObject{}, jsonObject{"condition": "ready"})
	if got := b.row(); got != "none" {
		t.Errorf("{}: row is %s, want none", got)
	}
	b.put(jsonObject{"nextDue": "2024-05-06"}, jsonObject{"condition": "ready", "nextDue": "2024-05-06"},
		map[string]any{"item_id": b.item, "next_due_date": "2024-05-06T00:00:00.000Z"})

	b.exec(`UPDATE inventory_item_status SET condition = 'damaged', deleted_at = '2024-05-07T00:00:00.000Z'`)
	before := b.row()
	b.put(jsonObject{}, jsonObject{"condition": "ready"})
	if got := b.row(); got != before {
		t.Errorf("deleted, then {}: row is %s, want %s", got, before)
	}
	b.put(jsonObject{"intervalMonths": 12}, jsonObject{"condition": "ready", "intervalMonths": 12.0},
		map[string]any{"condition": "ready", "interval_months": 12.0, "next_due_date": nil, "deleted_at": nil})
}

// "Ready" is recorded once somebody chooses it, also for an item that is ready
// only by default, and not a second time.
func TestItemStatusUpdateWithChosenReady(t *testing.T) {
	ready := jsonObject{"condition": "ready"}
	t.Run("no stored status", func(t *testing.T) {
		b := newItemStatusAPI(t)
		b.put(ready, ready, map[string]any{"item_id": b.item, "condition": "ready"})
		b.put(ready, ready)
	})
	t.Run("status without a condition", func(t *testing.T) {
		b := newItemStatusAPI(t)
		b.must(openapi.ADMIN, http.MethodPut, b.path, jsonObject{"intervalMonths": 12})
		both := jsonObject{"condition": "ready", "intervalMonths": 12.0}
		b.put(ready, both, map[string]any{"condition": "ready"})
		b.put(ready, both)
	})
}

// Values of another device this version cannot read or does not know stay until
// somebody enters new ones, and the other fields stay editable.
func TestItemStatusUpdateKeepsForeignValues(t *testing.T) {
	b := newItemStatusAPI(t)
	b.put(jsonObject{"condition": "damaged"}, jsonObject{"condition": "damaged"}, map[string]any{"item_id": b.item, "condition": "damaged"})
	b.exec(`UPDATE inventory_item_status SET condition = 'lost', next_due_date = '31.12.2020'`)
	b.put(jsonObject{}, jsonObject{"condition": "lost"})
	b.put(jsonObject{"nextDue": nil}, jsonObject{"condition": "lost"})
	b.put(jsonObject{"intervalMonths": 12}, jsonObject{"condition": "lost", "intervalMonths": 12.0}, map[string]any{"interval_months": 12.0})
	if got := b.row(); !strings.Contains(got, `"31.12.2020"`) {
		t.Errorf("row is %s, want the unreadable date kept", got)
	}
	b.put(jsonObject{"nextDue": "2024-05-06"}, jsonObject{"condition": "lost", "intervalMonths": 12.0, "nextDue": "2024-05-06"},
		map[string]any{"next_due_date": "2024-05-06T00:00:00.000Z"})

	// A readable date in another form is not rewritten either.
	b.exec(`UPDATE inventory_item_status SET next_due_date = '2024-05-06'`)
	b.put(jsonObject{"condition": "ready"}, jsonObject{"condition": "ready", "intervalMonths": 12.0, "nextDue": "2024-05-06"},
		map[string]any{"condition": "ready"})
}

// An interval of another device that is not a whole number reads as none. It
// stays until a new one or null replaces it, and hides neither the other items
// nor the recorded maintenance.
func TestItemStatusUpdateWithUnreadableInterval(t *testing.T) {
	b := newItemStatusAPI(t)
	b.must(openapi.ADMIN, http.MethodPut, b.path, jsonObject{"condition": "damaged"})
	for _, value := range []any{12.5, "abc"} {
		stored := func(want any) {
			t.Helper()
			var got any
			if err := b.conn.QueryRow(`SELECT interval_months FROM inventory_item_status`).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Errorf("%v: interval is %v, want %v", value, got, want)
			}
		}
		damage := func() {
			b.exec(`UPDATE inventory_item_status SET condition = 'damaged', interval_months = ?, next_due_date = NULL`, value)
		}
		damage()
		b.put(jsonObject{}, jsonObject{"condition": "damaged"})
		b.put(jsonObject{"condition": "ready"}, jsonObject{"condition": "ready"}, map[string]any{"condition": "ready"})
		stored(value)

		ctx, now := context.Background(), time.Date(2024, 5, 6, 0, 0, 0, 0, time.UTC)
		states, err := b.api.store().MaintenanceStates(ctx, now, 30)
		if err != nil || len(states) != 1 || states[0].IntervalMonths != nil {
			t.Errorf("%v: states are %+v, %v, want the item without an interval", value, states, err)
		}
		if _, err := b.api.store().RecordMaintenance(ctx, b.item, store.MaintenanceInput{Date: now}); err != nil {
			t.Errorf("%v: record maintenance: %v", value, err)
		}
		stored(value)

		b.put(jsonObject{"intervalMonths": 6}, jsonObject{"condition": "ready", "intervalMonths": 6.0}, map[string]any{"interval_months": 6.0})
		damage()
		b.put(jsonObject{"intervalMonths": nil}, jsonObject{"condition": "damaged"}, map[string]any{"interval_months": nil})
		stored(nil)
	}
}

// A maintenance that sets the condition changes neither an interval that cannot
// be read nor the next date, which it cannot move without one.
func TestMaintenanceWithConditionKeepsUnreadableInterval(t *testing.T) {
	b := newItemStatusAPI(t)
	b.must(openapi.ADMIN, http.MethodPut, b.path, jsonObject{"condition": "damaged", "nextDue": "2024-06-07"})
	for _, value := range []any{12.5, "abc"} {
		b.exec(`UPDATE inventory_item_status SET condition = 'damaged', interval_months = ?`, value)
		b.clearOutbox()
		ready := store.ConditionReady
		if _, err := b.api.store().RecordMaintenance(context.Background(), b.item,
			store.MaintenanceInput{Date: time.Date(2024, 5, 6, 0, 0, 0, 0, time.UTC), Condition: &ready}); err != nil {
			t.Fatalf("%v: record maintenance: %v", value, err)
		}
		var condition, next string
		var interval any
		if err := b.conn.QueryRow(`SELECT condition, interval_months, next_due_date FROM inventory_item_status`).
			Scan(&condition, &interval, &next); err != nil {
			t.Fatal(err)
		}
		if condition != "ready" || interval != value || next != "2024-06-07T00:00:00.000Z" {
			t.Errorf("%v: status is %s, %v, %s, want ready with the interval and the date kept", value, condition, interval, next)
		}
		var ops int
		if err := b.conn.QueryRow(`SELECT COUNT(*) FROM sync_outbox
			WHERE op LIKE '%"inventory_item_status"%' AND (op LIKE '%interval_months%' OR op LIKE '%next_due_date%')`).Scan(&ops); err != nil {
			t.Fatal(err)
		}
		if ops != 0 {
			t.Errorf("%v: the interval or the date is sent", value)
		}
	}
}

// Nothing of a refused update is saved.
func TestItemStatusUpdateRefusesInvalidValues(t *testing.T) {
	b := newItemStatusAPI(t)
	b.must(openapi.ADMIN, http.MethodPut, b.path, jsonObject{"condition": "damaged", "intervalMonths": 12, "nextDue": "2024-05-06"})
	b.clearOutbox()
	stored := b.row()
	for _, body := range []jsonObject{
		{"nextDue": nil, "condition": nil},
		{"nextDue": nil, "condition": ""},
		{"nextDue": nil, "condition": "broken"},
		{"condition": "ready", "intervalMonths": 0},
		{"condition": "ready", "intervalMonths": 1201},
		{"condition": "ready", "nextDue": "07.06.2024"},
	} {
		if rec := b.send(openapi.ADMIN, http.MethodPut, b.path, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%v: %d %s, want 400", body, rec.Code, rec.Body)
		}
	}
	if rec := b.send(openapi.ADMIN, http.MethodPut, "/api/v2/inventory/items/unknown/status", jsonObject{}); rec.Code != http.StatusNotFound {
		t.Errorf("unknown item: %d %s, want 404", rec.Code, rec.Body)
	}
	if got := b.row(); got != stored {
		t.Errorf("row is %s, want %s", got, stored)
	}
	b.wantChanges("refused")
}

// The worst case: the item is reported as damaged while somebody changes only
// the interval. It must not become ready again.
func TestItemStatusUpdateKeepsConcurrentChanges(t *testing.T) {
	b := newItemStatusAPI(t)
	b.must(openapi.ADMIN, http.MethodPut, b.path, jsonObject{"intervalMonths": 12})
	b.clearOutbox()
	rec := b.putDuring(`UPDATE inventory_item_status SET condition = 'damaged', next_due_date = '2024-06-07T00:00:00.000Z'`,
		b.path, jsonObject{"intervalMonths": 6})
	if want := `{"condition":"damaged","intervalMonths":6,"nextDue":"2024-06-07"}`; rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want {
		t.Errorf("update: %d %s, want 200 %s", rec.Code, rec.Body, want)
	}
	if got := b.row(); !strings.Contains(got, `"damaged" {6 true} "2024-06-07T00:00:00.000Z"`) {
		t.Errorf("row is %s, want the changes of both", got)
	}
	b.wantChanges("update", map[string]any{"interval_months": 6.0})
}
