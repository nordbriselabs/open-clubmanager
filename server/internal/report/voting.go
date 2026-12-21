package report

import (
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/csvsafe"
	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// VotingRollEntry is one member on the voting roll. It holds only what the
// roll prints: number and name, never contact or bank data.
type VotingRollEntry struct {
	MemberID  string
	Number    int
	FirstName string
	LastName  string
}

// VotingRollReport is the voting roll of a general meeting: the members
// entitled to vote, to sign at the meeting.
type VotingRollReport struct {
	// Title is the title of the meeting.
	Title string
	// Date is the day of the meeting.
	Date   time.Time
	MinAge int
	// Eligible are the members on the day of the meeting who have the
	// minimum age that day.
	Eligible []VotingRollEntry
	// NoBirthday are the members on the day of the meeting without a valid
	// birthday (none, or one after the day): their right to vote has to be
	// checked by hand.
	NoBirthday []VotingRollEntry
	// Underage counts the members on the day of the meeting below the
	// minimum age.
	Underage int
}

// VotingRoll determines who may vote at a meeting on day date. A member
// counts when the entry date is on or before that day (or not set) and the
// exit date is on or after it (or not set), as in the census, and may vote
// with the age of at least minAge full years that day. Members without a
// valid birthday are listed on their own. Both lists are sorted by last
// name, first name and number.
func VotingRoll(members []store.Member, title string, date time.Time, minAge int) VotingRollReport {
	r := VotingRollReport{Title: title, Date: date, MinAge: minAge,
		Eligible: []VotingRollEntry{}, NoBirthday: []VotingRollEntry{}}
	refDay := date.Format(dayLayout)
	for _, m := range members {
		entry, exit := dayOf(m.EntryDate), dayOf(m.ExitDate)
		if (entry != "" && entry > refDay) || (exit != "" && exit < refDay) {
			continue
		}
		e := VotingRollEntry{MemberID: m.ID, Number: m.Number, FirstName: m.FirstName, LastName: m.LastName}
		age := -1
		if m.Birthday != nil {
			age = ageOn(*m.Birthday, date)
		}
		switch {
		case age < 0:
			r.NoBirthday = append(r.NoBirthday, e)
		case age >= minAge:
			r.Eligible = append(r.Eligible, e)
		default:
			r.Underage++
		}
	}
	sortVoters(r.Eligible)
	sortVoters(r.NoBirthday)
	return r
}

func sortVoters(list []VotingRollEntry) {
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if x, y := strings.ToLower(a.LastName), strings.ToLower(b.LastName); x != y {
			return x < y
		}
		if x, y := strings.ToLower(a.FirstName), strings.ToLower(b.FirstName); x != y {
			return x < y
		}
		return a.Number < b.Number
	})
}

// CSV writes one row per member with an empty signature column: first the
// members entitled to vote, then those without birthday, marked for a check.
// Names are user text and get neutralised.
func (r VotingRollReport) CSV(w io.Writer, l Text) error {
	rows := [][]string{{l.T("voting.col.number"), l.T("voting.col.lastName"), l.T("voting.col.firstName"),
		l.T("voting.col.right"), l.T("voting.col.signature")}}
	add := func(list []VotingRollEntry, right string) {
		for _, e := range list {
			rows = append(rows, []string{strconv.Itoa(e.Number), csvsafe.Cell(e.LastName), csvsafe.Cell(e.FirstName), right, ""})
		}
	}
	add(r.Eligible, l.T("voting.right.yes"))
	add(r.NoBirthday, l.T("voting.right.check"))
	return writeCSV(w, rows)
}

// PDF renders the voting roll on A4 with a line to sign per member: the
// members entitled to vote, then those without birthday under a heading of
// their own. The print template s heads each page.
func (r VotingRollReport) PDF(l Text, s pdfdoc.Style) []byte {
	d := newDoc(false, s, l)
	const size = 10
	const signX = 300
	header := []pdfdoc.Cell{{X: 0, Text: l.T("voting.col.number")}, {X: 45, Text: l.T("voting.col.name")},
		{X: signX, Text: l.T("voting.col.signature")}}
	line := strings.Repeat("_", 34)
	table := func(list []VotingRollEntry) {
		head := func() {
			d.Row(size, true, header...)
			d.Rule()
		}
		head()
		d.OnNewPage(head)
		for _, e := range list {
			// Room above each line to sign.
			d.NeedSpace(2, size+4)
			d.Row(size+4, false)
			d.Row(size, false, pdfdoc.Cell{X: 0, Text: strconv.Itoa(e.Number)},
				pdfdoc.Cell{X: 45, Text: pdfdoc.Fit(e.LastName+", "+e.FirstName, 44)},
				pdfdoc.Cell{X: signX, Text: line})
		}
		d.OnNewPage(nil)
	}

	d.Line(16, true, l.T("voting.title"))
	d.Line(10, false, l.T("voting.assembly")+": "+r.Title)
	d.Line(10, false, l.T("voting.date")+": "+l.Date(r.Date))
	d.Line(10, false, l.T("voting.minAge")+": "+strconv.Itoa(r.MinAge)+" "+l.T("voting.years"))
	d.Line(10, false, l.T("created")+": "+l.Date(time.Now()))
	d.Line(10, false, l.T("voting.eligible")+": "+strconv.Itoa(len(r.Eligible)))
	d.Row(10, false)
	if len(r.Eligible) == 0 {
		d.Line(10, false, l.T("voting.none"))
	} else {
		table(r.Eligible)
	}
	if len(r.NoBirthday) > 0 {
		d.NeedSpace(6, size)
		d.Row(10, false)
		d.Line(12, true, l.T("voting.noBirthday")+" ("+strconv.Itoa(len(r.NoBirthday))+")")
		d.Line(9, false, l.T("voting.noBirthdayHint"))
		table(r.NoBirthday)
	}
	return d.Bytes()
}
