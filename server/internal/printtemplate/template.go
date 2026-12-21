// Package printtemplate holds the checks of the print template for report
// PDFs (ADR 0007): the text fields, the accent colour and the font, and the
// strict handling of the uploaded logo. The same checks run when the API
// writes a value and when a stored value is used, because the database may
// come from a restored backup made by someone else.
package printtemplate

import (
	"errors"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Limits of the text fields, in characters (ADR 0007 section 2).
const (
	MaxClubNameLen = 120
	MaxFooterLen   = 200
)

// Fonts are the two built-in PDF standard font families a template may use.
const (
	FontHelvetica = "helvetica"
	FontTimes     = "times"
)

// Template is the print template as the API reads and writes it. An empty
// AccentColor means no accent colour.
type Template struct {
	ClubName    string
	AccentColor string
	Font        string
	Footer      string
	PageNumbers bool
}

// Default is the template of a database without a row: plain reports as
// before the template existed.
func Default(clubName string) Template {
	return Template{ClubName: clubName, Font: FontHelvetica}
}

// Field errors name the field and the problem; the API turns them into
// VALIDATION_FAILED answers.
var (
	ErrTooLong      = errors.New("too long")
	ErrNotOneLine   = errors.New("not a single line")
	ErrInvalidColor = errors.New("invalid colour")
	ErrInvalidFont  = errors.New("invalid font")
)

// FieldError is a problem with one field of a template.
type FieldError struct {
	Field string
	Err   error
	Limit int
}

func (e *FieldError) Error() string { return e.Field + ": " + e.Err.Error() }

// CheckText checks a single-line text field and returns it trimmed.
func CheckText(value string, limit int) (string, error) {
	value = strings.TrimSpace(value)
	if !utf8.ValidString(value) || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return "", ErrNotOneLine
	}
	if utf8.RuneCountInString(value) > limit {
		return "", ErrTooLong
	}
	return value, nil
}

// CheckAccentColor checks a colour of the form #rrggbb and returns it in
// lower case. An empty value means no accent colour.
func CheckAccentColor(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if len(value) != 7 || value[0] != '#' {
		return "", ErrInvalidColor
	}
	for _, c := range value[1:] {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return "", ErrInvalidColor
		}
	}
	return strings.ToLower(value), nil
}

// AccentRGB returns the three channels of a colour that passes
// CheckAccentColor. ok is false for no colour or an invalid one, so only
// these numbers, never the stored text, reach a PDF.
func AccentRGB(value string) (r, g, b uint8, ok bool) {
	v, err := CheckAccentColor(value)
	if err != nil || v == "" {
		return 0, 0, 0, false
	}
	n, err := strconv.ParseUint(v[1:], 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}
	return uint8(n >> 16), uint8(n >> 8), uint8(n), true
}

// CheckFont accepts only the two standard font families, exactly as stored.
func CheckFont(value string) (string, error) {
	if value != FontHelvetica && value != FontTimes {
		return "", ErrInvalidFont
	}
	return value, nil
}

// Normalize checks every field of t and returns it as it is stored, or the
// problems of all invalid fields.
func Normalize(t Template) (Template, []FieldError) {
	var problems []FieldError
	var err error
	if t.ClubName, err = CheckText(t.ClubName, MaxClubNameLen); err != nil {
		problems = append(problems, FieldError{Field: "clubName", Err: err, Limit: MaxClubNameLen})
	}
	if t.Footer, err = CheckText(t.Footer, MaxFooterLen); err != nil {
		problems = append(problems, FieldError{Field: "footer", Err: err, Limit: MaxFooterLen})
	}
	if t.AccentColor, err = CheckAccentColor(t.AccentColor); err != nil {
		problems = append(problems, FieldError{Field: "accentColor", Err: err})
	}
	if t.Font, err = CheckFont(t.Font); err != nil {
		problems = append(problems, FieldError{Field: "font", Err: err})
	}
	return t, problems
}
