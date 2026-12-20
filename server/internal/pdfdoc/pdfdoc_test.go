package pdfdoc

import (
	"bytes"
	"strings"
	"testing"
)

func manyRows(d *Doc) {
	for i := 0; i < 150; i++ {
		d.Line(10, false, "Zeile")
	}
}

func TestHeaderOnEveryPage(t *testing.T) {
	d := New(false)
	d.SetHeader("TV Musterstadt (1880) e.V.")
	manyRows(d)
	pdf := d.Bytes()
	pages := bytes.Count(pdf, []byte("/Type /Page "))
	if pages < 2 {
		t.Fatalf("expected several pages, got %d", pages)
	}
	// Parentheses in the name are escaped, so the text stays one PDF string.
	if got := bytes.Count(pdf, []byte(`(TV Musterstadt \(1880\) e.V.) Tj`)); got != pages {
		t.Fatalf("header on %d of %d pages", got, pages)
	}
}

func TestHeaderStaysAboveTheContent(t *testing.T) {
	d := New(true)
	d.SetHeader("Verein")
	d.Line(16, true, "Titel")
	pdf := string(d.Bytes())
	// The header sits in the top margin; the first row starts below it at
	// the same place as without a header.
	if !strings.Contains(pdf, "BT /F2 10 Tf 50 563 Td (Verein) Tj ET") {
		t.Fatalf("header not in the top margin:\n%s", pdf)
	}
	if !strings.Contains(pdf, "Td (Titel) Tj") || !strings.Contains(pdf, " 50 525 Td (Titel)") {
		t.Fatalf("title moved:\n%s", pdf)
	}
}

func TestEmptyHeaderChangesNothing(t *testing.T) {
	plain, withEmpty := New(false), New(false)
	withEmpty.SetHeader("   ")
	manyRows(plain)
	manyRows(withEmpty)
	if !bytes.Equal(plain.Bytes(), withEmpty.Bytes()) {
		t.Fatal("an empty header changed the document")
	}
}

func TestLongHeaderIsShortened(t *testing.T) {
	d := New(false)
	d.SetHeader(strings.Repeat("Langer Vereinsname ", 20))
	pdf := string(d.Bytes())
	i := strings.Index(pdf, "BT /F2 10 Tf")
	if i < 0 {
		t.Fatal("no header")
	}
	line := pdf[i : strings.Index(pdf[i:], "\n")+i]
	if !strings.Contains(line, "...) Tj") || len(line) > 150 {
		t.Fatalf("header not shortened to the page width: %q", line)
	}
}
