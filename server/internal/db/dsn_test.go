package db

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPathURI(t *testing.T) {
	for in, want := range map[string]string{
		"/home/a/club.db":     "file:///home/a/club.db",
		"data/club.db":        "file:data/club.db",
		"/a/#1?x%/club.db":    "file:///a/%231%3Fx%25/club.db",
		"/a/%3F ü.db":         "file:///a/%253F ü.db",
		"//server/share/c.db": "file:////server/share/c.db",
		// Ordinary names on Unix.
		"C:/x/club.db":      "file:C:/x/club.db",
		"//?/C:/x/club.db":  "file:////%3F/C:/x/club.db",
		`/a/back\slash.db`:  `file:///a/back\slash.db`,
		"file:x?mode=ro.db": "file:file:x%3Fmode=ro.db",
	} {
		if got, err := pathURI(in, false); err != nil || got != want {
			t.Errorf("pathURI(%q, false) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestPathURIWindows(t *testing.T) {
	const volume = `Volume{0f3c1f2e-0000-0000-0000-100000000000}`
	for in, want := range map[string]string{
		`C:\x\club.db`:                      `file:C:\x\club.db`,
		`C:/x/club.db`:                      `file:C:\x\club.db`,
		`C:\Verein #1 100%\Übung.db`:        `file:C:\Verein %231 100%25\Übung.db`,
		`\\server\share\Verein #1\c.db`:     `file:\\server\share\Verein %231\c.db`,
		`//server/share/c.db`:               `file:\\server\share\c.db`,
		`\\?\` + volume + `\club.db`:        `file:\\%3F\` + volume + `\club.db`,
		`//?/` + volume + `/a/club.db`:      `file:\\%3F\` + volume + `\a\club.db`,
		`\\?\C:\x\club.db`:                  `file:\\%3F\C:\x\club.db`,
		`\\?\UNC\server\share\Vör ein\c.db`: `file:\\%3F\UNC\server\share\Vör ein\c.db`,
		`\x\club.db`:                        `file:\x\club.db`,
		`data\club.db`:                      `file:data\club.db`,
	} {
		got, err := pathURI(in, true)
		if err != nil || got != want {
			t.Errorf("pathURI(%q, true) = %q, %v; want %q", in, got, err, want)
			continue
		}
		// What SQLite decodes is the path itself.
		decoded, err := url.PathUnescape(strings.TrimPrefix(got, "file:"))
		if err != nil || decoded != strings.ReplaceAll(in, "/", `\`) {
			t.Errorf("%q decodes to %q, %v", got, decoded, err)
		}
	}
}

func TestPathURIRefuses(t *testing.T) {
	for name, path := range map[string]string{
		"empty":          "",
		"null character": "/x/club\x00.db",
		"in memory":      ":memory:",
	} {
		for _, windows := range []bool{false, true} {
			if got, err := pathURI(path, windows); !errors.Is(err, ErrUnsafePath) {
				t.Errorf("%s: %q, %v; want ErrUnsafePath", name, got, err)
			}
		}
	}
	const half = "C:/x/\xed\xa0\x80.db" // half a UTF-16 character, as Go names it
	if got, err := pathURI(half, true); !errors.Is(err, ErrUnsafePath) {
		t.Errorf("invalid character on Windows: %q, %v; want ErrUnsafePath", got, err)
	}
	if _, err := pathURI(half, false); err != nil {
		t.Errorf("on Unix a name can hold any bytes: %v", err)
	}
}

// Nothing is created for a path SQLite would take for another one.
func TestOpenRefusesUnsafePath(t *testing.T) {
	dir := realTempDir(t)
	t.Chdir(dir)
	for _, path := range []string{filepath.Join(dir, "club\x00.db"), ":memory:"} {
		conn, err := Open(context.Background(), path)
		if err == nil {
			conn.Close()
		}
		if !errors.Is(err, ErrUnsafePath) {
			t.Errorf("Open(%q): %v, want ErrUnsafePath", path, err)
		}
		if conn, err := OpenExisting(path, url.Values{}); !errors.Is(err, ErrUnsafePath) {
			if err == nil {
				conn.Close()
			}
			t.Errorf("OpenExisting(%q): %v, want ErrUnsafePath", path, err)
		}
	}
	assertNames(t, dir)
}

func TestOpenExistingCreatesNothing(t *testing.T) {
	dir := realTempDir(t)
	conn, err := OpenExisting(filepath.Join(dir, "club.db"), url.Values{})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.Ping(); err == nil {
		t.Error("a missing database was opened")
	}
	assertNames(t, dir)
}

// oldOpen opens a database the way versions before #616 did.
func oldOpen(t *testing.T, path string) *sql.DB {
	t.Helper()
	conn, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	return conn
}

func insertOld(t *testing.T, path string) *sql.DB {
	t.Helper()
	conn := oldOpen(t, path)
	for _, stmt := range []string{`CREATE TABLE club (name)`, `INSERT INTO club VALUES ('Jugend')`} {
		if _, err := conn.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	return conn
}

// Earlier versions kept the database for "/x/Verein?/club.db" in "/x/Verein".
// Open must not hide that database behind a new or another one.
func TestOpenRefusesWhileDatabaseIsMisplaced(t *testing.T) {
	if runtime.GOOS == "windows" {
		return // no such names there
	}
	type state struct{ root, path, configured, short string }
	for name, prepare := range map[string]func(t *testing.T, s *state){
		"missing": func(*testing.T, *state) {},
		// Earlier versions created one when they checked the path.
		"empty file":       func(t *testing.T, s *state) { writeEmpty(t, s.path) },
		"another database": func(t *testing.T, s *state) { clubAt(t, s.path) },
		"through a link": func(t *testing.T, s *state) {
			s.configured = filepath.Join(realTempDir(t), "club.db")
			symlink(t, s.path, s.configured)
		},
	} {
		for _, crashed := range []bool{false, true} {
			t.Run(name+map[bool]string{true: " after a crash"}[crashed], func(t *testing.T) {
				root := realTempDir(t)
				s := state{root: root, path: filepath.Join(root, "Verein?", "club.db"), short: filepath.Join(root, "Verein")}
				s.configured = s.path
				if err := os.Mkdir(filepath.Dir(s.path), 0o700); err != nil {
					t.Fatal(err)
				}
				conn := insertOld(t, s.path)
				if crashed {
					// The changes are only in the journal.
					wal := readTestFile(t, s.short+"-wal")
					if err := conn.Close(); err != nil {
						t.Fatal(err)
					}
					writeEmpty(t, s.short)
					if err := os.WriteFile(s.short+"-wal", wal, 0o600); err != nil {
						t.Fatal(err)
					}
				} else if err := conn.Close(); err != nil {
					t.Fatal(err)
				}
				if !exists(s.short) {
					t.Fatal("the earlier way did not use the shortened name; the test is wrong")
				}
				prepare(t, &s)
				before := treeOf(t, root)

				opened, err := Open(context.Background(), s.configured)
				if err == nil {
					opened.Close()
				}
				if !errors.Is(err, ErrMisplacedDatabase) || !strings.Contains(err.Error(), s.short+" ") {
					t.Errorf("Open: %v, want ErrMisplacedDatabase naming %s", err, s.short)
				}
				if err := CheckMisplaced(s.configured); !errors.Is(err, ErrMisplacedDatabase) {
					t.Errorf("CheckMisplaced: %v, want ErrMisplacedDatabase", err)
				}
				if after := treeOf(t, root); !maps.Equal(before, after) {
					t.Errorf("files changed: %v, want %v", after, before)
				}
			})
		}
	}
}

// The way out the error names.
func TestOpenAfterMisplacedDatabaseWasMoved(t *testing.T) {
	if runtime.GOOS == "windows" {
		return // no such names there
	}
	root := realTempDir(t)
	path, short := filepath.Join(root, "Verein?", "club.db"), filepath.Join(root, "Verein")
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	clubAt(t, short)
	if _, err := Open(context.Background(), path); !errors.Is(err, ErrMisplacedDatabase) {
		t.Fatalf("Open: %v, want ErrMisplacedDatabase", err)
	}
	// The file itself can still be chosen.
	conn, err := Open(context.Background(), short)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(short, path); err != nil {
		t.Fatal(err)
	}
	if conn, err = Open(context.Background(), path); err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if got := openGroup(t, conn); got != "Jugend" {
		t.Errorf("group %q, want Jugend", got)
	}
}

// Only a database at the shortened name counts.
func TestCheckMisplacedIgnoresOtherFiles(t *testing.T) {
	root := realTempDir(t)
	at := func(name string) string { return filepath.Join(root, name) }
	if err := os.Mkdir(at("folder"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, root, "text")
	writeEmpty(t, at("empty"))
	clubAt(t, at("club"))
	for _, name := range []string{"folder?.db", "text?.db", "empty?.db", "none?.db", "?.db", "club.db"} {
		if err := CheckMisplaced(at(name)); err != nil {
			t.Errorf("CheckMisplaced(%q): %v", name, err)
		}
	}
	if err := checkMisplaced(Location{Path: at("club?.db")}, false); !errors.Is(err, ErrMisplacedDatabase) {
		t.Errorf("a database at the shortened name: %v, want ErrMisplacedDatabase", err)
	}
	// A damaged one counts, too: it can be the only one of the club.
	data := readTestFile(t, at("club"))
	badHeader := append([]byte(nil), data...)
	clear(badHeader[len(sqliteHeader):100])
	for name, content := range map[string][]byte{"cut": data[:len(data)/2], "cut-header": data[:50], "bad-header": badHeader} {
		if err := os.WriteFile(at(name), content, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := checkMisplaced(Location{Path: at(name + "?.db")}, false); !errors.Is(err, ErrMisplacedDatabase) {
			t.Errorf("damaged database %q at the shortened name: %v, want ErrMisplacedDatabase", name, err)
		}
	}
	// On Windows only the prefix of a path has a '?'.
	if err := checkMisplaced(Location{Path: at("club?.db")}, true); err != nil {
		t.Errorf("on Windows: %v", err)
	}
}

func writeEmpty(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// treeOf returns the content of all files below root.
func treeOf(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			files[path] = string(readTestFile(t, path))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}
