package report

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

func day(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

func dayPtr(s string) *time.Time {
	t := day(s)
	return &t
}

func str(s string) *string { return &s }

func members() []store.Member {
	youth := store.NamedEntity{ID: "g1", Name: "Jugend"}
	return []store.Member{
		{ID: "a", Number: 1, FirstName: "Anna", LastName: "Alt", EntryDate: dayPtr("2010-01-01"), ExitDate: dayPtr("2025-06-30"),
			Groups: []store.NamedEntity{youth}},
		{ID: "b", Number: 2, FirstName: "Ben", LastName: "Bach", EntryDate: dayPtr("2026-03-01"), Birthday: dayPtr("2012-05-04"),
			Contact: store.MemberContact{Email: str("ben@example.org"), Street: str("Weg 1"), PostalCode: str("12345"), City: str("Ort")},
			Bank:    store.MemberBank{IBAN: str("DE02120300000000202051")},
			Groups:  []store.NamedEntity{youth}},
		{ID: "c", Number: 3, FirstName: "Cem", LastName: "Cord", EntryDate: dayPtr("2020-01-01")},
		{ID: "d", Number: 4, FirstName: "Dora", LastName: "Dorn"},
	}
}

func names(t MemberTable) []string {
	var out []string
	for _, r := range t.Rows {
		out = append(out, r[0])
	}
	return out
}

func TestMemberListStatusInPeriod(t *testing.T) {
	cases := []struct {
		status Status
		want   string
	}{
		{StatusActive, "2,3,4"}, // Anna left before the period
		{StatusJoined, "2"},
		{StatusLeft, ""},
		{StatusAll, "1,2,3,4"},
	}
	for _, c := range cases {
		tab, err := MemberList(members(), MemberListOptions{From: day("2026-01-01"), To: day("2026-12-31"), Status: c.status,
			Columns: []Column{ColNumber}}, Labels("de"))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(names(tab), ","); got != c.want {
			t.Errorf("%s: got %q, want %q", c.status, got, c.want)
		}
	}
	tab, _ := MemberList(members(), MemberListOptions{From: day("2025-01-01"), To: day("2025-12-31"), Status: StatusLeft,
		Columns: []Column{ColNumber}}, Labels("de"))
	if got := strings.Join(names(tab), ","); got != "1" {
		t.Errorf("left 2025: got %q", got)
	}
}

func TestMemberListGroupFilterAndColumns(t *testing.T) {
	tab, err := MemberList(members(), MemberListOptions{From: day("2026-01-01"), To: day("2026-12-31"), Status: StatusAll, GroupID: "g1",
		Columns: []Column{ColName, ColBirthday, ColEmail, ColAddress, ColIBAN, ColGroups}}, Labels("de"))
	if err != nil {
		t.Fatal(err)
	}
	if len(tab.Rows) != 2 {
		t.Fatalf("want 2 rows in the youth group, got %v", tab.Rows)
	}
	want := []string{"Bach, Ben", "04.05.2012", "ben@example.org", "Weg 1, 12345 Ort", "DE02120300000000202051", "Jugend"}
	if strings.Join(tab.Rows[1], "|") != strings.Join(want, "|") {
		t.Errorf("row = %v, want %v", tab.Rows[1], want)
	}
	if tab.Header[0] != "Name" || tab.Header[4] != "IBAN" {
		t.Errorf("header = %v", tab.Header)
	}
}

func TestMemberListRejectsUnknownColumn(t *testing.T) {
	if _, err := MemberList(members(), MemberListOptions{Status: StatusAll, Columns: []Column{"password"}}, Labels("de")); err == nil {
		t.Fatal("unknown column accepted")
	}
	if _, err := MemberList(members(), MemberListOptions{Status: "gone", Columns: []Column{ColName}}, Labels("de")); err == nil {
		t.Fatal("unknown status accepted")
	}
	if _, err := MemberList(members(), MemberListOptions{Status: StatusAll}, Labels("de")); err == nil {
		t.Fatal("no columns accepted")
	}
}

func TestColumnScopes(t *testing.T) {
	if ColIBAN.Scope() != db.ScopeMembersBank || ColEmail.Scope() != db.ScopeMembersContact || ColAddress.Scope() != db.ScopeMembersContact ||
		ColName.Scope() != db.ScopeMembersCore || ColGroups.Scope() != db.ScopeMembersCore {
		t.Fatal("column scopes wrong")
	}
}

func TestMemberListOutputs(t *testing.T) {
	tab, _ := MemberList(members(), MemberListOptions{From: day("2026-01-01"), To: day("2026-12-31"), Status: StatusActive,
		Columns: []Column{ColNumber, ColName}}, Labels("de"))
	pdf := tab.PDF(Labels("de"), day("2026-01-01"), day("2026-12-31"), "alle", "")
	if !bytes.HasPrefix(pdf, []byte("%PDF-1.4")) || !bytes.Contains(pdf, []byte("Mitgliederliste")) || !bytes.Contains(pdf, []byte("Bach, Ben")) {
		t.Fatal("PDF lacks title or rows")
	}
	var csv bytes.Buffer
	if err := tab.CSV(&csv); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(csv.String(), "Nr.,Name\n2,\"Bach, Ben\"\n") {
		t.Fatalf("csv = %q", csv.String())
	}
}

func TestWidePDFKeepsDatesAndIBAN(t *testing.T) {
	var all []Column
	for c := range columnSpec {
		all = append(all, c)
	}
	tab, _ := MemberList(members(), MemberListOptions{Status: StatusAll, Columns: all}, Labels("de"))
	pdf := tab.PDF(Labels("de"), day("2026-01-01"), day("2026-12-31"), "alle", "")
	for _, s := range []string{"04.05.2012", "01.03.2026", "DE02120300000000202051"} {
		if !bytes.Contains(pdf, []byte("("+s+")")) {
			t.Errorf("%s cut off in a wide table", s)
		}
	}
}

func TestCSVNeutralisesFormulas(t *testing.T) {
	tab := MemberTable{Header: []string{"Name"}, Rows: [][]string{{"=HYPERLINK(1)"}}}
	var csv bytes.Buffer
	_ = tab.CSV(&csv)
	if !strings.Contains(csv.String(), "'=HYPERLINK") {
		t.Fatalf("formula not neutralised: %q", csv.String())
	}
}

func TestCSVSafeLeadingWhitespace(t *testing.T) {
	cases := map[string]string{
		" =HYPERLINK(1)": "' =HYPERLINK(1)",
		"\n=1+1":         "'\n=1+1",
		"\t@SUM(A1)":     "'\t@SUM(A1)",
		"\r+1":           "'\r+1",
		"  -2+3":         "'  -2+3",
		"=1":             "'=1",
		" Jugend":        " Jugend",
		"Jugend":         "Jugend",
		"":               "",
		"a=1":            "a=1",
	}
	for in, want := range cases {
		if got := csvSafe(in); got != want {
			t.Errorf("csvSafe(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMemberCSVNeutralisesGroupNameWithLeadingSpace(t *testing.T) {
	m := store.Member{ID: "x", Number: 9, FirstName: "Eva", LastName: "Ernst", EntryDate: dayPtr("2020-01-01"),
		Groups: []store.NamedEntity{{ID: "g9", Name: " =HYPERLINK(1)"}}}
	tab, err := MemberList([]store.Member{m}, MemberListOptions{From: day("2026-01-01"), To: day("2026-12-31"), Status: StatusAll,
		Columns: []Column{ColName, ColGroups}}, Labels("de"))
	if err != nil {
		t.Fatal(err)
	}
	var csv bytes.Buffer
	if err := tab.CSV(&csv); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(csv.String(), "' =HYPERLINK(1)") {
		t.Fatalf("group name formula not neutralised: %q", csv.String())
	}
}

func tx(date, typ string, amount float64, category string) store.Transaction {
	t := store.Transaction{Date: day(date), Type: typ, Amount: amount, Description: "x"}
	if category != "" {
		t.Category = &category
	}
	return t
}

func TestCashReport(t *testing.T) {
	list := []store.Transaction{
		tx("2025-12-31", "income", 1000, "Beiträge"),
		tx("2025-06-01", "expense", 200.10, "Hallenmiete"),
		tx("2026-01-01", "income", 50.05, "Beiträge"),
		tx("2026-02-01", "income", 25, "Beiträge"),
		tx("2026-03-01", "income", 10, ""),
		tx("2026-12-31", "expense", 80.5, "Hallenmiete"),
		tx("2027-01-01", "expense", 999, "Hallenmiete"),
	}
	r := Cash(list, day("2026-01-01"), day("2026-12-31"), Labels("de"))
	if r.Opening != 79990 || r.Income != 8505 || r.Expense != 8050 || r.Closing != 80445 {
		t.Fatalf("got opening %d income %d expense %d closing %d", r.Opening, r.Income, r.Expense, r.Closing)
	}
	if len(r.IncomeByCategory) != 2 || r.IncomeByCategory[0].Name != "Beiträge" || r.IncomeByCategory[0].Cents != 7505 ||
		r.IncomeByCategory[1].Name != "ohne Kategorie" || r.IncomeByCategory[1].Cents != 1000 {
		t.Fatalf("income by category = %+v", r.IncomeByCategory)
	}
	if len(r.ExpenseByCategory) != 1 || r.ExpenseByCategory[0].Cents != 8050 {
		t.Fatalf("expense by category = %+v", r.ExpenseByCategory)
	}
	pdf := r.PDF(Labels("de"), "")
	if !bytes.Contains(pdf, []byte("Kassenbericht")) || !bytes.Contains(pdf, []byte("804,45 ")) {
		t.Fatal("PDF lacks title or closing balance")
	}
	var csv bytes.Buffer
	if err := r.CSV(&csv); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(csv.String(), "closing,,804.45") {
		t.Fatalf("csv = %q", csv.String())
	}
}

func TestCashReportNegativeBalancesStayNumbers(t *testing.T) {
	list := []store.Transaction{
		tx("2025-06-01", "expense", 50, "=Formel"),
		tx("2026-03-01", "expense", 20, "=Formel"),
	}
	r := Cash(list, day("2026-01-01"), day("2026-12-31"), Labels("de"))
	var csv bytes.Buffer
	if err := r.CSV(&csv); err != nil {
		t.Fatal(err)
	}
	want := "type,category,amount\nopening,,-50.00\nexpense,'=Formel,20.00\nclosing,,-70.00\n"
	if csv.String() != want {
		t.Fatalf("csv = %q, want %q", csv.String(), want)
	}
}

func TestCashReportClassifiesByType(t *testing.T) {
	// A negative income (e.g. a refunded fee) lowers the income, it is no expense.
	list := []store.Transaction{
		tx("2026-02-01", "income", 100, "Beiträge"),
		tx("2026-03-01", "income", -30, "Beiträge"),
		tx("2026-04-01", "expense", 40, "Hallenmiete"),
		tx("2026-05-01", "expense", -10, "Hallenmiete"),
	}
	r := Cash(list, day("2026-01-01"), day("2026-12-31"), Labels("de"))
	if r.Income != 7000 || r.Expense != 3000 || r.Closing != 4000 {
		t.Fatalf("got income %d expense %d closing %d", r.Income, r.Expense, r.Closing)
	}
	if len(r.IncomeByCategory) != 1 || r.IncomeByCategory[0].Cents != 7000 ||
		len(r.ExpenseByCategory) != 1 || r.ExpenseByCategory[0].Cents != 3000 {
		t.Fatalf("by category = %+v / %+v", r.IncomeByCategory, r.ExpenseByCategory)
	}
}

func TestMemberPDFRepeatsHeaderOnEveryPage(t *testing.T) {
	var many []store.Member
	for i := 1; i <= 200; i++ {
		many = append(many, store.Member{ID: strconv.Itoa(i), Number: i, FirstName: "Vor", LastName: "Nach"})
	}
	tab, _ := MemberList(many, MemberListOptions{Status: StatusAll, Columns: []Column{ColNumber, ColName}}, Labels("de"))
	pdf := tab.PDF(Labels("de"), day("2026-01-01"), day("2026-12-31"), "alle", "")
	pages := bytes.Count(pdf, []byte("/Type /Page "))
	if pages < 3 {
		t.Fatalf("expected several pages, got %d", pages)
	}
	if headers := bytes.Count(pdf, []byte("(Nr.) Tj")); headers != pages {
		t.Fatalf("header on %d of %d pages", headers, pages)
	}
}

// TestReportPDFsCarryClubName checks that every report PDF prints the club
// name at the top of each page when it is set, and nothing when it is not.
func TestReportPDFsCarryClubName(t *testing.T) {
	var many []store.Member
	for i := 1; i <= 200; i++ {
		many = append(many, store.Member{ID: strconv.Itoa(i), Number: i, FirstName: "Vor", LastName: "Nach"})
	}
	tab, _ := MemberList(many, MemberListOptions{Status: StatusAll, Columns: []Column{ColNumber, ColName}}, Labels("de"))
	cash := Cash([]store.Transaction{tx("2026-02-01", "income", 100, "Beiträge")}, day("2026-01-01"), day("2026-12-31"), Labels("de"))
	reports := map[string]func(club string) []byte{
		"member list": func(club string) []byte {
			return tab.PDF(Labels("de"), day("2026-01-01"), day("2026-12-31"), "alle", club)
		},
		"cash report": func(club string) []byte { return cash.PDF(Labels("de"), club) },
		"outstanding fees": func(club string) []byte {
			return Outstanding(manyFees(200), day("2026-01-01"), day("2026-12-31")).PDF(Labels("de"), club)
		},
		"inventory list": func(club string) []byte {
			items, conditions, loans, names := inventoryFixture()
			return Inventory(items, conditions, loans, names).PDF(Labels("de"), club)
		},
		"census": func(club string) []byte {
			var inSections []store.Member
			for i := 1; i <= 20; i++ {
				section := store.NamedEntity{ID: strconv.Itoa(i), Name: "Abteilung " + strconv.Itoa(i)}
				inSections = append(inSections, store.Member{ID: strconv.Itoa(i), Sections: []store.NamedEntity{section}})
			}
			return Census(inSections, 2027).PDF(Labels("de"), club)
		},
	}
	for name, render := range reports {
		pdf := render("TV Musterstadt e.V.")
		pages := bytes.Count(pdf, []byte("/Type /Page "))
		if got := bytes.Count(pdf, []byte("(TV Musterstadt e.V.) Tj")); got != pages {
			t.Errorf("%s: club name on %d of %d pages", name, got, pages)
		}
		if pdf := render(""); bytes.Contains(pdf, []byte("Musterstadt")) {
			t.Errorf("%s: header printed without a club name", name)
		}
	}
}

func TestMoney(t *testing.T) {
	cases := map[string]string{"de": "-1.234,56 €", "en": "-€1,234.56", "fr": "-1 234,56 €"}
	for lang, want := range cases {
		if got := Labels(lang).Money(-123456); got != want {
			t.Errorf("%s: got %q, want %q", lang, got, want)
		}
	}
	if Labels("xx").Lang != "en" {
		t.Error("unknown language must fall back to English")
	}
}
