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

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Tests of a database path that is a symbolic link (#595). On Windows, creating
// one needs the developer mode; without it these tests fail.

var linkKinds = []string{"absolute", "relative", "chain"}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func relativeTo(t *testing.T, dir, target string) string {
	t.Helper()
	rel, err := filepath.Rel(dir, target)
	if err != nil {
		t.Fatal(err)
	}
	return rel
}

// makeLink creates a link club.db to target in a folder of its own.
func makeLink(t *testing.T, kind, target string) string {
	t.Helper()
	dir := t.TempDir()
	link := filepath.Join(dir, "club.db")
	switch kind {
	case "absolute":
		symlink(t, target, link)
	case "relative":
		symlink(t, relativeTo(t, dir, target), link)
	case "chain":
		middle := filepath.Join(t.TempDir(), "middle.db")
		symlink(t, relativeTo(t, filepath.Dir(middle), target), middle)
		symlink(t, "next.db", link)
		symlink(t, middle, filepath.Join(dir, "next.db"))
	}
	return link
}

// eachLink runs test with every kind of link to a target club.db that does not
// exist yet.
func eachLink(t *testing.T, test func(t *testing.T, link, target string)) {
	for _, kind := range linkKinds {
		t.Run(kind, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "club.db")
			test(t, makeLink(t, kind, target), target)
		})
	}
}

// folderState returns what is in the folder: the content of each file and
// where each link leads.
func folderState(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	state := map[string]string{}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if entry.Type()&os.ModeSymlink != 0 {
			to, err := os.Readlink(path)
			if err != nil {
				t.Fatal(err)
			}
			state[entry.Name()] = "link to " + to
			continue
		}
		state[entry.Name()] = string(readFile(t, path))
	}
	return state
}

func assertFolder(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	got := folderState(t, dir)
	if !maps.Equal(got, want) {
		t.Errorf("the folder changed: files %v, want %v (or other content)",
			slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
	}
}

// assertLink checks that link is still a link and leads to target.
func assertLink(t *testing.T, link, target string) {
	t.Helper()
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatalf("the link is gone: %v", err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link was replaced by a file")
	}
	if !dbpkg.SameFile(link, target) {
		t.Error("the link does not lead to the database at its target")
	}
}

// linkedEnv is an app whose configured path is a link to its database.
func linkedEnv(t *testing.T, kind string) (e *restoreEnv, link string) {
	t.Helper()
	e = newRestoreEnv(t)
	link = makeLink(t, kind, e.dbPath)
	e.mustSwitch(t, link)
	return e, link
}

// closeDB closes the database of the app, as if it could not be opened.
func (e *restoreEnv) closeDB(t *testing.T) {
	t.Helper()
	if err := e.api.conn.Close(); err != nil {
		t.Fatal(err)
	}
	e.api.conn, e.api.st = nil, nil
}

func (e *restoreEnv) restoreOther(t *testing.T) {
	t.Helper()
	if status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, backupDB(t, "restored@example.org")})); status != http.StatusOK {
		t.Fatalf("status %d: %s", status, resp.Error)
	}
}

// Point 1: the only copy is aside next to the target.
func TestLinkMovesPreviousDatabaseBackAtTarget(t *testing.T) {
	for name, open := range map[string]func(t *testing.T, link string) *sql.DB{
		"start":  func(t *testing.T, link string) *sql.DB { return startApp(t, link, time.Now()) },
		"switch": func(t *testing.T, link string) *sql.DB { return closedEnv(t).mustSwitch(t, link) },
	} {
		t.Run(name, func(t *testing.T) {
			eachLink(t, func(t *testing.T, link, target string) {
				writePrevious(t, target+asideSuffix, target+asideSuffix)
				if got := markersIn(t, open(t, link)); !slices.Equal(got, previousMarkers) {
					t.Errorf("users %v, want %v", got, previousMarkers)
				}
				assertNoAside(t, target)
				assertLink(t, link, target)
			})
		})
	}
	t.Run("restore", func(t *testing.T) {
		eachLink(t, func(t *testing.T, link, target string) {
			writePrevious(t, target+asideSuffix, target+asideSuffix)
			e := closedEnv(t)
			e.api.cfg.DatabasePath = link
			e.restoreOther(t)
			e.dbPath = target
			copies := e.preRestoreCopies(t)
			if len(copies) != 1 {
				t.Fatalf("copies next to the target: %v, want one", copies)
			}
			if got := markersInFile(t, copies[0]); !slices.Equal(got, previousMarkers) {
				t.Errorf("the copy holds %v, want %v", got, previousMarkers)
			}
			assertLink(t, link, target)
		})
	})
}

// If the only copy cannot be moved back, nothing is created next to it, or it
// would expire.
func TestLinkOpensNothingWhileThePreviousDatabaseIsAside(t *testing.T) {
	eachLink(t, func(t *testing.T, link, target string) {
		writePrevious(t, target+asideSuffix, target+asideSuffix)
		failRename(t, func(from, _ string) bool { return strings.HasPrefix(from, asideName) })
		want := folderState(t, filepath.Dir(target))
		assertNothingOpens(t, link)
		assertFolder(t, filepath.Dir(target), want)
	})
}

// Point 2: a restore replaces the database at the target, not the link.
func TestRestoreThroughLinkKeepsLink(t *testing.T) {
	for _, kind := range linkKinds {
		t.Run(kind, func(t *testing.T) {
			e, link := linkedEnv(t, kind)
			linkFolder := folderState(t, filepath.Dir(link))
			rec := httptest.NewRecorder()
			e.router.ServeHTTP(rec, e.restoreRequest(t, zipOf(t, zipEntry{backupEntry, backupDB(t, "restored@example.org")})))
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			assertLink(t, link, e.dbPath)
			if got := e.markers(t); !slices.Equal(got, []string{"restored@example.org"}) {
				t.Errorf("active database: %v", got)
			}
			// Nothing in clear text next to the link, no old one at the target
			// that nobody knows of.
			assertFolder(t, filepath.Dir(link), linkFolder)
			assertNoAside(t, e.dbPath)
			copies := e.preRestoreCopies(t)
			if len(copies) != 1 {
				t.Fatalf("copies next to the target: %v, want one", copies)
			}
			var resp restoreResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if resp.PreRestoreCopy == nil || !dbpkg.SameFile(resp.PreRestoreCopy.Path, copies[0]) {
				t.Errorf("the answer names %+v, want %s", resp.PreRestoreCopy, copies[0])
			}

			e.closeDB(t)
			conn := startApp(t, link, time.Now())
			if got := markersIn(t, conn); !slices.Equal(got, []string{"restored@example.org"}) {
				t.Errorf("users on the next start: %v", got)
			}
			conn.Close()
			assertExist(t, filepath.Dir(e.dbPath), filepath.Base(copies[0]))
			_ = startApp(t, link, time.Now().Add(preRestoreRetention+time.Hour)).Close()
			assertGone(t, filepath.Dir(e.dbPath), filepath.Base(copies[0]))
		})
	}
}

// A crash during a restore through a link leaves the link alone, and the next
// start finds the previous or the restored database at its target.
func TestCrashDuringRestoreThroughLink(t *testing.T) {
	e, link := linkedEnv(t, "relative")
	images := map[string]string{}
	oldStep := restoreStep
	restoreStep = func(step string) {
		assertLinkOnly(t, link)
		images[step] = crashImage(t, e.dbPath)
	}
	t.Cleanup(func() { restoreStep = oldStep })
	e.restoreOther(t)
	for step, want := range map[string]string{
		"prepared":       "current@example.org",
		"previous aside": "current@example.org",
		"swapped":        "restored@example.org",
		"aside stamped":  "restored@example.org",
	} {
		t.Run(step, func(t *testing.T) {
			image := images[step]
			if image == "" {
				t.Fatal("step not reached")
			}
			link := makeLink(t, "relative", image)
			if got := markersIn(t, startApp(t, link, time.Now())); !slices.Equal(got, []string{want}) {
				t.Errorf("users %v, want %s", got, want)
			}
			assertLink(t, link, image)
			assertNoAside(t, image)
			if entries, err := filepath.Glob(image + ".restore-[0-9]*"); err != nil || len(entries) != 0 {
				t.Errorf("staging files left: %v, %v", entries, err)
			}
		})
	}
}

func assertLinkOnly(t *testing.T, link string) {
	t.Helper()
	for name, content := range folderState(t, filepath.Dir(link)) {
		if !strings.HasPrefix(content, "link to ") {
			t.Errorf("%s was written next to the link", name)
		}
	}
}

// Point 3: a database that is not open has its last changes only in the
// journal at the target.
func TestRestoreThroughLinkCopiesJournal(t *testing.T) {
	eachLink(t, func(t *testing.T, link, target string) {
		writePrevious(t, target, target)
		e := closedEnv(t)
		e.api.cfg.DatabasePath = link
		e.restoreOther(t)
		copies, err := filepath.Glob(filepath.Join(filepath.Dir(target), "club.pre-restore-*.db"))
		if err != nil || len(copies) != 1 {
			t.Fatalf("copies next to the target: %v, %v; want one", copies, err)
		}
		if got := markersInFile(t, copies[0]); !slices.Equal(got, previousMarkers) {
			t.Errorf("the copy holds %v, want %v", got, previousMarkers)
		}
		assertLinkOnly(t, link)
	})
}

// On Windows, earlier versions left the journal next to the link. Its changes
// are taken over before anything uses the database.
func TestJournalNextToLinkIsTakenOver(t *testing.T) {
	assertKept := func(t *testing.T, link, wal string) {
		t.Helper()
		assertMissing(t, link+"-wal")
		copies, err := listCopies(link, &restoreFailedKind)
		if err != nil || len(copies) != 1 {
			t.Fatalf("kept journals next to the link: %+v, %v; want one", copies, err)
		}
		if got := string(readFile(t, filepath.Join(filepath.Dir(link), copies[0].name+"-wal"))); got != wal {
			t.Error("the kept journal has other content")
		}
	}
	eachLink(t, func(t *testing.T, link, target string) {
		writePrevious(t, target, link)
		wal := string(readFile(t, link+"-wal"))
		conn := startApp(t, link, time.Now())
		if got := markersIn(t, conn); !slices.Equal(got, previousMarkers) {
			t.Errorf("users %v, want %v", got, previousMarkers)
		}
		conn.Close()
		assertKept(t, link, wal)
		// The journal holds member data, so it does not stay for good.
		_ = startApp(t, link, time.Now().Add(preRestoreRetention+time.Hour)).Close()
		assertLinkOnly(t, link)
	})
	t.Run("restore", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "club.db")
		link := makeLink(t, "absolute", target)
		writePrevious(t, target, link)
		wal := string(readFile(t, link+"-wal"))
		e := closedEnv(t)
		e.api.cfg.DatabasePath = link
		e.restoreOther(t)
		assertKept(t, link, wal)
		e.dbPath = target
		if copies := e.preRestoreCopies(t); len(copies) != 1 || !slices.Equal(markersInFile(t, copies[0]), previousMarkers) {
			t.Errorf("copies %v, want one with %v", copies, previousMarkers)
		}
	})
}

// What is kept when a journal is taken over holds member data in clear text, so
// it expires next to every link of a chain, and so does the copy of the
// database at the target. Other copies are only the app's next to the
// configured link.
func TestTakenOverJournalExpiresNextToEveryLink(t *testing.T) {
	target := filepath.Join(t.TempDir(), "club.db")
	link := makeLink(t, "chain", target)
	loc, err := dbpkg.Locate(link)
	if err != nil || len(loc.Links) != 3 {
		t.Fatalf("links %v, %v; want three", loc.Links, err)
	}
	for _, at := range loc.Links {
		t.Run(filepath.Base(at), func(t *testing.T) {
			writePrevious(t, target, at)
			before := string(readFile(t, target))
			now := time.Now()
			old := at + restoreOldKind.infix + now.Add(-2*preRestoreRetention).UTC().Format(copyStampLayout)
			if at != link {
				writeFiles(t, map[string]string{old: "x"})
			}
			if got := markersIn(t, startApp(t, link, now)); !slices.Equal(got, previousMarkers) {
				t.Errorf("users %v, want %v", got, previousMarkers)
			}
			kept := func(path string) []dbCopy {
				t.Helper()
				copies, err := listCopies(path, &restoreFailedKind)
				if err != nil {
					t.Fatal(err)
				}
				return copies
			}
			if got := kept(at); len(got) != 1 {
				t.Errorf("kept journals next to the link: %+v, want one", got)
			}
			if got := kept(target); len(got) != 1 || !slices.Equal(got[0].files, []string{got[0].name}) {
				t.Errorf("copies of the database before: %+v, want one", got)
			} else if string(readFile(t, filepath.Join(filepath.Dir(target), got[0].name))) != before {
				t.Error("the copy differs from the database before")
			}

			_ = startApp(t, link, now.Add(preRestoreRetention-time.Hour)).Close()
			if len(kept(at)) != 1 || len(kept(target)) != 1 {
				t.Error("deleted before 30 days")
			}
			_ = startApp(t, link, now.Add(preRestoreRetention+time.Hour)).Close()
			if got := append(kept(at), kept(target)...); len(got) != 0 {
				t.Errorf("not deleted after 30 days: %+v", got)
			}
			if at != link {
				assertExist(t, filepath.Dir(old), filepath.Base(old))
			}
		})
	}
}

// The link leads to a file that is named like a staging file of the database at
// the link. The files next to that one are not staging files.
func TestStagingCleanupSparesFilesOfTheTarget(t *testing.T) {
	dir := t.TempDir()
	const name = "club.db.restore-1234"
	link, target := filepath.Join(dir, "club.db"), filepath.Join(dir, name)
	symlink(t, name, link)
	writePrevious(t, target+asideSuffix, target+asideSuffix)
	stamp := time.Now().UTC().Format(copyStampLayout)
	createFiles(t, dir, name+dbpkg.KeptJournalInfix+stamp, name+"5", name+"5-wal", name+".restore-6")
	RemoveRestoreStaging(link)
	assertExist(t, dir, name+asideSuffix, name+asideSuffix+"-wal", name+dbpkg.KeptJournalInfix+stamp)
	assertGone(t, dir, name+"5", name+"5-wal", name+".restore-6")
	if got := markersIn(t, startApp(t, link, time.Now())); !slices.Equal(got, previousMarkers) {
		t.Errorf("users %v, want %v", got, previousMarkers)
	}
}

// The name of the link begins with that of the target in the same folder. A
// staging file of the link looks like a file of the target then, but is none.
func TestStagingOfLinkNamedAfterTargetIsRemoved(t *testing.T) {
	for _, linkName := range []string{"club.db.sicher", "club.db-sicher"} {
		t.Run(linkName, func(t *testing.T) {
			dir := t.TempDir()
			symlink(t, "club.db", filepath.Join(dir, linkName))
			unfinished := linkName + ".discarded-restore-" + time.Now().UTC().Format(copyStampLayout) + ".tmp"
			gone := []string{linkName + ".restore-1234", linkName + ".restore-1234-wal", unfinished}
			kept := []string{"club.db", "club.db-wal", "club.db.sicher2", linkName + asideSuffix, linkName + ".restore-x"}
			createFiles(t, dir, append(gone, kept...)...)
			// A further name of the database itself is never cleaned up.
			symlink(t, "club.db", filepath.Join(dir, linkName+".restore-5"))

			RemoveRestoreStaging(filepath.Join(dir, linkName))

			assertGone(t, dir, gone...)
			assertExist(t, dir, append(kept, linkName, linkName+".restore-5")...)
		})
	}
}

// The link itself is named like a staging file of the target in the same folder.
// What a restore of an earlier version set aside next to the link, maybe the only
// copy of a previous database, begins like that staging file but is none.
func TestStagingCleanupSparesDatabaseAsideNextToLink(t *testing.T) {
	dir := t.TempDir()
	const linkName = "club.db.restore-7"
	link, target := filepath.Join(dir, linkName), filepath.Join(dir, "club.db")
	symlink(t, "club.db", link)
	writePrevious(t, target, target)
	stamp := time.Now().UTC().Format(copyStampLayout)
	kept := []string{
		linkName + asideSuffix, linkName + asideSuffix + "-wal", linkName + asideSuffix + "-" + stamp,
		linkName + dbpkg.KeptJournalInfix + stamp + "-wal", linkName + ".discarded-restore-" + stamp,
		"club.db.restore-2026-copy",
	}
	gone := []string{
		linkName + ".restore-1234", linkName + ".restore-1234-wal",
		linkName + ".discarded-restore-" + stamp + ".tmp", "club.db.restore-8", "club.db.restore-8-journal",
	}
	createFiles(t, dir, append(slices.Clone(kept), gone...)...)

	RemoveRestoreStaging(link)

	assertExist(t, dir, append(kept, linkName, "club.db")...)
	assertGone(t, dir, gone...)
	if got := markersIn(t, startApp(t, link, time.Now())); !slices.Equal(got, previousMarkers) {
		t.Errorf("users %v, want %v", got, previousMarkers)
	}
}

// A journal next to the link that cannot be taken over keeps everything
// closed and unchanged.
func TestForeignJournalNextToLinkChangesNothing(t *testing.T) {
	eachLink(t, func(t *testing.T, link, target string) {
		writePrevious(t, target, link)
		// The database went on without the journal.
		setModTime(t, target, time.Now().Add(time.Hour))
		linkFolder, folder := folderState(t, filepath.Dir(link)), folderState(t, filepath.Dir(target))
		if err := RecoverInterruptedRestore(link, time.Now()); err != nil {
			t.Fatal(err)
		}
		if conn, err := dbpkg.Open(context.Background(), link); !errors.Is(err, dbpkg.ErrLinkJournal) {
			if err == nil {
				conn.Close()
			}
			t.Errorf("start: error %v, want ErrLinkJournal", err)
		}
		e := closedEnv(t)
		if rec := e.switchTo(t, link); rec.Code != http.StatusInternalServerError {
			t.Errorf("switch: %d %s", rec.Code, rec.Body)
		}
		e.api.cfg.DatabasePath = link
		status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, backupDB(t, "restored@example.org")}))
		wantCode(t, status, resp, http.StatusInternalServerError, "RESTORE_FAILED")
		assertFolder(t, filepath.Dir(link), linkFolder)
		assertFolder(t, filepath.Dir(target), folder)
	})
}

// A link that cannot be followed is refused, and nothing is created or moved.
func TestLinkThatLeadsNowhereIsRefused(t *testing.T) {
	for name, prepare := range map[string]func(t *testing.T, link string){
		"circle": func(t *testing.T, link string) {
			symlink(t, "other.db", link)
			symlink(t, "club.db", filepath.Join(filepath.Dir(link), "other.db"))
		},
		"itself": func(t *testing.T, link string) { symlink(t, "club.db", link) },
		"folder missing": func(t *testing.T, link string) {
			symlink(t, filepath.Join("missing", "club.db"), link)
		},
		"folder is a file": func(t *testing.T, link string) {
			writeFiles(t, map[string]string{filepath.Join(filepath.Dir(link), "file"): "x"})
			symlink(t, filepath.Join("file", "club.db"), link)
		},
		"folder of the second link missing": func(t *testing.T, link string) {
			symlink(t, "other.db", link)
			symlink(t, filepath.Join("missing", "club.db"), filepath.Join(filepath.Dir(link), "other.db"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			link := filepath.Join(dir, "club.db")
			prepare(t, link)
			createFiles(t, dir, "club.db.restore-1234", asideName, restoreOldName(time.Now().Add(-2*preRestoreRetention)))
			want := folderState(t, dir)

			if err := RecoverInterruptedRestore(link, time.Now()); !errors.Is(err, dbpkg.ErrLink) {
				t.Errorf("start: error %v, want ErrLink", err)
			}
			RemoveRestoreStaging(link)
			e := newRestoreEnv(t)
			RemoveExpiredCopies(context.Background(), e.api.conn, link, time.Now())
			if rec := e.switchTo(t, link); rec.Code != http.StatusInternalServerError {
				t.Errorf("switch: %d %s", rec.Code, rec.Body)
			}
			e.assertUntouched(t)
			if got := validateSQLitePath(link); got.Valid {
				t.Error("the path check accepts the link")
			}
			e.closeDB(t)
			e.api.cfg.DatabasePath = link
			status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, backupDB(t, "restored@example.org")}))
			wantCode(t, status, resp, http.StatusInternalServerError, "RESTORE_FAILED")
			assertFolder(t, dir, want)
		})
	}
}

// A link to a folder without a database creates the database at its target.
func TestLinkToMissingFileCreatesDatabaseAtTarget(t *testing.T) {
	eachLink(t, func(t *testing.T, link, target string) {
		if got := validateSQLitePath(link); !got.Valid {
			t.Error("the path check refuses the link")
		}
		assertMissing(t, target)
		closedEnv(t).mustSwitch(t, link)
		assertLink(t, link, target)
		assertLinkOnly(t, link)
	})
}

// An earlier version moved the link itself aside and was cut off.
func TestLinkMovedAsideByEarlierVersionComesBack(t *testing.T) {
	for name, open := range map[string]func(t *testing.T, link string) *sql.DB{
		"start":  func(t *testing.T, link string) *sql.DB { return startApp(t, link, time.Now()) },
		"switch": func(t *testing.T, link string) *sql.DB { return closedEnv(t).mustSwitch(t, link) },
	} {
		for _, journals := range []string{"target", "link"} {
			t.Run(name+", journal at the "+journals, func(t *testing.T) {
				eachLink(t, func(t *testing.T, link, target string) {
					at := target
					if journals == "link" { // as on Windows
						at = link + asideSuffix
					}
					writePrevious(t, target, at)
					if err := os.Rename(link, link+asideSuffix); err != nil {
						t.Fatal(err)
					}
					if got := markersIn(t, open(t, link)); !slices.Equal(got, previousMarkers) {
						t.Errorf("users %v, want %v", got, previousMarkers)
					}
					assertLink(t, link, target)
					assertNoAside(t, link)
				})
			})
		}
	}

	// The drive of the target is not there: the link comes back, but no empty
	// database takes its place.
	t.Run("target not reachable", func(t *testing.T) {
		link := filepath.Join(t.TempDir(), "club.db")
		symlink(t, filepath.Join(t.TempDir(), "drive", "club.db"), link+asideSuffix)
		if rec := closedEnv(t).switchTo(t, link); rec.Code != http.StatusInternalServerError {
			t.Errorf("switch: %d %s", rec.Code, rec.Body)
		}
		assertLinkOnly(t, link)
	})

	// The upload was prepared next to the link while the link was aside. The
	// restore stops; the next one works at the target.
	t.Run("restore", func(t *testing.T) {
		eachLink(t, func(t *testing.T, link, target string) {
			writePrevious(t, target, target)
			if err := os.Rename(link, link+asideSuffix); err != nil {
				t.Fatal(err)
			}
			e := closedEnv(t)
			e.api.cfg.DatabasePath = link
			status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, backupDB(t, "restored@example.org")}))
			wantCode(t, status, resp, http.StatusConflict, "RESTORE_DATABASE_SWITCHED")
			assertLink(t, link, target)
			assertLinkOnly(t, link)
			e.restoreOther(t)
			assertLink(t, link, target)
			assertLinkOnly(t, link)
		})
	})
}

// A database aside next to the link may be the only copy too: while there is
// none at the target, no empty one is created.
func TestDatabaseAsideNextToLinkIsNotIgnored(t *testing.T) {
	eachLink(t, func(t *testing.T, link, target string) {
		writePrevious(t, link+asideSuffix, link+asideSuffix)
		want := folderState(t, filepath.Dir(link))
		assertNothingOpens(t, link)
		assertMissing(t, target)
		assertFolder(t, filepath.Dir(link), want)
	})
	t.Run("with a database at the target", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "club.db")
		link := makeLink(t, "relative", target)
		writePrevious(t, target, target)
		createFiles(t, filepath.Dir(link), asideName)
		_ = startApp(t, link, time.Now()).Close()
		assertNoAside(t, link)
		assertLink(t, link, target)
		_ = startApp(t, link, time.Now().Add(preRestoreRetention+time.Hour)).Close()
		assertLinkOnly(t, link)
	})
}

// Copies earlier versions left next to the link follow the same rules.
func TestCopiesNextToLinkExpire(t *testing.T) {
	now := time.Now()
	old, fresh := now.Add(-preRestoreRetention-time.Hour), now.Add(-time.Hour)
	eachLink(t, func(t *testing.T, link, target string) {
		writePrevious(t, target, target)
		expired := []string{restoreOldName(old), restoreFailedName(old) + "-wal", discardedRestoreName(old), preUUIDName(old),
			filepath.Base(preRestorePath(link, old))}
		kept := []string{restoreOldName(fresh), filepath.Base(preRestorePath(link, fresh)), "other.db"}
		for _, dir := range []string{filepath.Dir(link), filepath.Dir(target)} {
			createFiles(t, dir, append(append([]string{"club.db.restore-1234"}, expired...), kept...)...)
		}
		conn := startApp(t, link, now)
		for _, dir := range []string{filepath.Dir(link), filepath.Dir(target)} {
			assertGone(t, dir, append([]string{"club.db.restore-1234"}, expired...)...)
			assertExist(t, dir, kept...)
		}
		conn.Close()

		// A restore keeps only its own pre-restore copy.
		e := closedEnv(t)
		e.mustSwitch(t, link)
		e.restoreOther(t)
		assertGone(t, filepath.Dir(link), filepath.Base(preRestorePath(link, fresh)))
		assertGone(t, filepath.Dir(target), filepath.Base(preRestorePath(target, fresh)))
	})
}

// A link may lead to a file that looks like a copy of the database at the
// link. It is the database in use and never cleaned up.
func TestLinkToFileNamedLikeACopy(t *testing.T) {
	old := time.Now().Add(-2 * preRestoreRetention)
	for _, name := range []string{asideName, "club.db.restore-1234", restoreOldName(old), preUUIDName(old),
		filepath.Base(preRestorePath("club.db", old))} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			link, target := filepath.Join(dir, "club.db"), filepath.Join(dir, name)
			symlink(t, name, link)
			writePrevious(t, target, target)
			for range 2 {
				conn := startApp(t, link, time.Now())
				if got := markersIn(t, conn); !slices.Equal(got, previousMarkers) {
					t.Errorf("users %v, want %v", got, previousMarkers)
				}
				conn.Close()
			}
			e := closedEnv(t)
			e.mustSwitch(t, link)
			e.restoreOther(t)
			assertLink(t, link, target)
			if got := e.markers(t); !slices.Equal(got, []string{"restored@example.org"}) {
				t.Errorf("active database: %v", got)
			}
		})
	}
}

// While the app runs, the link is turned to another database. A restore must
// not replace that one: the copy would be of the database in use.
func TestRestoreRefusesWhenLinkMovedOn(t *testing.T) {
	setup := func(t *testing.T) (e *restoreEnv, other string, turn func()) {
		e, link := linkedEnv(t, "absolute")
		other = filepath.Join(t.TempDir(), "club.db")
		writePrevious(t, other, other)
		return e, other, func() {
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
			symlink(t, other, link)
		}
	}
	check := func(t *testing.T, e *restoreEnv, other string, want map[string]string) {
		t.Helper()
		status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, backupDB(t, "restored@example.org")}))
		if status == http.StatusOK || !strings.Contains(resp.Error, "nothing was changed") {
			t.Errorf("status %d: %s", status, resp.Error)
		}
		e.assertUntouched(t)
		assertFolder(t, filepath.Dir(other), want)
		if copies := e.preRestoreCopies(t); len(copies) != 0 {
			t.Errorf("copies: %v", copies)
		}
	}
	t.Run("before the restore", func(t *testing.T) {
		e, other, turn := setup(t)
		turn()
		check(t, e, other, folderState(t, filepath.Dir(other)))
	})
	t.Run("while the upload is checked", func(t *testing.T) {
		e, other, turn := setup(t)
		beforeRestorePause = turn
		t.Cleanup(func() { beforeRestorePause = nil })
		check(t, e, other, folderState(t, filepath.Dir(other)))
	})
}
