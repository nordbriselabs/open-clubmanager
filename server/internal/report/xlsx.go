package report

import (
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/xlsx"
)

// The XLSX output holds the same rows and columns as the CSV of each report,
// with typed cells as ADR 0008 section 2 requires: member numbers, counts and
// quantities as integers, amounts from cents, dates as calendar dates and
// everything else as text. Text is never neutralised as in the CSV; the
// writer keeps it a string and protects formula-like text itself. The sheet
// is named after the translated report title.

func writeXLSX(w io.Writer, name string, header []string, rows [][]xlsx.Cell) error {
	return xlsx.Write(w, xlsx.Sheet{Name: name, Header: header, Rows: rows})
}

// text is a text cell, or an empty cell for an empty text.
func text(s string) xlsx.Cell {
	if s == "" {
		return xlsx.EmptyCell()
	}
	return xlsx.TextCell(s)
}

// date is a date cell, or an empty cell for an unknown date.
func date(t *time.Time) xlsx.Cell {
	if t == nil {
		return xlsx.EmptyCell()
	}
	return xlsx.DateCell(xlsx.DateOf(*t))
}

func amount(cents int64) xlsx.Cell { return xlsx.AmountCell(xlsx.Cents(cents)) }

func integer(n int) xlsx.Cell { return xlsx.IntCell(int64(n)) }

func typedCell(m store.Member, c Column, l Text) xlsx.Cell {
	switch c {
	case ColNumber:
		return integer(m.Number)
	case ColBirthday:
		return date(m.Birthday)
	case ColEntryDate:
		return date(m.EntryDate)
	case ColExitDate:
		return date(m.ExitDate)
	}
	return text(cell(m, c, l))
}

// XLSX writes the member list with the selected columns.
func (t MemberTable) XLSX(w io.Writer, l Text) error {
	rows := make([][]xlsx.Cell, 0, len(t.members))
	for _, m := range t.members {
		row := make([]xlsx.Cell, len(t.Columns))
		for i, c := range t.Columns {
			row[i] = typedCell(m, c, l)
		}
		rows = append(rows, row)
	}
	return writeXLSX(w, l.T("members.title"), t.Header, rows)
}

// XLSX writes the cash report with the rows and labels of the CSV.
func (r CashReport) XLSX(w io.Writer, l Text) error {
	rows := [][]xlsx.Cell{{xlsx.TextCell("opening"), xlsx.EmptyCell(), amount(r.Opening)}}
	for _, c := range r.IncomeByCategory {
		rows = append(rows, []xlsx.Cell{xlsx.TextCell("income"), text(c.Name), amount(c.Cents)})
	}
	for _, c := range r.ExpenseByCategory {
		rows = append(rows, []xlsx.Cell{xlsx.TextCell("expense"), text(c.Name), amount(c.Cents)})
	}
	rows = append(rows, []xlsx.Cell{xlsx.TextCell("closing"), xlsx.EmptyCell(), amount(r.Closing)})
	return writeXLSX(w, l.T("cash.title"), []string{"type", "category", "amount"}, rows)
}

// XLSX writes the members with open fees and the total row.
func (r OutstandingReport) XLSX(w io.Writer, l Text) error {
	rows := make([][]xlsx.Cell, 0, len(r.Rows)+1)
	for _, m := range r.Rows {
		rows = append(rows, []xlsx.Cell{integer(m.Number), text(m.Name), amount(m.AmountCents), amount(m.PaidCents), amount(m.OpenCents)})
	}
	rows = append(rows, []xlsx.Cell{xlsx.EmptyCell(), text(l.T("total")), amount(r.AmountCents), amount(r.PaidCents), amount(r.OpenCents)})
	header := []string{l.T("col.number"), l.T("col.name"), l.T("col.claim"), l.T("col.paid"), l.T("col.open")}
	return writeXLSX(w, l.T("outstanding.title"), header, rows)
}

// XLSX writes the census blocks one below the other, as the CSV does.
func (r CensusReport) XLSX(w io.Writer, l Text) error {
	var rows [][]xlsx.Cell
	for i, b := range r.blocks() {
		area := text(b.title(l, i == 0))
		labels, counts := b.rows(l)
		for j, label := range labels {
			c := counts[j]
			rows = append(rows, []xlsx.Cell{area, text(label),
				integer(c[0]), integer(c[1]), integer(c[2]), integer(c[3]), integer(c.Total())})
		}
	}
	header := append([]string{l.T("census.col.area"), l.T("census.col.ageGroup")}, l.censusHeader()...)
	return writeXLSX(w, l.T("census.title")+" "+strconv.Itoa(r.Year), header, rows)
}

// XLSX writes one row per item and the total value. The loan date of an item
// with one open loan is a date; several open loans are joined as text, like
// the borrowers.
func (r InventoryReport) XLSX(w io.Writer, l Text) error {
	rows := make([][]xlsx.Cell, 0, len(r.Rows)+1)
	for _, it := range r.Rows {
		price := xlsx.EmptyCell()
		if it.PriceCents != nil {
			price = amount(*it.PriceCents)
		}
		var who, since []string
		for _, loan := range it.Loans {
			who = append(who, borrower(loan, l))
			since = append(since, l.Date(loan.Since))
		}
		lentSince := text(strings.Join(since, "; "))
		if len(it.Loans) == 1 {
			lentSince = date(&it.Loans[0].Since)
		}
		rows = append(rows, []xlsx.Cell{text(it.Name), text(it.Category), text(it.Location),
			text(l.T("condition." + it.Condition)), integer(it.Quantity), date(it.PurchaseDate), price,
			text(strings.Join(who, "; ")), lentSince})
	}
	total := make([]xlsx.Cell, 7)
	total[0], total[6] = text(l.T("inventory.total")), amount(r.TotalCents)
	rows = append(rows, total)
	header := []string{l.T("inventory.col.name"), l.T("inventory.col.category"), l.T("inventory.col.location"),
		l.T("inventory.col.condition"), l.T("inventory.col.quantity"), l.T("inventory.col.purchaseDate"),
		l.T("inventory.col.price"), l.T("inventory.col.lentTo"), l.T("inventory.col.lentSince")}
	return writeXLSX(w, l.T("inventory.title"), header, rows)
}

// XLSX writes the voting roll with an empty signature column: the members
// entitled to vote, then those without birthday, marked for a check.
func (r VotingRollReport) XLSX(w io.Writer, l Text) error {
	var rows [][]xlsx.Cell
	add := func(list []VotingRollEntry, right string) {
		for _, e := range list {
			rows = append(rows, []xlsx.Cell{integer(e.Number), text(e.LastName), text(e.FirstName), text(right), xlsx.EmptyCell()})
		}
	}
	add(r.Eligible, l.T("voting.right.yes"))
	add(r.NoBirthday, l.T("voting.right.check"))
	header := []string{l.T("voting.col.number"), l.T("voting.col.lastName"), l.T("voting.col.firstName"),
		l.T("voting.col.right"), l.T("voting.col.signature")}
	return writeXLSX(w, l.T("voting.title"), header, rows)
}
