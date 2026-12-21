package report

import (
	"bytes"
	"strconv"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

func fee(member store.MemberRef, due string, amount, paid int64) store.ReconcileFee {
	return store.ReconcileFee{ID: member.ID + due, Member: member, DueDate: day(due), AmountCents: amount, PaidCents: paid}
}

var (
	alt  = store.MemberRef{ID: "a", Number: 1, FirstName: "Anna", LastName: "Alt"}
	bach = store.MemberRef{ID: "b", Number: 2, FirstName: "Ben", LastName: "Bach"}
	cord = store.MemberRef{ID: "c", Number: 3, FirstName: "Cem", LastName: "=Cord"}
)

func TestOutstandingSumsPerMemberAndTotal(t *testing.T) {
	list := []store.ReconcileFee{
		fee(alt, "2026-03-01", 12000, 0),
		fee(alt, "2026-09-01", 6000, 2500),
		fee(alt, "2026-05-01", 5000, 5000), // paid in full: not open
		fee(bach, "2026-03-01", 12000, 12000),
		fee(cord, "2026-06-30", 4550, 1000),
	}
	r := Outstanding(list, day("2026-01-01"), day("2026-12-31"))
	if len(r.Rows) != 2 {
		t.Fatalf("rows = %+v", r.Rows)
	}
	want := []OutstandingRow{
		{Number: 1, Name: "Alt, Anna", AmountCents: 18000, PaidCents: 2500, OpenCents: 15500},
		{Number: 3, Name: "=Cord, Cem", AmountCents: 4550, PaidCents: 1000, OpenCents: 3550},
	}
	for i, w := range want {
		if r.Rows[i] != w {
			t.Errorf("row %d = %+v, want %+v", i, r.Rows[i], w)
		}
	}
	if r.AmountCents != 22550 || r.PaidCents != 3500 || r.OpenCents != 19050 {
		t.Fatalf("totals = %d / %d / %d", r.AmountCents, r.PaidCents, r.OpenCents)
	}
}

func TestOutstandingPeriodBoundaries(t *testing.T) {
	list := []store.ReconcileFee{
		fee(alt, "2025-12-31", 100, 0),
		fee(alt, "2026-01-01", 200, 0),
		fee(alt, "2026-12-31", 400, 0),
		fee(alt, "2027-01-01", 800, 0),
	}
	r := Outstanding(list, day("2026-01-01"), day("2026-12-31"))
	if len(r.Rows) != 1 || r.Rows[0].AmountCents != 600 || r.OpenCents != 600 {
		t.Fatalf("report = %+v", r)
	}
	// A fee due late in the evening of the last day still counts, whatever
	// the time of day the due date carries.
	late := fee(bach, "2026-12-31", 50, 0)
	late.DueDate = late.DueDate.Add(23*3600e9 + 59*60e9)
	if r := Outstanding([]store.ReconcileFee{late}, day("2026-12-31"), day("2026-12-31")); r.OpenCents != 50 {
		t.Fatalf("fee on the last day missing: %+v", r)
	}
}

func TestOutstandingIgnoresPaidAndOverpaidFees(t *testing.T) {
	paidDate := day("2026-02-01")
	settled := fee(alt, "2026-01-15", 3000, 3000)
	settled.PaidDate = &paidDate
	list := []store.ReconcileFee{settled, fee(bach, "2026-01-15", 3000, 4000), fee(cord, "2026-01-15", 0, 0)}
	r := Outstanding(list, day("2026-01-01"), day("2026-12-31"))
	if len(r.Rows) != 0 || r.AmountCents != 0 || r.PaidCents != 0 || r.OpenCents != 0 {
		t.Fatalf("report = %+v", r)
	}
	pdf := r.PDF(Labels("de"), pdfdoc.Style{})
	if !bytes.Contains(pdf, []byte("Keine offenen Beitr")) {
		t.Fatal("PDF lacks the empty note")
	}
}

func TestOutstandingOutputs(t *testing.T) {
	list := []store.ReconcileFee{fee(alt, "2026-03-01", 123456, 6), fee(cord, "2026-03-01", 4550, 1000)}
	r := Outstanding(list, day("2026-01-01"), day("2026-12-31"))
	var csv bytes.Buffer
	if err := r.CSV(&csv, Labels("de")); err != nil {
		t.Fatal(err)
	}
	want := "Nr.,Name,Forderung,bezahlt,offen\n" +
		"1,\"Alt, Anna\",1234.56,0.06,1234.50\n" +
		"3,\"'=Cord, Cem\",45.50,10.00,35.50\n" +
		",Summe,1280.06,10.06,1270.00\n"
	if csv.String() != want {
		t.Fatalf("csv = %q, want %q", csv.String(), want)
	}
	pdf := string(r.PDF(Labels("de"), pdfdoc.Style{}))
	for _, s := range []string{"Offene Beitr", "Alt, Anna", "1.234,50 ", "1.270,00 ", "Summe", "01.01.2026"} {
		if !strings.Contains(pdf, s) {
			t.Errorf("PDF lacks %q", s)
		}
	}
	if en := string(r.PDF(Labels("en"), pdfdoc.Style{})); !strings.Contains(en, "Outstanding fees") {
		t.Error("English PDF lacks the title")
	}
	if fr := string(r.PDF(Labels("fr"), pdfdoc.Style{})); !strings.Contains(fr, "Cotisations impay") {
		t.Error("French PDF lacks the title")
	}
}

// manyFees returns one open fee each for n members, enough for a PDF of
// several pages.
func manyFees(n int) []store.ReconcileFee {
	list := make([]store.ReconcileFee, 0, n)
	for i := 1; i <= n; i++ {
		m := store.MemberRef{ID: strconv.Itoa(i), Number: i, FirstName: "Vor", LastName: "Nach"}
		list = append(list, fee(m, "2026-03-01", 1000, 0))
	}
	return list
}
