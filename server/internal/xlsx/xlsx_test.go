package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// Parsed views of the parts the tests look at.

type xCell struct {
	R  string  `xml:"r,attr"`
	T  string  `xml:"t,attr"`
	S  string  `xml:"s,attr"`
	V  *string `xml:"v"`
	F  *string `xml:"f"`
	IS *struct {
		T struct {
			Space string `xml:"http://www.w3.org/XML/1998/namespace space,attr"`
			Text  string `xml:",chardata"`
		} `xml:"t"`
	} `xml:"is"`
}

type xRow struct {
	R     int     `xml:"r,attr"`
	Cells []xCell `xml:"c"`
}

type xSheet struct {
	Rows []xRow `xml:"sheetData>row"`
}

type xXf struct {
	NumFmtID    int    `xml:"numFmtId,attr"`
	FontID      int    `xml:"fontId,attr"`
	QuotePrefix string `xml:"quotePrefix,attr"`
}

type xFont struct {
	B *struct{} `xml:"b"`
}

type xStyles struct {
	Fonts   []xFont `xml:"fonts>font"`
	CellXfs []xXf   `xml:"cellXfs>xf"`
}

type xWorkbook struct {
	Sheets []struct {
		Name string `xml:"name,attr"`
		ID   string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships id,attr"`
	} `xml:"sheets>sheet"`
}

type xTypes struct {
	Defaults []struct {
		Extension   string `xml:"Extension,attr"`
		ContentType string `xml:"ContentType,attr"`
	} `xml:"Default"`
	Overrides []struct {
		PartName    string `xml:"PartName,attr"`
		ContentType string `xml:"ContentType,attr"`
	} `xml:"Override"`
}

type xRels struct {
	Rels []struct {
		ID     string `xml:"Id,attr"`
		Type   string `xml:"Type,attr"`
		Target string `xml:"Target,attr"`
	} `xml:"Relationship"`
}

// file is an unpacked XLSX.
type file struct {
	names []string
	parts map[string][]byte
}

func write(t *testing.T, s Sheet) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := Write(&buf, s); err != nil {
		t.Fatalf("Write: %v", err)
	}
	return buf.Bytes()
}

func unpack(t *testing.T, data []byte) file {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	f := file{parts: map[string][]byte{}}
	for _, zf := range zr.File {
		if zf.Method != zip.Deflate {
			t.Errorf("%s: method %d, want Deflate", zf.Name, zf.Method)
		}
		rc, err := zf.Open()
		if err != nil {
			t.Fatalf("open %s: %v", zf.Name, err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatalf("read %s: %v", zf.Name, err)
		}
		f.names = append(f.names, zf.Name)
		f.parts[zf.Name] = b
		assertWellFormed(t, zf.Name, b)
	}
	return f
}

// assertWellFormed parses a part to the end with encoding/xml.
func assertWellFormed(t *testing.T, name string, b []byte) {
	t.Helper()
	if !bytes.HasPrefix(b, []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)) {
		t.Errorf("%s: missing XML declaration", name)
	}
	if !utf8.Valid(b) {
		t.Errorf("%s: invalid UTF-8", name)
	}
	d := xml.NewDecoder(bytes.NewReader(b))
	for {
		_, err := d.Token()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Errorf("%s: invalid XML: %v", name, err)
			return
		}
	}
}

func decode(t *testing.T, f file, name string, v any) {
	t.Helper()
	b, ok := f.parts[name]
	if !ok {
		t.Fatalf("part %s missing", name)
	}
	if err := xml.Unmarshal(b, v); err != nil {
		t.Fatalf("unmarshal %s: %v", name, err)
	}
}

func sheetOf(t *testing.T, f file) xSheet {
	t.Helper()
	var s xSheet
	decode(t, f, "xl/worksheets/sheet1.xml", &s)
	return s
}

func stylesOf(t *testing.T, f file) xStyles {
	t.Helper()
	var s xStyles
	decode(t, f, "xl/styles.xml", &s)
	return s
}

// style returns the cell format a cell uses (s="" is format 0).
func style(t *testing.T, st xStyles, c xCell) xXf {
	t.Helper()
	i := 0
	if c.S != "" {
		for _, r := range c.S {
			if r < '0' || r > '9' {
				t.Fatalf("cell %s: bad style %q", c.R, c.S)
			}
			i = i*10 + int(r-'0')
		}
	}
	if i >= len(st.CellXfs) {
		t.Fatalf("cell %s: style %d out of range", c.R, i)
	}
	return st.CellXfs[i]
}

// readerText is what a spreadsheet program shows for an inline string: the
// text with _xHHHH_ escapes decoded.
func readerText(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if i+7 <= len(s) && s[i] == '_' && s[i+1] == 'x' && isHex4(s[i+2:i+6]) && s[i+6] == '_' {
			var r rune
			for _, h := range s[i+2 : i+6] {
				r = r*16 + rune(hexVal(byte(h)))
			}
			b.WriteRune(r)
			i += 7
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func isHex4(s string) bool {
	for i := 0; i < len(s); i++ {
		if hexVal(s[i]) < 0 {
			return false
		}
	}
	return true
}

func hexVal(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

func textOf(t *testing.T, c xCell) string {
	t.Helper()
	if c.T != "inlineStr" || c.IS == nil {
		t.Fatalf("cell %s: t=%q, want inline string", c.R, c.T)
	}
	if c.V != nil {
		t.Errorf("cell %s: inline string with <v>", c.R)
	}
	if c.IS.T.Space != "preserve" {
		t.Errorf("cell %s: missing xml:space=preserve", c.R)
	}
	return c.IS.T.Text
}

func mustDate(t *testing.T, y int, m time.Month, d int) Date {
	t.Helper()
	dt, err := NewDate(y, m, d)
	if err != nil {
		t.Fatalf("NewDate(%d, %d, %d): %v", y, m, d, err)
	}
	return dt
}

func TestPartsAndContentTypes(t *testing.T) {
	f := unpack(t, write(t, Sheet{Name: "Mitglieder", Header: []string{"Name"}}))

	want := []string{
		"[Content_Types].xml",
		"_rels/.rels",
		"xl/workbook.xml",
		"xl/_rels/workbook.xml.rels",
		"xl/worksheets/sheet1.xml",
		"xl/styles.xml",
	}
	if strings.Join(f.names, "\n") != strings.Join(want, "\n") {
		t.Fatalf("parts = %q, want %q", f.names, want)
	}

	var ct xTypes
	decode(t, f, "[Content_Types].xml", &ct)
	defaults := map[string]string{}
	for _, d := range ct.Defaults {
		defaults[d.Extension] = d.ContentType
	}
	wantDefaults := map[string]string{
		"rels": "application/vnd.openxmlformats-package.relationships+xml",
		"xml":  "application/xml",
	}
	if len(defaults) != len(wantDefaults) {
		t.Errorf("defaults = %v", defaults)
	}
	for k, v := range wantDefaults {
		if defaults[k] != v {
			t.Errorf("default %s = %q, want %q", k, defaults[k], v)
		}
	}
	overrides := map[string]string{}
	for _, o := range ct.Overrides {
		overrides[o.PartName] = o.ContentType
	}
	wantOverrides := map[string]string{
		"/xl/workbook.xml":          "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml",
		"/xl/worksheets/sheet1.xml": "application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml",
		"/xl/styles.xml":            "application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml",
	}
	if len(overrides) != len(wantOverrides) {
		t.Errorf("overrides = %v", overrides)
	}
	for k, v := range wantOverrides {
		if overrides[k] != v {
			t.Errorf("override %s = %q, want %q", k, overrides[k], v)
		}
	}

	var root xRels
	decode(t, f, "_rels/.rels", &root)
	if len(root.Rels) != 1 || root.Rels[0].Target != "xl/workbook.xml" ||
		root.Rels[0].Type != "http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" {
		t.Errorf("_rels/.rels = %+v", root.Rels)
	}

	var wbRels xRels
	decode(t, f, "xl/_rels/workbook.xml.rels", &wbRels)
	targets := map[string]string{}
	for _, r := range wbRels.Rels {
		targets[r.ID] = r.Type + " " + r.Target
	}

	var wb xWorkbook
	decode(t, f, "xl/workbook.xml", &wb)
	if len(wb.Sheets) != 1 || wb.Sheets[0].Name != "Mitglieder" {
		t.Fatalf("sheets = %+v", wb.Sheets)
	}
	if got := targets[wb.Sheets[0].ID]; got != "http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet worksheets/sheet1.xml" {
		t.Errorf("sheet relationship = %q", got)
	}
	foundStyles := false
	for _, v := range targets {
		if v == "http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles styles.xml" {
			foundStyles = true
		}
	}
	if !foundStyles || len(targets) != 2 {
		t.Errorf("workbook relationships = %v", targets)
	}

	for name, b := range f.parts {
		for _, banned := range []string{"<f>", "<f ", "docProps", "sharedStrings"} {
			if bytes.Contains(b, []byte(banned)) {
				t.Errorf("%s contains %q", name, banned)
			}
		}
	}
}

func TestCellTypesAndStyles(t *testing.T) {
	s := Sheet{
		Name:   "Kasse",
		Header: []string{"Nr", "Name", "Betrag", "Datum", "Leer"},
		Rows: [][]Cell{
			{IntCell(42), TextCell("Anna"), AmountCell(123456), DateCell(mustDate(t, 2000, time.January, 1)), EmptyCell()},
			{IntCell(-7), TextCell(""), AmountCell(-5), DateCell(mustDate(t, 1900, time.March, 1)), DateCell(Date{})},
			{IntCell(0), TextCell("x"), AmountCell(0), DateCell(mustDate(t, 1900, time.February, 28))},
			{},
			{EmptyCell(), IntCell(1)},
		},
	}
	f := unpack(t, write(t, s))
	sh := sheetOf(t, f)
	st := stylesOf(t, f)

	if len(st.Fonts) != 2 || st.Fonts[0].B != nil || st.Fonts[1].B == nil {
		t.Fatalf("fonts = %+v, want normal and bold", st.Fonts)
	}
	if len(sh.Rows) != 6 {
		t.Fatalf("rows = %d, want 6", len(sh.Rows))
	}
	for i, r := range sh.Rows {
		if r.R != i+1 {
			t.Errorf("row %d has r=%d", i, r.R)
		}
	}

	// Header: bold inline strings with references A1..E1.
	for i, c := range sh.Rows[0].Cells {
		ref := string(rune('A'+i)) + "1"
		if c.R != ref {
			t.Errorf("header cell %d ref %q, want %q", i, c.R, ref)
		}
		if got := textOf(t, c); got != s.Header[i] {
			t.Errorf("header %d = %q", i, got)
		}
		if xf := style(t, st, c); st.Fonts[xf.FontID].B == nil || xf.QuotePrefix != "" {
			t.Errorf("header %d style %+v, want bold without quotePrefix", i, xf)
		}
	}

	type want struct {
		ref, v string
		numFmt int
	}
	numbers := []want{
		{"A2", "42", 1}, {"C2", "1234.56", 4}, {"D2", "36526", 14},
		{"A3", "-7", 1}, {"C3", "-0.05", 4}, {"D3", "61", 14},
		{"A4", "0", 1}, {"C4", "0.00", 4},
		{"B6", "1", 1},
	}
	cells := map[string]xCell{}
	for _, r := range sh.Rows {
		for _, c := range r.Cells {
			if c.F != nil {
				t.Errorf("cell %s has a formula", c.R)
			}
			cells[c.R] = c
		}
	}
	for _, w := range numbers {
		c, ok := cells[w.ref]
		if !ok {
			t.Errorf("cell %s missing", w.ref)
			continue
		}
		if c.T != "" || c.IS != nil || c.V == nil || *c.V != w.v {
			t.Errorf("cell %s = t %q v %v, want number %s", w.ref, c.T, c.V, w.v)
			continue
		}
		if xf := style(t, st, c); xf.NumFmtID != w.numFmt || st.Fonts[xf.FontID].B != nil {
			t.Errorf("cell %s style %+v, want numFmtId %d, normal font", w.ref, xf, w.numFmt)
		}
	}

	if got := textOf(t, cells["B2"]); got != "Anna" {
		t.Errorf("B2 = %q", got)
	}
	if xf := style(t, st, cells["B2"]); xf.NumFmtID != 0 || xf.QuotePrefix != "" || st.Fonts[xf.FontID].B != nil {
		t.Errorf("B2 style %+v", xf)
	}
	if got := textOf(t, cells["B3"]); got != "" {
		t.Errorf("B3 = %q, want empty text", got)
	}
	// A date before 1900-03-01 is ISO text.
	if got := textOf(t, cells["D4"]); got != "1900-02-28" {
		t.Errorf("D4 = %q, want 1900-02-28", got)
	}
	// Empty cells and the zero Date are not written.
	for _, ref := range []string{"E2", "E3", "A6"} {
		if _, ok := cells[ref]; ok {
			t.Errorf("empty cell %s was written", ref)
		}
	}
	if len(sh.Rows[4].Cells) != 0 {
		t.Errorf("empty row has cells: %+v", sh.Rows[4].Cells)
	}
}

func TestAmountText(t *testing.T) {
	cases := []struct {
		in   Cents
		want string
	}{
		{0, "0.00"},
		{1, "0.01"},
		{-1, "-0.01"},
		{99, "0.99"},
		{100, "1.00"},
		{-100, "-1.00"},
		{123456789, "1234567.89"},
		{9223372036854775807, "92233720368547758.07"},
		{-9223372036854775808, "-92233720368547758.08"},
	}
	for _, c := range cases {
		if got := amountText(c.in); got != c.want {
			t.Errorf("amountText(%d) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestDates(t *testing.T) {
	if _, err := NewDate(2026, time.February, 29); err == nil {
		t.Error("NewDate accepted 2026-02-29")
	}
	if _, err := NewDate(2026, time.Month(13), 1); err == nil {
		t.Error("NewDate accepted month 13")
	}
	if _, err := NewDate(0, time.January, 1); err == nil {
		t.Error("NewDate accepted year 0")
	}
	if _, err := NewDate(10000, time.January, 1); err == nil {
		t.Error("NewDate accepted year 10000")
	}
	if d := DateOf(time.Date(2026, time.December, 21, 23, 30, 0, 0, time.FixedZone("x", 5*3600))); d != mustDate(t, 2026, time.December, 21) {
		t.Errorf("DateOf ignored the calendar date: %+v", d)
	}
	// The zero time means "not known", like a nil date: an empty cell, not
	// 0001-01-01.
	if d := DateOf(time.Time{}); d != (Date{}) {
		t.Errorf("DateOf(zero time) = %+v, want the zero Date", d)
	}
	f := unpack(t, write(t, Sheet{Name: "D", Rows: [][]Cell{{DateCell(DateOf(time.Time{})), TextCell("x")}}}))
	if cells := sheetOf(t, f).Rows[0].Cells; len(cells) != 1 || cells[0].R != "B1" {
		t.Errorf("zero time written as %+v, want only B1", cells)
	}

	cases := []struct {
		d      Date
		serial string
		text   string
	}{
		{mustDate(t, 1900, time.March, 1), "61", ""},
		{mustDate(t, 1900, time.January, 1), "", "1900-01-01"},
		{mustDate(t, 1899, time.December, 31), "", "1899-12-31"},
		{mustDate(t, 1, time.January, 1), "", "0001-01-01"},
		{mustDate(t, 2000, time.January, 1), "36526", ""},
		{mustDate(t, 2024, time.February, 29), "45351", ""},
		{mustDate(t, 9999, time.December, 31), "2958465", ""},
	}
	for _, c := range cases {
		f := unpack(t, write(t, Sheet{Name: "D", Rows: [][]Cell{{DateCell(c.d)}}}))
		cell := sheetOf(t, f).Rows[0].Cells[0]
		if c.text != "" {
			if got := textOf(t, cell); got != c.text {
				t.Errorf("%+v: text %q, want %q", c.d, got, c.text)
			}
			continue
		}
		if cell.V == nil || *cell.V != c.serial {
			t.Errorf("%+v: cell %+v, want serial %s", c.d, cell, c.serial)
			continue
		}
		if xf := style(t, stylesOf(t, f), cell); xf.NumFmtID != 14 {
			t.Errorf("%+v: numFmtId %d, want 14", c.d, xf.NumFmtID)
		}
	}
}

// oneText writes one text cell and returns how the reader sees it, plus
// whether it carries the quotePrefix format.
func oneText(t *testing.T, s string) (string, bool) {
	t.Helper()
	f := unpack(t, write(t, Sheet{Name: "T", Rows: [][]Cell{{TextCell(s)}}}))
	c := sheetOf(t, f).Rows[0].Cells[0]
	xf := style(t, stylesOf(t, f), c)
	return readerText(textOf(t, c)), xf.QuotePrefix == "1"
}

func TestEscaping(t *testing.T) {
	cases := []struct{ in, want string }{
		{`& < > " '`, `& < > " '`},
		{"Müller, Jürgen ß ÄÖÜ", "Müller, Jürgen ß ÄÖÜ"},
		{"Fest 🎉 mit 👨‍👩‍👧", "Fest 🎉 mit 👨‍👩‍👧"},
		{"  leading and trailing  ", "  leading and trailing  "},
		{"line1\nline2\r\nline3\rend", "line1\nline2\r\nline3\rend"},
		{"a\tb", "a\tb"},
		{"bell\x07nul\x00esc\x1b", "bell\uFFFDnul\uFFFDesc\uFFFD"},
		{"bad\xff\xfeutf8", "bad\uFFFD\uFFFDutf8"},
		{"non-char \uFFFE \uFFFF", "non-char \uFFFD \uFFFD"},
		{"_x0041_", "_x0041_"},
		{"_x00e4_", "_x00e4_"},
		{"_X00E4_", "_X00E4_"},
		{"a_x0041_b_x00e4__x005F_", "a_x0041_b_x00e4__x005F_"},
		{"_x004_ _xGGGG_ _x0041", "_x004_ _xGGGG_ _x0041"},
		{"]]> <![CDATA[", "]]> <![CDATA["},
	}
	for _, c := range cases {
		got, _ := oneText(t, c.in)
		if got != c.want {
			t.Errorf("text %q: reader sees %q, want %q", c.in, got, c.want)
		}
	}

	// The literal _x0041_ is stored with an escaped underscore.
	f := unpack(t, write(t, Sheet{Name: "T", Rows: [][]Cell{{TextCell("_x0041_")}}}))
	if raw := textOf(t, sheetOf(t, f).Rows[0].Cells[0]); raw != "_x005F_x0041_" {
		t.Errorf("stored %q, want _x005F_x0041_", raw)
	}
}

func TestFormulaInjection(t *testing.T) {
	formulaLike := []string{
		"=HYPERLINK(\"http://x\",\"y\")",
		"+49 431",
		"-1",
		"@SUM(A1)",
		"＝1+1",
		"＋1",
		"－1",
		"＠SUM(A1)",
		"\t=1",
		"\tplain",
		"\rplain",
		"\nplain",
		"  =1",
		"\u00a0=1",
		"\u200b=1",
		"\u200e+1",
		"\ufeff=1",
		" \u200b \ufeff-1",
	}
	for _, s := range formulaLike {
		got, quoted := oneText(t, s)
		if got != s {
			t.Errorf("%q: value changed to %q", s, got)
		}
		if !quoted {
			t.Errorf("%q: missing quotePrefix", s)
		}
	}

	plain := []string{"Anna", "", " ", "a=b", "1+1", "x-y", "mail@example.org", "\u200b", "_x003D_1"}
	for _, s := range plain {
		got, quoted := oneText(t, s)
		if got != s {
			t.Errorf("%q: value changed to %q", s, got)
		}
		if quoted {
			t.Errorf("%q: unexpected quotePrefix", s)
		}
	}

	// A formula-like header stays bold and gets the quotePrefix.
	f := unpack(t, write(t, Sheet{Name: "T", Header: []string{"=1"}}))
	st := stylesOf(t, f)
	xf := style(t, st, sheetOf(t, f).Rows[0].Cells[0])
	if xf.QuotePrefix != "1" || st.Fonts[xf.FontID].B == nil {
		t.Errorf("formula-like header style %+v", xf)
	}

	// No sheet part contains a formula element, whatever the input.
	var rows [][]Cell
	for _, s := range formulaLike {
		rows = append(rows, []Cell{TextCell(s)})
	}
	f = unpack(t, write(t, Sheet{Name: "T", Rows: rows}))
	for _, r := range sheetOf(t, f).Rows {
		for _, c := range r.Cells {
			if c.F != nil {
				t.Errorf("cell %s has <f>", c.R)
			}
		}
	}
}

func TestQuotePrefixOnStoredText(t *testing.T) {
	// The check runs on the replaced text: an invalid byte before "=" becomes
	// U+FFFD, which is a visible character, so the text is not formula-like.
	if _, quoted := oneText(t, "\x00=1"); quoted {
		t.Error("U+FFFD before = got quotePrefix")
	}
}

func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

func TestTruncation(t *testing.T) {
	// Exactly at the limit: unchanged.
	exact := strings.Repeat("a", maxCellUnits)
	if got, _ := oneText(t, exact); got != exact {
		t.Errorf("text at the limit was changed (len %d)", len(got))
	}

	// Over the limit: cut to the limit, ending in "…".
	long := strings.Repeat("ä", maxCellUnits+10)
	got, _ := oneText(t, long)
	if n := utf16Len(got); n != maxCellUnits {
		t.Errorf("cut text has %d units, want %d", n, maxCellUnits)
	}
	if !strings.HasSuffix(got, "…") || got != strings.Repeat("ä", maxCellUnits-1)+"…" {
		t.Error("cut text does not end in … after the kept prefix")
	}

	// An emoji whose two code units straddle the cut is dropped whole.
	straddle := strings.Repeat("a", maxCellUnits-2) + "😀" + "tail"
	got, _ = oneText(t, straddle)
	if want := strings.Repeat("a", maxCellUnits-2) + "…"; got != want {
		t.Errorf("straddling emoji: got len %d units, ends %q", utf16Len(got), got[len(got)-8:])
	}
	if !utf8.ValidString(got) || strings.ContainsRune(got, utf8.RuneError) {
		t.Error("straddling emoji left a broken character")
	}

	// An emoji that fits is kept whole.
	fits := strings.Repeat("a", maxCellUnits-3) + "😀" + "tail"
	got, _ = oneText(t, fits)
	if want := strings.Repeat("a", maxCellUnits-3) + "😀" + "…"; got != want {
		t.Errorf("fitting emoji: got %d units", utf16Len(got))
	}

	// Invalid characters are replaced before the cut: each invalid byte is
	// one U+FFFD (one unit).
	bad := strings.Repeat("\xff", maxCellUnits+1)
	got, _ = oneText(t, bad)
	if want := strings.Repeat("\uFFFD", maxCellUnits-1) + "…"; got != want {
		t.Errorf("invalid bytes: got %d units", utf16Len(got))
	}

	// The cut is measured on the unescaped text: "&" counts as one unit and
	// _x0041_ as seven, even though they are stored longer.
	amp := strings.Repeat("&", maxCellUnits)
	if got, _ := oneText(t, amp); got != amp {
		t.Error("text of & at the limit was cut")
	}
	xs := strings.Repeat("_x0041_", maxCellUnits/7)
	if got, _ := oneText(t, xs); got != xs {
		t.Error("text of _x0041_ under the limit was cut")
	}
}

func TestSheetName(t *testing.T) {
	long := strings.Repeat("x", 40)
	cases := []struct{ in, want string }{
		{"Mitgliederliste", "Mitgliederliste"},
		{"a:b\\c/d?e*f[g]h", "a-b-c-d-e-f-g-h"},
		{"'Kasse'", "Kasse"},
		{"''", "Report"},
		{"", "Report"},
		{"History", "Report"},
		{"hIsToRy", "Report"},
		{"History 2026", "History 2026"},
		{long, long[:31]},
		{strings.Repeat("ä", 40), strings.Repeat("ä", 31)},
		{strings.Repeat("a", 30) + "😀", strings.Repeat("a", 30)},
		{strings.Repeat("a", 29) + "😀b", strings.Repeat("a", 29) + "😀"},
		// Apostrophe at the end after the cut is removed.
		{strings.Repeat("a", 30) + "'b", strings.Repeat("a", 30)},
		// A leading apostrophe is removed before the cut.
		{"'" + strings.Repeat("a", 31), strings.Repeat("a", 31)},
		{"Bell\x07 & <Co>", "Bell\uFFFD & <Co>"},
		{"_x0041_", "_x0041_"},
		// Tab and line breaks are allowed in XML but not in a sheet name.
		{"Kasse\tbericht\r\n2026", "Kasse-bericht--2026"},
	}
	for _, c := range cases {
		f := unpack(t, write(t, Sheet{Name: c.in}))
		var wb xWorkbook
		decode(t, f, "xl/workbook.xml", &wb)
		if got := readerText(wb.Sheets[0].Name); got != c.want {
			t.Errorf("sheet name %q = %q, want %q", c.in, got, c.want)
		}
		if n := utf16Len(readerText(wb.Sheets[0].Name)); n > 31 {
			t.Errorf("sheet name %q has %d units", c.in, n)
		}
	}
}

func TestColumnRefs(t *testing.T) {
	cases := map[int]string{1: "A", 26: "Z", 27: "AA", 52: "AZ", 53: "BA", 702: "ZZ", 703: "AAA", 16384: "XFD"}
	for n, want := range cases {
		if got := columnName(n); got != want {
			t.Errorf("columnName(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestLimits(t *testing.T) {
	// The widest allowed row works and ends in column XFD.
	wide := make([]Cell, maxColumns)
	for i := range wide {
		wide[i] = IntCell(int64(i))
	}
	f := unpack(t, write(t, Sheet{Name: "W", Rows: [][]Cell{wide}}))
	cells := sheetOf(t, f).Rows[0].Cells
	if last := cells[len(cells)-1].R; last != "XFD1" {
		t.Errorf("last cell %q, want XFD1", last)
	}

	tooWide := make([]Cell, maxColumns+1)
	tooWideHeader := make([]string, maxColumns+1)
	tooManyRows := make([][]Cell, maxRows)
	cases := map[string]Sheet{
		"row too wide":    {Name: "W", Rows: [][]Cell{tooWide}},
		"header too wide": {Name: "W", Header: tooWideHeader},
		"too many rows":   {Name: "R", Header: []string{"h"}, Rows: tooManyRows},
	}
	for name, s := range cases {
		var buf bytes.Buffer
		err := Write(&buf, s)
		if !errors.Is(err, ErrTooLarge) {
			t.Errorf("%s: err = %v, want ErrTooLarge", name, err)
		}
		if buf.Len() != 0 {
			t.Errorf("%s: wrote %d bytes before the error", name, buf.Len())
		}
	}
}

func TestDeterministic(t *testing.T) {
	s := Sheet{
		Name:   "Inventar",
		Header: []string{"Nr", "Gegenstand", "Wert", "Gekauft"},
		Rows: [][]Cell{
			{IntCell(1), TextCell("Zelt"), AmountCell(19999), DateCell(mustDate(t, 2021, time.May, 3))},
			{IntCell(2), TextCell("=Fahne"), AmountCell(-1), EmptyCell()},
		},
	}
	a := write(t, s)
	b := write(t, s)
	if !bytes.Equal(a, b) {
		t.Fatal("same input gave different bytes")
	}
	zr, err := zip.NewReader(bytes.NewReader(a), int64(len(a)))
	if err != nil {
		t.Fatal(err)
	}
	for _, zf := range zr.File {
		if !zf.Modified.Equal(fixedTime) {
			t.Errorf("%s: modified %v, want %v", zf.Name, zf.Modified, fixedTime)
		}
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestWriteError(t *testing.T) {
	if err := Write(failWriter{}, Sheet{Name: "x", Header: []string{"a"}}); err == nil {
		t.Error("Write did not report the writer's error")
	}
}
