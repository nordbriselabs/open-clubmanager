package report

import (
	"strconv"
	"strings"

	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// signatureX is where the second signature line of the minutes starts.
const signatureX = 265

// Minutes renders the minutes (Protokoll) of a general meeting on A4: title,
// date, time and place of the meeting, the number of members present and
// entitled to vote and whether the meeting has a quorum (q), then per agenda
// item, numbered by its order, the text, votes and outcome of each of its
// resolutions (res, in the order given), and lines to sign for the chair and
// the keeper of the minutes. Resolutions of items that are not on the agenda
// are left out. The print template s heads every page. The minutes are built
// on request and never stored.
func Minutes(a store.Assembly, q QuorumReport, res []store.Resolution, l Text, s pdfdoc.Style) []byte {
	d := newDoc(false, s, l)
	d.Line(16, true, l.T("minutes.title"))
	meetingDetails(d, a, l)

	d.Row(10, false)
	d.NeedSpace(4, 13)
	d.Line(13, true, l.T("minutes.attendance"))
	d.Rule()
	count := func(key string, n int) string { return l.T(key) + " " + strconv.Itoa(n) }
	d.Line(11, false, count("minutes.eligible", q.Eligible))
	present := q.PresentEligible + q.PresentWithoutBirthday + q.PresentWithoutVote
	d.Line(11, false, count("minutes.present", present))
	if present == 0 {
		d.Line(11, false, l.T("minutes.noAttendance"))
	} else {
		d.Row(11, false, pdfdoc.Cell{X: 20, Text: count("minutes.presentEligible", q.PresentEligible)})
		if q.PresentWithoutBirthday > 0 {
			d.Row(11, false, pdfdoc.Cell{X: 20, Text: count("minutes.presentNoBirthday", q.PresentWithoutBirthday)})
		}
	}
	switch q.Quorum.Kind {
	case store.QuorumPercent, store.QuorumCount:
		required := strings.Replace(l.T("minutes.required"), "{n}", strconv.Itoa(q.Required), 1)
		if q.Quorum.Kind == store.QuorumPercent {
			required += strings.Replace(l.T("minutes.percent"), "{v}", strconv.Itoa(q.Quorum.Value), 1)
		}
		d.Line(11, false, required)
	default:
		d.Line(11, false, l.T("minutes.noQuorum"))
	}
	if q.Quorate {
		d.Line(11, true, l.T("minutes.quorate"))
	} else {
		d.Line(11, true, l.T("minutes.notQuorate"))
	}

	d.Row(10, false)
	d.NeedSpace(4, 13)
	d.Line(13, true, l.T("minutes.resolutions"))
	d.Rule()
	if len(a.Agenda) == 0 {
		d.Line(11, false, l.T("minutes.noAgenda"))
	}
	byItem := map[string][]store.Resolution{}
	for _, r := range res {
		byItem[r.AgendaItemID] = append(byItem[r.AgendaItemID], r)
	}
	for i, it := range a.Agenda {
		// Keep the number with the first lines of its item.
		d.NeedSpace(3, agendaTitleSize)
		d.Row(4, false)
		agendaNumber(d, l, i, it.Title)
		list := byItem[it.ID]
		if len(list) == 0 {
			d.Row(agendaTextSize, false, pdfdoc.Cell{X: agendaIndent, Text: l.T("minutes.noResolution")})
			continue
		}
		for j, r := range list {
			if j > 0 {
				d.Row(2, false)
			}
			indentedText(d, agendaTextSize, r.Text)
			votes := strings.NewReplacer("{yes}", strconv.Itoa(r.VotesYes), "{no}", strconv.Itoa(r.VotesNo),
				"{abstain}", strconv.Itoa(r.VotesAbstain)).Replace(l.T("minutes.votes"))
			d.Row(agendaTextSize, false, pdfdoc.Cell{X: agendaIndent, Text: votes})
			result := strings.Replace(l.T("minutes.result"), "{outcome}", l.T("minutes.outcome."+r.Outcome), 1)
			d.Row(agendaTextSize, true, pdfdoc.Cell{X: agendaIndent, Text: result})
		}
	}

	// Room to sign above both lines, kept together on one page.
	d.NeedSpace(6, 11)
	d.Row(11, false)
	d.Row(11, false)
	d.Row(11, false)
	line := strings.Repeat("_", 32)
	d.Row(11, false, pdfdoc.Cell{X: 0, Text: line}, pdfdoc.Cell{X: signatureX, Text: line})
	d.Row(10, false, pdfdoc.Cell{X: 0, Text: l.T("minutes.chair")}, pdfdoc.Cell{X: signatureX, Text: l.T("minutes.keeper")})
	return d.Bytes()
}
