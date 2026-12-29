package db

import (
	"os"
	"path/filepath"
	"testing"
)

// Journals that SQLite wrote itself are in handlers/foreign_journal_test.go.
func TestJournalEmptiesDatabase(t *testing.T) {
	const rest = "\x00\x00\x00\x01nonc" // records and nonce, bytes 8 to 15
	const zeros = "\x00\x00\x00\x00\x00\x00\x00\x00"
	for name, tc := range map[string]struct {
		journal string
		want    bool
	}{
		"0 pages before":              {rollbackJournalMagic + rest + "\x00\x00\x00\x00", true},
		"0 pages before, and records": {rollbackJournalMagic + rest + "\x00\x00\x00\x00 and more", true},
		"1 page before":               {rollbackJournalMagic + rest + "\x00\x00\x00\x01", false},
		"2^24 pages before":           {rollbackJournalMagic + rest + "\x01\x00\x00\x00", false},
		"not flushed":                 {zeros + rest + "\x00\x00\x00\x00", false},
		"cut off in the header":       {rollbackJournalMagic + rest + "\x00\x00\x00", false},
		"empty":                       {"", false},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "club.db-journal")
			if err := os.WriteFile(path, []byte(tc.journal), 0o600); err != nil {
				t.Fatal(err)
			}
			if got, err := JournalEmptiesDatabase(path); err != nil || got != tc.want {
				t.Errorf("got %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

func TestJournalEmptiesDatabaseCannotBeRead(t *testing.T) {
	dir := t.TempDir()
	// Reading a folder fails for every user, also for root.
	for name, path := range map[string]string{"folder": dir, "missing": filepath.Join(dir, "club.db-journal")} {
		if got, err := JournalEmptiesDatabase(path); err == nil || got {
			t.Errorf("%s: got %v, %v; want an error", name, got, err)
		}
	}
}
