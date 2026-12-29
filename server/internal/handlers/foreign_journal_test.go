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
// without an error. The app then creates a new, empty club in the file. These
// are observations: if one of them changes with SQLite, movePreviousBack and the
// user guide (funktionen/einstellungen) can be looked at again.
func TestJournalOfEmptyFileEmptiesAnotherDatabase(t *testing.T) {
	place := func(t *testing.T, flushed bool) string {
		dbPath := filepath.Join(t.TempDir(), "club.db")
		writePrevious(t, dbPath, dbPath)
		if wal, err := inWALMode(dbPath); err != nil || !wal {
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
	for name, tc := range map[string]struct {
		flushed bool
		want    []string
	}{
		"flushed, app":     {true, nil},
		"not flushed, app": {false, previousMarkers},
	} {
		t.Run(name, func(t *testing.T) {
			conn, err := dbpkg.Open(context.Background(), place(t, tc.flushed))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if got := markersIn(t, conn); !slices.Equal(got, tc.want) {
				t.Errorf("users %v, want %v", got, tc.want)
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
