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

// censusBands are the age groups of the DOSB census: the lowest age of each
// group in full years on the reference date. The last group is open.
var censusBands = [...]int{0, 7, 15, 19, 27, 41, 61}

// The columns of CensusCounts.
const (
	censusFemale = iota
	censusMale
	censusDiverse
	censusUnknown
)

// CensusCounts counts members by gender: female, male, diverse and without
// (or with an unknown) gender.
type CensusCounts [4]int

// Total is the sum over all genders.
func (c CensusCounts) Total() int { return c[0] + c[1] + c[2] + c[3] }

func (c *CensusCounts) add(o CensusCounts) {
	for i := range c {
		c[i] += o[i]
	}
}

// CensusBlock counts the members of the whole club or of one section by age
// group and gender. Members without a valid birthday count in NoBirthday.
type CensusBlock struct {
	// Name is the section name; empty for the whole club and for the
	// members without section (NoSection).
	Name       string
	NoSection  bool
	Bands      [len(censusBands)]CensusCounts
	NoBirthday CensusCounts
}

// Total is the sum over all age groups and the members without birthday.
func (b CensusBlock) Total() CensusCounts {
	t := b.NoBirthday
	for _, c := range b.Bands {
		t.add(c)
	}
	return t
}

func (b *CensusBlock) count(band, gender int) {
	if band < 0 {
		b.NoBirthday[gender]++
		return
	}
	b.Bands[band][gender]++
}

// CensusReport is the yearly membership census for the sports federations:
// the members on 1 January of Year by age group and gender, for the whole
// club and per section.
type CensusReport struct {
	Year int
	// Date is the reference date, 1 January of Year.
	Date  time.Time
	Total CensusBlock
	// Sections holds one block per section in use, sorted by name, and at the
	// end one for the members without section. It is empty when no member on
	// the reference date has a section.
	Sections []CensusBlock
}

// ageOn returns the age in full years on day ref, or -1 when birthday lies
// after ref. A member born on 29 February turns a year older on 1 March in
// common years; on 1 January this makes no difference.
func ageOn(birthday, ref time.Time) int {
	age := ref.Year() - birthday.Year()
	if ref.Month() < birthday.Month() || (ref.Month() == birthday.Month() && ref.Day() < birthday.Day()) {
		age--
	}
	if age < 0 {
		return -1
	}
	return age
}

func censusBand(m store.Member, ref time.Time) int {
	if m.Birthday == nil {
		return -1
	}
	age := ageOn(*m.Birthday, ref)
	if age < 0 {
		return -1
	}
	band := 0
	for i, low := range censusBands {
		if age >= low {
			band = i
		}
	}
	return band
}

func censusGender(m store.Member) int {
	if m.Gender == nil {
		return censusUnknown
	}
	switch *m.Gender {
	case store.GenderFemale:
		return censusFemale
	case store.GenderMale:
		return censusMale
	case store.GenderDiverse:
		return censusDiverse
	}
	return censusUnknown
}

// Census counts the members on 1 January of year. A member counts when the
// entry date is on or before that day (or not set) and the exit date is on or
// after it (or not set): the exit date is the last day of membership. A
// member in several sections counts once in the total and once in each of
// their sections.
func Census(members []store.Member, year int) CensusReport {
	ref := time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC)
	r := CensusReport{Year: year, Date: ref, Sections: []CensusBlock{}}
	refDay := ref.Format(dayLayout)
	sections := map[string]*CensusBlock{}
	none := &CensusBlock{NoSection: true}
	for _, m := range members {
		entry, exit := dayOf(m.EntryDate), dayOf(m.ExitDate)
		if (entry != "" && entry > refDay) || (exit != "" && exit < refDay) {
			continue
		}
		band, gender := censusBand(m, ref), censusGender(m)
		r.Total.count(band, gender)
		if len(m.Sections) == 0 {
			none.count(band, gender)
		}
		seen := map[string]bool{}
		for _, s := range m.Sections {
			if seen[s.ID] {
				continue
			}
			seen[s.ID] = true
			b, ok := sections[s.ID]
			if !ok {
				b = &CensusBlock{Name: s.Name}
				sections[s.ID] = b
			}
			b.count(band, gender)
		}
	}
	if len(sections) == 0 {
		return r
	}
	ids := make([]string, 0, len(sections))
	for id := range sections {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := strings.ToLower(sections[ids[i]].Name), strings.ToLower(sections[ids[j]].Name)
		if a != b {
			return a < b
		}
		return ids[i] < ids[j]
	})
	for _, id := range ids {
		r.Sections = append(r.Sections, *sections[id])
	}
	if none.Total().Total() > 0 {
		r.Sections = append(r.Sections, *none)
	}
	return r
}

// blocks returns the total and the section blocks in print order.
func (r CensusReport) blocks() []CensusBlock {
	return append([]CensusBlock{r.Total}, r.Sections...)
}

func (b CensusBlock) title(l Text, total bool) string {
	switch {
	case total:
		return l.T("census.total")
	case b.NoSection:
		return l.T("census.noSection")
	}
	return b.Name
}

// rows returns the label and counts of each line of a block: the age groups,
// the members without birthday and the sum.
func (b CensusBlock) rows(l Text) ([]string, []CensusCounts) {
	labels := make([]string, 0, len(censusBands)+2)
	counts := make([]CensusCounts, 0, len(censusBands)+2)
	for i, c := range b.Bands {
		labels = append(labels, l.T("census.band."+strconv.Itoa(i)))
		counts = append(counts, c)
	}
	labels = append(labels, l.T("census.noBirthday"), l.T("total"))
	counts = append(counts, b.NoBirthday, b.Total())
	return labels, counts
}

func (l Text) censusHeader() []string {
	return []string{l.T("census.col.female"), l.T("census.col.male"), l.T("census.col.diverse"),
		l.T("census.col.unknown"), l.T("census.col.total")}
}

func countCells(c CensusCounts) []string {
	return []string{strconv.Itoa(c[0]), strconv.Itoa(c[1]), strconv.Itoa(c[2]), strconv.Itoa(c[3]), strconv.Itoa(c.Total())}
}

// CSV writes one line per age group, the members without birthday and the
// sum, first for the whole club, then per section. Section names are user
// text and get neutralised.
func (r CensusReport) CSV(w io.Writer, l Text) error {
	rows := [][]string{append([]string{l.T("census.col.area"), l.T("census.col.ageGroup")}, l.censusHeader()...)}
	for i, b := range r.blocks() {
		area := csvsafe.Cell(b.title(l, i == 0))
		labels, counts := b.rows(l)
		for j, label := range labels {
			rows = append(rows, append([]string{area, label}, countCells(counts[j])...))
		}
	}
	return writeCSV(w, rows)
}

// PDF renders the census on A4: the whole club first, then one table per
// section. The print template s heads each page.
func (r CensusReport) PDF(l Text, s pdfdoc.Style) []byte {
	d := newDoc(false, s, l)
	const size = 9
	cells := func(label string, values []string) []pdfdoc.Cell {
		out := []pdfdoc.Cell{{X: 0, Text: pdfdoc.Fit(label, 28)}}
		for i, v := range values {
			out = append(out, pdfdoc.Cell{X: 150 + i*70, Text: v})
		}
		return out
	}

	d.Line(16, true, l.T("census.title")+" "+strconv.Itoa(r.Year))
	d.Line(10, false, l.T("census.date")+": "+l.Date(r.Date))
	d.Line(10, false, l.T("created")+": "+l.Date(time.Now()))
	d.Line(10, false, l.T("count")+": "+strconv.Itoa(r.Total.Total().Total()))
	for i, b := range r.blocks() {
		labels, counts := b.rows(l)
		// Keep the heading, the table header and the rows of a block together.
		d.NeedSpace(len(labels)+4, size)
		d.Row(10, false)
		d.Line(12, true, pdfdoc.Fit(b.title(l, i == 0), 70))
		d.Row(size, true, cells(l.T("census.col.ageGroup"), l.censusHeader())...)
		d.Rule()
		for j, label := range labels {
			d.Row(size, j == len(labels)-1, cells(label, countCells(counts[j]))...)
		}
	}
	return d.Bytes()
}
