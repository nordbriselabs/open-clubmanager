package report

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

func invitationFixture(t *testing.T) store.Assembly {
	t.Helper()
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2027, 3, 20, 19, 0, 0, 0, berlin)
	place, text := "Vereinsheim (Saal)", "Bericht des Vorstands.\nBericht der Kassenprüfer."
	return store.Assembly{
		Event:      store.Event{ID: "a", Title: "Jahreshauptversammlung", Location: &place, Category: store.EventAssembly, Start: start, End: start.Add(2 * time.Hour), TimeZone: "Europe/Berlin"},
		NoticeDays: 14,
		Agenda: []store.AgendaItem{
			{ID: "1", Position: 1, Title: "Begrüßung"},
			{ID: "2", Position: 5, Title: "Berichte", Description: &text},
			{ID: "3", Position: 9, Title: "Wahlen"},
		},
	}
}

// pdfHas reports whether the PDF shows s as one text piece.
func pdfHas(pdf []byte, s string) bool {
	return bytes.Contains(pdf, []byte("("+pdfdoc.WinAnsi(s)+") Tj"))
}

func TestInvitationPDF(t *testing.T) {
	a := invitationFixture(t)
	pdf := Invitation(a, Labels("de"), pdfdoc.Style{Header: "TV Muster e.V."})
	for _, want := range []string{
		"TV Muster e.V.", "Einladung zur Mitgliederversammlung", "Jahreshauptversammlung",
		"Datum: Samstag, 20.03.2027", "Uhrzeit: 19:00 Uhr", "Ort: Vereinsheim (Saal)", "Tagesordnung",
		// Items are numbered by their order, not by their stored position.
		"TOP 1", "Begrüßung", "TOP 2", "Berichte", "TOP 3", "Wahlen",
		// Lines of a description stay lines.
		"Bericht des Vorstands.", "Bericht der Kassenprüfer.", "Der Vorstand",
	} {
		if !pdfHas(pdf, want) {
			t.Errorf("German invitation lacks %q", want)
		}
	}
	if pdfHas(pdf, "TOP 5") || pdfHas(pdf, "TOP 9") {
		t.Error("items numbered by stored position")
	}

	en := Invitation(a, Labels("en"), pdfdoc.Style{Header: "Club"})
	for _, want := range []string{"Invitation to the general meeting", "Date: Saturday, 2027-03-20", "Time: 19:00", "Venue: Vereinsheim (Saal)", "Agenda", "Item 3"} {
		if !pdfHas(en, want) {
			t.Errorf("English invitation lacks %q", want)
		}
	}
	fr := Invitation(a, Labels("fr"), pdfdoc.Style{Header: "Club"})
	for _, want := range []string{"Convocation à l'assemblée générale", "Date : samedi 20/03/2027", "Heure : 19:00", "Lieu : Vereinsheim (Saal)", "Ordre du jour", "Point 3"} {
		if !pdfHas(fr, want) {
			t.Errorf("French invitation lacks %q", want)
		}
	}
}

// The time is the local time of the event, whatever zone the server runs in.
func TestInvitationUsesEventTimeZone(t *testing.T) {
	a := invitationFixture(t)
	a.Event.Start = time.Date(2027, 3, 19, 23, 30, 0, 0, time.UTC) // 00:30 on 20 March in Berlin
	pdf := Invitation(a, Labels("de"), pdfdoc.Style{Header: "Club"})
	if !pdfHas(pdf, "Datum: Samstag, 20.03.2027") || !pdfHas(pdf, "Uhrzeit: 00:30 Uhr") {
		t.Errorf("not in the event's time zone: %s", pdf)
	}
}

// An all-day meeting has no time, a meeting without place no venue, and an
// empty agenda says that it follows.
func TestInvitationWithoutOptionalParts(t *testing.T) {
	a := invitationFixture(t)
	a.Event.AllDay, a.Event.Location, a.Agenda = true, nil, nil
	pdf := Invitation(a, Labels("de"), pdfdoc.Style{Header: "Club"})
	if bytes.Contains(pdf, []byte("Uhrzeit")) || bytes.Contains(pdf, []byte("Ort:")) {
		t.Errorf("time or place printed: %s", pdf)
	}
	if !pdfHas(pdf, "Die Tagesordnung folgt.") || bytes.Contains(pdf, []byte("TOP ")) {
		t.Errorf("empty agenda: %s", pdf)
	}
}

// A long agenda runs over several pages, each headed by the club name; long
// titles and descriptions wrap instead of running off the page.
func TestInvitationClubNameOnEveryPage(t *testing.T) {
	a := invitationFixture(t)
	long := strings.Repeat("Satzungsänderung zu Paragraf sieben ", 8)
	a.Agenda = nil
	for i := 1; i <= 40; i++ {
		a.Agenda = append(a.Agenda, store.AgendaItem{ID: strconv.Itoa(i), Position: i, Title: long, Description: &long})
	}
	pdf := Invitation(a, Labels("de"), pdfdoc.Style{Header: "TV Musterstadt e.V."})
	pages := bytes.Count(pdf, []byte("/Type /Page "))
	if pages < 3 {
		t.Fatalf("expected several pages, got %d", pages)
	}
	if got := bytes.Count(pdf, []byte("(TV Musterstadt e.V.) Tj")); got != pages {
		t.Errorf("club name on %d of %d pages", got, pages)
	}
	if !pdfHas(pdf, "TOP 40") {
		t.Error("last item missing")
	}
	for _, line := range bytes.Split(pdf, []byte("\n")) {
		if bytes.HasSuffix(line, []byte(") Tj ET")) && len(line) > 160 {
			t.Fatalf("line not wrapped: %s", line)
		}
	}
}

// TestInvitationWrapsWithTheTemplateFont: the agenda indent is measured in
// the template's font, so Times (narrower) needs fewer lines than Helvetica.
func TestInvitationWrapsWithTheTemplateFont(t *testing.T) {
	a := invitationFixture(t)
	long := strings.Repeat("Satzungsänderung zu Paragraf sieben ", 8)
	a.Agenda = []store.AgendaItem{{ID: "1", Position: 1, Title: long, Description: &long}}
	lines := func(f pdfdoc.Font) int {
		return bytes.Count(Invitation(a, Labels("de"), pdfdoc.Style{Font: f}), []byte(") Tj ET"))
	}
	if helv, times := lines(pdfdoc.Helvetica), lines(pdfdoc.Times); times >= helv {
		t.Errorf("Times wraps like Helvetica: %d lines, Helvetica %d", times, helv)
	}
}
