package report

import (
	"bytes"
	"strconv"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

func person(id, birthday, gender string, sections ...store.NamedEntity) store.Member {
	m := store.Member{ID: id, FirstName: id, LastName: "Test", EntryDate: dayPtr("2000-01-01"), Sections: sections}
	if birthday != "" {
		m.Birthday = dayPtr(birthday)
	}
	if gender != "" {
		m.Gender = str(gender)
	}
	return m
}

// bandOf returns the index of the band that holds the one member of r, or -1
// when it is counted without birthday.
func bandOf(t *testing.T, r CensusReport) int {
	t.Helper()
	if got := r.Total.Total().Total(); got != 1 {
		t.Fatalf("total = %d, want 1", got)
	}
	if r.Total.NoBirthday.Total() == 1 {
		return -1
	}
	for i, c := range r.Total.Bands {
		if c.Total() == 1 {
			return i
		}
	}
	t.Fatal("member in no band")
	return 0
}

func TestCensusAgeBands(t *testing.T) {
	// Reference date 2027-01-01. Age is counted in full years on that day.
	cases := []struct {
		birthday string
		band     int
	}{
		{"2027-01-01", 0},  // born on the reference date: 0
		{"2020-01-02", 0},  // turns 7 a day later: still 6
		{"2020-01-01", 1},  // 7th birthday on the reference date
		{"2012-01-02", 1},  // 14
		{"2012-01-01", 2},  // 15 on the day
		{"2008-01-02", 2},  // 18
		{"2008-01-01", 3},  // 19
		{"2000-06-30", 3},  // 26
		{"2000-01-01", 4},  // 27
		{"1986-01-02", 4},  // 40
		{"1986-01-01", 5},  // 41
		{"1966-01-02", 5},  // 60
		{"1966-01-01", 6},  // 61
		{"1930-05-05", 6},  // 96
		{"2027-01-02", -1}, // born after the reference date: no valid birthday
	}
	for _, c := range cases {
		r := Census([]store.Member{person("a", c.birthday, store.GenderFemale)}, 2027)
		if got := bandOf(t, r); got != c.band {
			t.Errorf("born %s: band %d, want %d", c.birthday, got, c.band)
		}
	}
}

func TestCensusLeapDayBirthday(t *testing.T) {
	// Born 29 Feb 2016: on 1 Jan 2027 the member is 10.
	r := Census([]store.Member{person("a", "2016-02-29", store.GenderMale)}, 2027)
	if got := bandOf(t, r); got != 1 {
		t.Fatalf("band %d, want 1", got)
	}
}

func TestCensusReferenceDateAndMembership(t *testing.T) {
	withDates := func(id, entry, exit string) store.Member {
		m := person(id, "1990-01-01", store.GenderMale)
		m.EntryDate, m.ExitDate = nil, nil
		if entry != "" {
			m.EntryDate = dayPtr(entry)
		}
		if exit != "" {
			m.ExitDate = dayPtr(exit)
		}
		return m
	}
	members := []store.Member{
		withDates("joinedOnDay", "2027-01-01", ""),           // counts
		withDates("joinedLater", "2027-01-02", ""),           // not yet a member
		withDates("leftBefore", "2010-01-01", "2026-12-31"),  // left before
		withDates("leavesOnDay", "2010-01-01", "2027-01-01"), // still a member that day
		withDates("leavesLater", "2010-01-01", "2027-06-30"), // counts
		withDates("noEntry", "", ""),                         // no entry date: counts
	}
	r := Census(members, 2027)
	if got := r.Total.Total().Total(); got != 4 {
		t.Fatalf("members on 2027-01-01 = %d, want 4", got)
	}
	if !r.Date.Equal(day("2027-01-01")) {
		t.Fatalf("reference date %v", r.Date)
	}
}

func TestCensusGenderAndMissingData(t *testing.T) {
	members := []store.Member{
		person("f", "1990-03-03", store.GenderFemale),
		person("m", "1990-03-03", store.GenderMale),
		person("d", "1990-03-03", store.GenderDiverse),
		person("none", "1990-03-03", ""),
		person("odd", "1990-03-03", "something-synced"),
		person("noBirthday", "", store.GenderFemale),
		person("nothing", "", ""),
	}
	r := Census(members, 2027)
	if got := r.Total.Bands[4]; got != (CensusCounts{1, 1, 1, 2}) {
		t.Errorf("27-40 = %v, want [1 1 1 2]", got)
	}
	if got := r.Total.NoBirthday; got != (CensusCounts{1, 0, 0, 1}) {
		t.Errorf("without birthday = %v, want [1 0 0 1]", got)
	}
	if got := r.Total.Total(); got != (CensusCounts{2, 1, 1, 3}) || got.Total() != 7 {
		t.Errorf("total = %v", got)
	}
}

func TestCensusPerSection(t *testing.T) {
	swim := store.NamedEntity{ID: "s2", Name: "Schwimmen"}
	ball := store.NamedEntity{ID: "s1", Name: "Fußball"}
	members := []store.Member{
		person("a", "2015-05-05", store.GenderFemale, swim),
		person("b", "1980-05-05", store.GenderMale, swim, ball),
		person("c", "1980-05-05", store.GenderMale),
	}
	r := Census(members, 2027)
	if got := r.Total.Total().Total(); got != 3 {
		t.Fatalf("total = %d, want 3 (members in two sections count once)", got)
	}
	var names []string
	for _, s := range r.Sections {
		names = append(names, s.Name+":"+strings.Repeat("x", s.Total().Total()))
	}
	// Sorted by name; members without section get their own block at the end.
	if got := strings.Join(names, ","); got != "Fußball:x,Schwimmen:xx,:x" {
		t.Fatalf("sections = %q", got)
	}
	if !r.Sections[2].NoSection {
		t.Fatal("last block is not the one without section")
	}
	if got := r.Sections[1].Bands[1]; got != (CensusCounts{1, 0, 0, 0}) {
		t.Errorf("Schwimmen 7-14 = %v", got)
	}
}

func TestCensusWithoutSectionsHasNoSectionBlocks(t *testing.T) {
	r := Census([]store.Member{person("a", "1980-05-05", store.GenderMale)}, 2027)
	if len(r.Sections) != 0 {
		t.Fatalf("sections = %v, want none when no member has a section", r.Sections)
	}
}

func TestCensusCSV(t *testing.T) {
	members := []store.Member{
		person("a", "2015-05-05", store.GenderFemale, store.NamedEntity{ID: "s1", Name: "=Tennis"}),
		person("b", "", ""),
	}
	var buf bytes.Buffer
	if err := Census(members, 2027).CSV(&buf, Labels("de")); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	want := map[int]string{
		0:  "Bereich,Altersgruppe,weiblich,männlich,divers,ohne Angabe,gesamt",
		1:  "Gesamt,bis 6,0,0,0,0,0",
		2:  "Gesamt,7–14,1,0,0,0,1",
		8:  "Gesamt,ohne Geburtstag,0,0,0,1,1",
		9:  "Gesamt,Summe,1,0,0,1,2",
		11: "'=Tennis,7–14,1,0,0,0,1",
		26: "ohne Abteilung,ohne Geburtstag,0,0,0,1,1",
		27: "ohne Abteilung,Summe,0,0,0,1,1",
	}
	if len(lines) != 28 {
		t.Fatalf("%d lines:\n%s", len(lines), buf.String())
	}
	for i, w := range want {
		if lines[i] != w {
			t.Errorf("line %d = %q, want %q", i, lines[i], w)
		}
	}
}

func TestCensusPDF(t *testing.T) {
	members := []store.Member{person("a", "2015-05-05", store.GenderFemale, store.NamedEntity{ID: "s1", Name: "Tennis"})}
	pdf := string(Census(members, 2027).PDF(Labels("de"), pdfdoc.Style{Header: "TV Muster"}))
	for _, want := range []string{"Bestandserhebung", "Stichtag: 01.01.2027", "Tennis", "ohne Geburtstag", "(TV Muster) Tj"} {
		if !strings.Contains(pdf, want) {
			t.Errorf("PDF lacks %q", want)
		}
	}
}

func TestCensusTextsInEveryLanguage(t *testing.T) {
	keys := []string{"census.title", "census.date", "census.total", "census.noSection", "census.noBirthday",
		"census.col.area", "census.col.ageGroup", "census.col.female", "census.col.male", "census.col.diverse",
		"census.col.unknown", "census.col.total"}
	for i := range censusBands {
		keys = append(keys, "census.band."+strconv.Itoa(i))
	}
	for _, lang := range []string{"de", "en", "fr"} {
		for _, k := range keys {
			if Labels(lang).T(k) == k {
				t.Errorf("%s: no text for %s", lang, k)
			}
		}
	}
}
