package handlers

import (
	"context"
	"errors"
	"image"
	"io"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/printtemplate"
	"github.com/nordbriselabs/open-clubmanager/server/internal/report"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// ── Print template (ADR 0007) ────────────────────────────────────────────────
// The print template is stored in the local table print_template of the
// club database, never synced. These routes are wired in cmd/server (not
// generated), so the role check happens here: every logged-in role may read
// the template, only ADMIN may change it, as for printClubName.

// Values of printTemplateResponse.LogoStatus.
const (
	logoStatusNone    = "none"
	logoStatusOK      = "ok"
	logoStatusInvalid = "invalid"
)

// printTemplateResponse is the template as the API returns it.
type printTemplateResponse struct {
	ClubName    string  `json:"clubName"`
	AccentColor *string `json:"accentColor"`
	Font        string  `json:"font"`
	Footer      string  `json:"footer"`
	PageNumbers bool    `json:"pageNumbers"`
	// LogoStatus is none, ok or invalid; an invalid logo is never served.
	LogoStatus string `json:"logoStatus"`
	LogoWidth  *int   `json:"logoWidth"`
	LogoHeight *int   `json:"logoHeight"`
	// Saved is false while this database has no template: the values are
	// then the defaults, with the club name of the app preference
	// printClubName.
	Saved bool `json:"saved"`
	// InvalidFields names stored values that failed their checks; they are
	// returned as their default and left out of PDFs.
	InvalidFields []string   `json:"invalidFields"`
	UpdatedAt     *time.Time `json:"updatedAt"`
}

// printTemplateRequest is the body of PUT /print-template. Every field is
// required; accentColor may be null or "" for no accent colour.
type printTemplateRequest struct {
	ClubName    *string `json:"clubName"`
	AccentColor *string `json:"accentColor"`
	Font        *string `json:"font"`
	Footer      *string `json:"footer"`
	PageNumbers *bool   `json:"pageNumbers"`
}

// requireTemplateAdmin answers 403 FORBIDDEN unless the login is ADMIN.
func requireTemplateAdmin(w http.ResponseWriter, r *http.Request) bool {
	claims, ok := auth.ClaimsFromContext(r.Context())
	if !ok || claims.AppRole != openapi.ADMIN {
		code := "FORBIDDEN"
		writeJSON(w, http.StatusForbidden, openapi.ErrorResponse{Code: &code, Error: "only administrators may change the print template"})
		return false
	}
	return true
}

// loadedPrintTemplate is the template of the database after all checks of
// ADR 0007 section 6, with the logo only if it passed.
type loadedPrintTemplate struct {
	template      printtemplate.Template
	saved         bool
	invalidFields []string
	logo          *printtemplate.Logo
	// logoPDF is the logo encoded for PDFs, set together with logo.
	logoPDF    *pdfdoc.EncodedImage
	logoStatus string
	updatedAt  time.Time
}

// loadPrintTemplate reads the template with the guarded query and checks
// every value again; a value that fails is replaced by its default and
// named in invalidFields. Without a row, the defaults apply with the club
// name of the app preference printClubName.
func (a *API) loadPrintTemplate(ctx context.Context, st *store.Store) (loadedPrintTemplate, error) {
	stored, err := st.GetPrintTemplate(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return loadedPrintTemplate{template: printtemplate.Default(a.templateDefaultClubName()), logoStatus: logoStatusNone, invalidFields: []string{}}, nil
	}
	if err != nil {
		return loadedPrintTemplate{}, err
	}
	out := loadedPrintTemplate{template: printtemplate.Default(""), saved: true, invalidFields: []string{}, updatedAt: stored.UpdatedAt}
	invalid := func(field string) { out.invalidFields = append(out.invalidFields, field) }

	if v, err := checkStoredText(stored.ClubName, printtemplate.MaxClubNameLen); err == nil {
		out.template.ClubName = v
	} else {
		invalid("clubName")
	}
	if v, err := checkStoredText(stored.Footer, printtemplate.MaxFooterLen); err == nil {
		out.template.Footer = v
	} else {
		invalid("footer")
	}
	if stored.AccentColor != nil {
		if v, err := printtemplate.CheckAccentColor(*stored.AccentColor); err == nil {
			out.template.AccentColor = v
		} else {
			invalid("accentColor")
		}
	}
	if stored.Font != nil {
		if v, err := printtemplate.CheckFont(*stored.Font); err == nil {
			out.template.Font = v
		} else {
			invalid("font")
		}
	} else {
		invalid("font")
	}
	if stored.PageNumbers != nil && (*stored.PageNumbers == 0 || *stored.PageNumbers == 1) {
		out.template.PageNumbers = *stored.PageNumbers == 1
	} else {
		invalid("pageNumbers")
	}

	out.logoStatus = logoStatusNone
	switch {
	case stored.LogoType == "null":
	case stored.LogoType != "blob":
		log.Printf("print template: stored logo has the wrong type %q; left out", stored.LogoType)
		out.logoStatus = logoStatusInvalid
	case stored.Logo == nil:
		log.Printf("print template: stored logo too large (%d bytes); left out", derefInt64(stored.LogoLength))
		out.logoStatus = logoStatusInvalid
	case stored.LogoWidth == nil || stored.LogoHeight == nil:
		log.Printf("print template: stored logo has no valid size; left out")
		out.logoStatus = logoStatusInvalid
	default:
		logo := printtemplate.Logo{PNG: stored.Logo, Width: int(*stored.LogoWidth), Height: int(*stored.LogoHeight)}
		// The logo is encoded for PDFs while the logo slot is held, so no
		// pixel work on it runs outside the slot (ADR 0007 section 3 step 0).
		var encoded *pdfdoc.EncodedImage
		err := printtemplate.UseStored(ctx, logo, func(img image.Image) error {
			var err error
			encoded, err = pdfdoc.EncodeImage(img)
			return err
		})
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return loadedPrintTemplate{}, ctxErr
			}
			if errors.Is(err, printtemplate.ErrLogoBusy) {
				// Not checked, so neither served nor reported as invalid.
				return loadedPrintTemplate{}, err
			}
			log.Printf("print template: stored logo refused: %v; left out", err)
			out.logoStatus = logoStatusInvalid
			break
		}
		out.logo = &logo
		out.logoPDF = encoded
		out.logoStatus = logoStatusOK
	}
	return out, nil
}

// templateDefaultClubName is the club name of the app preference
// printClubName for a template that is not saved yet, after the same check
// as a saved name; a name that fails it is left out ("").
func (a *API) templateDefaultClubName() string {
	name, err := printtemplate.CheckText(a.printClubName(), printtemplate.MaxClubNameLen)
	if err != nil {
		return ""
	}
	return name
}

// writeLoadError answers a failed loadPrintTemplate.
func writeLoadError(w http.ResponseWriter, err error) {
	if errors.Is(err, printtemplate.ErrLogoBusy) {
		logoError(w, http.StatusServiceUnavailable, "LOGO_BUSY", "another logo is being processed; try again")
		return
	}
	writeStoreError(w, err, "", "failed to load the print template")
}

// checkStoredText checks a text value read with the guarded query.
func checkStoredText(v *string, limit int) (string, error) {
	if v == nil {
		return "", printtemplate.ErrTooLong
	}
	return printtemplate.CheckText(*v, limit)
}

func derefInt64(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}

func (l loadedPrintTemplate) response() printTemplateResponse {
	resp := printTemplateResponse{
		ClubName:      l.template.ClubName,
		Font:          l.template.Font,
		Footer:        l.template.Footer,
		PageNumbers:   l.template.PageNumbers,
		LogoStatus:    l.logoStatus,
		Saved:         l.saved,
		InvalidFields: l.invalidFields,
	}
	if l.template.AccentColor != "" {
		c := l.template.AccentColor
		resp.AccentColor = &c
	}
	if l.logo != nil {
		w, h := l.logo.Width, l.logo.Height
		resp.LogoWidth, resp.LogoHeight = &w, &h
	}
	if l.saved && !l.updatedAt.IsZero() {
		u := l.updatedAt
		resp.UpdatedAt = &u
	}
	return resp
}

// writePrintTemplate answers with the current template.
func (a *API) writePrintTemplate(w http.ResponseWriter, r *http.Request, st *store.Store, status int) {
	loaded, err := a.loadPrintTemplate(r.Context(), st)
	if err != nil {
		writeLoadError(w, err)
		return
	}
	writeJSON(w, status, loaded.response())
}

// GetPrintTemplate returns the print template of the open database.
func (a *API) GetPrintTemplate(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok {
		return
	}
	a.writePrintTemplate(w, r, st, http.StatusOK)
}

// SavePrintTemplate replaces the fields of the print template (not the
// logo). The first save creates the template of this database.
func (a *API) SavePrintTemplate(w http.ResponseWriter, r *http.Request) {
	if !requireTemplateAdmin(w, r) {
		return
	}
	st, ok := a.requireStore(w)
	if !ok {
		return
	}
	var req printTemplateRequest
	if !decodeStrict(w, r, 1<<14, &req) {
		return
	}
	var missing []store.FieldError
	for _, f := range []struct {
		name    string
		present bool
	}{
		{"clubName", req.ClubName != nil}, {"font", req.Font != nil}, {"footer", req.Footer != nil}, {"pageNumbers", req.PageNumbers != nil},
	} {
		if !f.present {
			missing = append(missing, store.FieldError{Field: f.name, Code: store.CodeRequired})
		}
	}
	if missing != nil {
		writeValidationError(w, missing)
		return
	}
	tpl := printtemplate.Template{ClubName: *req.ClubName, Font: *req.Font, Footer: *req.Footer, PageNumbers: *req.PageNumbers}
	if req.AccentColor != nil {
		tpl.AccentColor = *req.AccentColor
	}
	tpl, problems := printtemplate.Normalize(tpl)
	if problems != nil {
		fields := make([]store.FieldError, len(problems))
		for i, p := range problems {
			fields[i] = store.FieldError{Field: p.Field, Code: store.CodeInvalid}
			if errors.Is(p.Err, printtemplate.ErrTooLong) {
				fields[i].Code, fields[i].Limit = store.CodeTooLong, p.Limit
			}
		}
		writeValidationError(w, fields)
		return
	}
	if err := st.SavePrintTemplate(r.Context(), store.PrintTemplateFields(tpl)); err != nil {
		writeStoreError(w, err, "", "failed to save the print template")
		return
	}
	a.writePrintTemplate(w, r, st, http.StatusOK)
}

// GetPrintTemplateLogo serves the stored logo as PNG, only after it passed
// the checks of ADR 0007 section 6; a missing or invalid logo answers 404.
func (a *API) GetPrintTemplateLogo(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok {
		return
	}
	loaded, err := a.loadPrintTemplate(r.Context(), st)
	if err != nil {
		writeLoadError(w, err)
		return
	}
	if loaded.logo == nil {
		code := "LOGO_NOT_FOUND"
		writeJSON(w, http.StatusNotFound, openapi.ErrorResponse{Code: &code, Error: "no valid logo is stored"})
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(loaded.logo.PNG)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(loaded.logo.PNG)
}

// UploadPrintTemplateLogo accepts a PNG or JPEG file as the raw request
// body (at most 1 MiB, at most 2000 × 2000 pixels), re-encodes it as PNG and
// stores only the re-encoded logo (ADR 0007 section 3). The upload is held
// in memory and never written to disk.
func (a *API) UploadPrintTemplateLogo(w http.ResponseWriter, r *http.Request) {
	if !requireTemplateAdmin(w, r) {
		return
	}
	st, ok := a.requireStore(w)
	if !ok {
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, printtemplate.MaxUploadBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			logoError(w, http.StatusRequestEntityTooLarge, "LOGO_TOO_LARGE", "the logo file may have at most 1 MiB")
			return
		}
		badRequest(w, "the logo could not be read")
		return
	}
	logo, err := printtemplate.ProcessUpload(r.Context(), data)
	switch {
	case err == nil:
	case errors.Is(err, printtemplate.ErrLogoTooLarge):
		logoError(w, http.StatusRequestEntityTooLarge, "LOGO_TOO_LARGE", "the logo file may have at most 1 MiB")
		return
	case errors.Is(err, printtemplate.ErrLogoFormat):
		logoError(w, http.StatusUnsupportedMediaType, "LOGO_UNSUPPORTED_FORMAT", "the logo must be a PNG or JPEG file")
		return
	case errors.Is(err, printtemplate.ErrLogoDimensions):
		logoError(w, http.StatusBadRequest, "LOGO_TOO_MANY_PIXELS", "the logo may have at most 2000 × 2000 pixels")
		return
	case errors.Is(err, printtemplate.ErrLogoUnreadable), errors.Is(err, printtemplate.ErrLogoStoredLarge):
		logoError(w, http.StatusBadRequest, "LOGO_INVALID", "the logo file is damaged or cannot be read")
		return
	default:
		// ErrLogoBusy, or the request ended while another logo was being
		// processed.
		logoError(w, http.StatusServiceUnavailable, "LOGO_BUSY", "another logo is being processed; try again")
		return
	}
	if err := st.SetPrintTemplateLogo(r.Context(), logo.PNG, logo.Width, logo.Height,
		store.PrintTemplateFields(printtemplate.Default(a.templateDefaultClubName()))); err != nil {
		writeStoreError(w, err, "", "failed to save the logo")
		return
	}
	a.writePrintTemplate(w, r, st, http.StatusOK)
}

// DeletePrintTemplateLogo removes the logo; the other fields stay.
func (a *API) DeletePrintTemplateLogo(w http.ResponseWriter, r *http.Request) {
	if !requireTemplateAdmin(w, r) {
		return
	}
	st, ok := a.requireStore(w)
	if !ok {
		return
	}
	if err := st.RemovePrintTemplateLogo(r.Context()); err != nil {
		writeStoreError(w, err, "", "failed to remove the logo")
		return
	}
	a.writePrintTemplate(w, r, st, http.StatusOK)
}

// PrintTemplateSample renders a sample page with the saved print template
// as PDF: GET /api/v2/print-template/sample.pdf. It is built with the same
// style and document start as every report (pdfStyle, report.Sample) and
// holds only placeholder text, no club data, so every logged-in role may
// fetch it, as it may read the template. Values that fail their checks are
// left out as in the reports; a busy logo slot answers 503 LOGO_BUSY.
func (a *API) PrintTemplateSample(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok {
		return
	}
	style, ok := a.pdfStyle(w, r, st, true)
	if !ok {
		return
	}
	writeReport(w, "print-template-sample", "pdf", report.Sample(report.Labels(requestLanguage(r)), style))
}

func logoError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, openapi.ErrorResponse{Code: &code, Error: msg})
}
