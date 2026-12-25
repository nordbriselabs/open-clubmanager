package handlers

import (
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// addBookedMaintenance adds the item i1 with the maintenance w1, whose cost is
// booked as the expense t9.
func addBookedMaintenance(t *testing.T, api *API) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO finance_transactions (id, date, description, type, amount_cents) VALUES ('t9', '2026-05-01', 'Repair', 'expense', 8000)`,
		`INSERT INTO inventory_items (id, name, category, quantity, location) VALUES ('i1', 'Boat', 'Water', 1, 'Shed')`,
		`INSERT INTO inventory_maintenance (id, item_id, performed_on, cost_cents, transaction_id) VALUES ('w1', 'i1', '2026-05-01', 8000, 't9')`,
	} {
		if _, err := activeConn(api).Exec(q); err != nil {
			t.Fatal(err)
		}
	}
}

// maintenanceRouter serves the API with the routes of the maintenance to
// tokens of any role.
func maintenanceRouter(api *API) http.Handler {
	router := chi.NewRouter()
	api.MountAPI(router, auth.MiddlewareAllowing(testJWTSecret, api.AllowAnonymous))
	r := router.With(auth.Middleware(testJWTSecret))
	r.Get("/api/v2/inventory/items/{id}/maintenance", api.ListItemMaintenance)
	r.Post("/api/v2/inventory/items/{id}/maintenance", api.RecordMaintenance)
	r.Put("/api/v2/inventory/items/{id}/status", api.SetItemStatus)
	return router
}

// checkMaintenance checks that a role sees w1 of addBookedMaintenance with its
// cost, and the id of the expense only if booking is set.
func checkMaintenance(t *testing.T, h http.Handler, role openapi.AppRole, booking bool) {
	t.Helper()
	var list []map[string]any
	if code := doJSONAs(t, h, testJWTSecret, role, "/api/v2/inventory/items/i1/maintenance", &list); code != http.StatusOK {
		t.Fatalf("%q: maintenance: %d", role, code)
	}
	want := map[string]any{"id": "w1", "itemId": "i1", "date": "2026-05-01", "cost": 80.0}
	if booking {
		want["transactionId"] = "t9"
	}
	i := slices.IndexFunc(list, func(m map[string]any) bool { return m["id"] == "w1" })
	if i < 0 || !reflect.DeepEqual(list[i], want) {
		t.Errorf("%q gets %v, want the maintenance %v", role, list, want)
	}
}

// The inventory is open to every account, the booking of a maintenance in the
// cash book is not (#716). The cost belongs to the inventory and stays.
func TestMaintenanceHidesBooking(t *testing.T) {
	api, _ := newPublicTestRouter(t, "$2a$10$configured")
	addBookedMaintenance(t, api)
	h := maintenanceRouter(api)
	for _, role := range financeRoles {
		checkMaintenance(t, h, role, true)
	}
	for _, role := range otherRoles {
		checkMaintenance(t, h, role, false)
	}
}

// On a device without the finances not even an administrator sees the booking.
func TestMaintenanceHidesBookingOfDevice(t *testing.T) {
	_, device, _ := newHouseholdClub(t)
	addBookedMaintenance(t, device.api)
	h := maintenanceRouter(device.api)
	for _, role := range slices.Concat(financeRoles, otherRoles) {
		checkMaintenance(t, h, role, false)
	}
}

// An account that does not see the booking keeps it when it saves the item,
// its status or a further maintenance.
func TestMaintenanceKeepsHiddenBooking(t *testing.T) {
	api, _ := newPublicTestRouter(t, "$2a$10$configured")
	addBookedMaintenance(t, api)
	h := maintenanceRouter(api)
	token := tokenFor(t, openapi.SECRETARY)
	for _, c := range []struct {
		method, path, body string
		want               int
	}{
		{http.MethodPut, "/status", `{"condition":"in_repair","intervalMonths":12}`, http.StatusOK},
		{http.MethodPost, "/maintenance", `{"date":"2026-06-01","cost":80,"condition":"ready"}`, http.StatusCreated},
		{http.MethodPut, "", `{"name":"Boat 2","category":"Water","quantity":1,"location":"Shed"}`, http.StatusOK},
	} {
		if rec := serve(h, c.method, "/api/v2/inventory/items/i1"+c.path, c.body, token); rec.Code != c.want {
			t.Fatalf("%s %q: %d %s", c.method, c.path, rec.Code, rec.Body)
		}
	}
	checkMaintenance(t, h, openapi.SECRETARY, false)
	checkMaintenance(t, h, openapi.TREASURER, true)
}
