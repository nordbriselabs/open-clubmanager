package report

import (
	"bytes"
	"strconv"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

func minutesFixture(t *testing.T) (store.Assembly, QuorumReport, []store.Resolution) {
	t.Helper()
	a := invitationFixture(t)
	q := QuorumReport{Date: a.Day(), Quorum: store.Quorum{Kind: store.QuorumPercent, Value: 50}, Eligible: 40,
		PresentEligible: 23, PresentWithoutBirthday: 1, PresentWithoutVote: 2, Required: 20, Quorate: true}
	res := []store.Resolution{
		{ID: "r1", AgendaItemID: "2", Text: "Der Vorstand wird entlastet.", VotesYes: 20, VotesNo: 1, VotesAbstain: 2, Outcome: store.OutcomeAdopted},
		{ID: "r2", AgendaItemID: "2", Text: "Die Kassenprüfer werden entlastet.\nEinstimmig vorgeschlagen.", VotesYes: 5, VotesNo: 15, VotesAbstain: 3, Outcome: store.OutcomeRejected},
		// A resolution of an item that is not on the agenda any more is not printed.
		{ID: "r3", AgendaItemID: "gone", Text: "Verwaister Beschluss", Outcome: store.OutcomeAdopted},
	}
	return a, q, res
}

func TestMinutesPDF(t *testing.T) {
	a, q, res := minutesFixture(t)
	pdf := Minutes(a, q, res, Labels("de"), pdfdoc.Style{Header: "TV Muster e.V."})
	for _, want := range []string{
		"TV Muster e.V.", "Protokoll der Mitgliederversammlung", "Jahreshauptversammlung",
		"Datum: Samstag, 20.03.2027", "Uhrzeit: 19:00 Uhr", "Ort: Vereinsheim (Saal)",
		"Anwesenheit und Beschlussfähigkeit", "Stimmberechtigte Mitglieder: 40", "Anwesend: 26",
		"davon stimmberechtigt: 23", "davon ohne Geburtstag (Stimmrecht prüfen): 1",
		"Erforderlich: 20 anwesende Stimmberechtigte (50 %)", "Die Versammlung ist beschlussfähig.",
		"Beschlüsse", "TOP 1", "Begrüßung", "TOP 2", "Berichte", "TOP 3", "Wahlen",
		"Der Vorstand wird entlastet.", "Ja: 20, Nein: 1, Enthaltungen: 2", "Ergebnis: angenommen",
		"Die Kassenprüfer werden entlastet.", "Einstimmig vorgeschlagen.", "Ja: 5, Nein: 15, Enthaltungen: 3",
		"Ergebnis: abgelehnt", "Kein Beschluss.", "Versammlungsleitung", "Protokollführung",
	} {
		if !pdfHas(pdf, want) {
			t.Errorf("German minutes lack %q", want)
		}
	}
	if bytes.Contains(pdf, []byte("Verwaister Beschluss")) {
		t.Error("resolution of a removed item printed")
	}
	// The item descriptions belong to the invitation, not to the minutes.
	if bytes.Contains(pdf, []byte("Bericht der Kassenpr")) {
		t.Error("agenda description printed")
	}
	// Resolutions print under their own item, in the order given.
	if i, j := bytes.Index(pdf, []byte("(Berichte)")), bytes.Index(pdf, []byte("(Der Vorstand wird entlastet.)")); i < 0 || j < i {
		t.Error("resolution not under its item")
	}
	if i, j := bytes.Index(pdf, []byte("(Der Vorstand wird")), bytes.Index(pdf, []byte("(Die Kassenpr")); j < i {
		t.Error("resolutions out of order")
	}

	en := Minutes(a, q, res, Labels("en"), pdfdoc.Style{Header: "Club"})
	for _, want := range []string{"Minutes of the general meeting", "Present: 26", "of them entitled to vote: 23",
		"The meeting has a quorum.", "Yes: 20, No: 1, Abstentions: 2", "Result: adopted", "Result: rejected",
		"No resolution.", "Chair of the meeting", "Keeper of the minutes", "Item 3"} {
		if !pdfHas(en, want) {
			t.Errorf("English minutes lack %q", want)
		}
	}
	fr := Minutes(a, q, res, Labels("fr"), pdfdoc.Style{Header: "Club"})
	for _, want := range []string{"Procès-verbal de l'assemblée générale", "Présents : 26", "dont ayant le droit de vote : 23",
		"L'assemblée peut valablement délibérer.", "Pour : 20, contre : 1, abstentions : 2", "Résultat : adoptée",
		"Résultat : rejetée", "Aucune résolution.", "Président de séance", "Secrétaire de séance", "Point 3"} {
		if !pdfHas(fr, want) {
			t.Errorf("French minutes lack %q", want)
		}
	}
}

// Without a quorum the meeting always has one; with too few present members
// it has none, and without any attendance the minutes say so.
func TestMinutesQuorumStates(t *testing.T) {
	a, q, res := minutesFixture(t)
	none := q
	none.Quorum, none.Required, none.Quorate = store.Quorum{Kind: store.QuorumNone}, 0, true
	pdf := Minutes(a, none, res, Labels("de"), pdfdoc.Style{Header: "Club"})
	if !pdfHas(pdf, "Keine Mindestzahl festgelegt.") || !pdfHas(pdf, "Die Versammlung ist beschlussfähig.") || bytes.Contains(pdf, []byte("Erforderlich")) {
		t.Errorf("no quorum: %s", pdf)
	}

	count := q
	count.Quorum, count.Required, count.PresentEligible, count.Quorate = store.Quorum{Kind: store.QuorumCount, Value: 30}, 30, 23, false
	pdf = Minutes(a, count, res, Labels("de"), pdfdoc.Style{Header: "Club"})
	if !pdfHas(pdf, "Erforderlich: 30 anwesende Stimmberechtigte") || !pdfHas(pdf, "Die Versammlung ist nicht beschlussfähig.") {
		t.Errorf("not quorate: %s", pdf)
	}

	empty := QuorumReport{Date: a.Day(), Quorum: q.Quorum, Eligible: 40, Required: 20}
	pdf = Minutes(a, empty, nil, Labels("de"), pdfdoc.Style{Header: "Club"})
	if !pdfHas(pdf, "Keine Anwesenheit erfasst.") || !pdfHas(pdf, "Anwesend: 0") || bytes.Contains(pdf, []byte("ohne Geburtstag")) {
		t.Errorf("no attendance: %s", pdf)
	}
}

// An all-day meeting has no time, and a meeting without agenda says so.
func TestMinutesWithoutAgenda(t *testing.T) {
	a, q, _ := minutesFixture(t)
	a.Event.AllDay, a.Agenda = true, nil
	pdf := Minutes(a, q, nil, Labels("de"), pdfdoc.Style{Header: "Club"})
	if bytes.Contains(pdf, []byte("Uhrzeit")) || !pdfHas(pdf, "Keine Tagesordnung erfasst.") || bytes.Contains(pdf, []byte("TOP ")) {
		t.Errorf("without agenda: %s", pdf)
	}
	if !pdfHas(pdf, "Versammlungsleitung") || !pdfHas(pdf, "Protokollführung") {
		t.Error("signature lines missing")
	}
}

// Long minutes run over several pages, each headed by the club name; long
// resolution texts wrap.
func TestMinutesClubNameOnEveryPage(t *testing.T) {
	a, q, _ := minutesFixture(t)
	long := strings.Repeat("Die Beitragsordnung wird in Paragraf sieben geändert ", 8)
	a.Agenda = nil
	var res []store.Resolution
	for i := 1; i <= 30; i++ {
		id := strconv.Itoa(i)
		a.Agenda = append(a.Agenda, store.AgendaItem{ID: id, Position: i, Title: long})
		res = append(res, store.Resolution{ID: "r" + id, AgendaItemID: id, Text: long, VotesYes: i, Outcome: store.OutcomeAdopted})
	}
	pdf := Minutes(a, q, res, Labels("de"), pdfdoc.Style{Header: "TV Musterstadt e.V."})
	pages := bytes.Count(pdf, []byte("/Type /Page "))
	if pages < 3 {
		t.Fatalf("expected several pages, got %d", pages)
	}
	if got := bytes.Count(pdf, []byte("(TV Musterstadt e.V.) Tj")); got != pages {
		t.Errorf("club name on %d of %d pages", got, pages)
	}
	if !pdfHas(pdf, "TOP 30") || !pdfHas(pdf, "Ja: 30, Nein: 0, Enthaltungen: 0") {
		t.Error("last item missing")
	}
	for _, line := range bytes.Split(pdf, []byte("\n")) {
		if bytes.HasSuffix(line, []byte(") Tj ET")) && len(line) > 160 {
			t.Fatalf("line not wrapped: %s", line)
		}
	}
}
