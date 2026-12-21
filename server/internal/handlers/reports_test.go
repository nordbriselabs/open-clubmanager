package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/xlsx/xlsxtest"
)

// readXLSXResponse checks the download headers of an XLSX report and reads
// the file back.
func readXLSXResponse(t *testing.T, rec *httptest.ResponseRecorder, filename string) xlsxtest.Book {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	h := rec.Header()
	if got := h.Get("Content-Type"); got != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := h.Get("Content-Disposition"); got != `attachment; filename="`+filename+`"` {
		t.Errorf("Content-Disposition = %q, want %q", got, filename)
	}
	if got := h.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	book, err := xlsxtest.Read(rec.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return book
}

func TestReports(t *testing.T) {
	conn, err := dbpkg.Open(context.Background(), filepath.Join(t.TempDir(), "club.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	t.Setenv("SERVER_CONFIG_FILE", filepath.Join(t.TempDir(), "config.json"))

	const secret = "test-secret"
	api := New(&config.Config{JWTSecret: secret}, conn)
	router := chi.NewRouter()
	openapi.HandlerWithOptions(api, openapi.ChiServerOptions{BaseURL: "/api/v2", BaseRouter: router,
		Middlewares: []openapi.MiddlewareFunc{api.ScopeGuard, auth.Middleware(secret)}})
	wrap := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			auth.Middleware(secret)(h).ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), openapi.BearerAuthScopes, []string{})))
		}
	}
	router.Get("/api/v2/reports/members", wrap(api.MemberListReport))
	router.Get("/api/v2/reports/cash", wrap(api.CashReport))
	router.Get("/api/v2/reports/outstanding-fees", wrap(api.OutstandingFeesReport))
	router.Get("/api/v2/reports/inventory", wrap(api.InventoryReport))
	router.Get("/api/v2/reports/census", wrap(api.CensusReport))

	call := func(role openapi.AppRole, method, path, body string) *httptest.ResponseRecorder {
		token, err := auth.NewToken(strings.ToLower(string(role))+"@example.org", role, secret)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept-Language", "de-DE")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	admin := func(method, path, body string) string {
		rec := call(openapi.ADMIN, method, path, body)
		if rec.Code >= 300 {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	var group struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(admin(http.MethodPost, "/api/v2/groups", `{"name":"Jugend"}`)), &group)
	var ida struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(admin(http.MethodPost, "/api/v2/members", `{"number":1,"firstName":"Ida","lastName":"Kite","email":"ida@example.org",`+
		`"entryDate":"2020-01-01T00:00:00Z","iban":"DE02120300000000202051","accountHolder":"Ida Kite","bic":"GENODEF1XXX","groupIds":["`+group.ID+`"]}`)), &ida)
	admin(http.MethodPost, "/api/v2/members", `{"number":2,"firstName":"Old","lastName":"Gone","entryDate":"2000-01-01T00:00:00Z",`+
		`"exitDate":"2019-12-31T00:00:00Z"}`)
	admin(http.MethodPost, "/api/v2/finance/transactions", `{"date":"2025-12-01T00:00:00Z","description":"Beitrag","amount":100,"type":"income","category":"Beiträge"}`)
	admin(http.MethodPost, "/api/v2/finance/transactions", `{"date":"2026-02-01T00:00:00Z","description":"Halle","amount":40,"type":"expense","category":"Hallenmiete"}`)

	const period = "from=2026-01-01&to=2026-12-31"

	t.Run("member list as CSV", func(t *testing.T) {
		rec := call(openapi.SECRETARY, http.MethodGet, "/api/v2/reports/members?"+period+"&status=active&columns=number,name,email&format=csv", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		if got := rec.Body.String(); got != "Nr.,Name,E-Mail\n1,\"Kite, Ida\",ida@example.org\n" {
			t.Fatalf("csv = %q", got)
		}
		if !strings.Contains(rec.Header().Get("Content-Disposition"), "members-2026-01-01-2026-12-31.csv") {
			t.Errorf("disposition = %q", rec.Header().Get("Content-Disposition"))
		}
	})

	t.Run("member list as XLSX", func(t *testing.T) {
		rec := call(openapi.SECRETARY, http.MethodGet, "/api/v2/reports/members?"+period+"&status=active&columns=number,name,email,entryDate&format=xlsx", "")
		book := readXLSXResponse(t, rec, "members-2026-01-01-2026-12-31.xlsx")
		if book.Sheet != "Mitgliederliste" || len(book.Rows) != 2 || book.Rows[0][0] != "s:Nr." {
			t.Fatalf("book = %+v", book)
		}
		if got, want := book.Rows[1], []string{"i:1", "s:Kite, Ida", "s:ida@example.org", "d:2020-01-01"}; !slices.Equal(got, want) {
			t.Fatalf("row = %v, want %v", got, want)
		}
	})

	t.Run("member list as PDF with group filter", func(t *testing.T) {
		rec := call(openapi.ADMIN, http.MethodGet, "/api/v2/reports/members?"+period+"&status=all&groupId="+group.ID+"&columns=name,iban&format=pdf", "")
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/pdf" {
			t.Fatalf("%d %s", rec.Code, rec.Header().Get("Content-Type"))
		}
		body := rec.Body.String()
		if !strings.Contains(body, "Jugend") || !strings.Contains(body, "DE02120300000000202051") || strings.Contains(body, "Gone") {
			t.Fatal("PDF lacks the filter name or bank data, or has a member outside the group")
		}
	})

	t.Run("no bank data for trainers", func(t *testing.T) {
		for _, role := range []openapi.AppRole{openapi.TRAINER, openapi.SECRETARY, openapi.READONLY} {
			for _, format := range []string{"csv", "xlsx"} {
				rec := call(role, http.MethodGet, "/api/v2/reports/members?"+period+"&status=all&columns=name,iban&format="+format, "")
				if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "DE02") {
					t.Fatalf("%s %s: %d %s", role, format, rec.Code, rec.Body)
				}
			}
		}
		rec := call(openapi.TRAINER, http.MethodGet, "/api/v2/reports/members?"+period+"&status=all&columns=name&format=csv", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("trainer without bank column: %d %s", rec.Code, rec.Body)
		}
	})

	t.Run("bad member list requests", func(t *testing.T) {
		for _, q := range []string{
			period + "&status=all&columns=name&format=ods",
			period + "&status=gone&columns=name&format=csv",
			period + "&status=all&columns=password&format=csv",
			period + "&status=all&columns=&format=csv",
			"from=2026-12-31&to=2026-01-01&status=active&columns=name&format=csv",
		} {
			if rec := call(openapi.ADMIN, http.MethodGet, "/api/v2/reports/members?"+q, ""); rec.Code != http.StatusBadRequest {
				t.Errorf("%s: %d", q, rec.Code)
			}
		}
	})

	t.Run("cash report", func(t *testing.T) {
		rec := call(openapi.TREASURER, http.MethodGet, "/api/v2/reports/cash?"+period+"&format=csv", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		want := "type,category,amount\nopening,,100.00\nexpense,Hallenmiete,40.00\nclosing,,60.00\n"
		if got := rec.Body.String(); got != want {
			t.Fatalf("csv = %q", got)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control = %q", got)
		}
		rec = call(openapi.ADMIN, http.MethodGet, "/api/v2/reports/cash?"+period+"&format=pdf", "")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Kassenbericht") {
			t.Fatalf("pdf: %d", rec.Code)
		}
	})

	t.Run("cash report as XLSX", func(t *testing.T) {
		rec := call(openapi.TREASURER, http.MethodGet, "/api/v2/reports/cash?"+period+"&format=xlsx", "")
		book := readXLSXResponse(t, rec, "cash-report-2026-01-01-2026-12-31.xlsx")
		want := [][]string{
			{"s:type", "s:category", "s:amount"},
			{"s:opening", "", "a:100.00"},
			{"s:expense", "s:Hallenmiete", "a:40.00"},
			{"s:closing", "", "a:60.00"},
		}
		if book.Sheet != "Kassenbericht" || !slices.EqualFunc(book.Rows, want, slices.Equal) {
			t.Fatalf("book = %+v", book)
		}
	})

	t.Run("club name in the PDF header", func(t *testing.T) {
		pdfs := []string{
			"/api/v2/reports/members?" + period + "&status=all&columns=number,name&format=pdf",
			"/api/v2/reports/cash?" + period + "&format=pdf",
			"/api/v2/reports/outstanding-fees?" + period + "&format=pdf",
			"/api/v2/reports/inventory?format=pdf",
			"/api/v2/reports/census?year=2027&format=pdf",
		}
		const header = "(TV Musterstadt e.V.) Tj"
		admin(http.MethodPut, "/api/v2/preferences/app/printClubName", `{"value":"TV Musterstadt e.V."}`)
		for _, path := range pdfs {
			if body := admin(http.MethodGet, path, ""); !strings.Contains(body, header) {
				t.Errorf("%s: no club name in the PDF", path)
			}
		}
		// The CSV stays data only.
		if body := admin(http.MethodGet, "/api/v2/reports/cash?"+period+"&format=csv", ""); strings.Contains(body, "Musterstadt") {
			t.Errorf("club name in the CSV: %q", body)
		}
		admin(http.MethodPut, "/api/v2/preferences/app/printClubName", `{"value":""}`)
		for _, path := range pdfs {
			body := admin(http.MethodGet, path, "")
			if strings.Contains(body, "Musterstadt") {
				t.Errorf("%s: club name printed after it was cleared", path)
			}
			checkPlainPDF(t, path, body)
		}
	})

	t.Run("print template in every report PDF", func(t *testing.T) {
		pdfs := []string{
			"/api/v2/reports/members?" + period + "&status=all&columns=number,name&format=pdf",
			"/api/v2/reports/cash?" + period + "&format=pdf",
			"/api/v2/reports/outstanding-fees?" + period + "&format=pdf",
			"/api/v2/reports/inventory?format=pdf",
			"/api/v2/reports/census?year=2027&format=pdf",
		}
		useTestTemplate(t, api)
		for _, path := range pdfs {
			body := admin(http.MethodGet, path, "")
			checkTemplatePDF(t, path, body, tplClubName, tplFooter, tplLogo, tplAccent, tplFont)
			if !strings.Contains(body, "(Seite 1 von ") {
				t.Errorf("%s: no page number", path)
			}
		}
		if _, err := conn.ExecContext(context.Background(), `DELETE FROM print_template`); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("cash report only for finance roles", func(t *testing.T) {
		for _, role := range []openapi.AppRole{openapi.TRAINER, openapi.SECRETARY, openapi.READONLY} {
			for _, format := range []string{"pdf", "xlsx"} {
				if rec := call(role, http.MethodGet, "/api/v2/reports/cash?"+period+"&format="+format, ""); rec.Code != http.StatusForbidden {
					t.Errorf("%s %s: %d", role, format, rec.Code)
				}
			}
		}
	})

	fee := func(due, amount, paid string) {
		body := `{"memberId":"` + ida.ID + `","amount":` + amount + `,"dueDate":"` + due + `T00:00:00Z","year":` + due[:4]
		if paid != "" {
			body += `,"paidDate":"` + paid + `T00:00:00Z"`
		}
		admin(http.MethodPost, "/api/v2/finance/memberfees", body+`}`)
	}
	fee("2025-12-31", "10", "")           // before the period
	fee("2026-01-01", "60", "")           // first day
	fee("2026-12-31", "25.5", "")         // last day
	fee("2026-06-01", "30", "2026-06-15") // paid
	fee("2027-01-01", "99", "")           // after the period

	t.Run("outstanding fees", func(t *testing.T) {
		rec := call(openapi.TREASURER, http.MethodGet, "/api/v2/reports/outstanding-fees?"+period+"&format=csv", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		want := "Nr.,Name,Forderung,bezahlt,offen\n1,\"Kite, Ida\",85.50,0.00,85.50\n,Summe,85.50,0.00,85.50\n"
		if got := rec.Body.String(); got != want {
			t.Fatalf("csv = %q, want %q", got, want)
		}
		if rec.Header().Get("Cache-Control") != "no-store" ||
			!strings.Contains(rec.Header().Get("Content-Disposition"), "outstanding-fees-2026-01-01-2026-12-31.csv") {
			t.Fatalf("headers = %v", rec.Header())
		}
		rec = call(openapi.ADMIN, http.MethodGet, "/api/v2/reports/outstanding-fees?"+period+"&format=pdf", "")
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/pdf" {
			t.Fatalf("pdf: %d %s", rec.Code, rec.Header().Get("Content-Type"))
		}
		body := rec.Body.String()
		if !strings.Contains(body, "Offene Beitr") || !strings.Contains(body, "Kite, Ida") || !strings.Contains(body, "85,50 ") {
			t.Fatal("PDF lacks title, member or open amount")
		}
		for _, bank := range []string{"DE02120300000000202051", "GENODEF1XXX", "Ida Kite"} {
			if strings.Contains(body, bank) {
				t.Fatalf("PDF contains bank data %q", bank)
			}
		}
	})

	t.Run("outstanding fees as XLSX", func(t *testing.T) {
		rec := call(openapi.TREASURER, http.MethodGet, "/api/v2/reports/outstanding-fees?"+period+"&format=xlsx", "")
		book := readXLSXResponse(t, rec, "outstanding-fees-2026-01-01-2026-12-31.xlsx")
		want := [][]string{
			{"s:Nr.", "s:Name", "s:Forderung", "s:bezahlt", "s:offen"},
			{"i:1", "s:Kite, Ida", "a:85.50", "a:0.00", "a:85.50"},
			{"", "s:Summe", "a:85.50", "a:0.00", "a:85.50"},
		}
		if book.Sheet != "Offene Beiträge" || !slices.EqualFunc(book.Rows, want, slices.Equal) {
			t.Fatalf("book = %+v", book)
		}
		for _, bank := range []string{"DE02120300000000202051", "GENODEF1XXX", "Ida Kite"} {
			if strings.Contains(fmt.Sprint(book.Rows), bank) {
				t.Fatalf("XLSX contains bank data %q", bank)
			}
		}
	})

	t.Run("outstanding fees only for finance roles", func(t *testing.T) {
		for _, role := range []openapi.AppRole{openapi.TRAINER, openapi.SECRETARY, openapi.READONLY} {
			for _, format := range []string{"csv", "xlsx"} {
				rec := call(role, http.MethodGet, "/api/v2/reports/outstanding-fees?"+period+"&format="+format, "")
				if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "Kite") {
					t.Errorf("%s %s: %d %s", role, format, rec.Code, rec.Body)
				}
			}
		}
	})

	t.Run("bad outstanding fees requests", func(t *testing.T) {
		for _, q := range []string{
			period + "&format=ods",
			"from=2026-12-31&to=2026-01-01&format=csv",
			"from=2000-01-01&to=2026-12-31&format=csv",
			"to=2026-12-31&format=csv",
		} {
			if rec := call(openapi.ADMIN, http.MethodGet, "/api/v2/reports/outstanding-fees?"+q, ""); rec.Code != http.StatusBadRequest {
				t.Errorf("%s: %d", q, rec.Code)
			}
		}
	})

	t.Run("census", func(t *testing.T) {
		var section struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal([]byte(admin(http.MethodPost, "/api/v2/sections", `{"name":"Surfen"}`)), &section)
		admin(http.MethodPost, "/api/v2/members", `{"number":3,"firstName":"Kim","lastName":"Wave","birthday":"2015-01-01T00:00:00Z",`+
			`"gender":"diverse","entryDate":"2026-12-01T00:00:00Z","sectionIds":["`+section.ID+`"]}`)
		admin(http.MethodPost, "/api/v2/members", `{"number":4,"firstName":"Late","lastName":"Joiner","entryDate":"2027-01-02T00:00:00Z"}`)

		rec := call(openapi.SECRETARY, http.MethodGet, "/api/v2/reports/census?year=2027&format=csv", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		body := rec.Body.String()
		noNames := func(t *testing.T, what, body string) {
			t.Helper()
			for _, name := range []string{"Ida", "Kite", "Kim", "Wave", "Late", "Joiner", "DE02"} {
				if strings.Contains(body, name) {
					t.Errorf("census %s names a member or bank data (%q)", what, name)
				}
			}
		}
		noNames(t, "CSV", body)
		// Ida (no birthday, no gender) and Kim (12, diverse) are members on
		// 2027-01-01; Old left in 2019 and Late joins on 2027-01-02.
		for _, want := range []string{
			"Bereich,Altersgruppe,weiblich,männlich,divers,ohne Angabe,gesamt\n",
			"Gesamt,7–14,0,0,1,0,1\n", "Gesamt,ohne Geburtstag,0,0,0,1,1\n", "Gesamt,Summe,0,0,1,1,2\n",
			"Surfen,7–14,0,0,1,0,1\n", "Surfen,Summe,0,0,1,0,1\n", "ohne Abteilung,Summe,0,0,0,1,1\n",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("csv lacks %q:\n%s", want, body)
			}
		}
		if rec.Header().Get("Cache-Control") != "no-store" ||
			!strings.Contains(rec.Header().Get("Content-Disposition"), "census-2027.csv") {
			t.Fatalf("headers = %v", rec.Header())
		}
		rec = call(openapi.TRAINER, http.MethodGet, "/api/v2/reports/census?year=2027&format=pdf", "")
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/pdf" ||
			!strings.Contains(rec.Body.String(), "Bestandserhebung 2027") {
			t.Fatalf("pdf: %d %s", rec.Code, rec.Header().Get("Content-Type"))
		}
		noNames(t, "PDF", rec.Body.String())

		book := readXLSXResponse(t, call(openapi.SECRETARY, http.MethodGet, "/api/v2/reports/census?year=2027&format=xlsx", ""), "census-2027.xlsx")
		noNames(t, "XLSX", fmt.Sprint(book.Rows))
		if book.Sheet != "Bestandserhebung 2027" || len(book.Rows) != 28 {
			t.Fatalf("sheet %q with %d rows", book.Sheet, len(book.Rows))
		}
		for i, want := range map[int][]string{
			0:  {"s:Bereich", "s:Altersgruppe", "s:weiblich", "s:männlich", "s:divers", "s:ohne Angabe", "s:gesamt"},
			2:  {"s:Gesamt", "s:7–14", "i:0", "i:0", "i:1", "i:0", "i:1"},
			9:  {"s:Gesamt", "s:Summe", "i:0", "i:0", "i:1", "i:1", "i:2"},
			11: {"s:Surfen", "s:7–14", "i:0", "i:0", "i:1", "i:0", "i:1"},
		} {
			if !slices.Equal(book.Rows[i], want) {
				t.Errorf("row %d = %v, want %v", i, book.Rows[i], want)
			}
		}
	})

	t.Run("bad census requests", func(t *testing.T) {
		for _, q := range []string{"year=2027&format=ods", "year=2027&format=XLSX", "format=csv", "year=27&format=csv", "year=abc&format=csv", "year=3001&format=csv"} {
			if rec := call(openapi.ADMIN, http.MethodGet, "/api/v2/reports/census?"+q, ""); rec.Code != http.StatusBadRequest {
				t.Errorf("%s: %d", q, rec.Code)
			}
		}
	})

	t.Run("census fails on a store error", func(t *testing.T) {
		if _, err := conn.Exec(`ALTER TABLE member_sections RENAME TO member_sections_gone`); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = conn.Exec(`ALTER TABLE member_sections_gone RENAME TO member_sections`) })
		rec := call(openapi.ADMIN, http.MethodGet, "/api/v2/reports/census?year=2027&format=csv", "")
		if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "Gesamt") {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
	})

	t.Run("outstanding fees fail on a store error", func(t *testing.T) {
		if _, err := conn.Exec(`ALTER TABLE member_fee_payments RENAME TO member_fee_payments_gone`); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = conn.Exec(`ALTER TABLE member_fee_payments_gone RENAME TO member_fee_payments`) })
		rec := call(openapi.ADMIN, http.MethodGet, "/api/v2/reports/outstanding-fees?"+period+"&format=csv", "")
		if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "Kite") {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
	})

	// Scope checks fail closed: when the device's scopes cannot be read, even
	// an admin gets no finance report.
	t.Run("outstanding fees fail closed without the finance scope", func(t *testing.T) {
		if _, err := conn.Exec(`DROP TABLE sync_club`); err != nil {
			t.Fatal(err)
		}
		rec := call(openapi.ADMIN, http.MethodGet, "/api/v2/reports/outstanding-fees?"+period+"&format=csv", "")
		if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "Kite") {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		if rec := call(openapi.ADMIN, http.MethodGet, "/api/v2/reports/outstanding-fees?"+period+"&format=xlsx", ""); rec.Code != http.StatusForbidden {
			t.Fatalf("xlsx: %d", rec.Code)
		}
		// The census needs the member scope like the member list.
		for _, format := range []string{"csv", "xlsx"} {
			rec = call(openapi.ADMIN, http.MethodGet, "/api/v2/reports/census?year=2027&format="+format, "")
			if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "Gesamt") {
				t.Fatalf("census %s: %d %s", format, rec.Code, rec.Body)
			}
		}
	})
}
