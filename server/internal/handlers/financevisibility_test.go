package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

// What an account must be allowed to read to see the conflicts of a table.
const (
	needsNothing = "nothing"
	needsContact = "contact data"
	needsFinance = "finance"
	needsBank    = "finance and bank data"
)

// conflictNeeds lists the tables of db.UniqueColumns. A new one fails the
// tests until it is entered here.
var conflictNeeds = map[string]string{
	"members":              needsNothing,
	"member_contacts":      needsContact,
	"roles":                needsNothing,
	"groups":               needsNothing,
	"sections":             needsNothing,
	"qualification_types":  needsNothing,
	"member_sepa_mandates": needsBank,
	"fee_models":           needsFinance,
}

var (
	financeRoles = []openapi.AppRole{openapi.ADMIN, openapi.TREASURER}
	otherRoles   = []openapi.AppRole{openapi.SECRETARY, openapi.TRAINER, openapi.READONLY, "GUEST", ""}
)

// conflictTables returns the tables of db.UniqueColumns, sorted, whose
// conflicts are visible to an account that may read what is given.
func conflictTables(t *testing.T, contact, finance, bank bool) []string {
	t.Helper()
	out := []string{}
	for _, u := range dbpkg.UniqueColumns {
		need, ok := conflictNeeds[u.Table]
		if !ok {
			t.Fatalf("%s is missing in conflictNeeds", u.Table)
		}
		if need == needsNothing || need == needsContact && contact || need == needsFinance && finance || need == needsBank && finance && bank {
			out = append(out, u.Table)
		}
	}
	slices.Sort(out)
	return out
}

// addConflicts flags one row for every unique column.
func addConflicts(t *testing.T, api *API) {
	t.Helper()
	for _, u := range dbpkg.UniqueColumns {
		table, ok := dbpkg.SyncedTable(u.Table)
		if !ok {
			t.Fatalf("%s is not a synced table", u.Table)
		}
		value, err := op.EncodeValue("value of " + u.Table)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := activeConn(api).Exec(`INSERT INTO sync_conflicts (tbl, pk, col, value, kept_pk) VALUES (?, ?, ?, ?, ?)`,
			u.Table, op.EncodePK(map[string]any{table.PK[0]: "changes"}), u.Column, value, op.EncodePK(map[string]any{table.PK[0]: "keeps"})); err != nil {
			t.Fatal(err)
		}
	}
}

// accountRouter serves the API to tokens of any role, also unknown ones.
func accountRouter(api *API) http.Handler {
	router := chi.NewRouter()
	api.MountAPI(router, auth.MiddlewareAllowing(testJWTSecret, api.AllowAnonymous))
	router.With(auth.Middleware(testJWTSecret)).Get("/api/v2/statistics/charts", api.GetStatisticsCharts)
	return router
}

// checkConflicts compares the list and the count in the status and in the
// answer to a sync with the tables the role may see.
func checkConflicts(t *testing.T, h http.Handler, role openapi.AppRole, want []string) {
	t.Helper()
	var list []openapi.SyncConflict
	if code := doJSONAs(t, h, testJWTSecret, role, "/api/v2/collaboration/conflicts", &list); code != http.StatusOK {
		t.Fatalf("%q: conflicts: %d", role, code)
	}
	got := []string{}
	for _, c := range list {
		got = append(got, c.Table)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("%q sees the conflicts of %v, want %v", role, got, want)
	}
	var st openapi.CollaborationStatus
	if code := doJSONAs(t, h, testJWTSecret, role, "/api/v2/collaboration/status", &st); code != http.StatusOK {
		t.Fatalf("%q: status: %d", role, code)
	}
	if st.Conflicts != len(want) {
		t.Errorf("%q: the status counts %d conflicts, want %d", role, st.Conflicts, len(want))
	}
}

// Conflicts carry their value: names of fee models and mandate references are
// only for accounts that may read the finances (#644).
func TestConflictsHideFinances(t *testing.T) {
	d := newBoardDevice(t)
	d.newClub("admin-password")
	addConflicts(t, d.api)
	h := accountRouter(d.api)

	for _, role := range financeRoles {
		checkConflicts(t, h, role, conflictTables(t, true, true, true))
	}
	for _, role := range otherRoles {
		checkConflicts(t, h, role, conflictTables(t, true, false, false))
	}

	// While the device keys are locked nothing says what the device may read,
	// so contact data is hidden as well (#716).
	h = accountRouter(d.restarted().api)
	for _, role := range slices.Concat(financeRoles, otherRoles) {
		checkConflicts(t, h, role, conflictTables(t, false, false, false))
	}
}

// The conflicts need the right of the account and that of the device. No role
// of a club gives the finances without the bank data, so this combination is
// only checked here.
func TestConflictScopes(t *testing.T) {
	d := newBoardDevice(t)
	d.newClub("admin-password")
	addConflicts(t, d.api)
	conflicts, err := d.api.store().ListConflicts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range slices.Concat(financeRoles, otherRoles) {
		for i := range 8 {
			c := struct{ contact, finance, bank bool }{i&1 != 0, i&2 != 0, i&4 != 0}
			var visible map[dbpkg.Scope]bool
			h := auth.Middleware(testJWTSecret)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				visible = conflictScopes(r, func(s dbpkg.Scope) bool {
					return s == dbpkg.ScopeMembersContact && c.contact || s == dbpkg.ScopeFinance && c.finance || s == dbpkg.ScopeMembersBank && c.bank
				})
			}))
			serve(h, http.MethodGet, "/", "", tokenFor(t, role))
			got := []string{}
			for _, conflict := range conflicts {
				if visible[conflict.Scope()] {
					got = append(got, conflict.Table)
				}
			}
			slices.Sort(got)
			may := slices.Contains(financeRoles, role)
			if want := conflictTables(t, c.contact, may && c.finance, may && c.bank); !slices.Equal(got, want) {
				t.Errorf("%q on a device with %+v sees %v, want %v", role, c, got, want)
			}
		}
	}
}

// The answer to a sync replaces the status in the UI, so its count is
// filtered as well.
func TestSyncCountsVisibleConflicts(t *testing.T) {
	d := newBoardDevice(t)
	d.newClub("admin-password")
	createAccount(t, d.h, d.token, "reader@example.org", openapi.READONLY)
	addConflicts(t, d.api)
	d.token = loginToken(t, d.h, "reader@example.org", "user-password")
	var st openapi.CollaborationStatus
	if err := json.Unmarshal(d.must(http.StatusOK, http.MethodPost, "collaboration/sync", nil), &st); err != nil {
		t.Fatal(err)
	}
	if want := len(conflictTables(t, true, false, false)); st.Conflicts != want {
		t.Errorf("%d conflicts, want %d", st.Conflicts, want)
	}
}

// On a device without the finances and bank data not even an administrator
// sees conflicts about them, for example left from an earlier role.
func TestConflictsHideFinancesOfDevice(t *testing.T) {
	_, device, _ := newHouseholdClub(t)
	addConflicts(t, device.api)
	h := accountRouter(device.api)
	for _, role := range slices.Concat(financeRoles, otherRoles) {
		checkConflicts(t, h, role, conflictTables(t, true, false, false))
	}
}

// The role "coach" gives a device no contact data. Conflicts about email
// addresses, for example left from an earlier role, are hidden there (#716).
func TestConflictsHideContactOfDevice(t *testing.T) {
	_, device := newClubWith(t, acl.RoleCoach)
	addConflicts(t, device.api)
	h := accountRouter(device.api)
	for _, role := range slices.Concat(financeRoles, otherRoles) {
		checkConflicts(t, h, role, conflictTables(t, false, false, false))
	}
}

// addFinances books an income and an expense and adds a paid and an open fee.
func addFinances(t *testing.T, api *API) {
	t.Helper()
	conn, now := activeConn(api), time.Now()
	for _, s := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO finance_transactions (id, date, description, type, amount_cents) VALUES ('t1', ?, 'Gift', 'income', 1200), ('t2', ?, 'Balls', 'expense', 300)`,
			[]any{now.Format(dateLayout), now.Format(dateLayout)}},
		{`INSERT INTO members (id, number, first_name, last_name) VALUES ('m1', 1, 'Pia', 'Test')`, nil},
		{`INSERT INTO member_fees (id, member_id, year, amount_cents, due_date, paid_date) VALUES ('f1', 'm1', ?, 1000, ?, ?), ('f2', 'm1', ?, 1000, ?, NULL)`,
			[]any{now.UTC().Year(), now.Format(dateLayout), now.Format(dateLayout), now.UTC().Year(), now.Format(dateLayout)}},
	} {
		if _, err := conn.ExecContext(context.Background(), s.query, s.args...); err != nil {
			t.Fatal(err)
		}
	}
}

// checkStatistics checks which numbers of the dashboard a role gets.
func checkStatistics(t *testing.T, h http.Handler, role openapi.AppRole, finance bool) {
	t.Helper()
	var stats []openapi.Statistic
	if code := doJSONAs(t, h, testJWTSecret, role, "/api/v2/statistics", &stats); code != http.StatusOK {
		t.Fatalf("%q: statistics: %d", role, code)
	}
	got := map[int]int{}
	for _, s := range stats {
		got[s.Id] = s.Value
	}
	want := map[int]int{1: 1, 2: 1, 3: 0, 4: 0, 5: 0}
	if finance {
		want[6], want[7] = 2, 1
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%q gets the statistics %v, want %v", role, got, want)
	}

	var charts map[string]any
	if code := doJSONAs(t, h, testJWTSecret, role, "/api/v2/statistics/charts", &charts); code != http.StatusOK {
		t.Fatalf("%q: charts: %d", role, code)
	}
	wantCharts := map[string]any{"memberGrowth": []any{}, "membersBySection": []any{}}
	if finance {
		wantCharts["financeTimeSeries"] = []any{map[string]any{"month": time.Now().Format("2006-01"), "income": 12.0, "expenses": 3.0}}
		wantCharts["feeStatus"] = map[string]any{"paid": 1.0, "open": 1.0}
	}
	if !reflect.DeepEqual(charts, wantCharts) {
		t.Errorf("%q gets the charts %v, want %v", role, charts, wantCharts)
	}
}

// The dashboard is open to every account, its finances are not (#644).
func TestStatisticsHideFinances(t *testing.T) {
	api, _ := newPublicTestRouter(t, "$2a$10$configured")
	addFinances(t, api)
	h := accountRouter(api)
	for _, role := range financeRoles {
		checkStatistics(t, h, role, true)
	}
	for _, role := range otherRoles {
		checkStatistics(t, h, role, false)
	}
}

func TestStatisticsHideFinancesOfDevice(t *testing.T) {
	_, device, _ := newHouseholdClub(t)
	addFinances(t, device.api)
	h := accountRouter(device.api)
	for _, role := range slices.Concat(financeRoles, otherRoles) {
		checkStatistics(t, h, role, false)
	}
}

// A club without any booking still has its finance charts: only a missing
// field says that the account may not see them.
func TestStatisticsOfEmptyClub(t *testing.T) {
	api, _ := newPublicTestRouter(t, "$2a$10$configured")
	var charts map[string]any
	if code := doJSONAs(t, accountRouter(api), testJWTSecret, openapi.TREASURER, "/api/v2/statistics/charts", &charts); code != http.StatusOK {
		t.Fatal(code)
	}
	want := map[string]any{"memberGrowth": []any{}, "membersBySection": []any{}, "financeTimeSeries": []any{},
		"feeStatus": map[string]any{"paid": 0.0, "open": 0.0}}
	if !reflect.DeepEqual(charts, want) {
		t.Errorf("charts %v, want %v", charts, want)
	}
}
