package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// Tests of journal files that stay out of the way because the database went on
// without them (#598). Their changes must not be lost without a word: the
// database file from that moment is kept with them, they expire, and the UI is
// told.

// writePartlyCheckpointed writes a database whose checkpoint was cut off: a
// part of the -wal is already in the main file, the last user is only in the
// -wal, and the main file is the newer of the two. The main file goes to main,
// the journal files to journals+"-wal" and "-shm".
func writePartlyCheckpointed(t *testing.T, main, journals string) {
	t.Helper()
	src := filepath.Join(t.TempDir(), "src.db")
	conn, err := dbpkg.Open(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	insertMarker(t, conn, previousMarkers[0])
	// A reader that still needs the state before the second user: the
	// checkpoint cannot go past it, like one that was cut off there. It is
	// opened without the options of the app, which starts every transaction
	// as a writing one.
	reader, err := sql.Open("sqlite", src)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	tx, err := reader.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	var seen int
	if err := tx.QueryRow(`SELECT count(*) FROM users`).Scan(&seen); err != nil || seen != 1 {
		t.Fatalf("the reader sees %d users, %v", seen, err)
	}
	insertMarker(t, conn, previousMarkers[1])
	var busy, frames, done int
	if err := conn.QueryRow(`PRAGMA wal_checkpoint(PASSIVE)`).Scan(&busy, &frames, &done); err != nil {
		t.Fatal(err)
	}
	if done == 0 || done >= frames {
		t.Fatalf("checkpoint moved %d of %d frames, want a part of them", done, frames)
	}
	writeFiles(t, map[string]string{
		main:              string(readFile(t, src)),
		journals + "-wal": string(readFile(t, src+"-wal")),
		journals + "-shm": "an index that SQLite builds again",
	})
	// The checkpoint wrote the main file after the last change went to the -wal.
	setModTime(t, journals+"-wal", time.Now().Add(-time.Hour))
}

// keptPair returns the paths of the database file and the -wal kept at now.
func keptPair(dbPath string, now time.Time) (main, wal string) {
	main = filepath.Join(filepath.Dir(dbPath), restoreFailedName(now))
	return main, main + "-wal"
}

// markersOfPair opens a copy of the kept database file with its kept journal.
func markersOfPair(t *testing.T, main, wal string) []string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pair.db")
	writeFiles(t, map[string]string{path: string(readFile(t, main)), path + "-wal": string(readFile(t, wal))})
	return markersInFile(t, path)
}

func noticesOf(t *testing.T, dbPath string) []keptJournalNotice {
	t.Helper()
	notices, err := keptJournalNotices(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	return notices
}

// Point 2 of #598: a checkpoint that was cut off makes the database newer than
// the -wal it still needs. The time rule (journalBelongs) takes that -wal for
// a foreign one, and the database goes on without its last changes. The two
// stay together under one time stamp, so that they can be put back by hand.
func TestPartlyCheckpointedDatabaseStaysWithItsJournal(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "club.db")
	writePartlyCheckpointed(t, dbPath, dbPath+asideSuffix)
	before, wal := string(readFile(t, dbPath)), string(readFile(t, dbPath+asideSuffix+"-wal"))
	// What the issue describes: the rule is wrong about this -wal.
	if belongs, err := journalBelongs(dbPath, dbPath+asideSuffix, "-wal"); err != nil || belongs {
		t.Fatalf("journalBelongs: %v, %v; the test needs a -wal that is taken for a foreign one", belongs, err)
	}

	if err := RecoverInterruptedRestore(dbPath, expiryNow); err != nil {
		t.Fatal(err)
	}
	assertNoAside(t, dbPath)
	assertMissing(t, dbPath+"-wal")
	if got := markersInFile(t, dbPath); slices.Contains(got, previousMarkers[1]) {
		t.Fatalf("users without the journal: %v; the test needs a database that lacks %s", got, previousMarkers[1])
	}
	keptMain, keptWAL := keptPair(dbPath, expiryNow)
	assertFiles(t, map[string]string{dbPath: before, keptMain: before, keptWAL: wal})
	if got := markersOfPair(t, keptMain, keptWAL); !slices.Equal(got, previousMarkers) {
		t.Errorf("users in the kept pair: %v, want %v", got, previousMarkers)
	}
	// The way the user guide gives: copies of both under one name in an empty
	// folder, chosen as the database in the settings.
	check := filepath.Join(t.TempDir(), "pruefung.db")
	writeFiles(t, map[string]string{check: before, check + "-wal": wal})
	if got := markersIn(t, closedEnv(t).mustSwitch(t, check)); !slices.Equal(got, previousMarkers) {
		t.Errorf("users after choosing the copied pair as the database: %v, want %v", got, previousMarkers)
	}
	if info, err := os.Stat(keptMain); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode of the kept database file: %v, %v; want 0600", info.Mode().Perm(), err)
	}

	// Not only the log says so.
	want := []keptJournalNotice{{
		Kind:        noticeJournalAside,
		Files:       []string{keptMain, keptWAL, keptMain + "-shm"},
		DeleteAfter: expiryNow.Add(preRestoreRetention),
	}}
	got := noticesOf(t, dbPath)
	if len(got) != 1 || got[0].Kind != want[0].Kind || !slices.Equal(got[0].Files, want[0].Files) || !got[0].DeleteAfter.Equal(want[0].DeleteAfter) {
		t.Errorf("notices %+v, want %+v", got, want)
	}

	// The pair holds member data in clear text, so it expires, but not earlier.
	_ = startApp(t, dbPath, expiryNow.Add(preRestoreRetention-time.Hour)).Close()
	assertFiles(t, map[string]string{keptMain: before, keptWAL: wal})
	_ = startApp(t, dbPath, expiryNow.Add(preRestoreRetention+time.Hour)).Close()
	assertMissing(t, keptMain, keptWAL, keptMain+"-shm")
	if got := noticesOf(t, dbPath); len(got) != 0 {
		t.Errorf("notices after the files expired: %+v", got)
	}
}

// Point 3 of #598: if the database has a journal of its own by now, the one
// aside cannot come back. It must not stay for good under a name that never
// expires: it gets a time stamp, and the database still opens.
func TestJournalAsideGetsStampNextToOwnJournal(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "club.db")
	writePrevious(t, dbPath, dbPath)
	writeFiles(t, map[string]string{dbPath + ".restore-old-wal": "old wal"})
	before, own := string(readFile(t, dbPath)), string(readFile(t, dbPath+"-wal"))

	if err := RecoverInterruptedRestore(dbPath, expiryNow); err != nil {
		t.Fatal(err)
	}
	assertNoAside(t, dbPath)
	keptMain, keptWAL := keptPair(dbPath, expiryNow)
	assertFiles(t, map[string]string{dbPath: before, dbPath + "-wal": own, keptMain: before, keptWAL: "old wal"})
	if got := noticesOf(t, dbPath); len(got) != 1 || got[0].Kind != noticeJournalAside {
		t.Errorf("notices %+v, want one for the journal aside", got)
	}

	conn := startApp(t, dbPath, expiryNow.Add(preRestoreRetention-time.Hour))
	if got := markersIn(t, conn); !slices.Equal(got, previousMarkers) {
		t.Errorf("users %v, want %v", got, previousMarkers)
	}
	_ = conn.Close()
	assertFiles(t, map[string]string{keptMain: before, keptWAL: "old wal"})
	_ = startApp(t, dbPath, expiryNow.Add(preRestoreRetention+time.Hour)).Close()
	assertMissing(t, keptMain, keptWAL)
}

// The database file cannot be copied, or the journal cannot be renamed. Then
// nothing is half done: the journal stays aside without a time stamp, no copy
// is left, the database opens, and the next start tries again.
func TestKeepingJournalAsideFails(t *testing.T) {
	for name, breakIt := range map[string]func(t *testing.T){
		"copy": func(t *testing.T) {
			old := keepDatabaseCopy
			keepDatabaseCopy = func(string, string) error { return errors.New("disk full") }
			t.Cleanup(func() { keepDatabaseCopy = old })
		},
		"rename": func(t *testing.T) {
			failRename(t, func(from, _ string) bool { return from == asideName+"-wal" })
		},
	} {
		for _, ownJournal := range []bool{false, true} {
			t.Run(name+map[bool]string{false: "", true: " next to an own journal"}[ownJournal], func(t *testing.T) {
				dbPath := filepath.Join(t.TempDir(), "club.db")
				if ownJournal {
					writePrevious(t, dbPath, dbPath)
				} else {
					writePartlyCheckpointed(t, dbPath, dbPath+".unused")
				}
				writeFiles(t, map[string]string{dbPath + ".restore-old-wal": "old wal", dbPath + ".restore-old-shm": "index"})
				setModTime(t, dbPath+".restore-old-wal", time.Now().Add(-time.Hour))
				before := string(readFile(t, dbPath))
				worksRename, worksCopy := renameFile, keepDatabaseCopy
				breakIt(t)

				err := RecoverInterruptedRestore(dbPath, expiryNow)
				if err == nil || errors.Is(err, ErrPreviousDatabaseAside) {
					t.Errorf("error %v, want one that does not keep the database closed", err)
				}
				assertFiles(t, map[string]string{dbPath: before, dbPath + ".restore-old-wal": "old wal", dbPath + ".restore-old-shm": "index"})
				if copies, err := listCopies(dbPath, expiringKinds...); err != nil || len(copies) != 0 {
					t.Errorf("copies that expire: %+v, %v", copies, err)
				}
				if got := noticesOf(t, dbPath); len(got) != 0 {
					t.Errorf("notices %+v, want none", got)
				}

				renameFile, keepDatabaseCopy = worksRename, worksCopy
				if err := RecoverInterruptedRestore(dbPath, expiryNow); err != nil {
					t.Fatal(err)
				}
				keptMain, keptWAL := keptPair(dbPath, expiryNow)
				assertFiles(t, map[string]string{dbPath: before, keptMain: before, keptWAL: "old wal", keptMain + "-shm": "index"})
				assertNoAside(t, dbPath)
			})
		}
	}
}

// A start that was cut off after the copy of the database file, before the
// journal got its name, leaves a copy without a journal. It is no notice, and
// the next start keeps the journal with a copy of its own.
func TestKeepingJournalAsideCutOffAfterCopy(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "club.db")
	writePartlyCheckpointed(t, dbPath, dbPath+asideSuffix)
	before := string(readFile(t, dbPath))
	lone := filepath.Join(filepath.Dir(dbPath), restoreFailedName(expiryNow))
	writeFiles(t, map[string]string{lone: before})

	if got := noticesOf(t, dbPath); len(got) != 0 {
		t.Errorf("notices for a copy without a journal: %+v", got)
	}
	if err := RecoverInterruptedRestore(dbPath, expiryNow); err != nil {
		t.Fatal(err)
	}
	assertNoAside(t, dbPath)
	assertMissing(t, lone+"-wal")
	got := noticesOf(t, dbPath)
	if len(got) != 1 || len(got[0].Files) != 3 || got[0].Files[0] == lone {
		t.Fatalf("notices %+v, want one for a new pair", got)
	}
	if markers := markersOfPair(t, got[0].Files[0], got[0].Files[1]); !slices.Equal(markers, previousMarkers) {
		t.Errorf("users in the kept pair: %v, want %v", markers, previousMarkers)
	}
}

func (e *restoreEnv) keptJournals(t *testing.T, role openapi.AppRole) (int, keptJournalsResponse) {
	t.Helper()
	router := chi.NewRouter()
	router.Get("/api/v2/system/kept-journals", auth.Middleware(publicTestSecret)(http.HandlerFunc(e.api.KeptJournals)).ServeHTTP)
	req := httptest.NewRequest(http.MethodGet, "/api/v2/system/kept-journals", nil)
	req.Header.Set("Authorization", "Bearer "+tokenFor(t, role))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	var resp keptJournalsResponse
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("body %q: %v", rec.Body, err)
		}
	}
	return rec.Code, resp
}

// The UI asks for the kept files. Only an administrator gets them: the answer
// names folders, and only an administrator can do something about the files.
func TestKeptJournalsEndpoint(t *testing.T) {
	e := closedEnv(t)
	if status, resp := e.keptJournals(t, openapi.ADMIN); status != http.StatusOK || resp.Notices == nil || len(resp.Notices) != 0 {
		t.Errorf("without kept files: %d %+v, want an empty list", status, resp)
	}
	removeDBFiles(e.dbPath)
	writePartlyCheckpointed(t, e.dbPath, e.dbPath+asideSuffix)
	if err := RecoverInterruptedRestore(e.dbPath, expiryNow); err != nil {
		t.Fatal(err)
	}
	keptMain, keptWAL := keptPair(e.dbPath, expiryNow)
	status, resp := e.keptJournals(t, openapi.ADMIN)
	if status != http.StatusOK || len(resp.Notices) != 1 {
		t.Fatalf("%d %+v, want one notice", status, resp)
	}
	if n := resp.Notices[0]; n.Kind != noticeJournalAside || !slices.Equal(n.Files, []string{keptMain, keptWAL, keptMain + "-shm"}) ||
		!n.DeleteAfter.Equal(expiryNow.Add(preRestoreRetention)) {
		t.Errorf("notice %+v", n)
	}
	if status, resp := e.keptJournals(t, openapi.TREASURER); status != http.StatusForbidden || len(resp.Notices) != 0 {
		t.Errorf("not an administrator: %d %+v, want 403", status, resp)
	}
	e.api.cfg.DatabasePath = ""
	if status, resp := e.keptJournals(t, openapi.ADMIN); status != http.StatusOK || len(resp.Notices) != 0 {
		t.Errorf("without a database path: %d %+v, want an empty list", status, resp)
	}
}

// A -wal taken over from next to a link (#595) is told the same way: the
// database from before it and the journal next to the link, with their date.
func TestKeptJournalsNameJournalTakenOverFromLink(t *testing.T) {
	eachLink(t, func(t *testing.T, link, target string) {
		writePrevious(t, target, link)
		now := time.Now()
		_ = startApp(t, link, now).Close()
		got := noticesOf(t, link)
		if len(got) != 1 || got[0].Kind != noticeJournalTakenOver || len(got[0].Files) != 2 {
			t.Fatalf("notices %+v, want one for the journal taken over", got)
		}
		n := got[0]
		if filepath.Dir(n.Files[0]) != filepath.Dir(target) || filepath.Dir(n.Files[1]) != filepath.Dir(link) {
			t.Errorf("files %v, want the database next to the target and the journal next to the link", n.Files)
		}
		for _, file := range n.Files {
			if _, err := os.Stat(file); err != nil {
				t.Errorf("%s: %v", filepath.Base(file), err)
			}
		}
		if until := n.DeleteAfter.Sub(now); until < preRestoreRetention-time.Minute || until > preRestoreRetention+time.Minute {
			t.Errorf("deleted after %v, want 30 days", until)
		}
	})
}

// A link that cannot be followed is an error, not an empty list.
func TestKeptJournalsWithBrokenLink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "club.db")
	if err := os.Symlink(link, link); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	if _, err := keptJournalNotices(link); !errors.Is(err, dbpkg.ErrLink) {
		t.Errorf("error %v, want ErrLink", err)
	}
	e := closedEnv(t)
	e.api.cfg.DatabasePath = link
	if status, _ := e.keptJournals(t, openapi.ADMIN); status != http.StatusInternalServerError {
		t.Errorf("status %d, want 500", status)
	}
}
