package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/printtemplate"
)

type printTemplateTest struct {
	t      *testing.T
	api    *API
	router chi.Router
}

func newPrintTemplateTest(t *testing.T, cfg *config.Config) *printTemplateTest {
	t.Helper()
	conn, err := dbpkg.Open(context.Background(), filepath.Join(t.TempDir(), "club.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	t.Setenv("SERVER_CONFIG_FILE", filepath.Join(t.TempDir(), "config.json"))
	cfg.JWTSecret = publicTestSecret
	api := New(cfg, conn)
	router := chi.NewRouter()
	mw := auth.Middleware(publicTestSecret)
	router.Get("/api/v2/print-template", mw(http.HandlerFunc(api.GetPrintTemplate)).ServeHTTP)
	router.Put("/api/v2/print-template", mw(http.HandlerFunc(api.SavePrintTemplate)).ServeHTTP)
	router.Get("/api/v2/print-template/logo", mw(http.HandlerFunc(api.GetPrintTemplateLogo)).ServeHTTP)
	router.Put("/api/v2/print-template/logo", mw(http.HandlerFunc(api.UploadPrintTemplateLogo)).ServeHTTP)
	router.Delete("/api/v2/print-template/logo", mw(http.HandlerFunc(api.DeletePrintTemplateLogo)).ServeHTTP)
	router.Get("/api/v2/print-template/sample.pdf", mw(http.HandlerFunc(api.PrintTemplateSample)).ServeHTTP)
	return &printTemplateTest{t: t, api: api, router: router}
}

func (pt *printTemplateTest) call(role openapi.AppRole, method, path string, body []byte, contentType string) *httptest.ResponseRecorder {
	pt.t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Authorization", "Bearer "+tokenFor(pt.t, role))
	rec := httptest.NewRecorder()
	pt.router.ServeHTTP(rec, req)
	return rec
}

func (pt *printTemplateTest) get(role openapi.AppRole) printTemplateResponse {
	pt.t.Helper()
	rec := pt.call(role, http.MethodGet, "/api/v2/print-template", nil, "")
	if rec.Code != http.StatusOK {
		pt.t.Fatalf("get template: %d %s", rec.Code, rec.Body)
	}
	return decodeTemplate(pt.t, rec)
}

func decodeTemplate(t *testing.T, rec *httptest.ResponseRecorder) printTemplateResponse {
	t.Helper()
	var out printTemplateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
	return out
}

func (pt *printTemplateTest) upload(role openapi.AppRole, data []byte, contentType string) *httptest.ResponseRecorder {
	pt.t.Helper()
	return pt.call(role, http.MethodPut, "/api/v2/print-template/logo", data, contentType)
}

func (pt *printTemplateTest) errorCode(rec *httptest.ResponseRecorder) string {
	pt.t.Helper()
	var e openapi.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || e.Code == nil {
		pt.t.Fatalf("no error code in %d %s", rec.Code, rec.Body)
	}
	return *e.Code
}

func logoPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func logoJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(logoPNG(t, w, h)))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestPrintTemplateTakesOverPrintClubName: without a template, the club
// name of the config is returned; after the first save the table has its
// own name, and the config value stays unchanged (ADR 0007 section 5).
func TestPrintTemplateTakesOverPrintClubName(t *testing.T) {
	pt := newPrintTemplateTest(t, &config.Config{AppPreferences: map[string]any{PrintClubNameKey: "  TV Musterstadt e.V. "}})

	got := pt.get(openapi.READONLY)
	if got.Saved || got.ClubName != "TV Musterstadt e.V." || got.Font != printtemplate.FontHelvetica ||
		got.AccentColor != nil || got.Footer != "" || got.PageNumbers || got.LogoStatus != logoStatusNone {
		t.Fatalf("defaults: %+v", got)
	}

	rec := pt.call(openapi.ADMIN, http.MethodPut, "/api/v2/print-template",
		[]byte(`{"clubName":" SV Beispiel ","accentColor":"#AA0033","font":"times","footer":"VR 42","pageNumbers":true}`), "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	got = decodeTemplate(t, rec)
	if !got.Saved || got.ClubName != "SV Beispiel" || got.AccentColor == nil || *got.AccentColor != "#aa0033" ||
		got.Font != "times" || got.Footer != "VR 42" || !got.PageNumbers || got.UpdatedAt == nil {
		t.Fatalf("saved: %+v", got)
	}
	if pt.api.printClubName() != "TV Musterstadt e.V." {
		t.Fatalf("config value changed: %q", pt.api.printClubName())
	}

	// An empty name in the table means no name; it does not fall back.
	rec = pt.call(openapi.ADMIN, http.MethodPut, "/api/v2/print-template",
		[]byte(`{"clubName":"","accentColor":null,"font":"helvetica","footer":"","pageNumbers":false}`), "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("save empty: %d %s", rec.Code, rec.Body)
	}
	if got = pt.get(openapi.ADMIN); got.ClubName != "" || got.AccentColor != nil || !got.Saved {
		t.Fatalf("after saving an empty name: %+v", got)
	}
}

// TestPrintTemplateLogoFirstKeepsConfigName: uploading a logo before the
// template was saved creates the row with the config's club name.
func TestPrintTemplateLogoFirstKeepsConfigName(t *testing.T) {
	pt := newPrintTemplateTest(t, &config.Config{AppPreferences: map[string]any{PrintClubNameKey: "TV Musterstadt e.V."}})
	if rec := pt.upload(openapi.ADMIN, logoPNG(t, 40, 20), "image/png"); rec.Code != http.StatusOK {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	got := pt.get(openapi.ADMIN)
	if !got.Saved || got.ClubName != "TV Musterstadt e.V." || got.LogoStatus != logoStatusOK || *got.LogoWidth != 40 || *got.LogoHeight != 20 {
		t.Fatalf("after logo upload: %+v", got)
	}
}

// TestPrintTemplateIgnoresBadConfigName: a club name in the config file
// that fails the template's check (here one character too long, as a
// hand-edited config could hold) is neither shown nor stored by the first
// logo upload; the template starts without a name.
func TestPrintTemplateIgnoresBadConfigName(t *testing.T) {
	long := strings.Repeat("x", printtemplate.MaxClubNameLen+1)
	pt := newPrintTemplateTest(t, &config.Config{AppPreferences: map[string]any{PrintClubNameKey: long}})
	if got := pt.get(openapi.ADMIN); got.Saved || got.ClubName != "" {
		t.Fatalf("defaults: %+v", got)
	}
	rec := pt.upload(openapi.ADMIN, logoPNG(t, 16, 16), "image/png")
	if rec.Code != http.StatusOK {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	got := pt.get(openapi.ADMIN)
	if !got.Saved || got.ClubName != "" || len(got.InvalidFields) != 0 || got.LogoStatus != logoStatusOK {
		t.Fatalf("after logo upload: %+v", got)
	}
}

func TestPrintTemplateRejectsInvalidInput(t *testing.T) {
	pt := newPrintTemplateTest(t, &config.Config{})
	valid := map[string]any{"clubName": "Verein", "accentColor": "#112233", "font": "helvetica", "footer": "", "pageNumbers": false}
	for name, tc := range map[string]struct {
		change map[string]any
		field  string
		code   string
	}{
		"color without hash": {map[string]any{"accentColor": "112233"}, "accentColor", "invalid"},
		"color short":        {map[string]any{"accentColor": "#fff"}, "accentColor", "invalid"},
		"color name":         {map[string]any{"accentColor": "red"}, "accentColor", "invalid"},
		"font courier":       {map[string]any{"font": "courier"}, "font", "invalid"},
		"font file":          {map[string]any{"font": "../fonts/x.ttf"}, "font", "invalid"},
		"name too long":      {map[string]any{"clubName": strings.Repeat("x", 121)}, "clubName", "too_long"},
		"name two lines":     {map[string]any{"clubName": "a\nb"}, "clubName", "invalid"},
		"footer too long":    {map[string]any{"footer": strings.Repeat("x", 201)}, "footer", "too_long"},
		"font missing":       {map[string]any{"font": nil}, "font", "required"},
	} {
		body := map[string]any{}
		for k, v := range valid {
			body[k] = v
		}
		for k, v := range tc.change {
			if v == nil {
				delete(body, k)
			} else {
				body[k] = v
			}
		}
		raw, _ := json.Marshal(body)
		rec := pt.call(openapi.ADMIN, http.MethodPut, "/api/v2/print-template", raw, "application/json")
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
			continue
		}
		var e openapi.ErrorResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &e)
		if e.Fields == nil || len(*e.Fields) != 1 || (*e.Fields)[0].Field != tc.field || (*e.Fields)[0].Code != tc.code {
			t.Errorf("%s: %s", name, rec.Body)
		}
	}
	for name, body := range map[string]string{
		"unknown field": `{"clubName":"x","font":"helvetica","footer":"","pageNumbers":false,"logo":"AAAA"}`,
		"not json":      `clubName=x`,
		"wrong type":    `{"clubName":1,"font":"helvetica","footer":"","pageNumbers":false}`,
	} {
		if rec := pt.call(openapi.ADMIN, http.MethodPut, "/api/v2/print-template", []byte(body), "application/json"); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if got := pt.get(openapi.ADMIN); got.Saved {
		t.Fatalf("an invalid request created the template: %+v", got)
	}
}

// TestPrintTemplateRoles: every role may read, only ADMIN may change.
func TestPrintTemplateRoles(t *testing.T) {
	pt := newPrintTemplateTest(t, &config.Config{})
	if rec := pt.upload(openapi.ADMIN, logoPNG(t, 10, 10), "image/png"); rec.Code != http.StatusOK {
		t.Fatalf("admin upload: %d %s", rec.Code, rec.Body)
	}
	body := []byte(`{"clubName":"Fremd","accentColor":null,"font":"times","footer":"","pageNumbers":true}`)
	for _, role := range []openapi.AppRole{openapi.TREASURER, openapi.SECRETARY, openapi.TRAINER, openapi.READONLY} {
		for _, req := range []struct {
			method string
			path   string
			body   []byte
		}{
			{http.MethodPut, "/api/v2/print-template", body},
			{http.MethodPut, "/api/v2/print-template/logo", logoPNG(t, 12, 12)},
			{http.MethodDelete, "/api/v2/print-template/logo", nil},
		} {
			rec := pt.call(role, req.method, req.path, req.body, "application/json")
			if rec.Code != http.StatusForbidden || pt.errorCode(rec) != "FORBIDDEN" {
				t.Errorf("%s %s %s: %d %s", role, req.method, req.path, rec.Code, rec.Body)
			}
		}
		if got := pt.get(role); got.ClubName != "" || got.LogoStatus != logoStatusOK || *got.LogoWidth != 10 {
			t.Errorf("%s read: %+v", role, got)
		}
		if rec := pt.call(role, http.MethodGet, "/api/v2/print-template/logo", nil, ""); rec.Code != http.StatusOK {
			t.Errorf("%s logo read: %d", role, rec.Code)
		}
	}
	// Without a token nothing is served.
	req := httptest.NewRequest(http.MethodGet, "/api/v2/print-template/logo", nil)
	rec := httptest.NewRecorder()
	pt.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("logo without token: %d", rec.Code)
	}
}

func TestPrintTemplateLogoUploadAndServe(t *testing.T) {
	pt := newPrintTemplateTest(t, &config.Config{})

	if rec := pt.call(openapi.ADMIN, http.MethodGet, "/api/v2/print-template/logo", nil, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("logo before upload: %d", rec.Code)
	}

	// The format is taken from the content: a PNG sent as image/jpeg is a
	// PNG, a JPEG sent as octet-stream a JPEG.
	for name, data := range map[string][]byte{"png as jpeg": logoPNG(t, 30, 10), "jpeg": logoJPEG(t, 30, 10)} {
		rec := pt.upload(openapi.ADMIN, data, "image/jpeg")
		if name == "jpeg" {
			rec = pt.upload(openapi.ADMIN, data, "application/octet-stream")
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", name, rec.Code, rec.Body)
		}
		got := decodeTemplate(t, rec)
		if got.LogoStatus != logoStatusOK || *got.LogoWidth != 30 || *got.LogoHeight != 10 {
			t.Fatalf("%s: %+v", name, got)
		}
	}

	rec := pt.call(openapi.READONLY, http.MethodGet, "/api/v2/print-template/logo", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("serve: %d %s", rec.Code, rec.Body)
	}
	if rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("headers: %v", rec.Header())
	}
	if _, err := png.Decode(bytes.NewReader(rec.Body.Bytes())); err != nil {
		t.Fatalf("served logo is not a PNG: %v", err)
	}

	// Removing the logo keeps the other fields.
	if rec := pt.call(openapi.ADMIN, http.MethodPut, "/api/v2/print-template",
		[]byte(`{"clubName":"Verein","accentColor":null,"font":"times","footer":"","pageNumbers":false}`), "application/json"); rec.Code != http.StatusOK {
		t.Fatalf("save: %d", rec.Code)
	}
	rec = pt.call(openapi.ADMIN, http.MethodDelete, "/api/v2/print-template/logo", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if got := decodeTemplate(t, rec); got.LogoStatus != logoStatusNone || got.LogoWidth != nil || got.ClubName != "Verein" || got.Font != "times" {
		t.Fatalf("after delete: %+v", got)
	}
	if rec := pt.call(openapi.ADMIN, http.MethodGet, "/api/v2/print-template/logo", nil, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("logo after delete: %d", rec.Code)
	}
}

func TestPrintTemplateLogoUploadErrors(t *testing.T) {
	pt := newPrintTemplateTest(t, &config.Config{})
	if rec := pt.upload(openapi.ADMIN, logoPNG(t, 16, 16), "image/png"); rec.Code != http.StatusOK {
		t.Fatalf("first upload: %d", rec.Code)
	}
	before := pt.call(openapi.ADMIN, http.MethodGet, "/api/v2/print-template/logo", nil, "").Body.Bytes()

	tooLarge := logoPNG(t, 8, 8)
	tooLarge = append(tooLarge, make([]byte, printtemplate.MaxUploadBytes+1-len(tooLarge))...)
	good := logoPNG(t, 40, 40)
	for name, tc := range map[string]struct {
		data   []byte
		status int
		code   string
	}{
		"1 MiB + 1 byte":     {tooLarge, http.StatusRequestEntityTooLarge, "LOGO_TOO_LARGE"},
		"png 2001 wide":      {logoPNG(t, 2001, 1), http.StatusBadRequest, "LOGO_TOO_MANY_PIXELS"},
		"jpeg 2001 high":     {logoJPEG(t, 1, 2001), http.StatusBadRequest, "LOGO_TOO_MANY_PIXELS"},
		"broken png":         {good[:len(good)/2], http.StatusBadRequest, "LOGO_INVALID"},
		"gif":                {[]byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;"), http.StatusUnsupportedMediaType, "LOGO_UNSUPPORTED_FORMAT"},
		"svg":                {[]byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), http.StatusUnsupportedMediaType, "LOGO_UNSUPPORTED_FORMAT"},
		"text named png":     {[]byte("hello, I am a logo"), http.StatusUnsupportedMediaType, "LOGO_UNSUPPORTED_FORMAT"},
		"empty":              {nil, http.StatusUnsupportedMediaType, "LOGO_UNSUPPORTED_FORMAT"},
		"webp":               {[]byte("RIFF\x24\x00\x00\x00WEBPVP8 "), http.StatusUnsupportedMediaType, "LOGO_UNSUPPORTED_FORMAT"},
		"pdf":                {[]byte("%PDF-1.4"), http.StatusUnsupportedMediaType, "LOGO_UNSUPPORTED_FORMAT"},
		"truncated jpeg":     {[]byte{0xff, 0xd8, 0xff, 0xe0}, http.StatusBadRequest, "LOGO_INVALID"},
		"html in png name":   {[]byte("<html><script>alert(1)</script>"), http.StatusUnsupportedMediaType, "LOGO_UNSUPPORTED_FORMAT"},
		"jpeg 2001 wide big": {logoJPEG(t, 2001, 3), http.StatusBadRequest, "LOGO_TOO_MANY_PIXELS"},
	} {
		rec := pt.upload(openapi.ADMIN, tc.data, "image/png")
		if rec.Code != tc.status || pt.errorCode(rec) != tc.code {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	// No failed upload changed the stored logo.
	after := pt.call(openapi.ADMIN, http.MethodGet, "/api/v2/print-template/logo", nil, "").Body.Bytes()
	if !bytes.Equal(before, after) {
		t.Fatal("a refused upload changed the stored logo")
	}
}

// TestPrintTemplateIgnoresBadStoredValues writes values directly into the
// table, as a crafted backup could: they are reported as invalid and never
// served (ADR 0007 section 6).
func TestPrintTemplateIgnoresBadStoredValues(t *testing.T) {
	pt := newPrintTemplateTest(t, &config.Config{AppPreferences: map[string]any{PrintClubNameKey: "Aus der Config"}})
	if rec := pt.upload(openapi.ADMIN, logoPNG(t, 20, 20), "image/png"); rec.Code != http.StatusOK {
		t.Fatalf("upload: %d", rec.Code)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pt.api.conn.ExecContext(context.Background(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	logoGone := func(what string) {
		t.Helper()
		got := pt.get(openapi.ADMIN)
		if got.LogoStatus != logoStatusInvalid || got.LogoWidth != nil {
			t.Fatalf("%s: %+v", what, got)
		}
		if rec := pt.call(openapi.ADMIN, http.MethodGet, "/api/v2/print-template/logo", nil, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("%s: logo served with %d", what, rec.Code)
		}
	}

	exec(`UPDATE print_template SET logo_png = x'00112233'`)
	logoGone("broken logo")
	exec(`UPDATE print_template SET logo_png = zeroblob(3145729)`)
	logoGone("logo of 3 MiB + 1 byte")
	exec(`UPDATE print_template SET logo_png = 'short text'`)
	logoGone("text in logo_png")
	exec(`UPDATE print_template SET logo_png = ?, logo_width = 21`, logoPNG(t, 20, 20))
	logoGone("size does not match")
	exec(`UPDATE print_template SET logo_width = zeroblob(1048576), logo_height = 20`)
	logoGone("blob in logo_width")

	exec(`UPDATE print_template SET club_name = ?, footer = ?, accent_color = 'red', font = 'courier', page_numbers = zeroblob(1048576)`,
		strings.Repeat("x", 100000), strings.Repeat("y", 100000))
	got := pt.get(openapi.ADMIN)
	want := []string{"clubName", "footer", "accentColor", "font", "pageNumbers"}
	if strings.Join(got.InvalidFields, ",") != strings.Join(want, ",") {
		t.Fatalf("invalid fields %v, want %v", got.InvalidFields, want)
	}
	// Invalid values come back as defaults; the name does not fall back to
	// the config, because the database has its own template.
	if got.ClubName != "" || got.Footer != "" || got.AccentColor != nil || got.Font != printtemplate.FontHelvetica || got.PageNumbers {
		t.Fatalf("defaults for invalid values: %+v", got)
	}

	// Texts that pass the SQL bounds but not Go (control character, 201
	// characters).
	exec(`UPDATE print_template SET club_name = ?, footer = ?`, "a\x07b", strings.Repeat("z", 201))
	if got := pt.get(openapi.ADMIN); got.ClubName != "" || got.Footer != "" || len(got.InvalidFields) < 2 ||
		got.InvalidFields[0] != "clubName" || got.InvalidFields[1] != "footer" {
		t.Fatalf("Go checks of stored text: %+v", got)
	}

	// Replacing the logo fixes it.
	if rec := pt.upload(openapi.ADMIN, logoPNG(t, 20, 20), "image/png"); rec.Code != http.StatusOK || decodeTemplate(t, rec).LogoStatus != logoStatusOK {
		t.Fatalf("replace broken logo: %d %s", rec.Code, rec.Body)
	}
}
