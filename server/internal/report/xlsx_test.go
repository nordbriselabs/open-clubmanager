package report

import (
	"bytes"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/xlsx/xlsxtest"
)

// readXLSX renders a report with write and reads it back.
func readXLSX(t *testing.T, write func(io.Writer) error) xlsxtest.Book {
	t.Helper()
	var buf bytes.Buffer
	if err := write(&buf); err != nil {
		t.Fatal(err)
	}
	book, err := xlsxtest.Read(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return book
}

func checkBook(t *testing.T, got xlsxtest.Book, sheet string, want [][]string) {
	t.Helper()
	if got.Sheet != sheet {
		t.Errorf("sheet = %q, want %q", got.Sheet, sheet)
	}
	if !reflect.DeepEqual(got.Rows, want) {
		t.Errorf("rows =\n%s\nwant\n%s", show(got.Rows), show(want))
	}
}

func show(rows [][]string) string {
	var b strings.Builder
	for _, r := range rows {
		b.WriteString(strings.Join(r, " | ") + "\n")
	}
	return b.String()
}

// headerOf returns the header cells as xlsxtest shows them.
func headerOf(l Text, keys ...string) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = "s:" + l.T(k)
	}
	return out
}

func TestMemberListXLSX(t *testing.T) {
	l := Labels("de")
	tab, err := MemberList(members(), MemberListOptions{From: day("2026-01-01"), To: day("2026-12-31"), Status: StatusAll,
		Columns: []Column{ColNumber, ColName, ColBirthday, ColEntryDate, ColExitDate, ColEmail, ColIBAN}}, l)
	if err != nil {
		t.Fatal(err)
	}
	book := readXLSX(t, func(w io.Writer) error { return tab.XLSX(w, l) })
	checkBook(t, book, "Mitgliederliste", [][]string{
		headerOf(l, "col.number", "col.name", "col.birthday", "col.entryDate", "col.exitDate", "col.email", "col.iban"),
		{"i:1", "s:Alt, Anna", "", "d:2010-01-01", "d:2025-06-30"},
		{"i:2", "s:Bach, Ben", "d:2012-05-04", "d:2026-03-01", "", "s:ben@example.org", "s:DE02120300000000202051"},
		{"i:3", "s:Cord, Cem", "", "d:2020-01-01"},
		{"i:4", "s:Dorn, Dora"},
	})
}

// The XLSX holds the selected columns only, in the chosen order, like the CSV.
func TestMemberListXLSXKeepsColumnSelection(t *testing.T) {
	l := Labels("en")
	ms := members()
	ms[1].LastName = "=Bach"
	tab, err := MemberList(ms, MemberListOptions{From: day("2026-01-01"), To: day("2026-12-31"), Status: StatusJoined,
		Columns: []Column{ColAddress, ColGroups, ColNumber}}, l)
	if err != nil {
		t.Fatal(err)
	}
	book := readXLSX(t, func(w io.Writer) error { return tab.XLSX(w, l) })
	checkBook(t, book, "Member list", [][]string{
		headerOf(l, "col.address", "col.groups", "col.number"),
		{"s:Weg 1, 12345 Ort", "s:Jugend", "i:2"},
	})
	if strings.Contains(show(book.Rows), "Bach") {
		t.Error("name column written although not selected")
	}
}

func TestCashReportXLSX(t *testing.T) {
	list := []store.Transaction{
		tx("2025-12-31", "income", 1000, "Beiträge"),
		tx("2025-06-01", "expense", 200.10, "Hallenmiete"),
		tx("2026-01-01", "income", 50.05, "Beiträge"),
		tx("2026-02-01", "income", 25, "Beiträge"),
		tx("2026-03-01", "income", 10, ""),
		tx("2026-12-31", "expense", 80.5, "+Hallenmiete"),
	}
	l := Labels("de")
	r := Cash(list, day("2026-01-01"), day("2026-12-31"), l)
	checkBook(t, readXLSX(t, func(w io.Writer) error { return r.XLSX(w, l) }), "Kassenbericht", [][]string{
		{"s:type", "s:category", "s:amount"},
		{"s:opening", "", "a:799.90"},
		{"s:income", "s:Beiträge", "a:75.05"},
		{"s:income", "s:ohne Kategorie", "a:10.00"},
		{"s:expense", "s:+Hallenmiete", "a:80.50"},
		{"s:closing", "", "a:804.45"},
	})
	neg := Cash([]store.Transaction{tx("2026-01-05", "expense", 12.34, "Halle")}, day("2026-01-01"), day("2026-12-31"), l)
	if rows := readXLSX(t, func(w io.Writer) error { return neg.XLSX(w, l) }).Rows; rows[len(rows)-1][2] != "a:-12.34" {
		t.Errorf("negative closing = %q", rows[len(rows)-1][2])
	}
}

func TestOutstandingXLSX(t *testing.T) {
	list := []store.ReconcileFee{fee(alt, "2026-03-01", 123456, 6), fee(cord, "2026-03-01", 4550, 1000)}
	r := Outstanding(list, day("2026-01-01"), day("2026-12-31"))
	l := Labels("de")
	checkBook(t, readXLSX(t, func(w io.Writer) error { return r.XLSX(w, l) }), "Offene Beiträge", [][]string{
		headerOf(l, "col.number", "col.name", "col.claim", "col.paid", "col.open"),
		{"i:1", "s:Alt, Anna", "a:1234.56", "a:0.06", "a:1234.50"},
		{"i:3", "s:=Cord, Cem", "a:45.50", "a:10.00", "a:35.50"},
		{"", "s:Summe", "a:1280.06", "a:10.06", "a:1270.00"},
	})
}

func TestCensusXLSX(t *testing.T) {
	members := []store.Member{
		person("a", "2015-05-05", store.GenderFemale, store.NamedEntity{ID: "s1", Name: "=Tennis"}),
		person("b", "", ""),
	}
	l := Labels("de")
	book := readXLSX(t, func(w io.Writer) error { return Census(members, 2027).XLSX(w, l) })
	if book.Sheet != "Bestandserhebung 2027" {
		t.Errorf("sheet = %q", book.Sheet)
	}
	if len(book.Rows) != 28 {
		t.Fatalf("%d rows:\n%s", len(book.Rows), show(book.Rows))
	}
	want := map[int][]string{
		0:  headerOf(l, "census.col.area", "census.col.ageGroup", "census.col.female", "census.col.male", "census.col.diverse", "census.col.unknown", "census.col.total"),
		2:  {"s:Gesamt", "s:7–14", "i:1", "i:0", "i:0", "i:0", "i:1"},
		9:  {"s:Gesamt", "s:Summe", "i:1", "i:0", "i:0", "i:1", "i:2"},
		11: {"s:=Tennis", "s:7–14", "i:1", "i:0", "i:0", "i:0", "i:1"},
		27: {"s:ohne Abteilung", "s:Summe", "i:0", "i:0", "i:0", "i:1", "i:1"},
	}
	for i, w := range want {
		if !reflect.DeepEqual(book.Rows[i], w) {
			t.Errorf("row %d = %v, want %v", i, book.Rows[i], w)
		}
	}
}

func TestInventoryXLSX(t *testing.T) {
	items, conditions, loans, names := inventoryFixture()
	l := Labels("de")
	r := Inventory(items, conditions, loans, names)
	checkBook(t, readXLSX(t, func(w io.Writer) error { return r.XLSX(w, l) }), "Inventarliste", [][]string{
		headerOf(l, "inventory.col.name", "inventory.col.category", "inventory.col.location", "inventory.col.condition",
			"inventory.col.quantity", "inventory.col.purchaseDate", "inventory.col.price", "inventory.col.lentTo", "inventory.col.lentSince"),
		// Several open loans of one item hold several dates: text.
		{"s:Ball", "s:Sport", "s:Halle", "s:Einsatzbereit", "i:10", "d:2024-03-01", "a:199.99", "s:Bach, Ben; Kite, Ida", "s:10.01.2026; 05.03.2026"},
		{"s:=Beamer", "s:Technik", "s:Büro", "s:Beschädigt", "i:1", "", "a:450.50"},
		{"s:Zelt", "s:Lager", "s:Keller", "s:Einsatzbereit", "i:1", "", "", "s:unbekanntes Mitglied", "d:2026-04-01"},
		{"s:Gesamtwert", "", "", "", "", "", "a:650.49"},
	})
}

func TestVotingRollXLSX(t *testing.T) {
	adult := voter("a", 1, "=HYPERLINK(1)", "1990-01-01", "", "")
	adult.FirstName = "Eva"
	adult.Contact.Email, adult.Bank.IBAN = str("eva@example.org"), str("DE02120300000000202051")
	members := []store.Member{adult, voter("b", 2, "Berg", "", "", "")}
	members[1].FirstName = "@Bo"
	l := Labels("de")
	book := readXLSX(t, func(w io.Writer) error {
		return VotingRoll(members, "Versammlung", day("2027-03-20"), 16).XLSX(w, l)
	})
	checkBook(t, book, "Stimmliste", [][]string{
		headerOf(l, "voting.col.number", "voting.col.lastName", "voting.col.firstName", "voting.col.right", "voting.col.signature"),
		{"i:1", "s:=HYPERLINK(1)", "s:Eva", "s:ja"},
		{"i:2", "s:Berg", "s:@Bo", "s:prüfen: kein Geburtstag"},
	})
	for _, leak := range []string{"example.org", "DE02", "1990"} {
		if strings.Contains(show(book.Rows), leak) {
			t.Errorf("XLSX contains %q", leak)
		}
	}
}

// Every report names its sheet in the request language.
func TestXLSXSheetNamesInEveryLanguage(t *testing.T) {
	for _, lang := range []string{"de", "en", "fr"} {
		l := Labels(lang)
		book := readXLSX(t, func(w io.Writer) error { return Inventory(nil, nil, nil, nil).XLSX(w, l) })
		if book.Sheet != l.T("inventory.title") {
			t.Errorf("%s: sheet = %q", lang, book.Sheet)
		}
	}
}
