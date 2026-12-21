package report

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

func voter(id string, number int, last, birthday, entry, exit string) store.Member {
	m := store.Member{ID: id, Number: number, FirstName: id, LastName: last}
	for _, d := range []struct {
		s   string
		dst **time.Time
	}{{birthday, &m.Birthday}, {entry, &m.EntryDate}, {exit, &m.ExitDate}} {
		if d.s != "" {
			*d.dst = dayPtr(d.s)
		}
	}
	return m
}

func rollIDs(entries []VotingRollEntry) string {
	ids := make([]string, len(entries))
	for i, e := range entries {
		ids[i] = e.MemberID
	}
	return strings.Join(ids, ",")
}

// The minimum age counts in full years exactly on the day of the meeting:
// whoever turns 16 that day may vote, whoever turns 16 a day later may not.
func TestVotingRollMinimumAgeOnTheDay(t *testing.T) {
	members := []store.Member{
		voter("turnsToday", 1, "A", "2011-03-20", "", ""),
		voter("turnsTomorrow", 2, "B", "2011-03-21", "", ""),
		voter("turnedYesterday", 3, "C", "2011-03-19", "", ""),
		voter("older", 4, "D", "1950-07-01", "", ""),
		voter("child", 5, "E", "2020-01-01", "", ""),
	}
	r := VotingRoll(members, "Versammlung", day("2027-03-20"), 16)
	if got := rollIDs(r.Eligible); got != "turnsToday,turnedYesterday,older" {
		t.Errorf("eligible = %s", got)
	}
	if len(r.NoBirthday) != 0 || r.Underage != 2 {
		t.Errorf("without birthday %v, under age %d", r.NoBirthday, r.Underage)
	}
	// With minimum age 0 everyone with a birthday votes.
	if got := len(VotingRoll(members, "", day("2027-03-20"), 0).Eligible); got != 5 {
		t.Errorf("minimum age 0: %d eligible, want 5", got)
	}
}

// A member born on 29 February turns a year older on 1 March in common
// years.
func TestVotingRollLeapDayBirthday(t *testing.T) {
	m := []store.Member{voter("leap", 1, "L", "2012-02-29", "", "")}
	if got := len(VotingRoll(m, "", day("2028-02-28"), 16).Eligible); got != 0 {
		t.Errorf("28 Feb 2028: %d eligible, want 0", got)
	}
	if got := len(VotingRoll(m, "", day("2028-02-29"), 16).Eligible); got != 1 {
		t.Errorf("29 Feb 2028: %d eligible, want 1", got)
	}
	if got := len(VotingRoll(m, "", day("2027-02-28"), 15).Eligible); got != 0 {
		t.Errorf("28 Feb 2027 at 15: %d eligible, want 0", got)
	}
	if got := len(VotingRoll(m, "", day("2027-03-01"), 15).Eligible); got != 1 {
		t.Errorf("1 Mar 2027 at 15: %d eligible, want 1", got)
	}
}

// Only members on the day of the meeting count: entry on or before it (or
// none), exit on or after it (or none).
func TestVotingRollMembershipOnTheDay(t *testing.T) {
	members := []store.Member{
		voter("joinsOnDay", 1, "A", "1990-01-01", "2027-03-20", ""),
		voter("joinsLater", 2, "B", "1990-01-01", "2027-03-21", ""),
		voter("leftBefore", 3, "C", "1990-01-01", "2010-01-01", "2027-03-19"),
		voter("leavesOnDay", 4, "D", "1990-01-01", "2010-01-01", "2027-03-20"),
		voter("leavesLater", 5, "E", "1990-01-01", "2010-01-01", "2027-12-31"),
		voter("noDates", 6, "F", "1990-01-01", "", ""),
		voter("noBirthdayLeft", 7, "G", "", "2010-01-01", "2020-01-01"),
	}
	r := VotingRoll(members, "", day("2027-03-20"), 16)
	if got := rollIDs(r.Eligible); got != "joinsOnDay,leavesOnDay,leavesLater,noDates" {
		t.Errorf("eligible = %s", got)
	}
	if len(r.NoBirthday) != 0 {
		t.Errorf("former member without birthday listed: %v", r.NoBirthday)
	}
}

// Members without birthday, or with one after the day of the meeting, are
// listed on their own, not left out.
func TestVotingRollWithoutBirthday(t *testing.T) {
	members := []store.Member{
		voter("adult", 1, "A", "1990-01-01", "", ""),
		voter("none", 2, "B", "", "", ""),
		voter("future", 3, "C", "2030-01-01", "", ""),
	}
	r := VotingRoll(members, "", day("2027-03-20"), 16)
	if got := rollIDs(r.Eligible); got != "adult" {
		t.Errorf("eligible = %s", got)
	}
	if got := rollIDs(r.NoBirthday); got != "none,future" {
		t.Errorf("without birthday = %s", got)
	}
}

// Both lists are sorted by last name, first name (ignoring case), then
// number.
func TestVotingRollOrder(t *testing.T) {
	members := []store.Member{
		voter("z", 1, "zander", "1990-01-01", "", ""),
		voter("b2", 3, "Bach", "1990-01-01", "", ""),
		voter("b1", 2, "Bach", "1990-01-01", "", ""),
		voter("a", 4, "Adler", "1990-01-01", "", ""),
	}
	members[1].FirstName, members[2].FirstName = "Ben", "ben"
	r := VotingRoll(members, "", day("2027-03-20"), 16)
	if got := rollIDs(r.Eligible); got != "a,b1,b2,z" {
		t.Errorf("order = %s", got)
	}
}

// The CSV has one row per member with an empty signature column, marks the
// members without birthday, neutralises formulas and carries no contact or
// bank data.
func TestVotingRollCSV(t *testing.T) {
	adult := voter("a", 1, "=HYPERLINK(1)", "1990-01-01", "", "")
	adult.FirstName = "Eva"
	adult.Contact.Email, adult.Bank.IBAN = str("eva@example.org"), str("DE02120300000000202051")
	members := []store.Member{adult, voter("b", 2, "Berg", "", "", "")}
	members[1].FirstName = "@Bo"
	var buf bytes.Buffer
	if err := VotingRoll(members, "Versammlung", day("2027-03-20"), 16).CSV(&buf, Labels("de")); err != nil {
		t.Fatal(err)
	}
	want := "Nr.,Name,Vorname,Stimmrecht,Unterschrift\n" +
		"1,'=HYPERLINK(1),Eva,ja,\n" +
		"2,Berg,'@Bo,prüfen: kein Geburtstag,\n"
	if buf.String() != want {
		t.Errorf("CSV =\n%s\nwant\n%s", buf.String(), want)
	}
	for _, leak := range []string{"example.org", "DE02", "1990"} {
		if strings.Contains(buf.String(), leak) {
			t.Errorf("CSV contains %q", leak)
		}
	}
}

func TestVotingRollPDF(t *testing.T) {
	adult := voter("a", 1, "Adler", "1990-01-01", "", "")
	adult.Contact.Email, adult.Bank.IBAN = str("eva@example.org"), str("DE02120300000000202051")
	members := []store.Member{adult, voter("b", 2, "Berg", "", "", "")}
	pdf := string(VotingRoll(members, "Jahreshauptversammlung", day("2027-03-20"), 16).PDF(Labels("de"), pdfdoc.Style{Header: "TV Muster"}))
	for _, want := range []string{"Stimmliste", "Jahreshauptversammlung", "20.03.2027", "Mindestalter: 16",
		"Adler, a", "Berg, b", "Unterschrift", "(TV Muster) Tj"} {
		if !strings.Contains(pdf, want) {
			t.Errorf("PDF lacks %q", want)
		}
	}
	for _, leak := range []string{"example.org", "DE02", "01.01.1990"} {
		if strings.Contains(pdf, leak) {
			t.Errorf("PDF contains %q", leak)
		}
	}
	empty := string(VotingRoll(nil, "Leer", day("2027-03-20"), 16).PDF(Labels("en"), pdfdoc.Style{}))
	if !strings.Contains(empty, "No members entitled to vote") {
		t.Errorf("empty PDF lacks the note")
	}
}

func TestVotingRollTextsInEveryLanguage(t *testing.T) {
	keys := []string{"voting.title", "voting.assembly", "voting.date", "voting.minAge", "voting.years", "voting.eligible",
		"voting.noBirthday", "voting.noBirthdayHint", "voting.none", "voting.col.number", "voting.col.lastName",
		"voting.col.firstName", "voting.col.name", "voting.col.right", "voting.col.signature", "voting.right.yes",
		"voting.right.check"}
	for _, lang := range []string{"de", "en", "fr"} {
		for _, k := range keys {
			if Labels(lang).T(k) == k {
				t.Errorf("%s: no text for %s", lang, k)
			}
		}
	}
}
