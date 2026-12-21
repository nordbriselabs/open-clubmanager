package report

import (
	"bytes"
	"image"
	"image/color"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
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
	pdf := tab.PDF(Labels("de"), day("2026-01-01"), day("2026-12-31"), "alle", pdfdoc.Style{})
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
	pdf := tab.PDF(Labels("de"), day("2026-01-01"), day("2026-12-31"), "alle", pdfdoc.Style{})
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
	pdf := r.PDF(Labels("de"), pdfdoc.Style{})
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
	pdf := tab.PDF(Labels("de"), day("2026-01-01"), day("2026-12-31"), "alle", pdfdoc.Style{})
	pages := bytes.Count(pdf, []byte("/Type /Page "))
	if pages < 3 {
		t.Fatalf("expected several pages, got %d", pages)
	}
	if headers := bytes.Count(pdf, []byte("(Nr.) Tj")); headers != pages {
		t.Fatalf("header on %d of %d pages", headers, pages)
	}
}

// reportRenderers renders every report PDF with the given print template,
// each long enough for several pages where the report has a table.
func reportRenderers(t *testing.T) map[string]func(s pdfdoc.Style) []byte {
	var many []store.Member
	for i := 1; i <= 200; i++ {
		many = append(many, store.Member{ID: strconv.Itoa(i), Number: i, FirstName: "Vor", LastName: "Nach"})
	}
	tab, _ := MemberList(many, MemberListOptions{Status: StatusAll, Columns: []Column{ColNumber, ColName}}, Labels("de"))
	cash := Cash([]store.Transaction{tx("2026-02-01", "income", 100, "Beiträge")}, day("2026-01-01"), day("2026-12-31"), Labels("de"))
	var voters []store.Member
	for i := 1; i <= 60; i++ {
		voters = append(voters, voter(strconv.Itoa(i), i, "Nach", "1990-01-01", "", ""))
	}
	assembly := invitationFixture(t)
	return map[string]func(s pdfdoc.Style) []byte{
		"member list": func(s pdfdoc.Style) []byte {
			return tab.PDF(Labels("de"), day("2026-01-01"), day("2026-12-31"), "alle", s)
		},
		"cash report": func(s pdfdoc.Style) []byte { return cash.PDF(Labels("de"), s) },
		"outstanding fees": func(s pdfdoc.Style) []byte {
			return Outstanding(manyFees(200), day("2026-01-01"), day("2026-12-31")).PDF(Labels("de"), s)
		},
		"inventory list": func(s pdfdoc.Style) []byte {
			items, conditions, loans, names := inventoryFixture()
			return Inventory(items, conditions, loans, names).PDF(Labels("de"), s)
		},
		"census": func(s pdfdoc.Style) []byte {
			var inSections []store.Member
			for i := 1; i <= 20; i++ {
				section := store.NamedEntity{ID: strconv.Itoa(i), Name: "Abteilung " + strconv.Itoa(i)}
				inSections = append(inSections, store.Member{ID: strconv.Itoa(i), Sections: []store.NamedEntity{section}})
			}
			return Census(inSections, 2027).PDF(Labels("de"), s)
		},
		"voting roll": func(s pdfdoc.Style) []byte {
			return VotingRoll(voters, "Jahreshauptversammlung", day("2027-03-20"), 16).PDF(Labels("de"), s)
		},
		"invitation": func(s pdfdoc.Style) []byte { return Invitation(assembly, Labels("de"), s) },
	}
}

// TestReportPDFsCarryClubName checks that every report PDF prints the club
// name at the top of each page when it is set, and nothing when it is not.
func TestReportPDFsCarryClubName(t *testing.T) {
	for name, render := range reportRenderers(t) {
		pdf := render(pdfdoc.Style{Header: "TV Musterstadt e.V."})
		pages := bytes.Count(pdf, []byte("/Type /Page "))
		if got := bytes.Count(pdf, []byte("(TV Musterstadt e.V.) Tj")); got != pages {
			t.Errorf("%s: club name on %d of %d pages", name, got, pages)
		}
		if pdf := render(pdfdoc.Style{}); bytes.Contains(pdf, []byte("Musterstadt")) {
			t.Errorf("%s: header printed without a club name", name)
		}
	}
}

// templateLogo is a small synthetic logo with a transparent corner, encoded
// for pdfdoc.
func templateLogo(t *testing.T) *pdfdoc.EncodedImage {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 30, 10))
	for y := 0; y < 10; y++ {
		for x := 0; x < 30; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 10, G: 80, B: 160, A: 255})
		}
	}
	img.SetNRGBA(0, 0, color.NRGBA{})
	e, err := pdfdoc.EncodeImage(img)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// TestReportPDFsUseTheTemplate: with a full print template every report shows
// logo, accent colour, Times, footer and page numbers on every page; without
// one none of them appears.
func TestReportPDFsUseTheTemplate(t *testing.T) {
	full := pdfdoc.Style{
		Header:      "TV Musterstadt e.V.",
		Logo:        templateLogo(t),
		Accent:      &pdfdoc.RGB{R: 0x1a, G: 0x2b, B: 0x3c},
		Font:        pdfdoc.Times,
		Footer:      "Amtsgericht Musterstadt VR 1234",
		PageNumbers: true,
	}
	accent := "0.102 0.169 0.235 RG"
	for name, render := range reportRenderers(t) {
		pdf := string(render(full))
		pages := strings.Count(pdf, "/Type /Page ")
		if got := strings.Count(pdf, "/Im1 Do"); got != pages {
			t.Errorf("%s: logo on %d of %d pages", name, got, pages)
		}
		if strings.Count(pdf, "/Subtype /Image") != 2 {
			t.Errorf("%s: logo and its soft mask not embedded once", name)
		}
		if got := strings.Count(pdf, accent); got < pages {
			t.Errorf("%s: accent colour used %d times on %d pages", name, got, pages)
		}
		if !strings.Contains(pdf, "/BaseFont /Times-Roman") || strings.Contains(pdf, "Helvetica") {
			t.Errorf("%s: not in Times", name)
		}
		if got := strings.Count(pdf, "(Amtsgericht Musterstadt VR 1234) Tj"); got != pages {
			t.Errorf("%s: footer on %d of %d pages", name, got, pages)
		}
		for p := 1; p <= pages; p++ {
			if !strings.Contains(pdf, "(Seite "+strconv.Itoa(p)+" von "+strconv.Itoa(pages)+") Tj") {
				t.Errorf("%s: page %d has no page number", name, p)
			}
		}

		plain := string(render(pdfdoc.Style{Header: "TV Musterstadt e.V."}))
		for _, absent := range []string{"/Subtype /Image", " RG ", "Times", "Amtsgericht", "(Seite "} {
			if strings.Contains(plain, absent) {
				t.Errorf("%s: %q without a template", name, absent)
			}
		}
	}
}

// TestPageLabelLanguages checks the page number text in every language.
func TestPageLabelLanguages(t *testing.T) {
	for lang, want := range map[string]string{"de": "Seite 2 von 5", "en": "Page 2 of 5", "fr": "Page 2 sur 5"} {
		if got := PageLabel(Labels(lang))(2, 5); got != want {
			t.Errorf("%s: %q, want %q", lang, got, want)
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
