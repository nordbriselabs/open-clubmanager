package handlers

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Tests of a -journal that SQLite wrote while it created a database in an empty
// file, and that ends up next to the previous database (#693). It says that the
// database had no pages before, so rolling it back empties whatever is there.

// hotJournalMagic starts a -journal that SQLite rolls back. Until the journal is
// flushed, zeros are there instead
// (https://www.sqlite.org/fileformat.html, "The Rollback Journal").
const hotJournalMagic = "\xd9\xd5\x05\xf9\x20\xa1\x63\xd7"

// journalOfEmptyFile returns the -journal SQLite writes while it creates a
// database in an empty file, as a crash would leave it.
//
// SQLite flushes the journal before it writes the first page. A small cache
// makes it do so in the middle of the transaction, where the test can read the
// file. If the app crashed right after the flush, the database file would still
// be empty. Without flushed, the journal is read before that.
func journalOfEmptyFile(t *testing.T, flushed bool) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "empty.db")
	writeFiles(t, map[string]string{path: ""})
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	if flushed {
		execAll(t, conn, `PRAGMA cache_size=1`)
	}
	execAll(t, conn, `BEGIN`, `CREATE TABLE t (x)`)
	if flushed {
		execAll(t, conn, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 200)
			INSERT INTO t SELECT randomblob(2000) FROM n`)
	}
	journal := string(readFile(t, path+"-journal"))
	if strings.HasPrefix(journal, hotJournalMagic) != flushed {
		t.Fatalf("the journal starts with %x, flushed is %v", journal[:8], flushed)
	}
	// Bytes 16 to 19: the pages the database had before.
	if pages := journal[16:20]; pages != "\x00\x00\x00\x00" {
		t.Fatalf("pages before: %x, want 0", pages)
	}
	execAll(t, conn, `ROLLBACK`)
	return journal
}

// What SQLite does with such a journal next to a database in WAL mode: once the
// journal was flushed, everything is lost, the changes in the -wal too, and
// without an error. This is an observation: if it changes with SQLite,
// movePreviousBack, dbpkg.KeepForeignJournal and the user guide
// (funktionen/einstellungen) can be looked at again. The app loses nothing: it
// moves the journal away before it opens the database.
func TestJournalOfEmptyFileEmptiesAnotherDatabase(t *testing.T) {
	place := func(t *testing.T, flushed bool) string {
		dbPath := filepath.Join(t.TempDir(), "club.db")
		writePrevious(t, dbPath, dbPath)
		if wal, err := dbpkg.InWALMode(dbPath); err != nil || !wal {
			t.Fatalf("WAL mode: %v, %v", wal, err)
		}
		writeFiles(t, map[string]string{dbPath + "-journal": journalOfEmptyFile(t, flushed)})
		return dbPath
	}
	t.Run("flushed, SQLite alone", func(t *testing.T) {
		dbPath := place(t, true)
		conn, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if n := countIn(t, conn, `SELECT count(*) FROM sqlite_master`); n != 0 {
			t.Errorf("%d tables and indexes left, want none", n)
		}
		if info, err := os.Stat(dbPath); err != nil || info.Size() != 0 {
			t.Errorf("the database file: %v, %v; want it empty", info, err)
		}
		assertMissing(t, dbPath+"-wal", dbPath+"-journal")
	})
	for name, flushed := range map[string]bool{"flushed, app": true, "not flushed, app": false} {
		t.Run(name, func(t *testing.T) {
			conn, err := dbpkg.Open(context.Background(), place(t, flushed))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if got := markersIn(t, conn); !slices.Equal(got, previousMarkers) {
				t.Errorf("users %v, want %v", got, previousMarkers)
			}
		})
	}
}

// keptForeignJournals returns the contents of the -journal files kept under a
// name that expires.
func keptForeignJournals(t *testing.T, dbPath string) []string {
	t.Helper()
	copies, err := listCopies(dbPath, &restoreFailedKind)
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, c := range copies {
		if !slices.Equal(c.files, []string{c.name + "-journal"}) {
			t.Errorf("kept files %v, want one -journal", c.files)
			continue
		}
		kept = append(kept, string(readFile(t, filepath.Join(filepath.Dir(dbPath), c.files[0]))))
	}
	slices.Sort(kept)
	return kept
}

// A -journal never comes back with the previous database, wherever it is: aside
// under the name of the previous database, or at the path of the database. It is
// kept with a time stamp, and nothing is deleted.
func TestMovingBackKeepsForeignJournalOut(t *testing.T) {
	hot := journalOfEmptyFile(t, true)
	for name, journals := range map[string]map[string]string{
		"aside":                 {asideSuffix + "-journal": hot},
		"at the path":           {"-journal": hot},
		"both":                  {asideSuffix + "-journal": hot, "-journal": hot + "other"},
		"aside, empty in place": {asideSuffix + "-journal": hot, "": ""},
	} {
		t.Run(name, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "club.db")
			writePrevious(t, dbPath+asideSuffix, dbPath+asideSuffix)
			var want []string
			for suffix, content := range journals {
				writeFiles(t, map[string]string{dbPath + suffix: content})
				if content != "" {
					want = append(want, content)
				}
			}
			slices.Sort(want)
			now := time.Now()
			if got := markersIn(t, startApp(t, dbPath, now)); !slices.Equal(got, previousMarkers) {
				t.Errorf("users %v, want %v", got, previousMarkers)
			}
			assertNoAside(t, dbPath)
			assertMissing(t, dbPath+"-journal")
			if got := keptForeignJournals(t, dbPath); !slices.Equal(got, want) {
				t.Errorf("%d journals kept, want %d with their content", len(got), len(want))
			}
		})
	}
}

// If the journal cannot be kept out of the way, the previous database stays
// aside and nothing is opened. Once the trouble is over, it is complete.
func TestMovingBackStopsIfForeignJournalStays(t *testing.T) {
	for _, suffix := range []string{asideSuffix + "-journal", "-journal"} {
		t.Run(suffix, func(t *testing.T) {
			hot := journalOfEmptyFile(t, true)
			dbPath := filepath.Join(t.TempDir(), "club.db")
			writePrevious(t, dbPath+asideSuffix, dbPath+asideSuffix)
			writeFiles(t, map[string]string{dbPath + suffix: hot})
			previous := string(readFile(t, dbPath+asideSuffix))
			works := renameFile
			failRename(t, func(from, _ string) bool { return strings.HasSuffix(from, "-journal") })
			if err := RecoverInterruptedRestore(dbPath, time.Now()); !errors.Is(err, ErrPreviousDatabaseAside) {
				t.Errorf("error %v, want ErrPreviousDatabaseAside", err)
			}
			assertMissing(t, dbPath)
			assertFiles(t, map[string]string{dbPath + asideSuffix: previous, dbPath + suffix: hot})
			renameFile = works
			assertComesBack(t, dbPath)
		})
	}
}

// writeNotInWALMode writes a database with the users previousMarkers to path that
// is not in WAL mode, and returns its content. It has no journal files.
func writeNotInWALMode(t *testing.T, path string) string {
	t.Helper()
	src := filepath.Join(t.TempDir(), "src.db")
	writePrevious(t, src, src)
	conn, err := sql.Open("sqlite", src)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	execAll(t, conn, `PRAGMA journal_mode=DELETE`)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	assertMissing(t, src+"-wal", src+"-journal")
	if wal, err := dbpkg.InWALMode(src); err != nil || wal {
		t.Fatalf("WAL mode: %v, %v; want none", wal, err)
	}
	content := string(readFile(t, src))
	writeFiles(t, map[string]string{path: content})
	return content
}

// cutOffChange returns what a crash in the middle of a change leaves of the
// database with this content, which is not in WAL mode: the database file, half
// written and without its users, and the -journal it needs to get them back.
func cutOffChange(t *testing.T, content string) (database, journal string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "changing.db")
	writeFiles(t, map[string]string{path: content})
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	// The small cache makes SQLite write to the database before the commit.
	execAll(t, conn, `PRAGMA cache_size=1`, `BEGIN`, `DELETE FROM users`, `CREATE TABLE filler (x)`,
		`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 200)
			INSERT INTO filler SELECT randomblob(2000) FROM n`)
	database, journal = string(readFile(t, path)), string(readFile(t, path+"-journal"))
	if database == content || !strings.HasPrefix(journal, hotJournalMagic) || journal[16:20] == "\x00\x00\x00\x00" {
		t.Fatal("the test needs a changed database and a flushed journal of more than 0 pages")
	}
	execAll(t, conn, `ROLLBACK`)
	return database, journal
}

// A previous database that is not in WAL mode loses everything to the journal of
// an empty file, too. So that one does not come back here either.
func TestMovingBackKeepsJournalOfEmptyFileFromDatabaseNotInWALMode(t *testing.T) {
	hot := journalOfEmptyFile(t, true)
	for name, journals := range map[string]map[string]string{
		"aside":       {asideSuffix + "-journal": hot},
		"at the path": {"-journal": hot},
		// The one at the path is of the restored database then, whatever it says.
		"aside, another at the path": {asideSuffix + "-journal": hot, "-journal": "of the restored database"},
	} {
		t.Run(name, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "club.db")
			writeNotInWALMode(t, dbPath+asideSuffix)
			var want []string
			for suffix, content := range journals {
				writeFiles(t, map[string]string{dbPath + suffix: content})
				want = append(want, content)
			}
			slices.Sort(want)
			if got := markersIn(t, startApp(t, dbPath, time.Now())); !slices.Equal(got, previousMarkers) {
				t.Errorf("users %v, want %v", got, previousMarkers)
			}
			assertNoAside(t, dbPath)
			assertMissing(t, dbPath+"-journal")
			if got := keptForeignJournals(t, dbPath); !slices.Equal(got, want) {
				t.Errorf("%d journals kept, want %d with their content", len(got), len(want))
			}
		})
	}
}

// If moving the journals away is cut off after the first of two, the next start
// must not take the other one for the journal of the previous database.
func TestMovingBackCutOffBetweenTwoJournals(t *testing.T) {
	hot := journalOfEmptyFile(t, true)
	dbPath := filepath.Join(t.TempDir(), "club.db")
	writeNotInWALMode(t, dbPath+asideSuffix)
	writeFiles(t, map[string]string{dbPath + asideSuffix + "-journal": hot, dbPath + "-journal": "of the restored database"})
	works, moved := renameFile, 0
	failRename(t, func(from, _ string) bool {
		moved++
		return moved > 1
	})
	if err := RecoverInterruptedRestore(dbPath, time.Now()); !errors.Is(err, ErrPreviousDatabaseAside) {
		t.Errorf("error %v, want ErrPreviousDatabaseAside", err)
	}
	renameFile = works
	assertComesBack(t, dbPath)
	if err := RecoverInterruptedRestore(dbPath, time.Now()); err != nil {
		t.Fatal(err)
	}
	assertMissing(t, dbPath+"-journal")
}

// Its own journal is what a database that is not in WAL mode needs after a crash
// in the middle of a change: with it, the last saved state comes back.
func TestMovingBackUsesOwnJournalOfDatabaseNotInWALMode(t *testing.T) {
	for _, suffix := range []string{asideSuffix + "-journal", "-journal"} {
		t.Run(suffix, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "club.db")
			database, journal := cutOffChange(t, writeNotInWALMode(t, filepath.Join(t.TempDir(), "before.db")))
			writeFiles(t, map[string]string{dbPath + asideSuffix: database, dbPath + suffix: journal})
			if got := markersIn(t, startApp(t, dbPath, time.Now())); !slices.Equal(got, previousMarkers) {
				t.Errorf("users %v, want %v", got, previousMarkers)
			}
			if got := keptForeignJournals(t, dbPath); len(got) != 0 {
				t.Errorf("%d journals kept, want none", len(got))
			}
		})
	}
}

// If the journal cannot be read, nothing says that it is harmless. The previous
// database stays aside, and nothing is changed or opened.
func TestMovingBackStopsIfJournalCannotBeRead(t *testing.T) {
	for _, suffix := range []string{asideSuffix + "-journal", "-journal"} {
		t.Run(suffix, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "club.db")
			content := writeNotInWALMode(t, dbPath+asideSuffix)
			// Reading a folder fails for every user, also for root.
			if err := os.Mkdir(dbPath+suffix, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := RecoverInterruptedRestore(dbPath, time.Now()); !errors.Is(err, ErrPreviousDatabaseAside) {
				t.Errorf("error %v, want ErrPreviousDatabaseAside", err)
			}
			assertFiles(t, map[string]string{dbPath + asideSuffix: content})
			assertMissing(t, dbPath)
			if info, err := os.Stat(dbPath + suffix); err != nil || !info.IsDir() {
				t.Errorf("the journal: %v, %v; want it unchanged", info, err)
			}
		})
	}
}

// The same if an earlier version left the journal aside after it had moved the
// database back: without reading it, nothing says whose it is.
func TestJournalAsideCannotBeRead(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "club.db")
	content := writeNotInWALMode(t, dbPath)
	journal := dbPath + asideSuffix + "-journal"
	if err := os.Mkdir(journal, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := RecoverInterruptedRestore(dbPath, time.Now()); !errors.Is(err, ErrPreviousDatabaseAside) {
		t.Errorf("error %v, want ErrPreviousDatabaseAside", err)
	}
	assertFiles(t, map[string]string{dbPath: content})
	assertMissing(t, dbPath+"-journal")
	if info, err := os.Stat(journal); err != nil || !info.IsDir() {
		t.Errorf("the journal: %v, %v; want it unchanged", info, err)
	}
}

// The same for a journal an earlier version left aside after it had moved the
// database back (recoverJournalAfterRollback): the journal of an empty file stays
// out of the way, the database's own one comes back.
func TestJournalAsideNextToDatabaseNotInWALMode(t *testing.T) {
	content := writeNotInWALMode(t, filepath.Join(t.TempDir(), "before.db"))
	changed, own := cutOffChange(t, content)
	for name, tc := range map[string]struct {
		database, journal string
		kept              bool
	}{
		"of an empty file": {content, journalOfEmptyFile(t, true), true},
		"its own":          {changed, own, false},
	} {
		t.Run(name, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "club.db")
			writeFiles(t, map[string]string{dbPath: tc.database, dbPath + asideSuffix + "-journal": tc.journal})
			if got := markersIn(t, startApp(t, dbPath, time.Now())); !slices.Equal(got, previousMarkers) {
				t.Errorf("users %v, want %v", got, previousMarkers)
			}
			assertNoAside(t, dbPath)
			copies, err := listCopies(dbPath, &restoreAsideKind)
			if err != nil || (len(copies) == 1) != tc.kept {
				t.Fatalf("kept journals: %+v, %v; want one: %v", copies, err, tc.kept)
			}
			if tc.kept {
				kept := filepath.Join(filepath.Dir(dbPath), copies[0].name)
				if string(readFile(t, kept)) != content || string(readFile(t, kept+"-journal")) != tc.journal {
					t.Error("the kept journal or the copy of the database has changed")
				}
			}
		})
	}
}

// A previous database that is not in WAL mode may need its -journal, so the two
// come back together.
func TestMovingBackKeepsJournalWithDatabaseNotInWALMode(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "club.db")
	writeFiles(t, map[string]string{
		dbPath + asideSuffix:              "previous, not in WAL mode",
		dbPath + asideSuffix + "-journal": "its journal",
	})
	if err := RecoverInterruptedRestore(dbPath, time.Now()); err != nil {
		t.Fatal(err)
	}
	assertFiles(t, map[string]string{dbPath: "previous, not in WAL mode", dbPath + "-journal": "its journal"})
	assertNoAside(t, dbPath)
}
