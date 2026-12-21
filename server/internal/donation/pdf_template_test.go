package donation

import (
	"bytes"
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
)

func templateReceipts() []Receipt {
	issuer := Issuer{Name: "Kiteclub Nordwind e.V.", Address: "Deichweg 1\n25980 Sylt", TaxOffice: "Nordfriesland",
		TaxNumber: "15/290/12345", ExemptionKind: ExemptionNotice, ExemptionDate: time.Date(2024, 5, 2, 0, 0, 0, 0, time.UTC),
		AssessmentPeriod: "2023", Purposes: "des Sports", Signatory: "Kai Kasse", Place: "Sylt"}
	day := func(m time.Month, d int) time.Time { return time.Date(2026, m, d, 0, 0, 0, 0, time.UTC) }
	single := Receipt{Number: "2026-0001", Kind: KindSingle, RecipientName: "Merle Hansen", RecipientAddress: "Strandweg 2\n25980 Sylt",
		PeriodStart: day(3, 1), PeriodEnd: day(3, 1), IssueDate: day(12, 30), Issuer: issuer,
		Items: []Item{{Date: day(3, 1), Kind: ItemDonation, AmountCents: 15000}}}
	second := single
	second.Number, second.RecipientName = "2026-0002", "Jan Jensen"
	return []Receipt{single, second}
}

// bodyText returns the text operators of a PDF that are not in the page
// margins: the content of the receipts themselves.
func bodyText(pdf []byte, margin ...string) [][]byte {
	var out [][]byte
next:
	for _, line := range bytes.Split(pdf, []byte("\n")) {
		if !bytes.HasSuffix(line, []byte(" Tj ET")) {
			continue
		}
		for _, m := range margin {
			if bytes.Contains(line, []byte(m)) {
				continue next
			}
		}
		out = append(out, line)
	}
	return out
}

// TestPDFUsesOnlyHeadAndFooterOfTheTemplate: the receipt gets logo, club name
// and footer in the margins; the content after the official template keeps
// its font, layout and colour, and no page numbers are added.
func TestPDFUsesOnlyHeadAndFooterOfTheTemplate(t *testing.T) {
	logo := image.NewNRGBA(image.Rect(0, 0, 20, 10))
	for i := range logo.Pix {
		logo.Pix[i] = 0xff
	}
	logo.SetNRGBA(0, 0, color.NRGBA{})
	encoded, err := pdfdoc.EncodeImage(logo)
	if err != nil {
		t.Fatal(err)
	}
	full := pdfdoc.Style{
		Header:      "Kiteclub Nordwind e.V.",
		Logo:        encoded,
		Accent:      &pdfdoc.RGB{R: 200},
		Font:        pdfdoc.Times,
		Footer:      "Vereinsregister VR 4711",
		PageNumbers: true,
	}
	receipts := templateReceipts()
	plain := PDF(receipts, pdfdoc.Style{})
	styled := PDF(receipts, full)

	pages := bytes.Count(styled, []byte("/Type /Page "))
	if pages != 2 {
		t.Fatalf("expected 2 pages, got %d", pages)
	}
	// The club name sits in the top margin, at y = 842 - 50 + 18.
	headLine := " 810 Td (Kiteclub Nordwind e.V.) Tj"
	for _, want := range []string{"/Im1 Do", headLine, "(Vereinsregister VR 4711) Tj"} {
		if got := bytes.Count(styled, []byte(want)); got != pages {
			t.Errorf("%q on %d of %d pages", want, got, pages)
		}
	}
	for _, absent := range []string{"Times", " RG ", "Seite", "Page "} {
		if bytes.Contains(styled, []byte(absent)) && !bytes.Contains(plain, []byte(absent)) {
			t.Errorf("template part %q reached the receipt", absent)
		}
	}
	// The body of the receipts is the same text at the same positions.
	a, b := bodyText(plain), bodyText(styled, headLine, "Vereinsregister VR 4711")
	if len(a) != len(b) {
		t.Fatalf("receipt body has %d text lines with template, %d without", len(b), len(a))
	}
	for i := range a {
		if !bytes.Equal(a[i], b[i]) {
			t.Fatalf("receipt body changed at line %d:\n%s\n%s", i, a[i], b[i])
		}
	}
}

// TestPDFWithoutTemplateIsUnchanged: the zero Style gives the document that
// pdfdoc.New wrote before the template existed.
func TestPDFWithoutTemplateIsUnchanged(t *testing.T) {
	receipts := templateReceipts()
	d := pdfdoc.New(false)
	for i, r := range receipts {
		if i > 0 {
			d.NewPage()
		}
		r.write(d)
	}
	if !bytes.Equal(PDF(receipts, pdfdoc.Style{}), d.Bytes()) {
		t.Error("receipt PDF without template changed")
	}
}
