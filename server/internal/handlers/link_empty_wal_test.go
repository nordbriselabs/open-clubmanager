package handlers

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Tests of a journal next to a link whose database has an empty -wal (#692).

// A journal is aside, and both the link and its target have an empty -wal. The
// journal comes back next to the link, and opening the database takes it over.
func TestAsideJournalNextToLinkWithEmptyWALAtTarget(t *testing.T) {
	eachLink(t, func(t *testing.T, link, target string) {
		writePrevious(t, target, link+asideSuffix)
		writeFiles(t, map[string]string{link + "-wal": "", target + "-wal": "", target + "-shm": emptiedIndex(t)})
		if got := markersIn(t, startApp(t, link, time.Now())); !slices.Equal(got, previousMarkers) {
			t.Errorf("users %v, want %v", got, previousMarkers)
		}
		assertNoAside(t, link)
		assertLink(t, link, target)
	})
}

// The database is open, so its -wal is empty but in use, and it is chosen again
// through a link that has a journal next to it. If the journal took the place of
// the -wal, SQLite would go on with the index of the empty one and write over
// it. So the switch is refused, nothing is touched, and the database stays in
// use. Once it is closed, a start takes the journal over.
func TestSwitchToSameFileRefusesLinkJournal(t *testing.T) {
	eachLink(t, func(t *testing.T, link, target string) {
		writePrevious(t, target, link)
		e := closedEnv(t)
		old, err := dbpkg.Open(context.Background(), target)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { old.Close() })
		e.api.conn, e.api.cfg.DatabasePath = old, target
		// Older than the journal, so that its time does not refuse the switch.
		setModTime(t, target, time.Now().Add(-time.Hour))
		ownWAL, err := os.Stat(target + "-wal")
		if err != nil || ownWAL.Size() != 0 {
			t.Fatalf("own -wal: %v, %v; the test needs an empty one", ownWAL, err)
		}
		// Not the -shm, which holds the locks of the open database.
		state := func(dir string) map[string]string {
			files := folderState(t, dir)
			delete(files, "club.db-shm")
			return files
		}
		linkFolder, folder := state(filepath.Dir(link)), state(filepath.Dir(target))

		if rec := e.switchTo(t, link); rec.Code != http.StatusInternalServerError {
			t.Errorf("switch: %d %s, want it refused", rec.Code, rec.Body)
		}
		for dir, want := range map[string]map[string]string{filepath.Dir(link): linkFolder, filepath.Dir(target): folder} {
			got := state(dir)
			for name, content := range want {
				if got[name] != content {
					t.Errorf("%s changed", name)
				}
			}
			if len(got) != len(want) {
				t.Errorf("%d files, want %d", len(got), len(want))
			}
		}
		if now, err := os.Stat(target + "-wal"); err != nil || !os.SameFile(ownWAL, now) {
			t.Errorf("the own -wal was replaced or removed: %v", err)
		}
		if got := e.api.databasePath(); got != target {
			t.Errorf("path %q, want %q", got, target)
		}
		if got := markersIn(t, e.active(t)); !slices.Equal(got, previousMarkers[:1]) {
			t.Errorf("users %v, want %v", got, previousMarkers[:1])
		}

		if err := old.Close(); err != nil {
			t.Fatal(err)
		}
		if got := markersIn(t, startApp(t, link, time.Now())); !slices.Equal(got, previousMarkers) {
			t.Errorf("users after the next start %v, want %v", got, previousMarkers)
		}
	})
}
