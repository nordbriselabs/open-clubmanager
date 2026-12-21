package report

import (
	"strconv"
	"strings"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// Layout of the agenda in the invitation: the number in the first column,
// title and description indented after it.
const (
	agendaIndent    = 50
	agendaTitleSize = 11
	agendaTextSize  = 10
)

// Invitation renders the invitation to a general meeting on A4: title, date,
// time and place of the meeting in the event's time zone and the agenda,
// numbered by its order. The print template s heads every page. It is a
// letter to print or attach in the club's own mail program; it is never sent
// from the app.
func Invitation(a store.Assembly, l Text, s pdfdoc.Style) []byte {
	d := newDoc(false, s, l)
	d.Line(16, true, l.T("assembly.title"))
	meetingDetails(d, a, l)
	d.Row(10, false)
	d.Line(11, false, l.T("assembly.intro"))

	d.Row(10, false)
	d.NeedSpace(3, 13)
	d.Line(13, true, l.T("assembly.agenda"))
	if len(a.Agenda) == 0 {
		d.Line(11, false, l.T("assembly.agendaFollows"))
	}
	for i, it := range a.Agenda {
		// Keep the number with the first lines of its item.
		d.NeedSpace(3, agendaTitleSize)
		d.Row(4, false)
		agendaNumber(d, l, i, it.Title)
		if it.Description != nil {
			indentedText(d, agendaTextSize, *it.Description)
		}
	}

	d.Row(10, false)
	d.Row(10, false)
	d.NeedSpace(1, 11)
	d.Line(11, false, l.T("assembly.signature"))
	return d.Bytes()
}

// meetingDetails writes the title of a general meeting and its date, time
// (not for all-day meetings) and place in the event's time zone, as the
// invitation and the minutes print them.
func meetingDetails(d *pdfdoc.Doc, a store.Assembly, l Text) {
	loc, err := time.LoadLocation(a.Event.TimeZone)
	if err != nil {
		loc = time.UTC
	}
	start := a.Event.Start.In(loc)
	d.Line(13, true, a.Event.Title)
	d.Row(10, false)
	d.Line(11, false, l.T("assembly.date")+" "+l.T("weekday."+strconv.Itoa(int(start.Weekday())))+l.T("assembly.weekdaySep")+l.Date(start))
	if !a.Event.AllDay {
		d.Line(11, false, l.T("assembly.time")+" "+start.Format("15:04")+l.T("assembly.timeSuffix"))
	}
	if a.Event.Location != nil && strings.TrimSpace(*a.Event.Location) != "" {
		d.Line(11, false, l.T("assembly.place")+" "+strings.TrimSpace(*a.Event.Location))
	}
}

// agendaNumber writes the number and title of the i-th agenda item (from 0)
// in bold, the title wrapped right of the number.
func agendaNumber(d *pdfdoc.Doc, l Text, i int, title string) {
	number := strings.Replace(l.T("assembly.item"), "{n}", strconv.Itoa(i+1), 1)
	for j, line := range pdfdoc.Wrap(title, indentedChars(d, agendaTitleSize)) {
		cells := []pdfdoc.Cell{{X: agendaIndent, Text: line}}
		if j == 0 {
			cells = append(cells, pdfdoc.Cell{X: 0, Text: number})
		}
		d.Row(agendaTitleSize, true, cells...)
	}
}

// indentedText writes text in the given size right of the agenda indent,
// one paragraph per line of the text, each wrapped; empty lines are dropped.
func indentedText(d *pdfdoc.Doc, size int, text string) {
	for _, para := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(para) == "" {
			continue
		}
		for _, line := range pdfdoc.Wrap(strings.TrimSpace(para), indentedChars(d, size)) {
			d.Row(size, false, pdfdoc.Cell{X: agendaIndent, Text: line})
		}
	}
}

// indentedChars is how many characters of the given size fit right of the
// agenda indent, measured with the bold width of the document's font
// (Helvetica or Times); the plain description uses the same measure and so
// stays a little narrower.
func indentedChars(d *pdfdoc.Doc, size int) int {
	return d.Chars(d.Width()-agendaIndent, size, true)
}
