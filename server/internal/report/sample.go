package report

import (
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
)

// sampleAmounts are the placeholder amounts (cents) of the sample table.
var sampleAmounts = []int64{12500, 4990, 230000}

// Sample renders the sample page of the print template: a one-page PDF with
// a title, a short text and a small table, all placeholders and no club
// data. It starts with newDoc like every report, so it shows exactly how the
// reports look with the given style.
func Sample(l Text, style pdfdoc.Style) []byte {
	d := newDoc(false, style, l)
	const size = 10
	xs := []int{0, 200, 400}
	cells := func(texts ...string) []pdfdoc.Cell {
		out := make([]pdfdoc.Cell, len(texts))
		for i, s := range texts {
			out[i] = pdfdoc.Cell{X: xs[i], Text: pdfdoc.Fit(s, 36)}
		}
		return out
	}

	d.Line(16, true, l.T("sample.title"))
	d.Line(size, false, l.T("created")+": "+l.Date(time.Now()))
	d.Row(size, false)
	d.Line(size, false, l.T("sample.intro"))
	d.Row(size, false)

	d.Line(12, true, l.T("sample.heading"))
	d.Rule()
	d.Row(size, true, cells(l.T("sample.col.item"), l.T("sample.col.note"), l.T("sample.col.amount"))...)
	d.Rule()
	var total int64
	for i, cents := range sampleAmounts {
		n := string(rune('1' + i))
		d.Row(size, false, cells(l.T("sample.row."+n), l.T("sample.note"), l.Money(cents))...)
		total += cents
	}
	d.Rule()
	d.Row(size, true, cells(l.T("total"), "", l.Money(total))...)
	d.Row(size, false)
	d.Line(size, false, l.T("sample.text"))
	return d.Bytes()
}
