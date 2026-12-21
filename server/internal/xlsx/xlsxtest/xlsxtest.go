// Package xlsxtest reads back the files that package xlsx writes, for tests
// of the reports only. It understands exactly the subset xlsx produces (one
// sheet, inline strings, the fixed cell formats) and is never used by the
// app, which does not read XLSX (ADR 0008 section 7).
package xlsxtest

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// Style indexes of package xlsx (cellXfs in styles.xml).
const (
	styleInt    = "4"
	styleAmount = "5"
	styleDate   = "6"
)

// Book is a read-back file: the sheet name and the rows. Each cell is
// written as "<type>:<value>": "s:" text, "i:" integer, "a:" amount with two
// decimal places, "d:" date as YYYY-MM-DD; an empty cell is "". Rows are
// filled up to their last written cell.
type Book struct {
	Sheet string
	Rows  [][]string
}

type cell struct {
	R  string  `xml:"r,attr"`
	T  string  `xml:"t,attr"`
	S  string  `xml:"s,attr"`
	V  *string `xml:"v"`
	F  *string `xml:"f"`
	IS *struct {
		T string `xml:"t"`
	} `xml:"is"`
}

type sheet struct {
	Rows []struct {
		Cells []cell `xml:"c"`
	} `xml:"sheetData>row"`
}

type workbook struct {
	Sheets []struct {
		Name string `xml:"name,attr"`
	} `xml:"sheets>sheet"`
}

var excelEpoch = time.Date(1899, time.December, 30, 0, 0, 0, 0, time.UTC)

// Read parses data. It fails on anything the reports must never contain,
// such as a formula.
func Read(data []byte) (Book, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return Book{}, err
	}
	parts := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			return Book{}, err
		}
		b, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			return Book{}, err
		}
		parts[f.Name] = b
	}
	var wb workbook
	if err := xml.Unmarshal(parts["xl/workbook.xml"], &wb); err != nil {
		return Book{}, fmt.Errorf("workbook: %w", err)
	}
	if len(wb.Sheets) != 1 {
		return Book{}, fmt.Errorf("%d sheets, want 1", len(wb.Sheets))
	}
	var sh sheet
	if err := xml.Unmarshal(parts["xl/worksheets/sheet1.xml"], &sh); err != nil {
		return Book{}, fmt.Errorf("sheet: %w", err)
	}
	book := Book{Sheet: unescape(wb.Sheets[0].Name), Rows: [][]string{}}
	for _, r := range sh.Rows {
		row := []string{}
		for _, c := range r.Cells {
			if c.F != nil {
				return Book{}, fmt.Errorf("%s: formula", c.R)
			}
			col := column(c.R)
			for len(row) < col {
				row = append(row, "")
			}
			v, err := value(c)
			if err != nil {
				return Book{}, fmt.Errorf("%s: %w", c.R, err)
			}
			row[col-1] = v
		}
		book.Rows = append(book.Rows, row)
	}
	return book, nil
}

func value(c cell) (string, error) {
	if c.T == "inlineStr" {
		if c.IS == nil {
			return "", fmt.Errorf("inline string without text")
		}
		return "s:" + unescape(c.IS.T), nil
	}
	if c.V == nil {
		return "", fmt.Errorf("number without value")
	}
	switch c.S {
	case styleInt:
		return "i:" + *c.V, nil
	case styleAmount:
		return "a:" + *c.V, nil
	case styleDate:
		n, err := strconv.Atoi(*c.V)
		if err != nil {
			return "", err
		}
		return "d:" + excelEpoch.AddDate(0, 0, n).Format("2006-01-02"), nil
	}
	return "", fmt.Errorf("unknown style %q", c.S)
}

// column returns the 1-based column of a cell reference such as "B7".
func column(ref string) int {
	n := 0
	for _, r := range ref {
		if r < 'A' || r > 'Z' {
			break
		}
		n = n*26 + int(r-'A'+1)
	}
	return n
}

// unescape undoes the _x005F_ escape of package xlsx, the only one it writes.
func unescape(s string) string { return strings.ReplaceAll(s, "_x005F_", "_") }
