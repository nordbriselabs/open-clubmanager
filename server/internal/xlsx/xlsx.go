// Package xlsx writes simple spreadsheets as XLSX (Office Open XML
// SpreadsheetML, Transitional) with the Go standard library only, as decided
// in ADR 0008: one worksheet, an optional bold header row and rows of typed
// cells (text, integer, amount, date). Text is always an inline string and
// the writer has no way to emit a formula; text that a spreadsheet program
// could turn into a formula on editing gets the quotePrefix format. The file
// carries no document properties and the same input gives the same bytes.
// The package only writes; it never reads XLSX.
package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"
)

const (
	// maxRows and maxColumns are Excel's sheet limits.
	maxRows    = 1048576
	maxColumns = 16384
)

// ErrTooLarge is returned when a sheet has more rows or columns than Excel
// allows. Nothing is written in that case.
var ErrTooLarge = errors.New("xlsx: sheet exceeds 1048576 rows or 16384 columns")

// fixedTime is the modification time of every ZIP entry, so the output does
// not depend on the clock.
var fixedTime = time.Date(1980, time.January, 1, 0, 0, 0, 0, time.UTC)

// Cents is an amount of money in cents.
type Cents int64

// Date is a calendar date without time and time zone. The zero Date means
// "not known" and is written as an empty cell.
type Date struct {
	year  int
	month time.Month
	day   int
}

// NewDate returns the date year-month-day. It fails for a date that does not
// exist and for years outside 1..9999.
func NewDate(year int, month time.Month, day int) (Date, error) {
	if year < 1 || year > 9999 {
		return Date{}, fmt.Errorf("xlsx: year %d out of range", year)
	}
	t := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	if t.Year() != year || t.Month() != month || t.Day() != day {
		return Date{}, fmt.Errorf("xlsx: invalid date %04d-%02d-%02d", year, int(month), day)
	}
	return Date{year: year, month: month, day: day}, nil
}

// DateOf returns the calendar date of t in t's own location. The zero time
// gives the zero Date, so an unknown date stays an empty cell.
func DateOf(t time.Time) Date {
	if t.IsZero() {
		return Date{}
	}
	y, m, d := t.Date()
	return Date{year: y, month: m, day: d}
}

func (d Date) isZero() bool { return d == Date{} }

func (d Date) iso() string {
	return fmt.Sprintf("%04d-%02d-%02d", d.year, int(d.month), d.day)
}

// excelEpoch is day 0 of the 1900 date system as Excel counts it after
// 1900-02-28 (Excel's fictitious 1900-02-29 shifts earlier serials).
var (
	excelEpoch = time.Date(1899, time.December, 30, 0, 0, 0, 0, time.UTC)
	firstExact = time.Date(1900, time.March, 1, 0, 0, 0, 0, time.UTC)
)

// serial returns the 1900-system serial number of d, or false for a date
// before 1900-03-01, which Excel cannot represent correctly.
func (d Date) serial() (int64, bool) {
	t := time.Date(d.year, d.month, d.day, 0, 0, 0, 0, time.UTC)
	if t.Before(firstExact) || d.year > 9999 {
		return 0, false
	}
	// Unix seconds, not t.Sub: a time.Duration saturates after about 292 years.
	return (t.Unix() - excelEpoch.Unix()) / 86400, true
}

type cellKind uint8

const (
	kindEmpty cellKind = iota
	kindText
	kindInt
	kindAmount
	kindDate
)

// Cell is one typed cell. Build it with TextCell, IntCell, AmountCell,
// DateCell or EmptyCell; the zero Cell is empty. Only TextCell takes a
// string, so text can never become a number, a date or a formula.
type Cell struct {
	kind cellKind
	text string
	num  int64
	date Date
}

// TextCell is a text cell, written as an inline string.
func TextCell(s string) Cell { return Cell{kind: kindText, text: s} }

// IntCell is an integer cell with number format "0".
func IntCell(n int64) Cell { return Cell{kind: kindInt, num: n} }

// AmountCell is an amount cell with number format "#,##0.00".
func AmountCell(c Cents) Cell { return Cell{kind: kindAmount, num: int64(c)} }

// DateCell is a date cell shown as the reader's short date. A date before
// 1900-03-01 is written as ISO text; the zero Date is an empty cell.
func DateCell(d Date) Cell { return Cell{kind: kindDate, date: d} }

// EmptyCell is a cell without a value; nothing is written for it.
func EmptyCell() Cell { return Cell{} }

// Sheet is the content of one worksheet.
type Sheet struct {
	// Name is the sheet name; it is sanitised as ADR 0008 requires.
	Name string
	// Header is written as a bold first row; no row when empty.
	Header []string
	// Rows follow the header.
	Rows [][]Cell
}

// Cell formats (indexes into cellXfs in styles.xml).
const (
	styleText = iota
	styleHeader
	styleTextQuoted
	styleHeaderQuoted
	styleInt
	styleAmount
	styleDate
)

// Write writes s as an XLSX file to w. It returns ErrTooLarge, without
// writing anything, when s exceeds Excel's row or column limit.
func Write(w io.Writer, s Sheet) error {
	rows := len(s.Rows)
	if len(s.Header) > 0 {
		rows++
	}
	if rows > maxRows || len(s.Header) > maxColumns {
		return ErrTooLarge
	}
	for _, r := range s.Rows {
		if len(r) > maxColumns {
			return ErrTooLarge
		}
	}

	zw := zip.NewWriter(w)
	parts := []struct {
		name string
		body []byte
	}{
		{"[Content_Types].xml", []byte(contentTypesXML)},
		{"_rels/.rels", []byte(rootRelsXML)},
		{"xl/workbook.xml", workbookXML(s.Name)},
		{"xl/_rels/workbook.xml.rels", []byte(workbookRelsXML)},
		{"xl/worksheets/sheet1.xml", sheetXML(s)},
		{"xl/styles.xml", []byte(stylesXML)},
	}
	for _, p := range parts {
		fw, err := zw.CreateHeader(&zip.FileHeader{Name: p.name, Method: zip.Deflate, Modified: fixedTime})
		if err != nil {
			return err
		}
		if _, err := fw.Write(p.body); err != nil {
			return err
		}
	}
	return zw.Close()
}

const xmlHeader = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"

const contentTypesXML = xmlHeader +
	`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
	`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
	`<Default Extension="xml" ContentType="application/xml"/>` +
	`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
	`<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>` +
	`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>` +
	`</Types>`

const rootRelsXML = xmlHeader +
	`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
	`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>` +
	`</Relationships>`

const workbookRelsXML = xmlHeader +
	`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
	`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>` +
	`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
	`</Relationships>`

// stylesXML holds two fonts (normal, bold) and the cell formats listed in
// the style constants above. Number formats 1 ("0"), 4 ("#,##0.00") and 14
// (short date) are built in and need no definition.
const stylesXML = xmlHeader +
	`<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
	`<fonts count="2">` +
	`<font><sz val="11"/><name val="Calibri"/><family val="2"/></font>` +
	`<font><b/><sz val="11"/><name val="Calibri"/><family val="2"/></font>` +
	`</fonts>` +
	`<fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills>` +
	`<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>` +
	`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` +
	`<cellXfs count="7">` +
	`<xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>` +
	`<xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1"/>` +
	`<xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0" quotePrefix="1"/>` +
	`<xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" quotePrefix="1" applyFont="1"/>` +
	`<xf numFmtId="1" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>` +
	`<xf numFmtId="4" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>` +
	`<xf numFmtId="14" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>` +
	`</cellXfs>` +
	`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles>` +
	`</styleSheet>`

const mainNS = `xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"`

func workbookXML(name string) []byte {
	var b bytes.Buffer
	b.WriteString(xmlHeader)
	b.WriteString(`<workbook ` + mainNS + ` xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">`)
	b.WriteString(`<sheets><sheet name="`)
	escape(&b, escapeUnderscore(sheetName(name)))
	b.WriteString(`" sheetId="1" r:id="rId1"/></sheets></workbook>`)
	return b.Bytes()
}

func sheetXML(s Sheet) []byte {
	var b bytes.Buffer
	b.WriteString(xmlHeader)
	b.WriteString(`<worksheet ` + mainNS + `><sheetData>`)
	row := 0
	if len(s.Header) > 0 {
		row++
		writeRowStart(&b, row)
		for i, h := range s.Header {
			writeText(&b, i+1, row, h, true)
		}
		b.WriteString(`</row>`)
	}
	for _, r := range s.Rows {
		row++
		writeRowStart(&b, row)
		for i, c := range r {
			writeCell(&b, i+1, row, c)
		}
		b.WriteString(`</row>`)
	}
	b.WriteString(`</sheetData></worksheet>`)
	return b.Bytes()
}

func writeRowStart(b *bytes.Buffer, row int) {
	b.WriteString(`<row r="`)
	b.WriteString(strconv.Itoa(row))
	b.WriteString(`">`)
}

func writeCell(b *bytes.Buffer, col, row int, c Cell) {
	switch c.kind {
	case kindText:
		writeText(b, col, row, c.text, false)
	case kindInt:
		writeNumber(b, col, row, styleInt, strconv.FormatInt(c.num, 10))
	case kindAmount:
		writeNumber(b, col, row, styleAmount, amountText(Cents(c.num)))
	case kindDate:
		if c.date.isZero() {
			return
		}
		if n, ok := c.date.serial(); ok {
			writeNumber(b, col, row, styleDate, strconv.FormatInt(n, 10))
			return
		}
		writeText(b, col, row, c.date.iso(), false)
	}
}

func writeRef(b *bytes.Buffer, col, row int) {
	b.WriteString(`<c r="`)
	b.WriteString(columnName(col))
	b.WriteString(strconv.Itoa(row))
	b.WriteString(`"`)
}

func writeNumber(b *bytes.Buffer, col, row, style int, v string) {
	writeRef(b, col, row)
	b.WriteString(` s="`)
	b.WriteString(strconv.Itoa(style))
	b.WriteString(`"><v>`)
	b.WriteString(v)
	b.WriteString(`</v></c>`)
}

func writeText(b *bytes.Buffer, col, row int, s string, header bool) {
	s = cellText(s)
	style := styleText
	if header {
		style = styleHeader
	}
	if formulaLike(s) {
		style += styleTextQuoted - styleText
	}
	writeRef(b, col, row)
	if style != styleText {
		b.WriteString(` s="`)
		b.WriteString(strconv.Itoa(style))
		b.WriteString(`"`)
	}
	b.WriteString(` t="inlineStr"><is><t xml:space="preserve">`)
	escape(b, escapeUnderscore(s))
	b.WriteString(`</t></is></c>`)
}

// escape writes s XML-escaped. s holds only characters XML allows (see
// replaceInvalid), so xml.EscapeText cannot fail on a bytes.Buffer.
func escape(b *bytes.Buffer, s string) {
	_ = xml.EscapeText(b, []byte(s))
}

// columnName returns the letters of a 1-based column number (1 = A).
func columnName(n int) string {
	var buf [4]byte
	i := len(buf)
	for n > 0 {
		n--
		i--
		buf[i] = byte('A' + n%26)
		n /= 26
	}
	return string(buf[i:])
}

// amountText formats cents as a decimal number with two places, using
// integer arithmetic only.
func amountText(c Cents) string {
	neg := c < 0
	u := uint64(c)
	if neg {
		u = -u
	}
	frac := u % 100
	s := strconv.FormatUint(u/100, 10) + "." + string([]byte{byte('0' + frac/10), byte('0' + frac%10)})
	if neg {
		return "-" + s
	}
	return s
}
