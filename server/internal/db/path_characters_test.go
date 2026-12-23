package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// Tests of database paths with characters that have a meaning in the name the
// SQLite driver gets (#616). A raw sql.Open on such a path would open another
// file, so these tests read files through a copy at a plain path.

// specialNames are file and folder names with such characters.
func specialNames() []string {
	names := []string{"Verein #1", "100%", "a%3Fb%00c", "mit Leerzeichen", "Übung äöüß", "x=1&mode=memory"}
	if runtime.GOOS != "windows" { // not allowed in names there
		names = append(names, "Verein?", "Übung #1 100% ?mode=memory&_pragma=foreign_keys(0)", "??", `back\slash?`)
	}
	return names
}

// eachSpecialPath runs test with a folder and a file of each such name. root
// holds only the folder; it is what a test looks at for stray files.
func eachSpecialPath(t *testing.T, test func(t *testing.T, root, path string)) {
	for i, name := range specialNames() {
		t.Run(fmt.Sprintf("%d %s", i, name), func(t *testing.T) {
			root := realTempDir(t)
			dir := filepath.Join(root, name)
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			test(t, root, filepath.Join(dir, name+".db"))
		})
	}
}

func assertNames(t *testing.T, dir string, want ...string) {
	t.Helper()
	got := dirNames(t, dir)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("files in %s: %q, want %q", filepath.Base(dir), got, want)
	}
}

// plainCopy copies the database at path with its -wal to a plain path.
func plainCopy(t *testing.T, path string) string {
	t.Helper()
	plain := filepath.Join(t.TempDir(), "copy.db")
	copyTo(t, path, plain)
	if exists(path + "-wal") {
		copyTo(t, path+"-wal", plain+"-wal")
	}
	return plain
}

// clubAt writes a closed database with the group g1 to path.
func clubAt(t *testing.T, path string) {
	t.Helper()
	src := filepath.Join(t.TempDir(), "src.db")
	conn, err := Open(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	insertGroup(t, conn, "Jugend")
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	copyTo(t, src, path)
}

func insertGroup(t *testing.T, conn *sql.DB, name string) {
	t.Helper()
	if _, err := conn.Exec(`INSERT INTO groups (id, name, created_at, updated_at) VALUES ('g1', ?, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`, name); err != nil {
		t.Fatal(err)
	}
}

func openGroup(t *testing.T, conn *sql.DB) string {
	t.Helper()
	var name string
	if err := conn.QueryRow(`SELECT name FROM groups WHERE id = 'g1'`).Scan(&name); err != nil {
		t.Errorf("read the group: %v", err)
	}
	return name
}

// Point 3 of #616: the target of a link has a '?' in the name of its folder or
// of the file.
func TestOpenThroughLinkToPathWithQuestionMark(t *testing.T) {
	if runtime.GOOS == "windows" {
		return // no such names there
	}
	for name, target := range map[string]string{
		"folder": filepath.Join("Verein?", "club.db"),
		"file":   filepath.Join("Verein", "club?.db"),
	} {
		t.Run(name, func(t *testing.T) {
			root := realTempDir(t)
			path := filepath.Join(root, target)
			if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			clubAt(t, path)
			link := filepath.Join(realTempDir(t), "club.db")
			symlink(t, path, link)

			conn, err := Open(context.Background(), link)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if got := openGroup(t, conn); got != "Jugend" {
				t.Errorf("group %q, want Jugend", got)
			}
			if file, err := MainFile(context.Background(), conn); err != nil || file != path {
				t.Errorf("open file = %q, %v; want %q", file, err, path)
			}
			assertNames(t, root, filepath.Base(filepath.Dir(path)))
			for _, f := range dirNames(t, filepath.Dir(path)) {
				if !strings.HasPrefix(f, filepath.Base(path)) {
					t.Errorf("another file was created: %q", f)
				}
			}
		})
	}
}

func TestOpenSpecialPath(t *testing.T) {
	eachSpecialPath(t, func(t *testing.T, root, path string) {
		ctx := context.Background()
		conn, err := Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		insertGroup(t, conn, "Jugend")
		assertNames(t, filepath.Dir(path), filepath.Base(path), filepath.Base(path)+"-wal", filepath.Base(path)+"-shm")
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		assertNames(t, root, filepath.Base(filepath.Dir(path)))
		assertNames(t, filepath.Dir(path), filepath.Base(path))
		if got := groupName(t, plainCopy(t, path)); got != "Jugend" {
			t.Errorf("group in the file %q, want Jugend", got)
		}

		conn, err = Open(ctx, path)
		if err != nil {
			t.Fatalf("reopen: %v", err)
		}
		defer conn.Close()
		if got := openGroup(t, conn); got != "Jugend" {
			t.Errorf("group after reopening %q, want Jugend", got)
		}
	})
}

// The options of the connection work whatever the path is.
func TestOpenOptions(t *testing.T) {
	eachSpecialPath(t, func(t *testing.T, _, path string) {
		ctx := context.Background()
		// Both ways: the file is created, and it exists.
		for _, state := range []string{"new", "existing"} {
			conn, err := Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			for pragma, want := range map[string]string{
				"journal_mode": "wal", "foreign_keys": "1", "busy_timeout": "5000", "synchronous": "1",
				"secure_delete": "1", "trusted_schema": "0",
			} {
				var got string
				if err := conn.QueryRow(`PRAGMA ` + pragma).Scan(&got); err != nil || got != want {
					t.Errorf("%s database: %s = %q, %v; want %q", state, pragma, got, err, want)
				}
			}
			// _txlock=immediate: BEGIN alone takes the write lock.
			tx, err := conn.Begin()
			if err != nil {
				t.Fatal(err)
			}
			other, err := OpenExisting(path, url.Values{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := other.Exec(`UPDATE groups SET name = 'x'`); err == nil || !strings.Contains(err.Error(), "locked") {
				t.Errorf("%s database: write beside an open transaction: %v, want it locked", state, err)
			}
			_ = other.Close()
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			if err := conn.Close(); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func TestVersionCheckAtSpecialPath(t *testing.T) {
	eachSpecialPath(t, func(t *testing.T, _, path string) {
		clubAt(t, path)
		latest, err := LatestVersion()
		if err != nil {
			t.Fatal(err)
		}
		if got, err := readDatabaseVersion(context.Background(), path); err != nil || got != latest {
			t.Errorf("version = %d, %v; want %d", got, err, latest)
		}

		src := filepath.Join(t.TempDir(), "newer.db")
		conn, err := Open(context.Background(), src)
		if err != nil {
			t.Fatal(err)
		}
		markNewer(t, conn)
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		copyTo(t, src, path)
		wantRefusedUnchanged(t, path, func(string) bool { return true })
		if err := readSchemaVersionRecovering(context.Background(), path); !errors.Is(err, ErrSchemaTooNew) {
			t.Errorf("version check with recovery: %v, want ErrSchemaTooNew", err)
		}
	})
}

func TestCheckRestorableAtSpecialPath(t *testing.T) {
	eachSpecialPath(t, func(t *testing.T, root, path string) {
		clubAt(t, path)
		if err := CheckRestorable(context.Background(), path); err != nil {
			t.Errorf("intact backup: %v", err)
		}
		// It is this file that is checked, not an empty new one.
		plain := plainCopy(t, path)
		conn, err := sql.Open("sqlite", plain)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(`CREATE VIEW foreign_view AS SELECT 1`); err != nil {
			t.Fatal(err)
		}
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		copyTo(t, plain, path)
		if err := CheckRestorable(context.Background(), path); !errors.Is(err, ErrUnexpectedSchema) {
			t.Errorf("backup with a view: %v, want ErrUnexpectedSchema", err)
		}
		assertNames(t, root, filepath.Base(filepath.Dir(path)))
		assertNames(t, filepath.Dir(path), filepath.Base(path))
	})
}

func TestBackupBeforeMigrationAtSpecialPath(t *testing.T) {
	eachSpecialPath(t, func(t *testing.T, root, path string) {
		version := previousVersion(t)
		copyDBAtVersion(t, path, version)
		conn, err := Open(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		var backup string
		for _, name := range dirNames(t, filepath.Dir(path)) {
			if strings.Contains(name, preMigrationInfix) {
				backup = name
			}
		}
		if backup == "" {
			t.Fatal("no backup before the migration")
		}
		assertNames(t, root, filepath.Base(filepath.Dir(path)))
		assertNames(t, filepath.Dir(path), filepath.Base(path), backup)
		if got := schemaVersion(t, plainCopy(t, filepath.Join(filepath.Dir(path), backup))); got != version {
			t.Errorf("backup has version %d, want %d", got, version)
		}
		latest, _ := LatestVersion()
		if got := schemaVersion(t, plainCopy(t, path)); got != latest {
			t.Errorf("database has version %d, want %d", got, latest)
		}
	})
}

func TestTakeOverLinkJournalAtSpecialPath(t *testing.T) {
	eachSpecialPath(t, func(t *testing.T, root, path string) {
		j := newJournalAtLink(t)
		copyTo(t, j.path, path)
		older, err := os.Stat(j.path)
		if err != nil {
			t.Fatal(err)
		}
		setTime(t, path, older.ModTime())
		if err := os.Remove(j.link); err != nil {
			t.Fatal(err)
		}
		symlink(t, path, j.link)
		setTime(t, j.link+"-wal", older.ModTime().AddDate(1, 0, 0))

		conn, err := Open(context.Background(), j.link)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if got := openGroup(t, conn); got != "Jugend" {
			t.Errorf("group %q, want the one from the journal", got)
		}
		assertNames(t, root, filepath.Base(filepath.Dir(path)))
	})
}
