package handlers

import (
	"context"
	"image"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/printtemplate"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// Markers of the template that useTestTemplate saves, as they appear in a PDF.
const (
	tplClubName = "(TV Vorlage e.V.) Tj"
	tplFooter   = "(Registergericht VR 99) Tj"
	tplLogo     = "/Im1 Do"
	tplAccent   = "0.102 0.169 0.235 RG"
	tplFont     = "/BaseFont /Times-Roman"
)

// useTestTemplate saves a print template with every option and a logo in
// the open database of api, as the settings page would.
func useTestTemplate(t *testing.T, api *API) {
	t.Helper()
	saveTestTemplate(t, api.store())
}

// saveTestTemplate saves the test template in st.
func saveTestTemplate(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := context.Background()
	fields := store.PrintTemplateFields(printtemplate.Template{ClubName: "TV Vorlage e.V.", AccentColor: "#1a2b3c",
		Font: printtemplate.FontTimes, Footer: "Registergericht VR 99", PageNumbers: true})
	if err := st.SavePrintTemplate(ctx, fields); err != nil {
		t.Fatal(err)
	}
	logo, err := printtemplate.ProcessUpload(ctx, logoPNG(t, 30, 12))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetPrintTemplateLogo(ctx, logo.PNG, logo.Width, logo.Height, fields); err != nil {
		t.Fatal(err)
	}
}

// checkTemplatePDF checks that a PDF carries the parts of the test template
// named in want on every page, and none of the others.
func checkTemplatePDF(t *testing.T, name, pdf string, want ...string) {
	t.Helper()
	pages := strings.Count(pdf, "/Type /Page ")
	if pages == 0 {
		t.Fatalf("%s: not a PDF", name)
	}
	wanted := map[string]bool{}
	for _, w := range want {
		wanted[w] = true
	}
	for _, marker := range []string{tplClubName, tplFooter, tplLogo, tplAccent, tplFont} {
		got := strings.Count(pdf, marker)
		switch {
		case marker == tplFont:
			if wanted[marker] != (got > 0) {
				t.Errorf("%s: template font used = %v, want %v", name, got > 0, wanted[marker])
			}
		case marker == tplAccent && wanted[marker]:
			if got < pages {
				t.Errorf("%s: accent colour used %d times on %d pages", name, got, pages)
			}
		case wanted[marker]:
			if got != pages {
				t.Errorf("%s: %q on %d of %d pages", name, marker, got, pages)
			}
		default:
			if got != 0 {
				t.Errorf("%s: %q printed although it must not be", name, marker)
			}
		}
	}
}

// checkPlainPDF checks that a PDF carries no part of a print template:
// no logo, no accent colour, Helvetica, no footer and no page numbers.
func checkPlainPDF(t *testing.T, name, pdf string) {
	t.Helper()
	for _, absent := range []string{"/Subtype /Image", " RG ", "Times", "Registergericht", "(Seite ", "(Page "} {
		if strings.Contains(pdf, absent) {
			t.Errorf("%s: %q without a template", name, absent)
		}
	}
}

// TestPDFStyleWithoutTemplate: without a saved template, reports that always
// printed the club name of printClubName keep it; all other PDFs stay plain.
func TestPDFStyleWithoutTemplate(t *testing.T) {
	pt := newPrintTemplateTest(t, &config.Config{AppPreferences: map[string]any{PrintClubNameKey: "Aus der Config"}})
	loaded, err := pt.api.loadPrintTemplate(context.Background(), pt.api.store())
	if err != nil {
		t.Fatal(err)
	}
	if got := styleOf(loaded, true); got.Header != "Aus der Config" || got.Logo != nil || got.Accent != nil ||
		got.Font != pdfdoc.Helvetica || got.Footer != "" || got.PageNumbers {
		t.Errorf("report style = %+v", got)
	}
	if got := styleOf(loaded, false); got.Header != "" || got.Logo != nil || got.Accent != nil || got.PageNumbers {
		t.Errorf("plain style = %+v", got)
	}
}

// TestPDFStyleFromTemplate: a saved template sets every part of the style,
// for every kind of PDF, and replaces the club name of printClubName.
func TestPDFStyleFromTemplate(t *testing.T) {
	pt := newPrintTemplateTest(t, &config.Config{AppPreferences: map[string]any{PrintClubNameKey: "Aus der Config"}})
	useTestTemplate(t, pt.api)
	loaded, err := pt.api.loadPrintTemplate(context.Background(), pt.api.store())
	if err != nil {
		t.Fatal(err)
	}
	for _, legacy := range []bool{true, false} {
		got := styleOf(loaded, legacy)
		if got.Header != "TV Vorlage e.V." || got.Footer != "Registergericht VR 99" || !got.PageNumbers ||
			got.Font != pdfdoc.Times || got.Accent == nil || *got.Accent != (pdfdoc.RGB{R: 0x1a, G: 0x2b, B: 0x3c}) {
			t.Errorf("style = %+v", got)
		}
		if got.Logo == nil {
			t.Fatal("no logo")
		}
		if w, h := got.Logo.Size(); w != 30 || h != 12 {
			t.Errorf("logo size %dx%d", w, h)
		}
	}
}

// TestPDFAnswersLogoBusy: while another logo holds the slot, a PDF endpoint
// with a template logo waits at most the bound and then answers 503
// LOGO_BUSY instead of doing pixel work outside the slot; once the slot is
// free it prints the logo again.
func TestPDFAnswersLogoBusy(t *testing.T) {
	pt := newPrintTemplateTest(t, &config.Config{})
	useTestTemplate(t, pt.api)
	pt.router.Get("/api/v2/attendance/export", auth.Middleware(publicTestSecret)(http.HandlerFunc(pt.api.ExportAttendance)).ServeHTTP)
	const path = "/api/v2/attendance/export?from=2026-10-01&to=2026-10-31&format=pdf"
	t.Cleanup(printtemplate.SetWaitLimitForTesting(50 * time.Millisecond))

	// Hold the slot the only way the app can: by using a stored logo.
	held, done := make(chan struct{}), make(chan struct{})
	go func() {
		logo := printtemplate.Logo{PNG: logoPNG(t, 4, 4), Width: 4, Height: 4}
		_ = printtemplate.UseStored(context.Background(), logo, func(image.Image) error {
			close(held)
			<-done
			return nil
		})
	}()
	<-held
	rec := pt.call(openapi.ADMIN, http.MethodGet, path, nil, "")
	close(done)
	if rec.Code != http.StatusServiceUnavailable || pt.errorCode(rec) != "LOGO_BUSY" {
		t.Fatalf("busy slot: %d %s", rec.Code, rec.Body)
	}

	// The slot is released by the goroutine above; the next request prints.
	deadline := time.Now().Add(2 * time.Second)
	for {
		rec = pt.call(openapi.ADMIN, http.MethodGet, path, nil, "")
		if rec.Code != http.StatusServiceUnavailable || time.Now().After(deadline) {
			break
		}
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("free slot: %d %s", rec.Code, rec.Body)
	}
	checkTemplatePDF(t, "attendance", rec.Body.String(), tplClubName, tplFooter, tplLogo, tplAccent, tplFont)
}

// TestPDFStyleLeavesOutBrokenValues: values that fail their checks (written
// directly into the table, as a restored backup could) are left out; the
// style is still produced.
func TestPDFStyleLeavesOutBrokenValues(t *testing.T) {
	pt := newPrintTemplateTest(t, &config.Config{})
	useTestTemplate(t, pt.api)
	if _, err := pt.api.conn.ExecContext(context.Background(),
		`UPDATE print_template SET accent_color = 'red', font = 'courier', logo_png = x'89504e470d0a1a0a0000', footer = ?`,
		"a\x07b"); err != nil {
		t.Fatal(err)
	}
	loaded, err := pt.api.loadPrintTemplate(context.Background(), pt.api.store())
	if err != nil {
		t.Fatal(err)
	}
	got := styleOf(loaded, true)
	if got.Header != "TV Vorlage e.V." || got.Logo != nil || got.Accent != nil || got.Font != pdfdoc.Helvetica ||
		got.Footer != "" || !got.PageNumbers {
		t.Errorf("style = %+v", got)
	}
}
