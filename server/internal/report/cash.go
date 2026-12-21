package report

import (
	"io"
	"sort"
	"strconv"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/csvsafe"
	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// CategorySum is the total of one category, in cents.
type CategorySum struct {
	Name  string
	Cents int64
}

// CashReport is the income and expense of a period by category, with the
// balances before and after. All amounts are in cents.
type CashReport struct {
	From, To          time.Time
	Opening, Closing  int64
	Income, Expense   int64
	IncomeByCategory  []CategorySum
	ExpenseByCategory []CategorySum
}

func sorted(m map[string]int64, uncategorized string) []CategorySum {
	out := make([]CategorySum, 0, len(m))
	for name, c := range m {
		out = append(out, CategorySum{Name: name, Cents: c})
	}
	sort.Slice(out, func(i, j int) bool {
		// Uncategorised last, the others by name.
		if (out[i].Name == uncategorized) != (out[j].Name == uncategorized) {
			return out[j].Name == uncategorized
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// Cash builds the cash report for the days from..to (inclusive). The opening
// balance is the sum of all bookings before from. Dates are compared as
// calendar days in the time zone the booking was saved with.
func Cash(list []store.Transaction, from, to time.Time, l Text) CashReport {
	r := CashReport{From: from, To: to}
	first, last := from.Format(dayLayout), to.Format(dayLayout)
	uncategorized := l.T("uncategorized")
	income, expense := map[string]int64{}, map[string]int64{}
	// Bookings are classified by their type and summed with their sign, like
	// the finance page does: a negative income (a refund) lowers the income.
	for _, t := range list {
		if t.Type != "income" && t.Type != "expense" {
			continue
		}
		cents := db.ToCents(t.Amount)
		d := t.Date.Format(dayLayout)
		switch {
		case d < first:
			if t.Type == "expense" {
				r.Opening -= cents
			} else {
				r.Opening += cents
			}
			continue
		case d > last:
			continue
		}
		cat := val(t.Category)
		if cat == "" {
			cat = uncategorized
		}
		if t.Type == "expense" {
			r.Expense += cents
			expense[cat] += cents
		} else {
			r.Income += cents
			income[cat] += cents
		}
	}
	r.Closing = r.Opening + r.Income - r.Expense
	r.IncomeByCategory, r.ExpenseByCategory = sorted(income, uncategorized), sorted(expense, uncategorized)
	return r
}

func plain(cents int64) string { return strconv.FormatFloat(db.FromCents(cents), 'f', 2, 64) }

// CSV writes the report as rows of type (opening, income, expense, closing),
// category and amount with a decimal point, for further calculation. Only the
// category names are user text and get neutralised; the amounts stay numbers,
// negative ones included.
func (r CashReport) CSV(w io.Writer) error {
	rows := [][]string{{"type", "category", "amount"}, {"opening", "", plain(r.Opening)}}
	for _, c := range r.IncomeByCategory {
		rows = append(rows, []string{"income", csvsafe.Cell(c.Name), plain(c.Cents)})
	}
	for _, c := range r.ExpenseByCategory {
		rows = append(rows, []string{"expense", csvsafe.Cell(c.Name), plain(c.Cents)})
	}
	rows = append(rows, []string{"closing", "", plain(r.Closing)})
	return writeCSV(w, rows)
}

// PDF renders the report on one A4 page (more if there are many categories),
// with the club name (if not empty) at the top of each page.
func (r CashReport) PDF(l Text, club string) []byte {
	d := newDoc(false, club)
	const amountX = 380
	row := func(size int, bold bool, label string, cents int64) {
		d.Row(size, bold, pdfdoc.Cell{X: 10, Text: pdfdoc.Fit(label, 60)}, pdfdoc.Cell{X: amountX, Text: l.Money(cents)})
	}
	section := func(title string, list []CategorySum, total int64) {
		d.NeedSpace(3, 12)
		d.Row(6, false)
		d.Line(12, true, title)
		for _, c := range list {
			row(10, false, c.Name, c.Cents)
		}
		row(10, true, l.T("total")+" "+title, total)
	}

	d.Line(16, true, l.T("cash.title"))
	d.Line(10, false, l.T("period")+": "+l.Date(r.From)+" – "+l.Date(r.To))
	d.Line(10, false, l.T("created")+": "+l.Date(time.Now()))
	d.Row(10, false)
	row(11, true, l.T("opening")+" ("+l.Date(r.From)+")", r.Opening)
	if len(r.IncomeByCategory)+len(r.ExpenseByCategory) == 0 {
		d.Row(6, false)
		d.Line(10, false, l.T("noBookings"))
	} else {
		section(l.T("income"), r.IncomeByCategory, r.Income)
		section(l.T("expense"), r.ExpenseByCategory, r.Expense)
	}
	d.Row(6, false)
	row(11, true, l.T("result"), r.Income-r.Expense)
	row(11, true, l.T("closing")+" ("+l.Date(r.To)+")", r.Closing)
	return d.Bytes()
}
