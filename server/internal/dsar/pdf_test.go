package dsar

import (
	"bytes"
	"image"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
)

func longReport() *Report {
	long := strings.Repeat("Müller-Lüdenscheid (Straße) € ", 12)
	rep := &Report{GeneratedAt: time.Now(), GeneratedBy: "a@b.c", MemberID: "m1"}
	for i := 0; i < 8; i++ {
		rows := make([]Record, 20)
		for j := range rows {
			rows[j] = Record{{"k", "Name", long}, {"n", "Empty", nil}}
		}
		rep.Sections = append(rep.Sections, Section{Key: "s", Title: "Section", Records: rows})
	}
	return rep
}

func TestPDFIsWellFormed(t *testing.T) {
	out := longReport().PDF(pdfdoc.Style{})
	if !strings.HasPrefix(string(out), "%PDF-1.4") || !strings.HasSuffix(string(out), "%%EOF\n") {
		t.Fatal("not a PDF")
	}
	if strings.Count(string(out), "/Type /Page ") < 2 {
		t.Error("expected multiple pages")
	}
	if p := os.Getenv("DSAR_PDF_OUT"); p != "" {
		os.WriteFile(p, out, 0o600)
	}
}

// TestPDFUsesTheTemplate: with a template every page carries logo, club
// name, footer and an English page number, in the template's font; without
// one the report is the plain document it was before.
func TestPDFUsesTheTemplate(t *testing.T) {
	rep := longReport()
	logo := image.NewRGBA(image.Rect(0, 0, 12, 12))
	for i := range logo.Pix {
		logo.Pix[i] = 0xff
	}
	encoded, err := pdfdoc.EncodeImage(logo)
	if err != nil {
		t.Fatal(err)
	}
	out := string(rep.PDF(pdfdoc.Style{Header: "TV Musterstadt e.V.", Logo: encoded, Accent: &pdfdoc.RGB{B: 255},
		Font: pdfdoc.Times, Footer: "Datenschutz: vorstand@example.org", PageNumbers: true}))
	pages := strings.Count(out, "/Type /Page ")
	for _, want := range []string{"/Im1 Do", "(TV Musterstadt e.V.) Tj", "(Datenschutz: vorstand@example.org) Tj", "0 0 1 RG"} {
		if got := strings.Count(out, want); got != pages {
			t.Errorf("%q on %d of %d pages", want, got, pages)
		}
	}
	for p := 1; p <= pages; p++ {
		if !strings.Contains(out, "(Page "+strconv.Itoa(p)+" of "+strconv.Itoa(pages)+") Tj") {
			t.Errorf("page %d has no page number", p)
		}
	}
	if !strings.Contains(out, "/BaseFont /Times-Roman") || strings.Contains(out, "Helvetica") {
		t.Error("template font not used")
	}

	plain := rep.PDF(pdfdoc.Style{})
	for _, absent := range []string{"/Subtype /Image", " RG ", "Times", "Page 1 of", "Musterstadt"} {
		if bytes.Contains(plain, []byte(absent)) {
			t.Errorf("%q without a template", absent)
		}
	}
}
