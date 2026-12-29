package handlers

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Tests of a -journal that lies next to a database when the app opens or copies
// it (#860, #867). What such a journal does to a database by itself is in
// TestJournalOfEmptyFileEmptiesAnotherDatabase.

// databasesWithContent write a database to path and return its users. SQLite
// would empty each of them with the journal of an empty file.
var databasesWithContent = map[string]func(t *testing.T, path string) []string{
	"in WAL mode": func(t *testing.T, path string) []string {
		writePrevious(t, path, path)
		return previousMarkers
	},
	"not in WAL mode": func(t *testing.T, path string) []string {
		writeNotInWALMode(t, path)
		return previousMarkers
	},
	// Someone put a backup in place by hand.
	"backup of the app": func(t *testing.T, path string) []string {
		writeFiles(t, map[string]string{path: string(backupDB(t, "backup@example.org"))})
		if wal, err := dbpkg.InWALMode(path); err != nil || wal {
			t.Fatalf("WAL mode: %v, %v; the test needs a backup without", wal, err)
		}
		return []string{"backup@example.org"}
	},
}

// Opening the database keeps the journal of an empty file out of the way, also
// if the path is a link. Every entry is there, those in the -wal too.
func TestOpenKeepsJournalOfEmptyFileOut(t *testing.T) {
	hot := journalOfEmptyFile(t, true)
	for name, write := range databasesWithContent {
		for kind, linked := range map[string]bool{"file": false, "link": true} {
			t.Run(name+", "+kind, func(t *testing.T) {
				dbPath := filepath.Join(t.TempDir(), "club.db")
				want := write(t, dbPath)
				writeFiles(t, map[string]string{dbPath + "-journal": hot})
				path := dbPath
				if linked {
					path = filepath.Join(t.TempDir(), "link.db")
					symlink(t, dbPath, path)
				}
				logs := captureLog(t)
				conn, err := dbpkg.Open(context.Background(), path)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				if got := markersIn(t, conn); !slices.Equal(got, want) {
					t.Errorf("users %v, want %v", got, want)
				}
				assertMissing(t, dbPath+"-journal")
				if got := keptForeignJournals(t, dbPath); !slices.Equal(got, []string{hot}) {
					t.Errorf("%d journals kept, want the one with its content", len(got))
				}
				if !strings.Contains(logs.String(), "club.db.restore-failed-") {
					t.Errorf("the log does not name the kept journal: %s", logs)
				}
				for _, dir := range []string{filepath.Dir(dbPath), filepath.Dir(path)} {
					assertNoDirInLog(t, logs.String(), dir)
				}
			})
		}
	}
}

// A restore while the database is not open copies its files as they are and then
// opens the copy. The copy must hold every entry: after the restore it is all
// that is left of the previous database.
func TestRestoreCopiesDatabaseWithJournalOfEmptyFile(t *testing.T) {
	hot := journalOfEmptyFile(t, true)
	for name, write := range databasesWithContent {
		t.Run(name, func(t *testing.T) {
			e := closedEnv(t)
			want := write(t, e.dbPath)
			writeFiles(t, map[string]string{e.dbPath + "-journal": hot})
			e.restoreOther(t)
			copies := e.preRestoreCopies(t)
			if len(copies) != 1 {
				t.Fatalf("copies of the previous database: %v, want one", copies)
			}
			if got := markersInFile(t, copies[0]); !slices.Equal(got, want) {
				t.Errorf("users in the copy %v, want %v", got, want)
			}
			if got := e.markers(t); !slices.Equal(got, []string{"restored@example.org"}) {
				t.Errorf("users after the restore %v", got)
			}
			if got := keptForeignJournals(t, e.dbPath); !slices.Equal(got, []string{hot}) {
				t.Errorf("%d journals kept, want the one with its content", len(got))
			}
		})
	}
}

// If the journal cannot be read, the restore stops before it writes anything.
func TestRestoreStopsIfJournalCannotBeRead(t *testing.T) {
	e := closedEnv(t)
	writePrevious(t, e.dbPath, e.dbPath)
	// Reading a folder fails for every user, also for root.
	if err := os.Mkdir(e.dbPath+"-journal", 0o700); err != nil {
		t.Fatal(err)
	}
	before := filesBelow(t, filepath.Dir(e.dbPath))
	status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, backupDB(t, "restored@example.org")}))
	wantCode(t, status, resp, http.StatusInternalServerError, "RESTORE_COPY_FAILED")
	assertFiles(t, before)
	if copies := e.preRestoreCopies(t); len(copies) != 0 {
		t.Errorf("copies %v, want none", copies)
	}
}

// inWALHeader returns the database file content with a header that names WAL
// mode, which SQLite writes last when it switches a database.
func inWALHeader(content string) string {
	return content[:18] + "\x02\x02" + content[20:]
}

// Its own journal brings the last saved state of a database back after a crash,
// also if the header already names WAL mode: SQLite switches to it with a
// rollback journal, and the app switches every database it opens.
func TestOpenUsesOwnJournal(t *testing.T) {
	database, journal := cutOffChange(t, writeNotInWALMode(t, filepath.Join(t.TempDir(), "before.db")))
	for name, content := range map[string]string{
		"not in WAL mode":            database,
		"header already in WAL mode": inWALHeader(database),
	} {
		t.Run(name, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "club.db")
			writeFiles(t, map[string]string{dbPath: content, dbPath + "-journal": journal})
			conn, err := dbpkg.Open(context.Background(), dbPath)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if got := markersIn(t, conn); !slices.Equal(got, previousMarkers) {
				t.Errorf("users %v, want %v", got, previousMarkers)
			}
			if got := keptForeignJournals(t, dbPath); len(got) != 0 {
				t.Errorf("%d journals kept, want none", len(got))
			}
		})
	}
}

// The app is cut off while it creates a database: SQLite writes its first page,
// which already names WAL mode, and has not deleted the journal of the empty
// file yet. The next start goes on with that empty database.
func TestOpenAfterCreatingWasCutOff(t *testing.T) {
	src := filepath.Join(t.TempDir(), "src.db")
	conn, err := sql.Open("sqlite", src)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	execAll(t, conn, `PRAGMA journal_mode=WAL`)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if wal, err := dbpkg.InWALMode(src); err != nil || !wal {
		t.Fatalf("WAL mode: %v, %v; the test needs a first page that names it", wal, err)
	}
	dbPath := filepath.Join(t.TempDir(), "club.db")
	writeFiles(t, map[string]string{
		dbPath:              string(readFile(t, src)),
		dbPath + "-journal": journalOfEmptyFile(t, true),
	})
	opened, err := dbpkg.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	insertMarker(t, opened, "new@example.org")
	if got := markersIn(t, opened); !slices.Equal(got, []string{"new@example.org"}) {
		t.Errorf("users %v", got)
	}
}

// Another program, or a copy, was cut off while it created a database that is not
// in WAL mode: the file is not complete, and the journal of the empty file is still
// there. SQLite would empty the file, and the app would begin an empty club in it.
// Instead, the app reports an error on every start and leaves the file as it is. A
// backup can be restored over it, which keeps the file as a copy.
func TestOpenAfterCreatingWithoutWALModeWasCutOff(t *testing.T) {
	const page = 4096
	hot := journalOfEmptyFile(t, true)
	full := string(backupDB(t, "incomplete@example.org"))
	pages := len(full) / page
	if len(full)%page != 0 || pages < 4 {
		t.Fatalf("%d bytes; the test needs some pages of %d", len(full), page)
	}
	for name, content := range map[string]string{
		"first page missing": strings.Repeat("\x00", page) + full[page:],
		"cut off":            full[:pages/2*page],
		"cut off in a page":  full[:pages/2*page+page/2],
	} {
		t.Run(name, func(t *testing.T) {
			e := closedEnv(t)
			writeFiles(t, map[string]string{e.dbPath: content, e.dbPath + "-journal": hot})
			for _, start := range []string{"first start", "second start"} {
				if conn, err := dbpkg.Open(context.Background(), e.dbPath); err == nil {
					conn.Close()
					t.Fatalf("%s: the incomplete database was opened", start)
				}
				assertFiles(t, map[string]string{e.dbPath: content})
				assertMissing(t, e.dbPath+"-journal", e.dbPath+"-wal")
				if got := keptForeignJournals(t, e.dbPath); !slices.Equal(got, []string{hot}) {
					t.Errorf("%s: %d journals kept, want the one with its content", start, len(got))
				}
			}

			e.restoreOther(t)
			if got := e.markers(t); !slices.Equal(got, []string{"restored@example.org"}) {
				t.Errorf("users after the restore %v", got)
			}
			copies := e.preRestoreCopies(t)
			if len(copies) != 1 {
				t.Fatalf("copies of the incomplete file: %v, want one", copies)
			}
			assertFiles(t, map[string]string{copies[0]: content})
		})
	}
}

// The database is open and chosen again under another name, and SQLite would find
// the journal of an empty file there. The app moves such a journal only while it
// does not have the database open itself. So the switch is refused, nothing is
// renamed, and the database stays in use. The same if the journal cannot be read.
func TestSwitchToSameFileRefusesJournalOfEmptyFile(t *testing.T) {
	hot := journalOfEmptyFile(t, true)
	for _, kind := range []string{"symbolic link", "hard link", "journal cannot be read"} {
		t.Run(kind, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "club.db")
			other := filepath.Join(t.TempDir(), "other.db")
			e := closedEnv(t)
			old, err := dbpkg.Open(context.Background(), dbPath)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { old.Close() })
			e.api.conn, e.api.cfg.DatabasePath = old, dbPath
			insertMarker(t, old, "before@example.org")

			// SQLite names the journal after the target of a symbolic link, but
			// after a hard link itself.
			journal := dbPath + "-journal"
			if kind == "hard link" {
				journal = other + "-journal"
				if err := os.Link(dbPath, other); err != nil {
					t.Fatal(err)
				}
			} else {
				symlink(t, dbPath, other)
			}
			if kind == "journal cannot be read" {
				// Reading a folder fails for every user, also for root.
				if err := os.Mkdir(journal, 0o700); err != nil {
					t.Fatal(err)
				}
			} else {
				writeFiles(t, map[string]string{journal: hot})
			}
			// Only the names: reading the open database here would drop its locks.
			names := func() []string {
				var all []string
				for _, dir := range []string{filepath.Dir(dbPath), filepath.Dir(other)} {
					entries, err := os.ReadDir(dir)
					if err != nil {
						t.Fatal(err)
					}
					for _, entry := range entries {
						all = append(all, filepath.Join(dir, entry.Name()))
					}
				}
				return all
			}
			before := names()

			rec := e.switchTo(t, other)
			if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), dbpkg.ErrJournalNextToOpenDatabase.Error()) {
				t.Errorf("switch: %d %s, want it refused because of the journal", rec.Code, rec.Body)
			}
			if got := names(); !slices.Equal(got, before) {
				t.Errorf("files %v, want %v", got, before)
			}
			if kind != "journal cannot be read" {
				assertFiles(t, map[string]string{journal: hot})
			}
			if got := e.api.databasePath(); got != dbPath {
				t.Errorf("path %q, want %q", got, dbPath)
			}
			if e.active(t) != old {
				t.Fatal("the connection was replaced")
			}
			insertMarker(t, old, "later@example.org")
			if got := markersIn(t, old); !slices.Equal(got, []string{"before@example.org", "later@example.org"}) {
				t.Errorf("users %v", got)
			}
		})
	}
}

// An observation, not a wish: a journal of another database that had pages is
// not told apart from the database's own one, so SQLite rolls it back. It cuts
// the database to the size of the other one and writes the pages of that over
// it. The database is damaged then and no longer opens.
func TestJournalOfAnotherDatabaseWithPages(t *testing.T) {
	other := filepath.Join(t.TempDir(), "other.db")
	writeFiles(t, map[string]string{other: string(backupDB(t, "other@example.org"))})
	if wal, err := dbpkg.InWALMode(other); err != nil || wal {
		t.Fatalf("WAL mode: %v, %v; the test needs a database without", wal, err)
	}
	_, foreign := cutOffChange(t, string(readFile(t, other)))
	dbPath := filepath.Join(t.TempDir(), "club.db")
	writePrevious(t, dbPath, dbPath)
	writeFiles(t, map[string]string{dbPath + "-journal": foreign})
	before := readFile(t, dbPath)
	conn, err := dbpkg.Open(context.Background(), dbPath)
	if err == nil {
		got := markersIn(t, conn)
		conn.Close()
		t.Fatalf("the database opened with the users %v; the observation has changed", got)
	}
	if slices.Equal(readFile(t, dbPath), before) {
		t.Errorf("the database file is unchanged after %v; the observation has changed", err)
	}
	assertMissing(t, dbPath+"-journal")
}
