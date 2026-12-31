package db

import (
	"bufio"
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// Tests of a database behind a link that someone has open while a journal lies
// next to the link (#692). Its -wal is empty then, but in use: if the journal
// took its place, the index of the empty -wal would hide the changes in it, and
// the two would write to different files.

const (
	holdDatabaseEnv = "OCM_TEST_HOLD_DATABASE"
	addGroup        = `INSERT INTO groups (id, name, created_at, updated_at) VALUES ('other', 'Senioren', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`
)

// TestHoldDatabaseOpen is the other process of the tests below, which start it;
// by itself it does nothing. It opens the database, says so, adds a group when
// told to, and ends without closing the database when its input ends.
func TestHoldDatabaseOpen(t *testing.T) {
	path := os.Getenv(holdDatabaseEnv)
	if path == "" {
		return
	}
	conn := openPlain(t, path)
	fmt.Println("\nopen")
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		if _, err := conn.Exec(addGroup); err != nil {
			t.Fatal(err)
		}
		fmt.Println("\nwritten")
	}
	os.Exit(0)
}

// openPlain opens the database at path and reads from it, as any SQLite tool
// would.
func openPlain(t *testing.T, path string) *sql.DB {
	t.Helper()
	conn, err := OpenExisting(path, map[string][]string{})
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	if _, err := countGroups(conn, "g1"); err != nil {
		t.Fatal(err)
	}
	return conn
}

func countGroups(conn *sql.DB, id string) (n int, err error) {
	err = conn.QueryRow(`SELECT COUNT(*) FROM groups WHERE id = ?`, id).Scan(&n)
	return n, err
}

// holder has a database open.
type holder struct {
	write func(t *testing.T) // adds the group "other"
	end   func(t *testing.T) // ends without closing the database, if it can
}

// otherProcess is a test of this package that runs as another program.
type otherProcess struct {
	in      io.WriteCloser
	waitFor func(t *testing.T, wants ...string) string // returns which one it said
	end     func(t *testing.T)                         // ends its input and waits for it
}

// startOtherProcess runs test in another process, with path in the environment
// variable env.
func startOtherProcess(t *testing.T, test, env, path string) otherProcess {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^"+test+"$")
	cmd.Env = append(os.Environ(), env+"="+path)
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
	out := bufio.NewScanner(stdout)
	return otherProcess{
		in: in,
		waitFor: func(t *testing.T, wants ...string) string {
			t.Helper()
			for out.Scan() {
				if slices.Contains(wants, out.Text()) {
					return out.Text()
				}
			}
			t.Fatalf("the other process ended before %q", wants)
			return ""
		},
		end: func(t *testing.T) {
			t.Helper()
			ended = true
			_ = in.Close()
			if err := cmd.Wait(); err != nil {
				t.Fatal(err)
			}
		},
	}
}

func holdInOtherProcess(t *testing.T, path string) holder {
	t.Helper()
	p := startOtherProcess(t, "TestHoldDatabaseOpen", holdDatabaseEnv, path)
	p.waitFor(t, "open")
	return holder{
		write: func(t *testing.T) {
			t.Helper()
			if _, err := io.WriteString(p.in, "write\n"); err != nil {
				t.Fatal(err)
			}
			p.waitFor(t, "written")
		},
		end: p.end,
	}
}

func holdInThisProcess(t *testing.T, path string) holder {
	t.Helper()
	conn := openPlain(t, path)
	t.Cleanup(func() { conn.Close() })
	return holder{
		write: func(t *testing.T) {
			t.Helper()
			if _, err := conn.Exec(addGroup); err != nil {
				t.Fatal(err)
			}
		},
		end: func(t *testing.T) {
			t.Helper()
			if err := conn.Close(); err != nil {
				t.Fatal(err)
			}
		},
	}
}

func TestOpenDatabaseKeepsItsEmptyWAL(t *testing.T) {
	for name, hold := range map[string]func(t *testing.T, path string) holder{
		"other process":    holdInOtherProcess,
		"other connection": holdInThisProcess,
	} {
		inUse := func(t *testing.T) (journalAtLink, holder, os.FileInfo) {
			t.Helper()
			j := newJournalAtLink(t)
			h := hold(t, j.path)
			// Older than the journal, so that its time is not what refuses it.
			setTime(t, j.path, time.Now().Add(-time.Hour))
			wal, err := os.Stat(j.path + "-wal")
			if err != nil || wal.Size() != 0 {
				t.Fatalf("-wal of the open database: %v, %v; the test needs an empty one", wal, err)
			}
			return j, h, wal
		}
		refused := func(t *testing.T, j journalAtLink, wal os.FileInfo) {
			t.Helper()
			main, err := os.Stat(j.path)
			if err != nil {
				t.Fatal(err)
			}
			before := j.files(t)
			if conn, err := Open(context.Background(), j.link); err == nil {
				n, err := countGroups(conn, "g1")
				conn.Close()
				t.Fatalf("taken over while the database is open; %d of 1 changes from the journal are there (%v)", n, err)
			}
			assertRefused(t, j, before)
			if now, err := os.Stat(j.path + "-wal"); err != nil || !os.SameFile(wal, now) {
				t.Errorf("the -wal in use was replaced or removed: %v", err)
			}
			if now, err := os.Stat(j.path); err != nil || !now.ModTime().Equal(main.ModTime()) {
				t.Errorf("the database file was written to: %v", err)
			}
		}
		t.Run(name+", then taken over", func(t *testing.T) {
			j, h, wal := inUse(t)
			refused(t, j, wal)
			h.end(t)
			j.assertGroup(t)
		})
		t.Run(name+", goes on writing", func(t *testing.T) {
			j, h, wal := inUse(t)
			refused(t, j, wal)
			h.write(t)
			conn := openPlain(t, j.path)
			defer conn.Close()
			if n, err := countGroups(conn, "other"); err != nil || n != 1 {
				t.Errorf("%d groups, %v; the change of the one who has the database open is lost", n, err)
			}
			// Now its -wal has content, and the journal does not fit any more.
			assertRefused(t, j, j.files(t))
		})
	}
}

// Someone opens the database, changes it and closes it again just after the
// empty -wal was removed. The journal no longer fits then.
func TestDatabaseChangedDuringTakeOver(t *testing.T) {
	j := newEmptyWALAtTarget(t)
	works := dropEmptyWAL
	replaceHook(t, &dropEmptyWAL, func(ctx context.Context, path string) error {
		if err := works(ctx, path); err != nil {
			return err
		}
		conn := openPlain(t, path)
		if _, err := conn.Exec(addGroup); err != nil {
			t.Error(err)
		}
		return conn.Close()
	})
	before := j.files(t)
	if err := TakeOverLinkJournal(context.Background(), j.loc); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Errorf("error %v, want one for the changed database", err)
	}
	if after := j.files(t); len(after) != len(before)-1 || after[j.key(j.link+"-wal")] != before[j.key(j.link+"-wal")] {
		t.Error("the journal next to the link changed, or a copy was left behind")
	}
	assertMissing(t, j.path+"-wal")
	conn := openPlain(t, j.path)
	defer conn.Close()
	if n, err := countGroups(conn, "other"); err != nil || n != 1 {
		t.Errorf("%d groups, %v; the change made in between is lost", n, err)
	}
}

// Removing the empty -wal leaves the database file as it is, also its time,
// which the next start compares with that of the journal. So a start that is
// cut off right after it loses nothing.
func TestDropEmptyWALLeavesTheDatabase(t *testing.T) {
	j := newEmptyWALAtTarget(t)
	writeEmptiedIndex(t, j.path+"-shm")
	before := j.files(t)
	info, err := os.Stat(j.path)
	if err != nil {
		t.Fatal(err)
	}
	if err := dropEmptyWAL(context.Background(), j.path); err != nil {
		t.Fatal(err)
	}
	assertMissing(t, j.path+"-wal")
	if j.files(t)[j.key(j.path)] != before[j.key(j.path)] {
		t.Error("the database file changed")
	}
	if now, err := os.Stat(j.path); err != nil || !now.ModTime().Equal(info.ModTime()) {
		t.Errorf("the time of the database file changed: %v", err)
	}
	if err := dropEmptyWAL(context.Background(), j.path); err != nil {
		t.Errorf("no -wal: %v", err)
	}
	j.assertGroup(t)
}
