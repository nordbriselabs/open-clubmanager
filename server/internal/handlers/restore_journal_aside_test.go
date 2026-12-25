package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

// restoreAsideName is the name of the copy of club.db that keepJournalsAside
// writes at the given time.
func restoreAsideName(created time.Time) string {
	return "club.db.restore-aside-" + created.UTC().Format(copyStampLayout)
}

// keptPair returns the paths of the database file and the -wal kept at now.
func keptPair(dbPath string, now time.Time) (main, wal string) {
	main = filepath.Join(filepath.Dir(dbPath), restoreAsideName(now))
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
		ID:          restoreAsideName(expiryNow),
		Kind:        noticeJournalAside,
		Files:       []string{keptMain, keptWAL, keptMain + "-shm"},
		DeleteAfter: expiryNow.Add(preRestoreRetention),
	}}
	got := noticesOf(t, dbPath)
	if len(got) != 1 || got[0].ID != want[0].ID || got[0].Kind != want[0].Kind || !slices.Equal(got[0].Files, want[0].Files) || !got[0].DeleteAfter.Equal(want[0].DeleteAfter) {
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

// The second journal file cannot be renamed. The first one, which already has
// its time stamp, goes back, and the copy is removed.
func TestKeepingJournalAsideGetsRenamedFilesBack(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "club.db")
	writePartlyCheckpointed(t, dbPath, dbPath+asideSuffix)
	before, wal := string(readFile(t, dbPath)), string(readFile(t, dbPath+asideSuffix+"-wal"))
	state := folderState(t, filepath.Dir(dbPath))
	var renamed []string
	failRename(t, func(from, _ string) bool {
		renamed = append(renamed, from)
		return from == asideName+"-shm"
	})

	err := RecoverInterruptedRestore(dbPath, expiryNow)
	if err == nil || errors.Is(err, ErrPreviousDatabaseAside) {
		t.Errorf("error %v, want one that does not keep the database closed", err)
	}
	if want := []string{asideName + "-wal", asideName + "-shm", restoreAsideName(expiryNow) + "-wal"}; !slices.Equal(renamed, want) {
		t.Errorf("renamed %v, want %v: the test needs a file that has to go back", renamed, want)
	}
	assertFolder(t, filepath.Dir(dbPath), state)
	assertFiles(t, map[string]string{dbPath: before, dbPath + asideSuffix + "-wal": wal})
	if got := noticesOf(t, dbPath); len(got) != 0 {
		t.Errorf("notices %+v, want none", got)
	}
}

// A journal file cannot be renamed, and the one that already has its time stamp
// cannot go back either. It must not stay there without the copy of the
// database file and without a notice: nothing else tells the user about it.
func TestKeepingJournalAsideKeepsCopyWithJournalThatCannotGoBack(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "club.db")
	writePartlyCheckpointed(t, dbPath, dbPath+asideSuffix)
	before, wal := string(readFile(t, dbPath)), string(readFile(t, dbPath+asideSuffix+"-wal"))
	works := renameFile
	failRename(t, func(from, _ string) bool {
		return from == asideName+"-shm" || from == restoreAsideName(expiryNow)+"-wal"
	})

	err := RecoverInterruptedRestore(dbPath, expiryNow)
	if err == nil || errors.Is(err, ErrPreviousDatabaseAside) {
		t.Errorf("error %v, want one that does not keep the database closed", err)
	}
	keptMain, keptWAL := keptPair(dbPath, expiryNow)
	assertFiles(t, map[string]string{dbPath: before, keptMain: before, keptWAL: wal})
	assertExist(t, filepath.Dir(dbPath), asideName+"-shm")
	assertMissing(t, dbPath+asideSuffix+"-wal", keptMain+"-shm")
	want := []string{keptMain, keptWAL}
	if got := noticesOf(t, dbPath); len(got) != 1 || got[0].Kind != noticeJournalAside || !slices.Equal(got[0].Files, want) {
		t.Errorf("notices %+v, want one for %v", got, want)
	}

	// The next start has only the -shm left, which holds no changes.
	renameFile = works
	if err := RecoverInterruptedRestore(dbPath, expiryNow); err != nil {
		t.Fatal(err)
	}
	assertNoAside(t, dbPath)
	assertFiles(t, map[string]string{dbPath: before, keptMain: before, keptWAL: wal})
	if got := noticesOf(t, dbPath); len(got) != 1 || !slices.Equal(got[0].Files, want) {
		t.Errorf("notices after the next start: %+v, want one for %v", got, want)
	}
	// It expires like every pair.
	_ = startApp(t, dbPath, expiryNow.Add(preRestoreRetention+time.Hour)).Close()
	assertMissing(t, keptMain, keptWAL)
}

// Only a -shm is aside, and the database has a journal of its own. A -shm holds
// no changes, so nothing is missing: it gets a time stamp and expires, but no
// copy of the whole database is written for it, and no notice appears.
func TestIndexAsideAloneGetsNoCopyOfTheDatabase(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "club.db")
	dir := filepath.Dir(dbPath)
	writePrevious(t, dbPath, dbPath)
	writeFiles(t, map[string]string{dbPath + ".restore-old-shm": "index"})
	before, own := string(readFile(t, dbPath)), string(readFile(t, dbPath+"-wal"))

	if err := RecoverInterruptedRestore(dbPath, expiryNow); err != nil {
		t.Fatal(err)
	}
	assertNoAside(t, dbPath)
	kept := filepath.Join(dir, restoreFailedName(expiryNow)) + "-shm"
	assertFiles(t, map[string]string{dbPath: before, dbPath + "-wal": own, kept: "index"})
	if copies, err := listCopies(dbPath, expiringKinds...); err != nil || len(copies) != 1 || !slices.Equal(copies[0].files, []string{filepath.Base(kept)}) {
		t.Errorf("copies that expire: %+v, %v; want only the -shm", copies, err)
	}
	if got := noticesOf(t, dbPath); len(got) != 0 {
		t.Errorf("notices %+v, want none", got)
	}
	_ = startApp(t, dbPath, expiryNow.Add(preRestoreRetention+time.Hour)).Close()
	assertMissing(t, kept)

	// If it cannot be renamed, it stays, and the database still opens.
	writeFiles(t, map[string]string{dbPath + ".restore-old-shm": "index"})
	failRename(t, func(from, _ string) bool { return from == asideName+"-shm" })
	later := expiryNow.Add(time.Hour)
	if err := RecoverInterruptedRestore(dbPath, later); err == nil || errors.Is(err, ErrPreviousDatabaseAside) {
		t.Errorf("error %v, want one that does not keep the database closed", err)
	}
	assertFiles(t, map[string]string{dbPath + ".restore-old-shm": "index"})
	assertMissing(t, filepath.Join(dir, restoreFailedName(later))+"-shm", filepath.Join(dir, restoreAsideName(later)))
}

// The configured path is a link, and an earlier version left the journal next to
// the link. The copy of the database holds all member and bank data in clear
// text: it must lie next to the database, never in the folder of the link, which
// the user did not choose for the database and which may be a cloud folder. The
// journal files stay where they are, and the notice names both places.
func TestJournalAsideNextToLinkKeepsCopyNextToDatabase(t *testing.T) {
	eachLink(t, func(t *testing.T, link, target string) {
		linkDir, targetDir := filepath.Dir(link), filepath.Dir(target)
		writePartlyCheckpointed(t, target, link+asideSuffix)
		before, wal := string(readFile(t, target)), string(readFile(t, link+asideSuffix+"-wal"))
		linksBefore := folderState(t, linkDir)

		if err := RecoverInterruptedRestore(link, expiryNow); err != nil {
			t.Fatal(err)
		}
		assertNoAside(t, link)
		assertLink(t, link, target)
		keptMain := filepath.Join(targetDir, restoreAsideName(expiryNow))
		keptWAL := filepath.Join(linkDir, restoreAsideName(expiryNow)) + "-wal"
		keptSHM := filepath.Join(linkDir, restoreAsideName(expiryNow)) + "-shm"
		assertFolder(t, targetDir, map[string]string{"club.db": before, restoreAsideName(expiryNow): before})
		// Next to the link: only the journal files, under their new names.
		wantLinks := maps.Clone(linksBefore)
		delete(wantLinks, asideName+"-wal")
		delete(wantLinks, asideName+"-shm")
		wantLinks[filepath.Base(keptWAL)] = wal
		wantLinks[filepath.Base(keptSHM)] = linksBefore[asideName+"-shm"]
		assertFolder(t, linkDir, wantLinks)
		if info, err := os.Stat(keptMain); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("mode of the kept database file: %v, %v; want 0600", info.Mode().Perm(), err)
		}
		if got := markersOfPair(t, keptMain, keptWAL); !slices.Equal(got, previousMarkers) {
			t.Errorf("users in the kept pair: %v, want %v", got, previousMarkers)
		}

		got := noticesOf(t, link)
		if len(got) != 1 || got[0].ID != restoreAsideName(expiryNow) || got[0].Kind != noticeJournalAside ||
			!got[0].DeleteAfter.Equal(expiryNow.Add(preRestoreRetention)) {
			t.Fatalf("notices %+v, want one for the journal aside", got)
		}
		files := got[0].Files
		if len(files) != 3 || !dbpkg.SameFile(files[0], keptMain) || files[1] != keptWAL || files[2] != keptSHM {
			t.Errorf("files %v, want the copy next to the database and the journal files next to the link", files)
		}

		// Both places expire, but not earlier.
		_ = startApp(t, link, expiryNow.Add(preRestoreRetention-time.Hour)).Close()
		assertFiles(t, map[string]string{keptMain: before, keptWAL: wal})
		_ = startApp(t, link, expiryNow.Add(preRestoreRetention+time.Hour)).Close()
		assertMissing(t, keptMain, keptWAL, keptSHM)
		if got := noticesOf(t, link); len(got) != 0 {
			t.Errorf("notices after the files expired: %+v", got)
		}
	})
}

// The link lies in the folder of the database under another name. The copy is
// named after the database, the journal files after the link, and the notice
// finds both.
func TestJournalAsideNextToLinkInTheFolderOfTheDatabase(t *testing.T) {
	dir := t.TempDir()
	target, link := filepath.Join(dir, "club.db"), filepath.Join(dir, "verein.db")
	symlink(t, "club.db", link)
	writePartlyCheckpointed(t, target, link+asideSuffix)
	before, wal := string(readFile(t, target)), string(readFile(t, link+asideSuffix+"-wal"))

	if err := RecoverInterruptedRestore(link, expiryNow); err != nil {
		t.Fatal(err)
	}
	stamp := ".restore-aside-" + expiryNow.UTC().Format(copyStampLayout)
	keptMain, keptWAL := target+stamp, link+stamp+"-wal"
	assertFiles(t, map[string]string{target: before, keptMain: before, keptWAL: wal})
	assertMissing(t, link+stamp, link+asideSuffix+"-wal", link+asideSuffix+"-shm")
	if got := noticesOf(t, link); len(got) != 1 || got[0].Kind != noticeJournalAside ||
		!slices.Equal(got[0].Files, []string{keptMain, keptWAL, link + stamp + "-shm"}) {
		t.Errorf("notices %+v, want one for the copy and the journal files", got)
	}
	_ = startApp(t, link, expiryNow.Add(preRestoreRetention+time.Hour)).Close()
	assertMissing(t, keptMain, keptWAL, link+stamp+"-shm")
}

// The time stamp must be free in both folders (freeAsidePaths). A name that is
// taken in only one of them, next to the link or next to the database, is never
// written over: a kept -wal may hold the last changes. The copy and the journal
// files both get the next time stamp, so that they still go together.
func TestJournalAsideNextToLinkSkipsStampTakenInOneFolder(t *testing.T) {
	stamp := func(at time.Time) string { return ".restore-aside-" + at.UTC().Format(copyStampLayout) }
	for name, taken := range map[string]func(link, target string) string{
		"journal next to the link":  func(link, _ string) string { return link + stamp(expiryNow) + "-wal" },
		"copy next to the database": func(_, target string) string { return target + stamp(expiryNow) },
	} {
		test := func(t *testing.T, link, target string) {
			writePartlyCheckpointed(t, target, link+asideSuffix)
			before, wal := string(readFile(t, target)), string(readFile(t, link+asideSuffix+"-wal"))
			shm := string(readFile(t, link+asideSuffix+"-shm"))
			occupied := taken(link, target)
			writeFiles(t, map[string]string{occupied: "kept earlier"})

			if err := RecoverInterruptedRestore(link, expiryNow); err != nil {
				t.Fatal(err)
			}
			assertNoAside(t, link)
			assertLink(t, link, target)
			next := stamp(expiryNow.Add(time.Millisecond))
			keptMain, keptWAL, keptSHM := target+next, link+next+"-wal", link+next+"-shm"
			assertFiles(t, map[string]string{occupied: "kept earlier", target: before, keptMain: before, keptWAL: wal, keptSHM: shm})
			// Nothing else got the time stamp that was taken, in either folder.
			for _, base := range []string{link + stamp(expiryNow), target + stamp(expiryNow)} {
				for _, suffix := range dbFileSuffixes {
					if base+suffix != occupied {
						assertMissing(t, base+suffix)
					}
				}
			}
			if got := markersOfPair(t, keptMain, keptWAL); !slices.Equal(got, previousMarkers) {
				t.Errorf("users in the kept pair: %v, want %v", got, previousMarkers)
			}

			got := noticesOf(t, link)
			if len(got) != 1 || got[0].ID != filepath.Base(keptMain) || got[0].Kind != noticeJournalAside {
				t.Fatalf("notices %+v, want one for the pair with the next time stamp", got)
			}
			files := got[0].Files
			if len(files) != 3 || !dbpkg.SameFile(files[0], keptMain) || files[1] != keptWAL || files[2] != keptSHM {
				t.Errorf("files %v, want %v", files, []string{keptMain, keptWAL, keptSHM})
			}
		}
		t.Run(name, func(t *testing.T) {
			// The link in a folder of its own, under the name of the database.
			eachLink(t, test)
			// The link in the folder of the database. It has another name there,
			// so the two names still differ and each can be taken on its own.
			// Without a link there is only one name, and nothing to tell apart.
			t.Run("same folder", func(t *testing.T) {
				dir := t.TempDir()
				target, link := filepath.Join(dir, "club.db"), filepath.Join(dir, "verein.db")
				symlink(t, "club.db", link)
				test(t, link, target)
			})
		})
	}
}

// With a link, too, nothing is half done if the copy or a rename fails: no copy
// is left in either folder, the journal stays next to the link, and the next
// start tries again.
func TestKeepingJournalAsideNextToLinkFails(t *testing.T) {
	for name, breakIt := range map[string]func(t *testing.T){
		"copy": func(t *testing.T) {
			old := keepDatabaseCopy
			keepDatabaseCopy = func(string, string) error { return errors.New("disk full") }
			t.Cleanup(func() { keepDatabaseCopy = old })
		},
		"rename": func(t *testing.T) {
			failRename(t, func(from, _ string) bool { return from == asideName+"-shm" })
		},
	} {
		t.Run(name, func(t *testing.T) {
			eachLink(t, func(t *testing.T, link, target string) {
				linkDir, targetDir := filepath.Dir(link), filepath.Dir(target)
				writePartlyCheckpointed(t, target, link+asideSuffix)
				before := string(readFile(t, target))
				links, targets := folderState(t, linkDir), folderState(t, targetDir)
				worksRename, worksCopy := renameFile, keepDatabaseCopy
				breakIt(t)

				err := RecoverInterruptedRestore(link, expiryNow)
				if err == nil || errors.Is(err, ErrPreviousDatabaseAside) {
					t.Errorf("error %v, want one that does not keep the database closed", err)
				}
				assertFolder(t, linkDir, links)
				assertFolder(t, targetDir, targets)
				if got := noticesOf(t, link); len(got) != 0 {
					t.Errorf("notices %+v, want none", got)
				}

				renameFile, keepDatabaseCopy = worksRename, worksCopy
				if err := RecoverInterruptedRestore(link, expiryNow); err != nil {
					t.Fatal(err)
				}
				assertNoAside(t, link)
				assertFolder(t, targetDir, map[string]string{"club.db": before, restoreAsideName(expiryNow): before})
				if got := noticesOf(t, link); len(got) != 1 || len(got[0].Files) != 3 {
					t.Errorf("notices %+v, want one for the pair", got)
				}
			})
		})
	}
}

// A start that was cut off after the copy of the database file, before the
// journal got its name, leaves a copy without a journal. It is no notice, and
// the next start keeps the journal with a copy of its own.
func TestKeepingJournalAsideCutOffAfterCopy(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "club.db")
	writePartlyCheckpointed(t, dbPath, dbPath+asideSuffix)
	before := string(readFile(t, dbPath))
	lone := filepath.Join(filepath.Dir(dbPath), restoreAsideName(expiryNow))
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
	if n := resp.Notices[0]; n.ID != filepath.Base(keptMain) || n.Kind != noticeJournalAside || !slices.Equal(n.Files, []string{keptMain, keptWAL, keptMain + "-shm"}) ||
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
		if n.ID != filepath.Base(n.Files[0]) || !strings.HasPrefix(n.ID, "club.db.restore-failed-") {
			t.Errorf("id %q, want the name of the copy of the database, without its folder", n.ID)
		}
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
		t.Fatal(err)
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
