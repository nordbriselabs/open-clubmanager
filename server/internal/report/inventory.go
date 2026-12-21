package report

import (
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/csvsafe"
	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// InventoryLoan is an open loan of an item: to whom (empty if the member is
// no longer known) and since when.
type InventoryLoan struct {
	Borrower string
	Since    time.Time
}

// InventoryRow is one item of the inventory list. PriceCents is nil when no
// purchase price was entered.
type InventoryRow struct {
	Name, Category, Location string
	// Condition is one of the store.Condition* values.
	Condition    string
	Quantity     int
	PurchaseDate *time.Time
	PriceCents   *int64
	Loans        []InventoryLoan
}

// InventoryReport is the list of all items with their open loans and the
// total value (the sum of the purchase prices as entered, in cents).
type InventoryReport struct {
	Rows       []InventoryRow
	TotalCents int64
	// Unpriced counts the items without purchase price; they add nothing to
	// the total.
	Unpriced int
}

// Inventory builds the inventory list. Items keep the order of items (the
// store sorts them by name). conditions maps item IDs to their condition;
// items without one are ready, as on the inventory page. Only loans not yet
// returned are shown, oldest first; names maps member IDs to the borrower's
// name. The purchase price is the price of the entry as entered and is not
// multiplied by the quantity.
func Inventory(items []store.Item, conditions map[string]string, loans []store.Loan, names map[string]string) InventoryReport {
	open := map[string][]store.Loan{}
	for _, l := range loans {
		if l.ReturnedAt == nil {
			open[l.ItemID] = append(open[l.ItemID], l)
		}
	}
	r := InventoryReport{Rows: []InventoryRow{}}
	for _, it := range items {
		row := InventoryRow{Name: it.Name, Category: it.Category, Location: it.Location, Condition: conditions[it.ID],
			Quantity: it.Quantity, PurchaseDate: it.PurchaseDate}
		if row.Condition == "" {
			row.Condition = store.ConditionReady
		}
		if it.PurchasePrice != nil {
			cents := db.ToCents(*it.PurchasePrice)
			row.PriceCents = &cents
			r.TotalCents += cents
		} else {
			r.Unpriced++
		}
		list := open[it.ID]
		sort.SliceStable(list, func(i, j int) bool { return list[i].LoanedAt.Before(list[j].LoanedAt) })
		for _, l := range list {
			row.Loans = append(row.Loans, InventoryLoan{Borrower: names[l.MemberID], Since: l.LoanedAt})
		}
		r.Rows = append(r.Rows, row)
	}
	return r
}

func borrower(l InventoryLoan, t Text) string {
	if l.Borrower == "" {
		return t.T("inventory.unknownMember")
	}
	return l.Borrower
}

// CSV writes one row per item with a header in the language of l and a last
// row with the total value. Prices use a decimal point, for further
// calculation; several open loans of one item are separated by "; ". Every
// text cell is user text (or holds a member name) and gets neutralised.
func (r InventoryReport) CSV(w io.Writer, l Text) error {
	rows := [][]string{{l.T("inventory.col.name"), l.T("inventory.col.category"), l.T("inventory.col.location"),
		l.T("inventory.col.condition"), l.T("inventory.col.quantity"), l.T("inventory.col.purchaseDate"),
		l.T("inventory.col.price"), l.T("inventory.col.lentTo"), l.T("inventory.col.lentSince")}}
	for _, it := range r.Rows {
		date, cost := "", ""
		if it.PurchaseDate != nil {
			date = l.Date(*it.PurchaseDate)
		}
		if it.PriceCents != nil {
			cost = plain(*it.PriceCents)
		}
		var who, since []string
		for _, loan := range it.Loans {
			who = append(who, borrower(loan, l))
			since = append(since, l.Date(loan.Since))
		}
		rows = append(rows, []string{csvsafe.Cell(it.Name), csvsafe.Cell(it.Category), csvsafe.Cell(it.Location),
			l.T("condition." + it.Condition), strconv.Itoa(it.Quantity), date, cost,
			csvsafe.Cell(strings.Join(who, "; ")), strings.Join(since, "; ")})
	}
	rows = append(rows, []string{l.T("inventory.total"), "", "", "", "", "", plain(r.TotalCents), "", ""})
	return writeCSV(w, rows)
}

// PDF renders the list on A4 landscape; the table header repeats on every
// page and the total value closes the list. The print template style heads
// each page.
func (r InventoryReport) PDF(l Text, style pdfdoc.Style) []byte {
	d := newDoc(true, style, l)
	const size = 8
	// Column offsets (points from the left margin) and widths in characters.
	xs := []int{0, 140, 225, 320, 395, 430, 490, 560}
	chars := []int{30, 18, 20, 16, 6, 12, 14, 40}
	cells := func(texts ...string) []pdfdoc.Cell {
		out := make([]pdfdoc.Cell, len(texts))
		for i, s := range texts {
			out[i] = pdfdoc.Cell{X: xs[i], Text: pdfdoc.Fit(s, chars[i])}
		}
		return out
	}

	d.Line(16, true, l.T("inventory.title"))
	d.Line(10, false, l.T("inventory.asOf")+": "+l.Date(time.Now()))
	d.Line(10, false, l.T("count")+": "+strconv.Itoa(len(r.Rows)))
	d.Row(10, false)
	if len(r.Rows) == 0 {
		d.Line(10, false, l.T("inventory.none"))
		return d.Bytes()
	}
	header := func() {
		d.Row(size, true, cells(l.T("inventory.col.name"), l.T("inventory.col.category"), l.T("inventory.col.location"),
			l.T("inventory.col.condition"), l.T("inventory.col.quantity"), l.T("inventory.col.purchaseDate"),
			l.T("inventory.col.price"), l.T("inventory.col.loan"))...)
		d.Rule()
	}
	header()
	d.OnNewPage(header)
	for _, it := range r.Rows {
		date, cost := "", ""
		if it.PurchaseDate != nil {
			date = l.Date(*it.PurchaseDate)
		}
		if it.PriceCents != nil {
			cost = l.Money(*it.PriceCents)
		}
		loan := ""
		if len(it.Loans) > 0 {
			loan = borrower(it.Loans[0], l) + " " + l.T("inventory.since") + " " + l.Date(it.Loans[0].Since)
		}
		d.Row(size, false, cells(it.Name, it.Category, it.Location, l.T("condition."+it.Condition),
			strconv.Itoa(it.Quantity), date, cost, loan)...)
		// Further open loans of the same item get a line of their own.
		for _, more := range it.Loans[min(1, len(it.Loans)):] {
			d.Row(size, false, pdfdoc.Cell{X: xs[7], Text: pdfdoc.Fit(borrower(more, l)+" "+l.T("inventory.since")+" "+l.Date(more.Since), chars[7])})
		}
	}
	d.NeedSpace(3, size)
	d.Row(4, false)
	d.Row(size, true, pdfdoc.Cell{X: 0, Text: l.T("inventory.total")}, pdfdoc.Cell{X: xs[6], Text: l.Money(r.TotalCents)})
	if r.Unpriced > 0 {
		d.Row(size, false, pdfdoc.Cell{X: 0, Text: l.T("inventory.unpriced") + ": " + strconv.Itoa(r.Unpriced)})
	}
	return d.Bytes()
}
