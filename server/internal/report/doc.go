package report

import (
	"strconv"
	"strings"

	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
)

// newDoc starts the PDF of a report. Every report starts its PDF here, so all
// of them use the print template (ADR 0007): the club name and logo at the top
// of each page, accent colour, font, footer and page numbers in the report's
// language. The zero Style prints no header and leaves the report as it was
// before the template existed.
func newDoc(landscape bool, s pdfdoc.Style, l Text) *pdfdoc.Doc {
	return pdfdoc.NewStyled(landscape, s, PageLabel(l))
}

// PageLabel returns the page number text of a language, e.g. "Seite 2 von 5".
func PageLabel(l Text) func(page, total int) string {
	return func(page, total int) string {
		return strings.NewReplacer("{n}", strconv.Itoa(page), "{total}", strconv.Itoa(total)).Replace(l.T("page"))
	}
}
