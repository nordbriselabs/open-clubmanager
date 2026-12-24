package handlers

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Copies whose time stamp lies in the future: the clock of the computer was
// ahead when they were made. RemoveExpiredCopies gives them the current time.

var in2090 = time.Date(2090, 1, 1, 0, 0, 0, 0, time.UTC)

// writeCopies creates files with the given content, so that a test can tell which
// file ended up where.
func writeCopies(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// assertCopies checks that dir holds exactly these files with this content,
// besides the open database.
func assertCopies(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if name := e.Name(); name == "club.db" || name == "club.db-wal" || name == "club.db-shm" {
			continue
		} else if _, ok := want[name]; !ok {
			t.Errorf("unexpected file %s", name)
		}
	}
	for name, content := range want {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != content {
			t.Errorf("%s holds %q (%v), want %q", name, got, err, content)
		}
	}
}

func TestRestampFutureCopiesOfEveryKind(t *testing.T) {
	for _, kind := range expiringKinds {
		t.Run(kind.what, func(t *testing.T) {
			dir, dbPath, conn := expiryEnv(t)
			old, renamed := kind.fileName(dbPath, in2090), kind.fileName(dbPath, expiryNow)
			writeCopies(t, dir, map[string]string{old: "main", old + "-wal": "wal", old + "-shm": "shm", old + "-journal": "journal"})
			want := map[string]string{renamed: "main", renamed + "-wal": "wal", renamed + "-shm": "shm", renamed + "-journal": "journal"}

			RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
			assertCopies(t, dir, want)

			RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow.Add(preRestoreRetention-time.Second))
			assertCopies(t, dir, want)

			RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow.Add(preRestoreRetention))
			assertCopies(t, dir, nil)
		})
	}
}

// Journal files kept without a main file are a copy too.
func TestRestampJournalFilesWithoutMainFile(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	writeCopies(t, dir, map[string]string{restoreFailedName(in2090) + "-wal": "wal", restoreFailedName(in2090) + "-shm": "shm"})

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	assertCopies(t, dir, map[string]string{restoreFailedName(expiryNow) + "-wal": "wal", restoreFailedName(expiryNow) + "-shm": "shm"})
}

func TestRestampLeavesUpToOneDayAhead(t *testing.T) {
	for _, kind := range expiringKinds {
		t.Run(kind.what, func(t *testing.T) {
			dir, dbPath, conn := expiryEnv(t)
			day := kind.fileName(dbPath, expiryNow.Add(24*time.Hour))
			writeCopies(t, dir, map[string]string{day: "a day"})

			RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
			assertCopies(t, dir, map[string]string{day: "a day"})

			// One second earlier it is more than a day.
			RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow.Add(-time.Second))
			assertCopies(t, dir, map[string]string{kind.fileName(dbPath, expiryNow.Add(-time.Second)): "a day"})
		})
	}
}

// With a slow clock, copies with a right time stamp look as if they were from
// the future. Renamed, they would be deleted on the next start with a right
// clock.
func TestRestampNothingWithSlowClock(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	files := map[string]string{}
	for _, kind := range expiringKinds {
		files[kind.fileName(dbPath, daysAgo(1))] = "main"
		files[kind.fileName(dbPath, daysAgo(1))+"-wal"] = "wal"
	}
	writeCopies(t, dir, files)

	for _, slow := range []time.Time{time.Unix(0, 0), earliestRightClock.Add(-time.Second)} {
		RemoveExpiredCopies(context.Background(), conn, dbPath, slow)
		assertCopies(t, dir, files)
	}
	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
	assertCopies(t, dir, files)
}

func TestRestampKeepsOrderAndOverwritesNothing(t *testing.T) {
	for _, kind := range expiringKinds {
		t.Run(kind.what, func(t *testing.T) {
			dir, dbPath, conn := expiryEnv(t)
			step := kind.step()
			at := func(steps int) string { return kind.fileName(dbPath, expiryNow.Add(time.Duration(steps)*step)) }
			writeCopies(t, dir, map[string]string{
				kind.fileName(dbPath, daysAgo(3)):                   "young",
				at(0):                                               "made now",
				at(2) + "-wal":                                      "made now too",
				kind.fileName(dbPath, in2090):                       "first",
				kind.fileName(dbPath, in2090.Add(step)):             "second",
				kind.fileName(dbPath, in2090.Add(step)) + "-wal":    "second wal",
				kind.fileName(dbPath, in2090.Add(100*24*time.Hour)): "third",
			})

			RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

			assertCopies(t, dir, map[string]string{
				kind.fileName(dbPath, daysAgo(3)): "young",
				at(0):                             "made now",
				at(2) + "-wal":                    "made now too",
				at(3):                             "first",
				at(4):                             "second",
				at(4) + "-wal":                    "second wal",
				at(5):                             "third",
			})
		})
	}
}

// A name counts as taken whatever is there, also a folder or a staging file.
func TestRestampSkipsNamesTakenByOtherThings(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	if err := os.Mkdir(filepath.Join(dir, restoreOldName(expiryNow)), 0o700); err != nil {
		t.Fatal(err)
	}
	createFiles(t, dir, restoreOldName(expiryNow.Add(time.Millisecond))+".tmp", restoreOldName(in2090))

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	assertExist(t, dir, restoreOldName(expiryNow), restoreOldName(expiryNow.Add(time.Millisecond))+".tmp", restoreOldName(expiryNow.Add(2*time.Millisecond)))
	assertGone(t, dir, restoreOldName(in2090))
}

func TestRestampNothingWhileSyncBlockedOrUnknown(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	createClub(t, conn, "TSV")
	files := map[string]string{}
	for _, kind := range expiringKinds {
		files[kind.fileName(dbPath, in2090)] = "main"
		files[kind.fileName(dbPath, in2090)+"-wal"] = "wal"
	}
	writeCopies(t, dir, files)
	if _, err := conn.Exec(`UPDATE sync_club SET restore_blocked = 'unverified'`); err != nil {
		t.Fatal(err)
	}
	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
	assertCopies(t, dir, files)

	RemoveExpiredCopies(context.Background(), nil, dbPath, expiryNow)
	assertCopies(t, dir, files)

	if _, err := conn.Exec(`UPDATE sync_club SET restore_blocked = NULL`); err != nil {
		t.Fatal(err)
	}
	conn.Close() // reading the state fails
	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
	assertCopies(t, dir, files)
}

func TestRestampedPreUUIDCopyStaysUntilMigrated(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	writeCopies(t, dir, map[string]string{preUUIDName(in2090): "main"})
	if _, err := conn.Exec(`CREATE TABLE "Member" (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	later := expiryNow.Add(2 * preRestoreRetention)

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
	RemoveExpiredCopies(context.Background(), conn, dbPath, later)
	assertCopies(t, dir, map[string]string{preUUIDName(expiryNow): "main"})

	if _, err := conn.Exec(`DROP TABLE "Member"`); err != nil {
		t.Fatal(err)
	}
	RemoveExpiredCopies(context.Background(), conn, dbPath, later)
	assertCopies(t, dir, nil)
}

// If one file cannot be renamed, the others go back, copies of that kind made
// later wait, so that the order stays, and other kinds go on.
func TestRestampFailureKeepsFilesTogether(t *testing.T) {
	for _, stuck := range []string{"", "-wal", "-journal"} {
		t.Run("main"+stuck, func(t *testing.T) {
			dir, dbPath, conn := expiryEnv(t)
			first, second := restoreOldName(in2090), restoreOldName(in2090.Add(time.Hour))
			before := map[string]string{
				first: "main", first + "-wal": "wal", first + "-journal": "journal",
				second:              "second",
				preUUIDName(in2090): "other kind",
			}
			writeCopies(t, dir, before)
			failRename(t, func(from, _ string) bool { return from == first+stuck })
			logged := captureLog(t)

			RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

			assertCopies(t, dir, map[string]string{
				first: "main", first + "-wal": "wal", first + "-journal": "journal",
				second:                 "second",
				preUUIDName(expiryNow): "other kind",
			})
			if out := logged.String(); !strings.Contains(out, "could not") || !strings.Contains(out, first) || strings.Contains(out, dir) {
				t.Errorf("log: %q", out)
			}

			renameFile = os.Rename
			next := expiryNow.Add(time.Hour)
			RemoveExpiredCopies(context.Background(), conn, dbPath, next)
			renamed := restoreOldName(next)
			assertCopies(t, dir, map[string]string{
				renamed: "main", renamed + "-wal": "wal", renamed + "-journal": "journal",
				restoreOldName(next.Add(time.Millisecond)): "second",
				preUUIDName(expiryNow):                     "other kind",
			})
		})
	}
}

// cutOffAfter makes every rename after the first n fail, also those that would
// undo the first ones: the files stay as a crash at that point leaves them.
func cutOffAfter(t *testing.T, n int) {
	t.Helper()
	done := 0
	failRename(t, func(_, _ string) bool {
		done++
		return done > n
	})
}

// A renaming cut off half-way is finished on the next start under the name it
// began with. Until then no part of the copy is deleted, however old its new
// name is, and it is not mixed up with journal files of another copy.
func TestRestampCutOffIsFinished(t *testing.T) {
	for _, kind := range expiringKinds {
		for n := 1; n <= 3; n++ {
			t.Run(kind.what, func(t *testing.T) {
				dir, dbPath, conn := expiryEnv(t)
				old, renamed := kind.fileName(dbPath, in2090), kind.fileName(dbPath, expiryNow)
				other := kind.fileName(dbPath, daysAgo(2)) + "-shm"
				writeCopies(t, dir, map[string]string{old: "main", old + "-wal": "wal", old + "-shm": "shm", old + "-journal": "journal", other: "other"})
				cutOffAfter(t, n)
				RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
				assertExist(t, dir, old, renamed+"-wal")

				halfWay := dirContent(t, dir)
				// Neither a slow clock nor a rename that still fails changes
				// anything, and a late start does not delete a part.
				RemoveExpiredCopies(context.Background(), conn, dbPath, time.Unix(0, 0))
				assertCopies(t, dir, halfWay)
				late := expiryNow.Add(preRestoreRetention + time.Hour)
				RemoveExpiredCopies(context.Background(), conn, dbPath, late)
				delete(halfWay, other) // expired
				assertCopies(t, dir, halfWay)

				renameFile = os.Rename
				RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow.Add(time.Hour))
				assertCopies(t, dir, map[string]string{renamed: "main", renamed + "-wal": "wal", renamed + "-shm": "shm", renamed + "-journal": "journal"})

				RemoveExpiredCopies(context.Background(), conn, dbPath, late)
				assertCopies(t, dir, nil)
			})
		}
	}
}

// dirContent returns the files in dir besides the open database.
func dirContent(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, e := range entries {
		if name := e.Name(); name != "club.db" && name != "club.db-wal" && name != "club.db-shm" {
			files[name] = string(readFile(t, filepath.Join(dir, name)))
		}
	}
	return files
}

// A crash before the first or after the last rename leaves only the note.
func TestRestampCutOffBeforeOrAfterRenaming(t *testing.T) {
	old, renamed := restoreOldName(in2090), restoreOldName(expiryNow)
	note := old + restampInfix + expiryNow.Format(copyStampLayout)
	for _, name := range []string{old, renamed} {
		dir, dbPath, conn := expiryEnv(t)
		writeCopies(t, dir, map[string]string{note: "", name: "main", name + "-wal": "wal"})

		RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow.Add(time.Hour))

		assertCopies(t, dir, map[string]string{renamed: "main", renamed + "-wal": "wal"})
	}
}

// If both names of a file are in use, it cannot be told what belongs where:
// nothing is renamed or deleted.
func TestRestampFinishNeverOverwrites(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	old, renamed := restoreOldName(in2090), restoreOldName(daysAgo(40))
	files := map[string]string{
		old + restampInfix + daysAgo(40).Format(copyStampLayout): "",
		old: "main", old + "-wal": "wal", renamed: "foreign",
	}
	writeCopies(t, dir, files)
	logged := captureLog(t)

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	assertCopies(t, dir, files)
	if out := logged.String(); !strings.Contains(out, renamed) || strings.Contains(out, dir) {
		t.Errorf("log: %q", out)
	}
}

// Files that only look like a note are left alone.
func TestRestampIgnoresOtherNotes(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	old := restoreOldName(daysAgo(1))
	files := map[string]string{
		old: "main",
		old + restampInfix + expiryNow.Format(copyStampLayout):                                "not empty",
		old + restampInfix + "20261399-000000.000":                                            "",
		"other" + old + restampInfix + expiryNow.Format(copyStampLayout):                      "",
		"club.db" + restampInfix + expiryNow.Format(copyStampLayout):                          "",
		old + restampInfix + expiryNow.Format(copyStampLayout) + ".bak":                       "",
		old + "-wal" + restampInfix + expiryNow.Add(time.Millisecond).Format(copyStampLayout): "",
	}
	writeCopies(t, dir, files)

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	assertCopies(t, dir, files)
}

// Without the note on disk, a renaming that is cut off could not be finished,
// so it does not begin.
func TestRestampNeedsItsNoteOnDisk(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	old := restoreOldName(in2090)
	files := map[string]string{old: "main", old + "-wal": "wal"}
	writeCopies(t, dir, files)
	before := syncDir
	syncDir = func(string) error { return errors.New("no flush") }
	t.Cleanup(func() { syncDir = before })
	logged := captureLog(t)

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	assertCopies(t, dir, files)
	if out := logged.String(); !strings.Contains(out, "no flush") || strings.Contains(out, dir) {
		t.Errorf("log: %q", out)
	}
}

// A folder or link named like a journal file of the copy cannot be moved along
// safely.
func TestRestampRefusesOddJournalFiles(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	old := restoreOldName(in2090)
	createFiles(t, dir, old)
	if err := os.Mkdir(filepath.Join(dir, old+"-wal"), 0o700); err != nil {
		t.Fatal(err)
	}

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	assertExist(t, dir, old, old+"-wal")
}

// While the main file is still aside, journal files with a time stamp are the
// part of it already renamed (keepLeftovers). It is found by that stamp.
func TestRestampLeavesPartOfDatabaseAside(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	files := map[string]string{"club.db.restore-old": "main", restoreOldName(in2090) + "-wal": "wal"}
	writeCopies(t, dir, files)

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
	assertCopies(t, dir, files)

	// The next start finishes it, and then it gets the current time.
	if err := RecoverInterruptedRestore(dbPath, expiryNow); err != nil {
		t.Fatal(err)
	}
	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
	assertCopies(t, dir, map[string]string{restoreOldName(expiryNow): "main", restoreOldName(expiryNow) + "-wal": "wal"})
}

// The other way round: the journal files of a copy whose renaming was cut off
// are not taken for a part of another database that is aside.
func TestCutOffRestampIsNotMixedWithDatabaseAside(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	old, renamed := restoreOldName(in2090), restoreOldName(expiryNow)
	writeCopies(t, dir, map[string]string{old: "main", old + "-wal": "wal"})
	cutOffAfter(t, 1)
	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
	renameFile = os.Rename
	assertExist(t, dir, old, renamed+"-wal")
	writeCopies(t, dir, map[string]string{"club.db.restore-old": "other"})
	if err := os.Chtimes(filepath.Join(dir, "club.db.restore-old"), daysAgo(1), daysAgo(1)); err != nil {
		t.Fatal(err)
	}

	next := expiryNow.Add(time.Hour)
	if err := RecoverInterruptedRestore(dbPath, next); err != nil {
		t.Fatal(err)
	}
	RemoveExpiredCopies(context.Background(), conn, dbPath, next)

	assertCopies(t, dir, map[string]string{renamed: "main", renamed + "-wal": "wal", restoreOldName(next): "other"})
}

// Behind a link, the copies at the target and those left next to the link get
// the current time.
func TestRestampThroughLink(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	linkDir := t.TempDir()
	link := filepath.Join(linkDir, "club.db")
	if err := os.Symlink(dbPath, link); err != nil {
		t.Skipf("no symbolic links: %v", err)
	}
	writeCopies(t, dir, map[string]string{restoreFailedName(in2090): "database"})
	writeCopies(t, linkDir, map[string]string{restoreFailedName(in2090) + "-wal": "wal"})

	RemoveExpiredCopies(context.Background(), conn, link, expiryNow)

	assertCopies(t, dir, map[string]string{restoreFailedName(expiryNow): "database"})
	assertCopies(t, linkDir, map[string]string{restoreFailedName(expiryNow) + "-wal": "wal"})
}

// The database itself may have the name of a copy of the link that leads to it.
func TestRestampNeverRenamesTheDatabase(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, restoreOldName(in2090))
	createFiles(t, dir, filepath.Base(dbPath), filepath.Base(dbPath)+"-wal")
	link := filepath.Join(dir, "club.db")
	if err := os.Symlink(dbPath, link); err != nil {
		t.Skipf("no symbolic links: %v", err)
	}
	_, _, conn := expiryEnv(t)
	note := filepath.Base(dbPath) + restampInfix + expiryNow.Format(copyStampLayout)
	createFiles(t, dir, note)
	if err := os.Truncate(filepath.Join(dir, note), 0); err != nil {
		t.Fatal(err)
	}

	RemoveExpiredCopies(context.Background(), conn, link, expiryNow)

	names := []string{}
	for name := range dirContent(t, dir) {
		names = append(names, name)
	}
	slices.Sort(names)
	if want := []string{filepath.Base(dbPath), filepath.Base(dbPath) + "-wal", note}; !slices.Equal(names, want) {
		t.Errorf("files %v, want %v", names, want)
	}
}
