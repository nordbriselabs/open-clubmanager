package pdfdoc

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Font selects one of the PDF standard font families. They need no font file
// in the PDF or in the app.
type Font int

const (
	// Helvetica (Helvetica, Helvetica-Bold) is the default.
	Helvetica Font = iota
	// Times uses Times-Roman and Times-Bold.
	Times
)

// fontNames are the base fonts behind /F1 (regular) and /F2 (bold).
func (f Font) fontNames() (string, string) {
	if f == Times {
		return "Times-Roman", "Times-Bold"
	}
	return "Helvetica", "Helvetica-Bold"
}

// avgWidth is the average character width in thousandths of an em, used to
// estimate how many characters fit a width.
func (f Font) avgWidth(bold bool) int {
	switch {
	case f == Times && bold:
		return 52
	case f == Times:
		return 48
	case bold:
		return 58
	default:
		return 54
	}
}

// RGB is a colour with 8 bits per channel.
type RGB struct{ R, G, B uint8 }

// SetFont selects the font family for all text of the document. Set it before
// the first row, because Line wraps with the width of the chosen font.
func (d *Doc) SetFont(f Font) {
	if f != Times {
		f = Helvetica
	}
	d.font = f
}

// SetAccent sets the colour of the rules under the page header and under
// table heads and headings (Rule). Without an accent no rule is drawn.
func (d *Doc) SetAccent(c RGB) {
	d.accent = &c
}

// SetFooter sets a line of text printed in the bottom margin of every page.
// An empty text (or only spaces) prints nothing.
func (d *Doc) SetFooter(text string) { d.footer = strings.TrimSpace(text) }

// SetPageNumbers prints the text label(page, total) at the right of the bottom
// margin of every page, e.g. "Seite 2 von 5" in the language of the report.
// The total is known only when the document is rendered. nil turns it off.
func (d *Doc) SetPageNumbers(label func(page, total int) string) { d.pageLabel = label }

// SetLogo prints an image of this document in the top margin of every page,
// at most logoMaxH points high and logoMaxW points wide with its aspect ratio
// kept; the header text moves to its right. nil removes the logo.
func (d *Doc) SetLogo(im *Image) {
	if im != nil && im.doc != d {
		return
	}
	d.logo = im
}

// Rule draws a thin line in the accent colour across the page width just
// below the last row, e.g. under a table head or a heading. It takes no space,
// so the layout is the same with and without accent. Without an accent it
// draws nothing.
func (d *Doc) Rule() {
	if d.accent == nil {
		return
	}
	d.cur.WriteString(d.ruleOp(d.y - 3))
}

const (
	// ruleWidth is the line width of rules in points.
	ruleWidth = 0.75
	// logoMaxH and logoMaxW bound the logo in the top margin (ADR 0007).
	logoMaxH, logoMaxW = 36, 144
	// logoGap is the space between logo and header text.
	logoGap = 8
	// footerSize is the font size of footer and page numbers; footerY is
	// their baseline in the bottom margin.
	footerSize = 8
	footerY    = Margin - 20
)

// head returns the content of the top margin: logo, header text and, with an
// accent, a rule below them. Without logo and accent it is the header line
// alone, as before these options existed.
func (d *Doc) head() string {
	var b strings.Builder
	x := Margin
	if d.logo != nil {
		w, h := fitBox(d.logo.w, d.logo.h, logoMaxW, logoMaxH)
		// The lower edge sits 4 pt above the body; the upper edge stays
		// inside the top margin.
		b.WriteString(drawOp(d.logo, Margin, float64(d.h-Margin+4), w, h))
		x += int(math.Ceil(w)) + logoGap
	}
	if d.header != "" {
		avail := d.Width() - (x - Margin)
		text := WinAnsi(Fit(d.header, avail*100/(headerSize*d.font.avgWidth(true))))
		fmt.Fprintf(&b, "BT /F2 %d Tf %d %d Td (%s) Tj ET\n", headerSize, x, d.h-Margin+18, text)
	}
	if d.accent != nil && b.Len() > 0 {
		b.WriteString(d.ruleOp(d.h - Margin + 2))
	}
	return b.String()
}

// pageLabelMax bounds the length of the page number text.
const pageLabelMax = 40

// foot returns the content of the bottom margin of one page: the footer text
// at the left and the page number at the right.
func (d *Doc) foot(page, total int) string {
	var b strings.Builder
	avg := d.font.avgWidth(false)
	avail := d.Width()
	if d.pageLabel != nil {
		label := Fit(strings.TrimSpace(d.pageLabel(page, total)), pageLabelMax)
		if label != "" {
			// Right-aligned by the estimated width of the label.
			labelW := len([]rune(label)) * footerSize * avg / 100
			fmt.Fprintf(&b, "BT /F1 %d Tf %d %d Td (%s) Tj ET\n", footerSize, d.w-Margin-labelW, footerY, WinAnsi(label))
			avail -= labelW + 12
		}
	}
	if d.footer != "" {
		text := WinAnsi(Fit(d.footer, avail*100/(footerSize*avg)))
		b.WriteString(fmt.Sprintf("BT /F1 %d Tf %d %d Td (%s) Tj ET\n", footerSize, Margin, footerY, text))
	}
	return b.String()
}

func (d *Doc) ruleOp(y int) string {
	c := d.accent
	return "q " + colour(c.R) + " " + colour(c.G) + " " + colour(c.B) + " RG " + num(ruleWidth) + " w " +
		strconv.Itoa(Margin) + " " + strconv.Itoa(y) + " m " + strconv.Itoa(d.w-Margin) + " " + strconv.Itoa(y) + " l S Q\n"
}

func colour(v uint8) string { return num(float64(v) / 255) }

// num formats a number for a content stream: at most three decimals, no
// trailing zeros. Only numbers computed by pdfdoc are written this way.
func num(v float64) string {
	v = math.Round(v*1000) / 1000
	if v == 0 {
		return "0"
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}
