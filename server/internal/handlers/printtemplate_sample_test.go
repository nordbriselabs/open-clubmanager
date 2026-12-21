package handlers

import (
	"context"
	"image"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/printtemplate"
)

const samplePath = "/api/v2/print-template/sample.pdf"

// getSample fetches the sample page as role in the given language.
func (pt *printTemplateTest) getSample(role openapi.AppRole, lang string) *httptest.ResponseRecorder {
	pt.t.Helper()
	req := httptest.NewRequest(http.MethodGet, samplePath, nil)
	req.Header.Set("Authorization", "Bearer "+tokenFor(pt.t, role))
	req.Header.Set("Accept-Language", lang)
	rec := httptest.NewRecorder()
	pt.router.ServeHTTP(rec, req)
	return rec
}

// checkSampleAnswer checks the headers of a sample page answer and returns
// the PDF.
func checkSampleAnswer(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("sample: %d %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/pdf" {
		t.Errorf("Content-Type %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); cd != `attachment; filename="print-template-sample.pdf"` {
		t.Errorf("Content-Disposition %q", cd)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control %q", cc)
	}
	pdf := rec.Body.String()
	if !strings.HasPrefix(pdf, "%PDF-") {
		t.Fatal("not a PDF")
	}
	return pdf
}

// TestPrintTemplateSampleWithoutTemplate: without a saved template the
// sample page looks like a report today: the club name of printClubName and
// nothing else of a template.
func TestPrintTemplateSampleWithoutTemplate(t *testing.T) {
	pt := newPrintTemplateTest(t, &config.Config{AppPreferences: map[string]any{PrintClubNameKey: "Aus der Config"}})
	pdf := checkSampleAnswer(t, pt.getSample(openapi.READONLY, "de"))
	if !strings.Contains(pdf, "(Aus der Config) Tj") || !strings.Contains(pdf, "(Beispielseite der Druckvorlage) Tj") {
		t.Errorf("club name or title missing:\n%s", pdf)
	}
	checkPlainPDF(t, "sample", pdf)
}

// TestPrintTemplateSampleWithTemplate: the sample page carries every part of
// the saved template, in the language of the request.
func TestPrintTemplateSampleWithTemplate(t *testing.T) {
	pt := newPrintTemplateTest(t, &config.Config{AppPreferences: map[string]any{PrintClubNameKey: "Aus der Config"}})
	useTestTemplate(t, pt.api)
	pdf := checkSampleAnswer(t, pt.getSample(openapi.ADMIN, "en"))
	checkTemplatePDF(t, "sample", pdf, tplClubName, tplFooter, tplLogo, tplAccent, tplFont)
	for _, want := range []string{"(Sample page of the print template) Tj", "(Page 1 of 1) Tj"} {
		if !strings.Contains(pdf, want) {
			t.Errorf("%q missing", want)
		}
	}
	if strings.Contains(pdf, "Aus der Config") {
		t.Error("config club name printed although the template has its own")
	}
}

// TestPrintTemplateSampleLeavesOutBrokenValues: a broken logo and an invalid
// colour written directly into the table (as a restored backup could) are
// left out; the sample page is still produced with the rest.
func TestPrintTemplateSampleLeavesOutBrokenValues(t *testing.T) {
	pt := newPrintTemplateTest(t, &config.Config{})
	useTestTemplate(t, pt.api)
	if _, err := pt.api.conn.ExecContext(context.Background(),
		`UPDATE print_template SET accent_color = 'red', logo_png = x'89504e470d0a1a0a0000'`); err != nil {
		t.Fatal(err)
	}
	pdf := checkSampleAnswer(t, pt.getSample(openapi.TREASURER, "de"))
	checkTemplatePDF(t, "sample", pdf, tplClubName, tplFooter, tplFont)
	if strings.Contains(pdf, "/Subtype /Image") {
		t.Error("broken logo embedded")
	}
}

// TestPrintTemplateSampleRoles: every logged-in role may fetch the sample
// page, as it may read the template; without a token nothing is served.
func TestPrintTemplateSampleRoles(t *testing.T) {
	pt := newPrintTemplateTest(t, &config.Config{})
	useTestTemplate(t, pt.api)
	for _, role := range []openapi.AppRole{openapi.ADMIN, openapi.TREASURER, openapi.SECRETARY, openapi.TRAINER, openapi.READONLY} {
		checkSampleAnswer(t, pt.getSample(role, "fr"))
	}
	req := httptest.NewRequest(http.MethodGet, samplePath, nil)
	rec := httptest.NewRecorder()
	pt.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("sample without token: %d", rec.Code)
	}
}

// TestPrintTemplateSampleAnswersLogoBusy: while another logo holds the slot,
// the sample page answers 503 LOGO_BUSY like the other logo endpoints.
func TestPrintTemplateSampleAnswersLogoBusy(t *testing.T) {
	pt := newPrintTemplateTest(t, &config.Config{})
	useTestTemplate(t, pt.api)
	t.Cleanup(printtemplate.SetWaitLimitForTesting(50 * time.Millisecond))

	held, done, released := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(released)
		logo := printtemplate.Logo{PNG: logoPNG(t, 4, 4), Width: 4, Height: 4}
		_ = printtemplate.UseStored(context.Background(), logo, func(image.Image) error {
			close(held)
			<-done
			return nil
		})
	}()
	<-held
	rec := pt.getSample(openapi.READONLY, "de")
	close(done)
	<-released
	if rec.Code != http.StatusServiceUnavailable || pt.errorCode(rec) != "LOGO_BUSY" {
		t.Fatalf("busy slot: %d %s", rec.Code, rec.Body)
	}
	checkTemplatePDF(t, "sample after busy", checkSampleAnswer(t, pt.getSample(openapi.READONLY, "de")),
		tplClubName, tplFooter, tplLogo, tplAccent, tplFont)
}
