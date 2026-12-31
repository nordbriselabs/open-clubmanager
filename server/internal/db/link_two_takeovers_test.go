package db

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Tests of a take-over that is not alone: a second one goes on from the journal
// the first one has put next to the database, or the database file is replaced
// (#709).

const (
	takeOverEnv = "OCM_TEST_TAKE_OVER"
	renaming    = "renaming"
	taken       = "taken"
)

// TestTakeOverInOtherProcess is the other process of the tests below, which start
// it; by itself it does nothing. It takes over the journal next to the link. When
// it is about to rename that journal, it says so and waits for a line; with
// "fail", the renaming fails. At the end it says how it went.
func TestTakeOverInOtherProcess(t *testing.T) {
	link := os.Getenv(takeOverEnv)
	if link == "" {
		return
	}
	in := bufio.NewScanner(os.Stdin)
	replaceHook(t, &renameJournal, func(from, to string) error {
		if !strings.HasSuffix(from, "-wal") {
			return os.Rename(from, to)
		}
		fmt.Println("\n" + renaming)
		if !in.Scan() || in.Text() == "fail" {
			return os.ErrPermission
		}
		return os.Rename(from, to)
	})
	loc, err := Locate(link)
	if err != nil {
		t.Fatal(err)
	}
	switch err := TakeOverLinkJournal(context.Background(), loc); {
	case err == nil:
		fmt.Println("\n" + taken)
	case errors.Is(err, ErrLinkJournal):
		fmt.Println("\n" + refused)
	default:
		t.Fatal(err)
	}
}

func say(t *testing.T, p otherProcess, line string) {
	t.Helper()
	if _, err := io.WriteString(p.in, line+"\n"); err != nil {
		t.Fatal(err)
	}
}

// The second one starts while the first one has the journal in place.
func TestSecondTakeOverWaitsForTheFirst(t *testing.T) {
	j := newJournalAtLink(t)
	ran := false
	works := renameJournal
	replaceHook(t, &renameJournal, func(from, to string) error {
		if !ran {
			ran = true
			p := startOtherProcess(t, "TestTakeOverInOtherProcess", takeOverEnv, j.link)
			if p.waitFor(t, renaming, refused) == renaming {
				t.Error("the second one goes on while the first one can still undo everything")
				say(t, p, "go")
				p.waitFor(t, taken)
			}
			p.end(t)
		}
		return works(from, to)
	})
	if err := TakeOverLinkJournal(context.Background(), j.loc); err != nil {
		t.Error(err)
	}
	if !ran {
		t.Fatal("there was no second one; the test tests nothing")
	}
	j.assertGroup(t)
	if n := j.keptDatabases(t); n != 1 {
		t.Errorf("%d copies of the database, want 1", n)
	}
}

// The first one fails and removes the journal from its place just after the
// second one has seen it there.
func TestFirstTakeOverFailsDuringTheSecond(t *testing.T) {
	j := newJournalAtLink(t)
	first := startOtherProcess(t, "TestTakeOverInOtherProcess", takeOverEnv, j.link)
	first.waitFor(t, renaming)
	ran := false
	replaceHook(t, &linkFile, func(from, to string) error { // copies the database
		if !ran {
			ran = true
			say(t, first, "fail")
			first.waitFor(t, refused)
			assertMissing(t, j.path+"-wal")
		}
		return os.Link(from, to)
	})
	if err := TakeOverLinkJournal(context.Background(), j.loc); !errors.Is(err, ErrLinkJournal) {
		t.Errorf("error %v, want ErrLinkJournal", err)
	}
	if !ran {
		t.Fatal("the first one did not fail in between; the test tests nothing")
	}
	first.end(t)
	if n := j.keptDatabases(t); n != 0 {
		t.Errorf("%d copies of the database are left, want 0", n)
	}
	j.assertGroup(t)
}

// The journal next to the link disappears although the take-over has not renamed
// it, for example through an earlier version of the app. The one next to the
// database must stay then.
func TestJournalNextToLinkGoneDuringTakeOver(t *testing.T) {
	j := newJournalAtLink(t)
	works := renameJournal
	replaceHook(t, &renameJournal, func(from, to string) error {
		if err := os.Rename(from, from+".moved"); err != nil {
			t.Error(err)
		}
		return works(from, to)
	})
	if err := TakeOverLinkJournal(context.Background(), j.loc); !errors.Is(err, ErrLinkJournal) {
		t.Errorf("error %v, want ErrLinkJournal", err)
	}
	if n := j.keptDatabases(t); n != 1 {
		t.Errorf("%d copies of the database, want 1", n)
	}
	j.assertGroup(t)
}

// After a take-over that was cut off, another program has the database open. It
// does not keep the next start from finishing: refusing could be for good, since
// the journal no longer fits once the other program has changed the database.
func TestTakeOverFinishesWhileDatabaseIsOpen(t *testing.T) {
	j := newJournalAtLink(t)
	copyTo(t, j.link+"-wal", j.path+"-wal")
	h := holdInOtherProcess(t, j.path)
	if err := TakeOverLinkJournal(context.Background(), j.loc); err != nil {
		t.Fatal(err)
	}
	h.write(t)
	h.end(t)
	j.assertGroup(t)
	conn := openPlain(t, j.path)
	defer conn.Close()
	if n, err := countGroups(conn, "other"); err != nil || n != 1 {
		t.Errorf("%d groups, %v; the change of the other program is lost", n, err)
	}
}

// replaceDatabase puts another file in place of the database, as a program that
// syncs files does.
func (j journalAtLink) replaceDatabase(t *testing.T) {
	t.Helper()
	other := filepath.Join(t.TempDir(), "other.db")
	copyTo(t, j.path, other)
	if err := os.Rename(other, j.path); err != nil {
		t.Fatal(err)
	}
}

// The lock is on the file that was opened. If another one has its name, the
// journal is not put next to it.
func TestDatabaseReplacedBeforeJournalIsPlaced(t *testing.T) {
	for name, prepare := range map[string]func(t *testing.T, j journalAtLink){
		"first try":              func(*testing.T, journalAtLink) {},
		"cut off after the copy": func(t *testing.T, j journalAtLink) { copyTo(t, j.link+"-wal", j.path+"-wal") },
	} {
		t.Run(name, func(t *testing.T) {
			j := newJournalAtLink(t)
			prepare(t, j)
			before := j.files(t)
			works := lockRange
			replaceHook(t, &lockRange, func(f *os.File, start, length uint32) error {
				j.replaceDatabase(t)
				return works(f, start, length)
			})
			if err := TakeOverLinkJournal(context.Background(), j.loc); !errors.Is(err, ErrLinkJournal) {
				t.Errorf("error %v, want ErrLinkJournal", err)
			}
			if !maps.Equal(j.files(t), before) {
				t.Error("files changed")
			}
		})
	}
}

// If the database is replaced later, the lock does not keep others from the new
// file, and they may use the journal next to it. Then nothing is deleted.
func TestDatabaseReplacedBeforeJournalIsRemovedAgain(t *testing.T) {
	j := newJournalAtLink(t)
	var w lateWriter
	replaceHook(t, &renameJournal, func(string, string) error {
		j.replaceDatabase(t)
		w.run(t, j)
		return os.ErrPermission
	})
	if err := TakeOverLinkJournal(context.Background(), j.loc); !errors.Is(err, ErrLinkJournal) {
		t.Errorf("error %v, want ErrLinkJournal", err)
	}
	if w.result != written {
		t.Fatalf("the other program: %q, want %q; the test tests nothing", w.result, written)
	}
	conn := openPlain(t, j.path)
	defer conn.Close()
	if n, err := countGroups(conn, "other"); err != nil || n != 1 {
		t.Errorf("%d groups, %v; the change of the other program is lost", n, err)
	}
	if n := j.keptDatabases(t); n != 1 {
		t.Errorf("%d copies of the database, want 1", n)
	}
	w.end(t)
}
