package report

import (
	"bytes"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

func price(v float64) *float64 { return &v }

func inventoryFixture() ([]store.Item, map[string]string, []store.Loan, map[string]string) {
	items := []store.Item{
		{ID: "i1", Name: "Ball", Category: "Sport", Location: "Halle", Quantity: 10, PurchaseDate: dayPtr("2024-03-01"), PurchasePrice: price(199.99)},
		{ID: "i2", Name: "=Beamer", Category: "Technik", Location: "Büro", Quantity: 1, PurchasePrice: price(450.5)},
		{ID: "i3", Name: "Zelt", Category: "Lager", Location: "Keller", Quantity: 1},
	}
	conditions := map[string]string{"i1": store.ConditionReady, "i2": store.ConditionDamaged}
	returned := dayPtr("2026-02-01")
	loans := []store.Loan{
		{ID: "l1", ItemID: "i1", MemberID: "m1", LoanedAt: day("2026-03-05")},
		{ID: "l2", ItemID: "i1", MemberID: "m2", LoanedAt: day("2026-01-10")},
		{ID: "l3", ItemID: "i2", MemberID: "m1", LoanedAt: day("2026-01-01"), ReturnedAt: returned},
		{ID: "l4", ItemID: "i3", MemberID: "gone", LoanedAt: day("2026-04-01")},
	}
	names := map[string]string{"m1": "Kite, Ida", "m2": "Bach, Ben"}
	return items, conditions, loans, names
}

func TestInventoryTotalValue(t *testing.T) {
	items, conditions, loans, names := inventoryFixture()
	r := Inventory(items, conditions, loans, names)
	if r.TotalCents != 65049 {
		t.Errorf("total = %d, want 65049 (199.99 + 450.50; the item without price adds nothing)", r.TotalCents)
	}
	if r.Unpriced != 1 {
		t.Errorf("unpriced = %d, want 1", r.Unpriced)
	}
	if len(r.Rows) != 3 || r.Rows[0].Name != "Ball" || r.Rows[2].Name != "Zelt" {
		t.Fatalf("rows = %+v", r.Rows)
	}
	if r.Rows[2].Condition != store.ConditionReady {
		t.Errorf("item without status: condition %q, want ready", r.Rows[2].Condition)
	}
	if empty := Inventory(nil, nil, nil, nil); empty.TotalCents != 0 || len(empty.Rows) != 0 {
		t.Errorf("empty inventory: %+v", empty)
	}
}

func TestInventoryShowsOpenLoansOnly(t *testing.T) {
	items, conditions, loans, names := inventoryFixture()
	r := Inventory(items, conditions, loans, names)
	ball := r.Rows[0].Loans
	// Both open loans of the ball, oldest first; the returned loan of the
	// beamer is not shown.
	if len(ball) != 2 || ball[0].Borrower != "Bach, Ben" || ball[1].Borrower != "Kite, Ida" || !ball[0].Since.Equal(day("2026-01-10")) {
		t.Errorf("ball loans = %+v", ball)
	}
	if len(r.Rows[1].Loans) != 0 {
		t.Errorf("returned loan shown: %+v", r.Rows[1].Loans)
	}
	if l := r.Rows[2].Loans; len(l) != 1 || l[0].Borrower != "" {
		t.Errorf("loan to an unknown member = %+v, want one loan without name", l)
	}
}

func TestInventoryCSV(t *testing.T) {
	items, conditions, loans, names := inventoryFixture()
	var buf bytes.Buffer
	if err := Inventory(items, conditions, loans, names).CSV(&buf, Labels("de")); err != nil {
		t.Fatal(err)
	}
	want := "Bezeichnung,Kategorie,Standort,Zustand,Menge,Kaufdatum,Kaufpreis,Ausgeliehen an,Ausgeliehen seit\n" +
		"Ball,Sport,Halle,Einsatzbereit,10,01.03.2024,199.99,\"Bach, Ben; Kite, Ida\",10.01.2026; 05.03.2026\n" +
		"'=Beamer,Technik,Büro,Beschädigt,1,,450.50,,\n" +
		"Zelt,Lager,Keller,Einsatzbereit,1,,,unbekanntes Mitglied,01.04.2026\n" +
		"Gesamtwert,,,,,,650.49,,\n"
	if got := buf.String(); got != want {
		t.Errorf("csv =\n%s\nwant\n%s", got, want)
	}
}

func TestInventoryPDF(t *testing.T) {
	items, conditions, loans, names := inventoryFixture()
	pdf := string(Inventory(items, conditions, loans, names).PDF(Labels("de"), pdfdoc.Style{}))
	for _, s := range []string{"Inventarliste", "Gesamtwert", "650,49", "Kite, Ida", "seit 05.03.2026", "ohne Kaufpreis: 1"} {
		if !strings.Contains(pdf, s) {
			t.Errorf("PDF lacks %q", s)
		}
	}
	if empty := string(Inventory(nil, nil, nil, nil).PDF(Labels("en"), pdfdoc.Style{})); !strings.Contains(empty, "No inventory items.") {
		t.Error("empty PDF lacks the note")
	}
}
