package report

import (
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
)

// TestSamplePageInEveryLanguage: the sample page is a one-page PDF with the
// placeholder texts of the language, through the same document start as
// every report.
func TestSamplePageInEveryLanguage(t *testing.T) {
	for _, lang := range []string{"de", "en", "fr"} {
		l := Labels(lang)
		pdf := string(Sample(l, pdfdoc.Style{}))
		if !strings.HasPrefix(pdf, "%PDF-") {
			t.Fatalf("%s: not a PDF", lang)
		}
		if n := strings.Count(pdf, "/Type /Page "); n != 1 {
			t.Errorf("%s: %d pages, want 1", lang, n)
		}
		for _, key := range []string{"sample.title", "sample.intro", "sample.col.item", "sample.row.1", "total"} {
			text := l.T(key)
			if text == key {
				t.Errorf("%s: no text for %q", lang, key)
				continue
			}
			if !strings.Contains(pdf, pdfdoc.WinAnsi(firstWords(text))) {
				t.Errorf("%s: %q missing in the PDF", lang, text)
			}
		}
	}
}

// firstWords returns the start of a text that is wrapped onto several lines.
func firstWords(s string) string {
	words := strings.Fields(s)
	return strings.Join(words[:min(3, len(words))], " ")
}

// TestSamplePageUsesStyle: the style of the print template reaches the
// sample page like any report: header, footer, page numbers, accent and font.
func TestSamplePageUsesStyle(t *testing.T) {
	l := Labels("de")
	s := pdfdoc.Style{Header: "TV Muster e.V.", Footer: "Fußzeile", PageNumbers: true,
		Accent: &pdfdoc.RGB{R: 0x1a, G: 0x2b, B: 0x3c}, Font: pdfdoc.Times}
	pdf := string(Sample(l, s))
	for _, want := range []string{"(TV Muster e.V.) Tj", "(" + pdfdoc.WinAnsi("Fußzeile") + ") Tj", "(Seite 1 von 1) Tj",
		"0.102 0.169 0.235 RG", "/BaseFont /Times-Roman"} {
		if !strings.Contains(pdf, want) {
			t.Errorf("%q missing", want)
		}
	}

	plain := string(Sample(l, pdfdoc.Style{}))
	for _, absent := range []string{"TV Muster", " RG", "Times", "(Seite "} {
		if strings.Contains(plain, absent) {
			t.Errorf("plain sample carries %q", absent)
		}
	}
}
