package pdfdoc

// Style is the print template (ADR 0007) as pdfdoc applies it to a document:
// header text, logo, accent colour, font, footer line and page numbers. The
// zero Style prints a document exactly as New does.
type Style struct {
	// Header is printed in the top margin of every page, e.g. the club name.
	Header string
	// Logo is an already checked and encoded image (EncodeImage) shown left
	// of the header; nil shows none. It is encoded before, so that building
	// a document never does pixel work outside the caller's bounds.
	Logo *EncodedImage
	// Accent is the colour of rules; nil draws no rules.
	Accent *RGB
	// Font is the font family of all text.
	Font Font
	// Footer is printed in the bottom margin of every page.
	Footer string
	// PageNumbers prints "page n of m" in the bottom margin, in the words of
	// the label function passed to NewStyled.
	PageNumbers bool
}

// NewStyled returns an empty A4 document with the style applied. pageLabel
// formats the page numbers in the language of the document; it is used only
// when s.PageNumbers is set, and nil prints none. The logo's pixels are not
// touched again.
func NewStyled(landscape bool, s Style, pageLabel func(page, total int) string) *Doc {
	d := New(landscape)
	d.SetHeader(s.Header)
	d.SetFont(s.Font)
	if s.Accent != nil {
		d.SetAccent(*s.Accent)
	}
	d.SetFooter(s.Footer)
	if s.PageNumbers && pageLabel != nil {
		d.SetPageNumbers(pageLabel)
	}
	if s.Logo != nil {
		d.SetLogo(d.AddEncodedImage(s.Logo))
	}
	return d
}

// Chars estimates how many characters of the given size fit into width
// points in the document's font, e.g. to wrap text in an indented column.
func (d *Doc) Chars(width, size int, bold bool) int {
	if width <= 0 || size <= 0 {
		return 0
	}
	return width * 100 / (size * d.font.avgWidth(bold))
}
