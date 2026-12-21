package report

import (
	"io"
	"strconv"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/csvsafe"
	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// OutstandingRow is one member with open fees: the amount of those fees, what
// has been paid on them so far and what is still open, in cents.
type OutstandingRow struct {
	Number      int
	Name        string
	AmountCents int64
	PaidCents   int64
	OpenCents   int64
}

// OutstandingReport lists the members who still owe fees due in a period,
// with the totals. It holds no bank data.
type OutstandingReport struct {
	From, To    time.Time
	Rows        []OutstandingRow
	AmountCents int64
	PaidCents   int64
	OpenCents   int64
}

// Outstanding builds the report of the fees due from..to (inclusive, compared
// as calendar days) that are not paid in full. A fee counts with its whole
// amount and the part already paid (partial payments); fees paid in full do
// not count. Members keep the order of list (the store sorts by name).
func Outstanding(list []store.ReconcileFee, from, to time.Time) OutstandingReport {
	r := OutstandingReport{From: from, To: to, Rows: []OutstandingRow{}}
	first, last := from.Format(dayLayout), to.Format(dayLayout)
	index := map[string]int{}
	for _, f := range list {
		if d := f.DueDate.Format(dayLayout); d < first || d > last {
			continue
		}
		paid := f.PaidCents
		if f.PaidDate != nil {
			paid = f.AmountCents
		}
		open := f.AmountCents - paid
		if open <= 0 {
			continue
		}
		i, ok := index[f.Member.ID]
		if !ok {
			i = len(r.Rows)
			index[f.Member.ID] = i
			r.Rows = append(r.Rows, OutstandingRow{Number: f.Member.Number, Name: f.Member.LastName + ", " + f.Member.FirstName})
		}
		row := &r.Rows[i]
		row.AmountCents += f.AmountCents
		row.PaidCents += paid
		row.OpenCents += open
		r.AmountCents += f.AmountCents
		r.PaidCents += paid
		r.OpenCents += open
	}
	return r
}

// CSV writes the rows with a header in the language of l and a total row.
// Amounts use a decimal point, for further calculation; names are user text
// and get neutralised.
func (r OutstandingReport) CSV(w io.Writer, l Text) error {
	rows := [][]string{{l.T("col.number"), l.T("col.name"), l.T("col.claim"), l.T("col.paid"), l.T("col.open")}}
	for _, m := range r.Rows {
		rows = append(rows, []string{strconv.Itoa(m.Number), csvsafe.Cell(m.Name), plain(m.AmountCents), plain(m.PaidCents), plain(m.OpenCents)})
	}
	rows = append(rows, []string{"", l.T("total"), plain(r.AmountCents), plain(r.PaidCents), plain(r.OpenCents)})
	return writeCSV(w, rows)
}

// PDF renders the report on A4; the table header repeats on every page and
// the print template s heads each page.
func (r OutstandingReport) PDF(l Text, s pdfdoc.Style) []byte {
	d := newDoc(false, s, l)
	const size = 9
	cells := func(number, name, amount, paid, open string) []pdfdoc.Cell {
		return []pdfdoc.Cell{{X: 0, Text: number}, {X: 40, Text: pdfdoc.Fit(name, 40)},
			{X: 255, Text: amount}, {X: 335, Text: paid}, {X: 415, Text: open}}
	}

	d.Line(16, true, l.T("outstanding.title"))
	d.Line(10, false, l.T("period")+": "+l.Date(r.From)+" – "+l.Date(r.To))
	d.Line(10, false, l.T("created")+": "+l.Date(time.Now()))
	d.Line(10, false, l.T("count")+": "+strconv.Itoa(len(r.Rows)))
	d.Row(10, false)
	if len(r.Rows) == 0 {
		d.Line(10, false, l.T("outstanding.none"))
		return d.Bytes()
	}
	header := func() {
		d.Row(size, true, cells(l.T("col.number"), l.T("col.name"), l.T("col.claim"), l.T("col.paid"), l.T("col.open"))...)
		d.Rule()
	}
	header()
	d.OnNewPage(header)
	for _, m := range r.Rows {
		d.Row(size, false, cells(strconv.Itoa(m.Number), m.Name, l.Money(m.AmountCents), l.Money(m.PaidCents), l.Money(m.OpenCents))...)
	}
	d.NeedSpace(2, size)
	d.Row(4, false)
	d.Row(size, true, cells("", l.T("total"), l.Money(r.AmountCents), l.Money(r.PaidCents), l.Money(r.OpenCents))...)
	return d.Bytes()
}
