package db

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Tests of a database path that is a symbolic link (#595). On Windows, creating
// one needs the developer mode; without it these tests fail.

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// realTempDir is a temporary folder without links in its path (macOS has one).
func realTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLocate(t *testing.T) {
	root := realTempDir(t)
	at := func(names ...string) string { return filepath.Join(append([]string{root}, names...)...) }
	for _, dir := range []string{"links", "deep", filepath.Join("deep", "data")} {
		if err := os.Mkdir(at(dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeFiles(t, root, "real.db")
	symlink(t, at("real.db"), at("links", "absolute.db"))
	symlink(t, filepath.Join("..", "real.db"), at("links", "relative.db"))
	symlink(t, filepath.Join("..", "deep", "new.db"), at("links", "missing.db"))
	symlink(t, "relative.db", at("links", "chain.db"))
	// "folder/.." is the parent of the folder the link leads to.
	symlink(t, at("deep", "data"), at("links", "folder"))
	symlink(t, "folder"+string(filepath.Separator)+".."+string(filepath.Separator)+"up.db", at("links", "up.db"))

	for name, tc := range map[string]struct {
		in, path string
		links    []string
	}{
		"file":           {at("real.db"), at("real.db"), nil},
		"missing file":   {at("none.db"), at("none.db"), nil},
		"missing folder": {at("none", "none.db"), at("none", "none.db"), nil},
		// Only a link at the path itself is followed.
		"file in a linked folder": {at("links", "folder", "x.db"), at("links", "folder", "x.db"), nil},
		"absolute":                {at("links", "absolute.db"), at("real.db"), []string{at("links", "absolute.db")}},
		"file prefix":             {"file:" + at("links", "absolute.db"), at("real.db"), []string{at("links", "absolute.db")}},
		"relative":                {at("links", "relative.db"), at("real.db"), []string{at("links", "relative.db")}},
		"target missing":          {at("links", "missing.db"), at("deep", "new.db"), []string{at("links", "missing.db")}},
		"chain":                   {at("links", "chain.db"), at("real.db"), []string{at("links", "chain.db"), at("links", "relative.db")}},
		"up from a linked folder": {at("links", "up.db"), at("deep", "up.db"), []string{at("links", "up.db")}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Locate(tc.in)
			if err != nil || got.Path != tc.path || !slices.Equal(got.Links, tc.links) {
				t.Errorf("Locate = %+v, %v; want %s, %v", got, err, tc.path, tc.links)
			}
		})
	}

	// A relative path stays relative, also through a link.
	t.Chdir(at("links"))
	if got, err := Locate("chain.db"); err != nil || got.Path != filepath.Join("..", "real.db") {
		t.Errorf("Locate = %+v, %v; want a relative path", got, err)
	}
}

func TestLocateRefuses(t *testing.T) {
	dir := realTempDir(t)
	link := func(name, target string) string {
		symlink(t, target, filepath.Join(dir, name))
		return filepath.Join(dir, name)
	}
	link("b.db", "a.db")
	long := link("0.db", "none.db")
	for i := 1; i <= maxLinks; i++ {
		long = link(fmt.Sprintf("%d.db", i), filepath.Base(long))
	}
	for name, tc := range map[string]struct {
		path          string
		folderMissing bool
	}{
		"circle":          {link("a.db", "b.db"), false},
		"too many links":  {long, false},
		"folder missing":  {link("c.db", filepath.Join("none", "club.db")), true},
		"parent folder":   {link("d.db", ".."), false},
		"ends in a slash": {link("e.db", "none"+string(filepath.Separator)), false},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Locate(tc.path)
			if !errors.Is(err, ErrLink) || errors.Is(err, fs.ErrNotExist) != tc.folderMissing {
				t.Errorf("error %v, want ErrLink, missing folder: %v", err, tc.folderMissing)
			}
			if err != nil && strings.Contains(err.Error(), dir) {
				t.Errorf("the error names the directory: %v", err)
			}
			if conn, err := Open(context.Background(), tc.path); !errors.Is(err, ErrLink) {
				if err == nil {
					conn.Close()
				}
				t.Errorf("Open: %v, want ErrLink", err)
			}
		})
	}
}

// journalAtLink is a closed database behind a link, whose last change, the
// group "g1", is only in a journal next to the link.
type journalAtLink struct {
	loc        Location
	link, path string
}

func newJournalAtLink(t *testing.T) journalAtLink {
	t.Helper()
	src := filepath.Join(t.TempDir(), "src.db")
	conn, err := Open(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec(`INSERT INTO groups (id, name, created_at, updated_at) VALUES ('g1', 'Jugend', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	j := journalAtLink{link: filepath.Join(realTempDir(t), "club.db"), path: filepath.Join(realTempDir(t), "data.db")}
	copyTo(t, src, j.path)
	copyTo(t, src+"-wal", j.link+"-wal")
	setTime(t, j.path, time.Now().Add(-time.Hour))
	symlink(t, j.path, j.link)
	if j.loc, err = Locate(j.link); err != nil {
		t.Fatal(err)
	}
	return j
}

func copyTo(t *testing.T, from, to string) {
	t.Helper()
	data, err := os.ReadFile(from)
	if err == nil {
		err = os.WriteFile(to, data, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func setTime(t *testing.T, path string, at time.Time) {
	t.Helper()
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// files returns the content of all files next to the link and the database.
func (j journalAtLink) files(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, dir := range []string{filepath.Dir(j.link), filepath.Dir(j.path)} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			key := filepath.Join(filepath.Base(dir), e.Name())
			if e.Type()&fs.ModeSymlink != 0 {
				out[key] = "link"
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			out[key] = string(data)
		}
	}
	return out
}

func (j journalAtLink) assertGroup(t *testing.T) {
	t.Helper()
	conn, err := Open(context.Background(), j.link)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM groups WHERE id = 'g1'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d groups, %v; the change in the journal is lost", n, err)
	}
	assertMissing(t, j.link+"-wal")
}

// foldIntoMain writes the journal next to the link into the database, as
// SQLite does from time to time, and leaves the journal.
func (j journalAtLink) foldIntoMain(t *testing.T) {
	t.Helper()
	tmp := filepath.Join(t.TempDir(), "club.db")
	copyTo(t, j.path, tmp)
	copyTo(t, j.link+"-wal", tmp+"-wal")
	if err := foldWAL(context.Background(), tmp); err != nil {
		t.Fatal(err)
	}
	copyTo(t, tmp, j.path)
	setTime(t, j.path, time.Now().Add(time.Hour))
}

func TestTakeOverLinkJournal(t *testing.T) {
	for name, prepare := range map[string]func(t *testing.T, j journalAtLink){
		"database older than the journal": func(*testing.T, journalAtLink) {},
		// It is newer then, but holds the same changes.
		"journal already written into the database": func(t *testing.T, j journalAtLink) { j.foldIntoMain(t) },
		"cut off after the copy": func(t *testing.T, j journalAtLink) {
			copyTo(t, j.link+"-wal", j.path+"-wal")
		},
		"empty rollback journal": func(t *testing.T, j journalAtLink) {
			if err := os.WriteFile(j.link+"-journal", nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			j := newJournalAtLink(t)
			prepare(t, j)
			j.assertGroup(t)
		})
	}
}

func TestTakeOverLinkJournalRefuses(t *testing.T) {
	write := func(t *testing.T, path string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("journal"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, prepare := range map[string]func(t *testing.T, j *journalAtLink){
		"database changed without it": func(t *testing.T, j *journalAtLink) { setTime(t, j.path, time.Now().Add(time.Hour)) },
		"database has its own":        func(t *testing.T, j *journalAtLink) { write(t, j.path+"-wal") },
		"database has a rollback journal": func(t *testing.T, j *journalAtLink) {
			write(t, j.path+"-journal")
		},
		"rollback journal next to the link": func(t *testing.T, j *journalAtLink) { write(t, j.link+"-journal") },
		"no database": func(t *testing.T, j *journalAtLink) {
			if err := os.Remove(j.path); err != nil {
				t.Fatal(err)
			}
		},
		"empty database": func(t *testing.T, j *journalAtLink) {
			if err := os.Truncate(j.path, 0); err != nil {
				t.Fatal(err)
			}
		},
		"damaged together": func(t *testing.T, j *journalAtLink) {
			// Pages of another database after the same header.
			f, err := os.OpenFile(j.path, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if _, err := f.WriteAt([]byte(strings.Repeat("x", 20000)), 8192); err != nil {
				t.Fatal(err)
			}
			setTime(t, j.path, time.Now().Add(-time.Hour))
		},
		"more than one": func(t *testing.T, j *journalAtLink) {
			second := filepath.Join(filepath.Dir(j.link), "second.db")
			symlink(t, j.link, second)
			copyTo(t, j.link+"-wal", second+"-wal")
			j.link = second
		},
		"copy fails": func(t *testing.T, _ *journalAtLink) {
			replaceHook(t, &linkFile, func(string, string) error { return fs.ErrExist })
		},
		"directory not flushed": func(t *testing.T, _ *journalAtLink) {
			replaceHook(t, &syncBackupDir, func(string) error { return errors.New("disk full") })
		},
		"old journal cannot be renamed": func(t *testing.T, _ *journalAtLink) {
			replaceHook(t, &renameJournal, func(from, to string) error {
				return &os.LinkError{Op: "rename", Old: from, New: to, Err: os.ErrPermission}
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			j := newJournalAtLink(t)
			prepare(t, &j)
			before := j.files(t)
			conn, err := Open(context.Background(), j.link)
			if err == nil {
				conn.Close()
			}
			if !errors.Is(err, ErrLinkJournal) {
				t.Fatalf("error %v, want ErrLinkJournal", err)
			}
			if strings.Contains(err.Error(), filepath.Dir(j.link)) || strings.Contains(err.Error(), filepath.Dir(j.path)) {
				t.Errorf("the error names the directory: %v", err)
			}
			if after := j.files(t); !maps.Equal(after, before) {
				t.Errorf("files changed: %v, want %v (or other content)", slices.Sorted(maps.Keys(after)), slices.Sorted(maps.Keys(before)))
			}
		})
	}
}

// A journal next to the link that is a link to the one of the database.
func TestLinkedJournalIsTheOneOfTheDatabase(t *testing.T) {
	j := newJournalAtLink(t)
	if err := os.Rename(j.link+"-wal", j.path+"-wal"); err != nil {
		t.Fatal(err)
	}
	symlink(t, j.path+"-wal", j.link+"-wal")
	if err := TakeOverLinkJournal(context.Background(), j.loc); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(j.link + "-wal"); err != nil {
		t.Error(err)
	}
}

// The backup before an update goes next to the database. Backups and temporary
// copies earlier versions wrote next to the link follow the same rules as
// before.
func TestOpenThroughLinkKeepsBackupsAtTarget(t *testing.T) {
	prev := previousVersion(t)
	linkDir, dataDir := realTempDir(t), realTempDir(t)
	link, path := filepath.Join(linkDir, "club.db"), filepath.Join(dataDir, "data.db")
	writeDBAtVersion(t, path, prev)
	symlink(t, path, link)
	stay := []string{backupName(prev-1, "20261101-090000.000"), backupName(prev-2, "20261001-090000.000"), "club-kopie.db"}
	writeFiles(t, linkDir, stay...)
	writeFiles(t, linkDir,
		backupName(prev, "20261110-090000.000"),
		backupName(prev-3, "20260901-090000.000"),
		backupName(prev, "20261112-090000.000")+tempBackupSuffix)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))

	conn, err := Open(context.Background(), link)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()

	assertFiles(t, linkDir, append(stay, "club.db")...)
	assertFiles(t, dataDir, "data.db", fmt.Sprintf("data%s%05d-20261215-101500.000.db", preMigrationInfix, prev))
}

// A link may lead to a file that looks like a backup of the database at the
// link. It is the database in use and never deleted.
func TestOpenThroughLinkToFileNamedLikeABackup(t *testing.T) {
	prev := previousVersion(t)
	for _, name := range []string{
		backupName(prev, "20261110-090000.000"),
		backupName(prev, "20261110-090000.000") + tempBackupSuffix,
		backupName(prev-3, "20260901-090000.000"),
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, name)
			writeDBAtVersion(t, path, prev)
			symlink(t, name, filepath.Join(dir, "club.db"))
			conn, err := Open(context.Background(), filepath.Join(dir, "club.db"))
			if err != nil {
				t.Fatal(err)
			}
			conn.Close()
			if v := schemaVersion(t, path); v != prev+1 {
				t.Errorf("schema version %d, want %d", v, prev+1)
			}
		})
	}
}
