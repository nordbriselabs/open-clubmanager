package handlers

import (
	"net/http"

	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/printtemplate"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// pdfStyle reads the print template of the open database (ADR 0007) and
// returns the pdfdoc style that every PDF of the app is rendered with: club
// name, logo, accent colour, font, footer and page numbers. Every value has
// passed the checks of loadPrintTemplate; one that failed is left out, so a
// broken template never stops a printout.
//
// Without a saved template the PDF looks as before the template existed:
// reports that printed the club name of the app preference printClubName
// keep it (clubNameWithoutTemplate), all others get no style at all.
//
// On failure it answers the request and returns false.
func (a *API) pdfStyle(w http.ResponseWriter, r *http.Request, st *store.Store, clubNameWithoutTemplate bool) (pdfdoc.Style, bool) {
	t, err := a.loadPrintTemplate(r.Context(), st)
	if err != nil {
		writeLoadError(w, err)
		return pdfdoc.Style{}, false
	}
	return styleOf(t, clubNameWithoutTemplate), true
}

// styleOf turns a checked template into a pdfdoc style.
func styleOf(t loadedPrintTemplate, clubNameWithoutTemplate bool) pdfdoc.Style {
	if !t.saved {
		if clubNameWithoutTemplate {
			return pdfdoc.Style{Header: t.template.ClubName}
		}
		return pdfdoc.Style{}
	}
	s := pdfdoc.Style{
		Header:      t.template.ClubName,
		Footer:      t.template.Footer,
		PageNumbers: t.template.PageNumbers,
		Logo:        t.logoImage,
	}
	if t.template.Font == printtemplate.FontTimes {
		s.Font = pdfdoc.Times
	}
	if r, g, b, ok := printtemplate.AccentRGB(t.template.AccentColor); ok {
		s.Accent = &pdfdoc.RGB{R: r, G: g, B: b}
	}
	return s
}
