package report

import (
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// Column is a selectable column of the member list.
type Column string

// The columns of the member list.
const (
	ColNumber    Column = "number"
	ColName      Column = "name"
	ColBirthday  Column = "birthday"
	ColEntryDate Column = "entryDate"
	ColExitDate  Column = "exitDate"
	ColEmail     Column = "email"
	ColPhone     Column = "phone"
	ColAddress   Column = "address"
	ColGroups    Column = "groups"
	ColSections  Column = "sections"
	ColRoles     Column = "roles"
	ColIBAN      Column = "iban"
)

// columnSpec gives each column its data scope and its width in the PDF (points).
var columnSpec = map[Column]struct {
	scope db.Scope
	width int
}{
	ColNumber: {db.ScopeMembersCore, 35}, ColName: {db.ScopeMembersCore, 130},
	ColBirthday: {db.ScopeMembersCore, 65}, ColEntryDate: {db.ScopeMembersCore, 60}, ColExitDate: {db.ScopeMembersCore, 60},
	ColEmail: {db.ScopeMembersContact, 150}, ColPhone: {db.ScopeMembersContact, 100}, ColAddress: {db.ScopeMembersContact, 170},
	ColGroups: {db.ScopeMembersCore, 110}, ColSections: {db.ScopeMembersCore, 110}, ColRoles: {db.ScopeMembersCore, 110},
	ColIBAN: {db.ScopeMembersBank, 150},
}

// fixedWidth columns keep their width when a wide table is shrunk to fit.
var fixedWidth = map[Column]bool{ColNumber: true, ColBirthday: true, ColEntryDate: true, ColExitDate: true, ColIBAN: true}

// Scope is the data scope a column reads. An unknown column has no scope ("").
func (c Column) Scope() db.Scope { return columnSpec[c].scope }

// Valid reports whether c is a known column.
func (c Column) Valid() bool { _, ok := columnSpec[c]; return ok }

// Status selects members by their membership in the period.
type Status string

// The selections of the member list.
const (
	// StatusActive: members at any time in the period.
	StatusActive Status = "active"
	// StatusJoined: members who joined in the period.
	StatusJoined Status = "joined"
	// StatusLeft: members who left in the period.
	StatusLeft Status = "left"
	// StatusAll: every member, the period is ignored.
	StatusAll Status = "all"
)

// Valid reports whether s is a known selection.
func (s Status) Valid() bool {
	return s == StatusActive || s == StatusJoined || s == StatusLeft || s == StatusAll
}

// MemberListOptions selects the members and columns of the list.
type MemberListOptions struct {
	From, To  time.Time
	Status    Status
	GroupID   string
	SectionID string
	Columns   []Column
}

// MemberTable is the member list as text cells, ready to render.
type MemberTable struct {
	Status  Status
	Columns []Column
	Header  []string
	Rows    [][]string
}

const dayLayout = "2006-01-02"

func dayOf(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(dayLayout)
}

func has(list []store.NamedEntity, id string) bool {
	for _, e := range list {
		if e.ID == id {
			return true
		}
	}
	return false
}

func selected(m store.Member, o MemberListOptions) bool {
	if o.GroupID != "" && !has(m.Groups, o.GroupID) {
		return false
	}
	if o.SectionID != "" && !has(m.Sections, o.SectionID) {
		return false
	}
	from, to := o.From.Format(dayLayout), o.To.Format(dayLayout)
	entry, exit := dayOf(m.EntryDate), dayOf(m.ExitDate)
	switch o.Status {
	case StatusActive:
		return (entry == "" || entry <= to) && (exit == "" || exit >= from)
	case StatusJoined:
		return entry != "" && entry >= from && entry <= to
	case StatusLeft:
		return exit != "" && exit >= from && exit <= to
	}
	return true
}

func val(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}

func join(parts []string, sep string) string {
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, sep)
}

func namesOf(list []store.NamedEntity) string {
	out := make([]string, len(list))
	for i, e := range list {
		out[i] = e.Name
	}
	return strings.Join(out, ", ")
}

func cell(m store.Member, c Column, l Text) string {
	date := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return l.Date(*t)
	}
	switch c {
	case ColNumber:
		return strconv.Itoa(m.Number)
	case ColName:
		return m.LastName + ", " + m.FirstName
	case ColBirthday:
		return date(m.Birthday)
	case ColEntryDate:
		return date(m.EntryDate)
	case ColExitDate:
		return date(m.ExitDate)
	case ColEmail:
		return val(m.Contact.Email)
	case ColPhone:
		return join([]string{val(m.Contact.Phone), val(m.Contact.PhoneMobile)}, " / ")
	case ColAddress:
		return join([]string{val(m.Contact.Street), join([]string{val(m.Contact.PostalCode), val(m.Contact.City)}, " ")}, ", ")
	case ColGroups:
		return namesOf(m.Groups)
	case ColSections:
		return namesOf(m.Sections)
	case ColRoles:
		return namesOf(m.Roles)
	case ColIBAN:
		return val(m.Bank.IBAN)
	}
	return ""
}

// MemberList selects the members and builds the table in the given order.
func MemberList(members []store.Member, o MemberListOptions, l Text) (MemberTable, error) {
	if !o.Status.Valid() {
		return MemberTable{}, fmt.Errorf("unknown selection %q", o.Status)
	}
	if len(o.Columns) == 0 {
		return MemberTable{}, fmt.Errorf("no columns selected")
	}
	t := MemberTable{Status: o.Status, Columns: o.Columns, Rows: [][]string{}}
	for _, c := range o.Columns {
		if !c.Valid() {
			return MemberTable{}, fmt.Errorf("unknown column %q", c)
		}
		t.Header = append(t.Header, l.T("col."+string(c)))
	}
	for _, m := range members {
		if !selected(m, o) {
			continue
		}
		row := make([]string, len(o.Columns))
		for i, c := range o.Columns {
			row[i] = cell(m, c, l)
		}
		t.Rows = append(t.Rows, row)
	}
	return t, nil
}

// csvSafe keeps spreadsheet programs from running a cell as a formula. A cell
// gets a leading apostrophe when it starts with a tab or line break, or when
// its first character after leading whitespace starts a formula: spreadsheet
// programs skip that whitespace before they look for "=", "+", "-" or "@".
func csvSafe(s string) string {
	if s == "" {
		return s
	}
	if strings.ContainsRune("\t\r\n", rune(s[0])) {
		return "'" + s
	}
	if t := strings.TrimLeftFunc(s, unicode.IsSpace); t != "" && strings.ContainsRune("=+-@", rune(t[0])) {
		return "'" + s
	}
	return s
}

// writeCSV writes the rows as they are; callers neutralise user text with
// csvSafe first.
func writeCSV(w io.Writer, rows [][]string) error {
	cw := csv.NewWriter(w)
	if err := cw.WriteAll(rows); err != nil {
		return err
	}
	return cw.Error()
}

// CSV writes the table with a header row. Every cell is user text (or derived
// from it), so every cell is neutralised.
func (t MemberTable) CSV(w io.Writer) error {
	rows := make([][]string, 0, len(t.Rows)+1)
	for _, r := range append([][]string{t.Header}, t.Rows...) {
		safe := make([]string, len(r))
		for i, s := range r {
			safe[i] = csvSafe(s)
		}
		rows = append(rows, safe)
	}
	return writeCSV(w, rows)
}

// PDF renders the table on A4, in landscape when the columns need it, with
// the club name (if not empty) at the top of each page.
func (t MemberTable) PDF(l Text, from, to time.Time, filterName, club string) []byte {
	widths := make([]int, len(t.Columns))
	total, fixed := 0, 0
	for i, c := range t.Columns {
		widths[i] = columnSpec[c].width
		total += widths[i]
		if fixedWidth[c] {
			fixed += widths[i]
		}
	}
	d := newDoc(total > pdfdoc.New(false).Width(), club)
	// Too wide even in landscape: shrink the text columns, keep numbers,
	// dates and IBAN readable.
	if avail := d.Width(); total > avail && total > fixed {
		for i, c := range t.Columns {
			if !fixedWidth[c] {
				widths[i] = widths[i] * max(avail-fixed, 0) / (total - fixed)
			}
		}
	}
	const size = 9
	cells := func(texts []string) []pdfdoc.Cell {
		out := make([]pdfdoc.Cell, len(texts))
		x := 0
		for i, s := range texts {
			// Helvetica averages about 0.54 em per character; keep a small gap.
			chars := (widths[i] - 6) * 100 / (size * 54)
			out[i] = pdfdoc.Cell{X: x, Text: pdfdoc.Fit(s, chars)}
			x += widths[i]
		}
		return out
	}

	d.Line(16, true, l.T("members.title"))
	if t.Status != StatusAll {
		d.Line(10, false, l.T("period")+": "+l.Date(from)+" – "+l.Date(to))
	}
	d.Line(10, false, l.T("status")+": "+l.T("status."+string(t.Status)))
	d.Line(10, false, l.T("filter")+": "+filterName)
	d.Line(10, false, l.T("created")+": "+l.Date(time.Now()))
	d.Line(10, false, l.T("count")+": "+strconv.Itoa(len(t.Rows)))
	d.Row(10, false)
	if len(t.Rows) == 0 {
		d.Line(10, false, l.T("none"))
		return d.Bytes()
	}
	header := func() { d.Row(size, true, cells(t.Header)...) }
	header()
	d.OnNewPage(header)
	for _, r := range t.Rows {
		d.Row(size, false, cells(r)...)
	}
	return d.Bytes()
}
