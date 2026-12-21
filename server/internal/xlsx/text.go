package xlsx

import (
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	// maxCellUnits is Excel's limit for the text of one cell, in UTF-16 code
	// units.
	maxCellUnits = 32767
	// maxSheetNameUnits is Excel's limit for a sheet name, in UTF-16 code units.
	maxSheetNameUnits = 31
	// fallbackSheetName replaces a sheet name that is empty after sanitising
	// or reserved by Excel.
	fallbackSheetName = "Report"
)

// replaceInvalid replaces invalid UTF-8 and every character XML 1.0 does not
// allow (control characters other than tab, line feed and carriage return,
// U+FFFE, U+FFFF) with U+FFFD.
func replaceInvalid(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size <= 1 || !xmlAllowed(r) {
			r = utf8.RuneError
		}
		b.WriteRune(r)
		i += size
	}
	return b.String()
}

func xmlAllowed(r rune) bool {
	switch {
	case r == '\t' || r == '\n' || r == '\r':
		return true
	case r >= 0x20 && r <= 0xD7FF:
		return true
	case r >= 0xE000 && r <= 0xFFFD:
		return true
	case r >= 0x10000 && r <= unicode.MaxRune:
		return true
	}
	return false
}

// truncate cuts s to at most limit UTF-16 code units, at whole characters.
// A cut text ends in ellipsis, which counts within the limit; an empty
// ellipsis cuts without a mark.
func truncate(s string, limit int, ellipsis string) string {
	units := 0
	for _, r := range s {
		units += utf16.RuneLen(r)
	}
	if units <= limit {
		return s
	}
	room := limit
	for _, r := range ellipsis {
		room -= utf16.RuneLen(r)
	}
	used := 0
	end := 0
	for i, r := range s {
		n := utf16.RuneLen(r)
		if used+n > room {
			break
		}
		used += n
		end = i + utf8.RuneLen(r)
	}
	return s[:end] + ellipsis
}

// escapeUnderscore writes the underscore of every literal _xHHHH_ (x in any
// case, hex digits in any case) as _x005F_, so that a spreadsheet program
// shows the text as it is instead of decoding the escape.
func escapeUnderscore(s string) string {
	if !strings.Contains(s, "_") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '_' && looksEscaped(s[i:]) {
			b.WriteString("_x005F_")
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// looksEscaped reports whether s starts with _xHHHH_.
func looksEscaped(s string) bool {
	if len(s) < 7 || s[0] != '_' || (s[1] != 'x' && s[1] != 'X') || s[6] != '_' {
		return false
	}
	for i := 2; i < 6; i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

// cellText prepares a text value as ADR 0008 section 3 requires: replace
// invalid characters, then cut to Excel's cell limit. The result is the text
// the reader will show; escaping for the file comes after.
func cellText(s string) string {
	return truncate(replaceInvalid(s), maxCellUnits, "…")
}

// formulaLike reports whether a spreadsheet program could read the text as a
// formula when a user edits the cell (ADR 0008 section 4): it starts with
// tab, carriage return or line feed, or its first character after whitespace
// and format characters (category Cf, which includes U+FEFF) is =, +, - or @
// or their full-width forms.
func formulaLike(s string) bool {
	if s == "" {
		return false
	}
	switch s[0] {
	case '\t', '\r', '\n':
		return true
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		switch r {
		case '=', '+', '-', '@', '\uFF1D', '\uFF0B', '\uFF0D', '\uFF20':
			return true
		}
		return false
	}
	return false
}

// sheetName sanitises a sheet name: invalid characters replaced, the
// characters Excel forbids in sheet names and tab, line feed and carriage
// return replaced by "-", apostrophes at
// the start and end removed, cut to 31 UTF-16 code units, apostrophes at the
// end removed again, and "Report" if nothing is left or the name is
// Excel's reserved "History".
func sheetName(s string) string {
	s = replaceInvalid(s)
	s = strings.Map(func(r rune) rune {
		switch r {
		case ':', '\\', '/', '?', '*', '[', ']', '\t', '\n', '\r':
			return '-'
		}
		return r
	}, s)
	s = strings.Trim(s, "'")
	s = truncate(s, maxSheetNameUnits, "")
	s = strings.TrimRight(s, "'")
	if s == "" || strings.EqualFold(s, "History") {
		return fallbackSheetName
	}
	return s
}
