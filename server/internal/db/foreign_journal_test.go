package db

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Tests of KeepForeignJournal (#860, #867). Those with a journal that SQLite wrote
// itself, and those of a restore, are in handlers/foreign_journal_open_test.go.

// emptyingJournal is a -journal of an empty file: 0 pages before, no records,
// sectors of 512 and pages of 4096 bytes.
var emptyingJournal = rollbackJournalMagic + "\x00\x00\x00\x00nonc\x00\x00\x00\x00\x00\x00\x02\x00\x00\x00\x10\x00" + strings.Repeat("\x00", 484)

var keptTestTime = time.Date(2026, 12, 29, 4, 0, 0, 0, time.UTC)

// newForeignJournal is a closed database with the group "g1", which is only in its
// -wal, and an emptyingJournal next to it.
func newForeignJournal(t *testing.T) string {
	t.Helper()
	j := newJournalAtLink(t)
	path := filepath.Join(realTempDir(t), "club.db")
	copyTo(t, j.path, path)
	copyTo(t, j.link+"-wal", path+"-wal")
	if err := os.WriteFile(path+"-journal", []byte(emptyingJournal), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// dropWALMode takes the closed database at path out of WAL mode. What is in its
// -wal goes into the database file.
func dropWALMode(t *testing.T, path string) {
	t.Helper()
	conn := openPlain(t, path)
	defer conn.Close()
	if _, err := conn.Exec(`PRAGMA journal_mode=DELETE`); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if wal, err := InWALMode(path); err != nil || wal {
		t.Fatalf("WAL mode: %v, %v; want none", wal, err)
	}
}

// eachForeignJournal runs test with a newForeignJournal, once as it is and once
// with a database that is not in WAL mode.
func eachForeignJournal(t *testing.T, test func(t *testing.T, path string)) {
	t.Run("in WAL mode", func(t *testing.T) { test(t, newForeignJournal(t)) })
	t.Run("not in WAL mode", func(t *testing.T) {
		path := newForeignJournal(t)
		if err := os.Remove(path + "-journal"); err != nil {
			t.Fatal(err)
		}
		dropWALMode(t, path)
		if err := os.WriteFile(path+"-journal", []byte(emptyingJournal), 0o600); err != nil {
			t.Fatal(err)
		}
		test(t, path)
	})
}

func filesNextTo(t *testing.T, path string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for name, content := range readFiles(t, filepath.Dir(path)) {
		files[name] = string(content)
	}
	return files
}

// assertStaysClosed checks that Open refuses the database and changes no file. An
// empty -wal and a -shm may be new if mayAddWAL (journalUnused).
func assertStaysClosed(t *testing.T, path string, mayAddWAL bool) {
	t.Helper()
	before := filesNextTo(t, path)
	conn, err := Open(context.Background(), path)
	if err == nil {
		conn.Close()
		t.Fatal("the database was opened")
	}
	if !errors.Is(err, ErrForeignJournal) || strings.Contains(err.Error(), filepath.Dir(path)) {
		t.Errorf("error %v, want an ErrForeignJournal without the folder", err)
	}
	after := filesNextTo(t, path)
	if name := filepath.Base(path); mayAddWAL && after[name+"-wal"] == "" {
		delete(after, name+"-wal")
		delete(after, name+"-shm")
	}
	if !maps.Equal(before, after) {
		t.Errorf("files %v, want %v with the same content", slices.Sorted(maps.Keys(after)), slices.Sorted(maps.Keys(before)))
	}
}

// assertOpensWithKeptJournal checks that Open finds the group "g1" and keeps the
// journal under the name kept.
func assertOpensWithKeptJournal(t *testing.T, path, kept string) {
	t.Helper()
	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if n, err := countGroups(conn, "g1"); err != nil || n != 1 {
		t.Errorf("%d groups, %v; the change in the -wal is lost", n, err)
	}
	assertMissing(t, path+"-journal")
	assertContent(t, kept, emptyingJournal)
}

func keptAt(path string, at time.Time) string {
	return path + KeptJournalInfix + at.Format(CopyStampLayout) + "-journal"
}

func TestForeignJournalCannotBeMoved(t *testing.T) {
	eachForeignJournal(t, func(t *testing.T, path string) {
		replaceHook(t, &now, func() time.Time { return keptTestTime })
		works := renameJournal
		replaceHook(t, &renameJournal, func(from, to string) error {
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: fs.ErrPermission}
		})
		assertStaysClosed(t, path, false)
		renameJournal = works
		assertOpensWithKeptJournal(t, path, keptAt(path, keptTestTime))
	})
}

func TestForeignJournalCannotBeRead(t *testing.T) {
	eachForeignJournal(t, func(t *testing.T, path string) {
		if err := os.Remove(path + "-journal"); err != nil {
			t.Fatal(err)
		}
		// Reading a folder fails for every user, also for root.
		if err := os.Mkdir(path+"-journal", 0o700); err != nil {
			t.Fatal(err)
		}
		main, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		before := dirNames(t, filepath.Dir(path))
		if conn, err := Open(context.Background(), path); !errors.Is(err, ErrForeignJournal) {
			if err == nil {
				conn.Close()
			}
			t.Errorf("error %v, want ErrForeignJournal", err)
		}
		assertContent(t, path, string(main))
		if names := dirNames(t, filepath.Dir(path)); !slices.Equal(names, before) {
			t.Errorf("files %v, want %v", names, before)
		}
	})
}

// A name that any file of a kept copy has is not used again.
func TestForeignJournalOverwritesNothing(t *testing.T) {
	replaceHook(t, &now, func() time.Time { return keptTestTime })
	path := newForeignJournal(t)
	next := keptTestTime.Add(time.Millisecond)
	taken := []string{keptAt(path, keptTestTime), path + KeptJournalInfix + next.Format(CopyStampLayout)}
	for _, name := range taken {
		if err := os.WriteFile(name, []byte("another"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	assertOpensWithKeptJournal(t, path, keptAt(path, next.Add(time.Millisecond)))
	for _, name := range taken {
		assertContent(t, name, "another")
	}
}

// Every other journal stays where it is.
func TestKeepForeignJournalLeavesOthers(t *testing.T) {
	wal := strings.Repeat("x", 18) + "\x02\x02" + "and more"
	noWAL := strings.Repeat("x", 18) + "\x01\x01" + "and more"
	for name, tc := range map[string]struct{ database, journal string }{
		"empty database":        {"", emptyingJournal},
		"database of one byte":  {"x", emptyingJournal},
		"1 page before":         {wal, emptyingJournal[:19] + "\x01" + emptyingJournal[20:]},
		"1 page before, no WAL": {noWAL, emptyingJournal[:19] + "\x01" + emptyingJournal[20:]},
		"not flushed":           {wal, strings.Repeat("\x00", 512)},
		"journal has no header": {wal, ""},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "club.db")
			for file, content := range map[string]string{path: tc.database, path + "-journal": tc.journal} {
				if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			before := filesNextTo(t, path)
			if err := KeepForeignJournal(context.Background(), path); err != nil {
				t.Error(err)
			}
			if after := filesNextTo(t, path); !maps.Equal(before, after) {
				t.Errorf("files %v, want them unchanged", slices.Sorted(maps.Keys(after)))
			}
		})
	}
	t.Run("no database", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "club.db")
		if err := os.WriteFile(path+"-journal", []byte(emptyingJournal), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := KeepForeignJournal(context.Background(), path); err != nil {
			t.Error(err)
		}
		assertContent(t, path+"-journal", emptyingJournal)
	})
}

// The journal is moved whatever the header of the database says, also if the file
// is too short for one: rolling it back could only empty the file.
func TestKeepForeignJournalLooksOnlyForContent(t *testing.T) {
	for name, database := range map[string]string{
		"in WAL mode":      strings.Repeat("x", 18) + "\x02\x02" + "and more",
		"not in WAL mode":  strings.Repeat("x", 18) + "\x01\x01" + "and more",
		"database cut off": "SQLite for",
		"two bytes":        "SQ",
	} {
		t.Run(name, func(t *testing.T) {
			replaceHook(t, &now, func() time.Time { return keptTestTime })
			path := filepath.Join(t.TempDir(), "club.db")
			for file, content := range map[string]string{path: database, path + "-journal": emptyingJournal} {
				if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := KeepForeignJournal(context.Background(), path); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"club.db": database, filepath.Base(keptAt(path, keptTestTime)): emptyingJournal}
			if after := filesNextTo(t, path); !maps.Equal(after, want) {
				t.Errorf("files %v, want %v with their content", slices.Sorted(maps.Keys(after)), slices.Sorted(maps.Keys(want)))
			}
		})
	}
}

// The database behind a link gets its journal kept next to it, and then the
// changes next to the link are taken over as usual. The copy of the database
// from before that gets another time stamp, so that the journal kept is not next
// to it.
func TestForeignJournalAtTargetBeforeLinkJournal(t *testing.T) {
	replaceHook(t, &now, func() time.Time { return keptTestTime })
	j := newJournalAtLink(t)
	if err := os.WriteFile(j.path+"-journal", []byte(emptyingJournal), 0o600); err != nil {
		t.Fatal(err)
	}
	j.assertGroup(t)
	assertMissing(t, j.path+"-journal")
	kept := keptAt(j.path, keptTestTime)
	assertContent(t, kept, emptyingJournal)
	assertMissing(t, strings.TrimSuffix(kept, "-journal"))
	next := KeptJournalInfix + keptTestTime.Add(time.Millisecond).Format(CopyStampLayout)
	for _, name := range []string{j.path + next, j.link + next + "-wal"} {
		if _, err := os.Stat(name); err != nil {
			t.Errorf("not kept: %v", err)
		}
	}
}

// Several Opens at once find the same journal.
func TestForeignJournalWithConcurrentOpens(t *testing.T) {
	eachForeignJournal(t, func(t *testing.T, path string) {
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				conn, err := Open(context.Background(), path)
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.Close()
				if n, err := countGroups(conn, "g1"); err != nil || n != 1 {
					t.Errorf("%d groups, %v; want 1", n, err)
				}
			})
		}
		wg.Wait()
		if kept, err := filepath.Glob(path + KeptJournalInfix + "*"); err != nil || len(kept) != 1 {
			t.Errorf("kept files %v, %v; want one", kept, err)
		}
	})
}

const (
	lockDatabaseEnv = "OCM_TEST_LOCK_DATABASE"
	lockModeEnv     = "OCM_TEST_LOCK_MODE"
)

// TestLockDatabase is the other process of the test below, which starts it; by
// itself it does nothing. It begins to write to the database, says so, and ends
// without having written anything when its input ends.
func TestLockDatabase(t *testing.T) {
	path := os.Getenv(lockDatabaseEnv)
	if path == "" {
		return
	}
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	if _, err := conn.Exec(`BEGIN ` + os.Getenv(lockModeEnv)); err != nil {
		t.Fatal(err)
	}
	fmt.Println("\nlocked")
	bufio.NewScanner(os.Stdin).Scan()
	os.Exit(0)
}

// A journal that another program uses is not moved, and the database is not
// opened. Once that program has ended, it is.
func TestForeignJournalInUse(t *testing.T) {
	for name, tc := range map[string]struct {
		mode string
		wal  bool
	}{
		"IMMEDIATE":                  {"IMMEDIATE", true},
		"EXCLUSIVE":                  {"EXCLUSIVE", true},
		"IMMEDIATE, not in WAL mode": {"IMMEDIATE", false},
		"EXCLUSIVE, not in WAL mode": {"EXCLUSIVE", false},
	} {
		t.Run(name, func(t *testing.T) {
			// The other process holds the locks of a rollback journal, so it gets a
			// database that is not in WAL mode. Then the journal is there, as while
			// another program creates a database, and the header may name WAL mode.
			path := newForeignJournal(t)
			if err := os.Rename(path+"-journal", path+".later"); err != nil {
				t.Fatal(err)
			}
			dropWALMode(t, path)
			cmd := exec.Command(os.Args[0], "-test.run=^TestLockDatabase$")
			cmd.Env = append(os.Environ(), lockDatabaseEnv+"="+path, lockModeEnv+"="+tc.mode)
			cmd.Stderr = os.Stderr
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			ended := false
			t.Cleanup(func() {
				if !ended {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			})
			locked := false
			for out := bufio.NewScanner(stdout); !locked && out.Scan(); {
				locked = out.Text() == "locked"
			}
			if !locked {
				t.Fatal("the other process ended before it had the lock")
			}
			if tc.wal {
				f, err := os.OpenFile(path, os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.WriteAt([]byte("\x02\x02"), 18); err != nil {
					t.Fatal(err)
				}
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Rename(path+".later", path+"-journal"); err != nil {
				t.Fatal(err)
			}

			assertStaysClosed(t, path, tc.wal && tc.mode == "IMMEDIATE")

			ended = true
			_ = in.Close()
			if err := cmd.Wait(); err != nil {
				t.Fatal(err)
			}
			replaceHook(t, &now, func() time.Time { return keptTestTime })
			assertOpensWithKeptJournal(t, path, keptAt(path, keptTestTime))
		})
	}
}
