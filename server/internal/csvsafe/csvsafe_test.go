package csvsafe

import "testing"

func TestCell(t *testing.T) {
	for in, want := range map[string]string{
		// Empty and ordinary text stay as they are.
		"":        "",
		"Pia":     "Pia",
		" Pia":    " Pia",
		"   ":     "   ",
		"a=1":     "a=1",
		"Jugend":  "Jugend",
		"present": "present",
		"Müller":  "Müller",
		"42":      "42",
		// Every formula character at the start.
		"=SUM(A1)": "'=SUM(A1)",
		"=1+1":     "'=1+1",
		"+49 431":  "'+49 431",
		"-1":       "'-1",
		"-5":       "'-5",
		"@cmd":     "'@cmd",
		// ASCII whitespace before a formula character.
		" =HYPERLINK(\"x\")": "' =HYPERLINK(\"x\")",
		"  \t+1":             "'  \t+1",
		" - Pia":             "' - Pia",
		"  -2+3":             "'  -2+3",
		"\v=1":               "'\v=1",
		"\f@x":               "'\f@x",
		// Unicode whitespace before a formula character.
		"\u00a0=1+1":   "'\u00a0=1+1",
		"\u3000=1+1":   "'\u3000=1+1",
		"\u2003@x":     "'\u2003@x",
		"\u0085+1":     "'\u0085+1",
		"\u00a0Pia":    "\u00a0Pia",
		"\u3000Jugend": "\u3000Jugend",
		// A leading tab, CR or LF is neutralised on its own.
		"\tPia":          "'\tPia",
		"\rPia":          "'\rPia",
		"\nPia":          "'\nPia",
		"\n@x":           "'\n@x",
		" =HYPERLINK(1)": "' =HYPERLINK(1)",
		"=1":             "'=1",
		"\n=1+1":         "'\n=1+1",
		"\t@SUM(A1)":     "'\t@SUM(A1)",
		"\r+1":           "'\r+1",
	} {
		if got := Cell(in); got != want {
			t.Errorf("Cell(%q) = %q, want %q", in, got, want)
		}
	}
}
