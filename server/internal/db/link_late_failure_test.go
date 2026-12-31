package db

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Tests of taking over a journal next to a link that fails after the journal was
// put next to the database (#709). It is removed again then, so no other program
// may have used it.

const (
	tryWriteEnv = "OCM_TEST_TRY_WRITE"
	written     = "written"
	refused     = "refused"
)

// TestTryWriteDatabase is the other process of the tests below, which start it;
// by itself it does nothing. It opens the database, tries to add a group, says
// whether that worked, and keeps the database open until its input ends. It ends
// without closing it.
func TestTryWriteDatabase(t *testing.T) {
	path := os.Getenv(tryWriteEnv)
	if path == "" {
		return
	}
	conn, err := OpenExisting(path, map[string][]string{"_pragma": {"busy_timeout(0)"}})
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	_, err = conn.Exec(addGroup)
	var sqliteErr *sqlite.Error
	switch {
	case err == nil:
		fmt.Println("\n" + written)
	case errors.As(err, &sqliteErr) && sqliteErr.Code()&0xff == sqlite3.SQLITE_BUSY:
		fmt.Println("\n" + refused)
	default:
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}

// lateWriter is another program that tries to change the database in the moment
// after the journal was put next to it.
type lateWriter struct {
	result string // written or refused; "" if it never ran
	end    func(t *testing.T)
}

func (w *lateWriter) run(t *testing.T, j journalAtLink) {
	t.Helper()
	if info, err := os.Stat(j.path + "-wal"); err != nil || info.Size() == 0 {
		t.Errorf("-wal at the target: %v, %v; the test needs the journal there", info, err)
	}
	p := startOtherProcess(t, "TestTryWriteDatabase", tryWriteEnv, j.path)
	w.result, w.end = p.waitFor(t, written, refused), p.end
}

// keptDatabases counts the copies of the database from before.
func (j journalAtLink) keptDatabases(t *testing.T) int {
	t.Helper()
	copies, err := filepath.Glob(j.path + KeptJournalInfix + "*")
	if err != nil {
		t.Fatal(err)
	}
	return len(copies)
}

func TestTakeOverFailsLateWhileAnotherProgramOpens(t *testing.T) {
	for name, breakIt := range map[string]func(t *testing.T, j journalAtLink, w *lateWriter){
		"old journal cannot be renamed": func(t *testing.T, j journalAtLink, w *lateWriter) {
			replaceHook(t, &renameJournal, func(from, to string) error {
				w.run(t, j)
				return &os.LinkError{Op: "rename", Old: from, New: to, Err: os.ErrPermission}
			})
		},
		"directory not flushed after the copy of the journal": func(t *testing.T, j journalAtLink, w *lateWriter) {
			replaceHook(t, &syncBackupDir, func(string) error {
				if w.result != "" || !exists(j.path+"-wal") {
					return nil
				}
				w.run(t, j)
				return errors.New("disk full")
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			j := newJournalAtLink(t)
			before := j.files(t)
			for range 2 {
				t.Run("failed start", func(t *testing.T) { // its hooks end with it
					var w lateWriter
					breakIt(t, j, &w)
					if err := TakeOverLinkJournal(context.Background(), j.loc); !errors.Is(err, ErrLinkJournal) {
						t.Fatalf("error %v, want ErrLinkJournal", err)
					}
					if w.result == "" {
						t.Fatal("no one tried to open the database; the test tests nothing")
					}
					if w.result == written {
						conn := openPlain(t, j.path)
						defer conn.Close()
						if n, err := countGroups(conn, "other"); err != nil || n != 1 {
							t.Errorf("%d groups, %v; the change of the other program is lost", n, err)
						}
					}
					w.end(t)
				})
			}
			if after := j.files(t); !maps.Equal(after, before) {
				t.Errorf("files %v, want %v (or other content)", slices.Sorted(maps.Keys(after)), slices.Sorted(maps.Keys(before)))
			}
			j.assertGroup(t)
			if n := j.keptDatabases(t); n != 1 {
				t.Errorf("%d copies of the database, want 1", n)
			}
		})
	}
}

// If nothing fails, the other program can go on right after that.
func TestAnotherProgramOpensDuringTakeOver(t *testing.T) {
	j := newJournalAtLink(t)
	var w lateWriter
	works := renameJournal
	replaceHook(t, &renameJournal, func(from, to string) error {
		if w.result == "" {
			w.run(t, j)
		}
		return works(from, to)
	})
	if err := TakeOverLinkJournal(context.Background(), j.loc); err != nil {
		t.Fatal(err)
	}
	if w.result != refused {
		t.Errorf("the other program: %q, want %q", w.result, refused)
	}
	w.end(t)

	h := holdInOtherProcess(t, j.path)
	h.write(t)
	h.end(t)
	j.assertGroup(t)
	conn := openPlain(t, j.path)
	defer conn.Close()
	if n, err := countGroups(conn, "other"); err != nil || n != 1 {
		t.Errorf("%d groups, %v; the change of the other program is lost", n, err)
	}
}

// If the journal cannot be removed again, the copy of the database stays with it,
// and the next start goes on from there. No attempt leaves another copy.
func TestTakeOverCannotRemoveTheJournalAgain(t *testing.T) {
	for name, breakIt := range map[string]func(t *testing.T, j journalAtLink){
		"old journal cannot be renamed": func(t *testing.T, _ journalAtLink) {
			replaceHook(t, &renameJournal, func(string, string) error { return os.ErrPermission })
		},
		"directory not flushed after the copy of the journal": func(t *testing.T, j journalAtLink) {
			replaceHook(t, &syncBackupDir, func(string) error {
				if exists(j.path + "-wal") {
					return errors.New("disk full")
				}
				return nil
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			j := newJournalAtLink(t)
			for range 3 {
				t.Run("failed start", func(t *testing.T) {
					breakIt(t, j)
					works := removeAgain
					replaceHook(t, &removeAgain, func(path string) error {
						if strings.HasSuffix(path, "-wal") {
							return os.ErrPermission
						}
						return works(path)
					})
					if err := TakeOverLinkJournal(context.Background(), j.loc); !errors.Is(err, ErrLinkJournal) {
						t.Fatalf("error %v, want ErrLinkJournal", err)
					}
				})
				if n := j.keptDatabases(t); n != 1 {
					t.Fatalf("%d copies of the database, want 1", n)
				}
			}
			j.assertGroup(t)
		})
	}
}
