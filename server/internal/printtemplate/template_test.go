package printtemplate

import (
	"errors"
	"strings"
	"testing"
)

func TestNormalizeAcceptsAndTrims(t *testing.T) {
	got, problems := Normalize(Template{
		ClubName:    "  TV Musterstadt e.V. ",
		AccentColor: "#1A2b3C",
		Font:        FontTimes,
		Footer:      " Vereinsregister VR 1234 ",
		PageNumbers: true,
	})
	if problems != nil {
		t.Fatalf("problems: %v", problems)
	}
	want := Template{ClubName: "TV Musterstadt e.V.", AccentColor: "#1a2b3c", Font: FontTimes, Footer: "Vereinsregister VR 1234", PageNumbers: true}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if _, problems := Normalize(Default("")); problems != nil {
		t.Fatalf("default template refused: %v", problems)
	}
	if _, problems := Normalize(Template{ClubName: strings.Repeat("ä", MaxClubNameLen), Footer: strings.Repeat("ß", MaxFooterLen), Font: FontHelvetica}); problems != nil {
		t.Fatalf("texts at the limit refused: %v", problems)
	}
}

func TestNormalizeRefusesBadValues(t *testing.T) {
	cases := map[string]struct {
		tpl   Template
		field string
		err   error
	}{
		"name too long":     {Template{ClubName: strings.Repeat("x", MaxClubNameLen+1), Font: FontHelvetica}, "clubName", ErrTooLong},
		"name two lines":    {Template{ClubName: "a\nb", Font: FontHelvetica}, "clubName", ErrNotOneLine},
		"name bad utf8":     {Template{ClubName: "a\xffb", Font: FontHelvetica}, "clubName", ErrNotOneLine},
		"footer too long":   {Template{Footer: strings.Repeat("x", MaxFooterLen+1), Font: FontHelvetica}, "footer", ErrTooLong},
		"footer control":    {Template{Footer: "a\x00b", Font: FontHelvetica}, "footer", ErrNotOneLine},
		"color no hash":     {Template{AccentColor: "112233", Font: FontHelvetica}, "accentColor", ErrInvalidColor},
		"color short":       {Template{AccentColor: "#123", Font: FontHelvetica}, "accentColor", ErrInvalidColor},
		"color not hex":     {Template{AccentColor: "#12345g", Font: FontHelvetica}, "accentColor", ErrInvalidColor},
		"color injection":   {Template{AccentColor: "#1) Tj", Font: FontHelvetica}, "accentColor", ErrInvalidColor},
		"font other":        {Template{Font: "Courier"}, "font", ErrInvalidFont},
		"font upper case":   {Template{Font: "Helvetica"}, "font", ErrInvalidFont},
		"font empty":        {Template{}, "font", ErrInvalidFont},
		"font with padding": {Template{Font: " times"}, "font", ErrInvalidFont},
	}
	for name, tc := range cases {
		_, problems := Normalize(tc.tpl)
		if len(problems) != 1 || problems[0].Field != tc.field || !errors.Is(problems[0].Err, tc.err) {
			t.Errorf("%s: problems = %v", name, problems)
		}
	}
}

func TestAccentRGB(t *testing.T) {
	if r, g, b, ok := AccentRGB("#1A2b3C"); !ok || r != 0x1a || g != 0x2b || b != 0x3c {
		t.Errorf("got %d %d %d %v", r, g, b, ok)
	}
	if r, g, b, ok := AccentRGB("#ffffff"); !ok || r != 255 || g != 255 || b != 255 {
		t.Errorf("white: got %d %d %d %v", r, g, b, ok)
	}
	for _, bad := range []string{"", "red", "#12345", "#1234567", "#12345g", "123456", "#-12345"} {
		if _, _, _, ok := AccentRGB(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}
