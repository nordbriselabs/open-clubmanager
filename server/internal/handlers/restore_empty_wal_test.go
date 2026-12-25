package handlers

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Tests of a journal aside next to a database whose own -wal is empty (#696). A
// start empties the -wal, and a kill leaves it there with its -shm. The empty
// file holds no changes, so it must not keep the journal aside from coming back.

// emptiedIndex returns the -shm of a database whose -wal was just emptied, as a
// kill leaves it.
func emptiedIndex(t *testing.T) string {
	t.Helper()
	src := filepath.Join(t.TempDir(), "src.db")
	conn, err := dbpkg.Open(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	insertMarker(t, conn, previousMarkers[0])
	execAll(t, conn, `PRAGMA wal_checkpoint(TRUNCATE)`)
	if wal := readFile(t, src+"-wal"); len(wal) != 0 {
		t.Fatalf("the -wal has %d bytes, want an empty one", len(wal))
	}
	index := string(readFile(t, src+"-shm"))
	if index == "" {
		t.Fatal("the -shm is empty, the test needs a real one")
	}
	return index
}

// asideNextTo writes a database whose last user is only in the -wal aside,
// which belongs to it, and next to the database the files own, by suffix.
func asideNextTo(t *testing.T, own map[string]string) string {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "club.db")
	writePrevious(t, dbPath, dbPath+asideSuffix)
	for suffix, data := range own {
		writeFiles(t, map[string]string{dbPath + suffix: data})
	}
	if belongs, err := journalBelongs(dbPath, dbPath+asideSuffix, "-wal"); err != nil || !belongs {
		t.Fatalf("journalBelongs: %v, %v; the test needs a -wal that belongs to the database", belongs, err)
	}
	return dbPath
}

func TestEmptyOwnWALDoesNotKeepJournalAside(t *testing.T) {
	index := emptiedIndex(t)
	for name, own := range map[string]map[string]string{
		"empty -wal":          {"-wal": ""},
		"empty -wal and -shm": {"-wal": "", "-shm": index},
		"-shm alone":          {"-shm": index},
	} {
		t.Run(name, func(t *testing.T) {
			dbPath := asideNextTo(t, own)
			assertComesBack(t, dbPath)

			before := folderState(t, filepath.Dir(dbPath))
			if err := RecoverInterruptedRestore(dbPath, expiryNow); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"club.db": before["club.db"], "club.db-wal": before[asideName+"-wal"]}
			if ownIndex, ok := own["-shm"]; ok {
				// Nothing with content is written over: the -shm aside gets a
				// time stamp. SQLite builds the index again either way.
				want["club.db-shm"] = ownIndex
				want[restoreFailedName(expiryNow)+"-shm"] = before[asideName+"-shm"]
			} else {
				want["club.db-shm"] = before[asideName+"-shm"]
			}
			assertFolder(t, filepath.Dir(dbPath), want)
			if got := noticesOf(t, dbPath); len(got) != 0 {
				t.Errorf("notices %+v, want none", got)
			}
		})
	}
}

// A database that is not in WAL mode gets its rollback journal back, too.
func TestEmptyOwnWALDoesNotKeepRollbackJournalAside(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "club.db")
	writeFiles(t, map[string]string{dbPath: "previous", dbPath + "-wal": "", dbPath + asideSuffix + "-journal": "old journal"})
	if err := RecoverInterruptedRestore(dbPath, expiryNow); err != nil {
		t.Fatal(err)
	}
	assertFolder(t, filepath.Dir(dbPath), map[string]string{"club.db": "previous", "club.db-journal": "old journal"})
}

// Files that can hold changes, or whose content is not known, still keep the
// journal aside, also if it belongs to the database. It gets a time stamp and a
// copy of the database, and the files in the way stay as they are.
func TestOwnJournalStillKeepsJournalAside(t *testing.T) {
	for name, own := range map[string]map[string]string{
		"-wal with content":             {"-wal": "own wal"},
		"-wal with content and -shm":    {"-wal": "own wal", "-shm": "own index"},
		"empty -journal":                {"-journal": ""},
		"-journal with content":         {"-journal": "own journal"},
		"empty -wal and empty -journal": {"-wal": "", "-journal": ""},
	} {
		t.Run(name, func(t *testing.T) {
			dbPath := asideNextTo(t, own)
			assertKeptAside(t, dbPath)
		})
	}
	t.Run("-wal that is a link to an empty file", func(t *testing.T) {
		dbPath := asideNextTo(t, nil)
		empty := filepath.Join(t.TempDir(), "empty")
		writeFiles(t, map[string]string{empty: ""})
		symlink(t, empty, dbPath+"-wal")
		assertKeptAside(t, dbPath)
	})
}

// assertKeptAside checks that a start gives the journal files aside a time
// stamp together with a copy of the database, and changes nothing else.
func assertKeptAside(t *testing.T, dbPath string) {
	t.Helper()
	dir := filepath.Dir(dbPath)
	want := folderState(t, dir)
	kept := restoreAsideName(expiryNow)
	want[kept] = want["club.db"]
	for _, suffix := range []string{"-wal", "-shm"} {
		want[kept+suffix] = want[asideName+suffix]
		delete(want, asideName+suffix)
	}
	if err := RecoverInterruptedRestore(dbPath, expiryNow); err != nil {
		t.Fatal(err)
	}
	assertFolder(t, dir, want)
	if got := noticesOf(t, dbPath); len(got) != 1 || got[0].Kind != noticeJournalAside {
		t.Errorf("notices %+v, want one for the journal aside", got)
	}
}

// The database was written to without the journal: next to an empty -wal it
// does not come back either, and the empty file stays.
func TestForeignJournalStaysAsideNextToEmptyWAL(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "club.db")
	writePartlyCheckpointed(t, dbPath, dbPath+asideSuffix)
	writeFiles(t, map[string]string{dbPath + "-wal": "", dbPath + "-shm": emptiedIndex(t)})
	assertKeptAside(t, dbPath)
}

// The empty -wal cannot be removed, or the journal cannot be moved back. The
// database lacks changes then and must not be opened. The journal stays aside,
// and the next start tries again.
func TestJournalStaysAsideIfEmptyWALCannotMakeRoom(t *testing.T) {
	for name, tc := range map[string]struct {
		breakIt func(t *testing.T)
		gone    string // removed before the failure; it was empty
	}{
		"remove": {func(t *testing.T) { failRemove(t, "club.db-wal") }, ""},
		"move back": {func(t *testing.T) {
			failRename(t, func(from, _ string) bool { return from == asideName+"-wal" })
		}, "club.db-wal"},
	} {
		t.Run(name, func(t *testing.T) {
			dbPath := asideNextTo(t, map[string]string{"-wal": "", "-shm": emptiedIndex(t)})
			want := folderState(t, filepath.Dir(dbPath))
			if tc.gone != "" {
				delete(want, tc.gone)
			}
			worksRemove, worksRename := removeFile, renameFile
			tc.breakIt(t)
			assertNothingOpens(t, dbPath)
			assertFolder(t, filepath.Dir(dbPath), want)

			removeFile, renameFile = worksRemove, worksRename
			assertComesBack(t, dbPath)
		})
	}
}

// Only a -shm is aside. It holds no changes, so the empty -wal does not have to
// make room for it, and nothing keeps the database closed.
func TestIndexAsideAloneLeavesEmptyWAL(t *testing.T) {
	dbPath := asideNextTo(t, map[string]string{"-wal": ""})
	if err := os.Remove(dbPath + asideSuffix + "-wal"); err != nil {
		t.Fatal(err)
	}
	failRemove(t, "club.db-wal")
	want := folderState(t, filepath.Dir(dbPath))
	want[restoreFailedName(expiryNow)+"-shm"] = want[asideName+"-shm"]
	delete(want, asideName+"-shm")
	if err := RecoverInterruptedRestore(dbPath, expiryNow); err != nil {
		t.Fatal(err)
	}
	assertFolder(t, filepath.Dir(dbPath), want)
}

// The journal is back, but the -shm aside, which has another one in its way,
// cannot get its time stamp. It holds no changes and keeps nothing closed.
func TestIndexWithoutStampKeepsNothingClosed(t *testing.T) {
	dbPath := asideNextTo(t, map[string]string{"-wal": "", "-shm": emptiedIndex(t)})
	index := string(readFile(t, dbPath+asideSuffix+"-shm"))
	works := renameFile
	failRename(t, func(from, _ string) bool { return from == asideName+"-shm" })
	if err := RecoverInterruptedRestore(dbPath, expiryNow); err == nil || errors.Is(err, ErrPreviousDatabaseAside) {
		t.Errorf("error %v, want one that does not keep the database closed", err)
	}
	assertFiles(t, map[string]string{dbPath + asideSuffix + "-shm": index})
	assertMissing(t, dbPath+asideSuffix+"-wal")

	renameFile = works
	if got := markersIn(t, startApp(t, dbPath, expiryNow)); !slices.Equal(got, previousMarkers) {
		t.Errorf("users %v, want %v", got, previousMarkers)
	}
	assertNoAside(t, dbPath)
}

// An earlier version left the journal aside and an empty -wal next to a link.
// The journal comes back there, and opening the database takes it over.
func TestEmptyWALNextToLinkDoesNotKeepJournalAside(t *testing.T) {
	eachLink(t, func(t *testing.T, link, target string) {
		writePrevious(t, target, link+asideSuffix)
		writeFiles(t, map[string]string{link + "-wal": ""})
		if got := markersIn(t, startApp(t, link, time.Now())); !slices.Equal(got, previousMarkers) {
			t.Errorf("users %v, want %v", got, previousMarkers)
		}
		assertNoAside(t, link)
		assertLink(t, link, target)
	})
}
