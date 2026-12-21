// Package csvsafe neutralises spreadsheet formulas in CSV exports. Every cell
// that holds member data or synced data goes through Cell before it is written.
package csvsafe

import (
	"strings"
	"unicode"
)

// Cell keeps spreadsheet programs from running a cell as a formula. A cell
// gets a leading apostrophe when it starts with a tab or line break, or when
// its first character after leading whitespace (any Unicode space) starts a
// formula: spreadsheet programs skip that whitespace before they look for
// "=", "+", "-" or "@". Numbers such as "-5" are neutralised too.
func Cell(s string) string {
	if s == "" {
		return s
	}
	if strings.ContainsRune("\t\r\n", rune(s[0])) {
		return "'" + s
	}
	if t := strings.TrimLeftFunc(s, unicode.IsSpace); t != "" && strings.ContainsRune("=+-@", rune(t[0])) {
		return "'" + s
	}
	return s
}
