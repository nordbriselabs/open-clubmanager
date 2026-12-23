package handlers

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Tests of a restore of a database whose path has characters with a meaning in
// the name the SQLite driver gets (#616).

// specialEnv is an app whose database is in a folder of that name, the only
// thing in root.
func specialEnv(t *testing.T, folder string) (e *restoreEnv, root string) {
	t.Helper()
	root = t.TempDir()
	path := filepath.Join(root, folder, folder+".db")
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	e = newRestoreEnv(t)
	conn := e.mustSwitch(t, path)
	insertMarker(t, conn, "current@example.org")
	e.dbPath = path
	return e, root
}

func specialFolders() []string {
	names := []string{"Verein #1 100% ü"}
	if runtime.GOOS != "windows" { // not allowed in names there
		names = append(names, "Verein?", "Übung #1 100% ?mode=memory&x=1")
	}
	return names
}

func TestRestoreAtSpecialPath(t *testing.T) {
	for _, folder := range specialFolders() {
		for _, closed := range []bool{false, true} {
			name := folder + map[bool]string{false: ", database open", true: ", database closed"}[closed]
			t.Run(name, func(t *testing.T) {
				e, root := specialEnv(t, folder)
				if closed {
					e.closeDB(t)
				}
				e.restoreOther(t)
				if got := e.markers(t); !slices.Equal(got, []string{"restored@example.org"}) {
					t.Errorf("users after the restore %v", got)
				}
				entries, err := os.ReadDir(root)
				if err != nil || len(entries) != 1 {
					t.Errorf("files next to the folder: %v, %v", entries, err)
				}
				// Not a filepath.Glob: '?' has a meaning there too.
				files, err := os.ReadDir(filepath.Dir(e.dbPath))
				if err != nil {
					t.Fatal(err)
				}
				var copies []string
				for _, f := range files {
					if strings.Contains(f.Name(), ".pre-restore-") {
						copies = append(copies, f.Name())
					}
				}
				if len(copies) != 1 {
					t.Fatalf("copies of the previous database: %q, want one", copies)
				}
				conn, err := dbpkg.OpenExisting(filepath.Join(filepath.Dir(e.dbPath), copies[0]), url.Values{})
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				if got := markersIn(t, conn); !slices.Equal(got, []string{"current@example.org"}) {
					t.Errorf("the copy holds %v", got)
				}
			})
		}
	}
}

// openCopy writes the journal into the copy itself.
func TestConsolidateCopyAtSpecialPath(t *testing.T) {
	for _, folder := range specialFolders() {
		t.Run(folder, func(t *testing.T) {
			e, root := specialEnv(t, folder)
			copyPath := filepath.Join(filepath.Dir(e.dbPath), "copy of "+folder)
			if err := os.WriteFile(copyPath, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := copyRawDatabase(e.dbPath, copyPath); err != nil {
				t.Fatal(err)
			}
			if info, err := os.Stat(copyPath + "-wal"); err != nil || info.Size() == 0 {
				t.Fatalf("the copy has no journal: %v", err)
			}
			consolidateCopy(context.Background(), copyPath)
			if _, err := os.Stat(copyPath + "-wal"); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the journal was not written into the copy: %v", err)
			}
			conn, err := openCopy(copyPath)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if got := markersIn(t, conn); !slices.Equal(got, []string{"current@example.org"}) {
				t.Errorf("the copy holds %v", got)
			}
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 {
				t.Errorf("files next to the folder: %v, %v", entries, err)
			}
		})
	}
}

// An earlier version kept the database for "Verein?/club.db" in "Verein".
// Neither choosing the path again nor a restore may put another one there.
func TestMisplacedDatabaseIsNotHidden(t *testing.T) {
	if runtime.GOOS == "windows" {
		return // no such names there
	}
	for name, tc := range map[string]struct {
		target, link, short string // below the root
		database            bool   // there is one at the target too
	}{
		"nothing at the path":      {target: "Verein?/club.db", short: "Verein"},
		"another one at the path":  {target: "Verein?/club.db", short: "Verein", database: true},
		"link, nothing at target":  {target: "data/club.db", link: "links/club?.db", short: "links/club"},
		"link, database at target": {target: "data/club.db", link: "links/club?.db", short: "links/club", database: true},
	} {
		// setUp returns the folder, the configured path, the database file it
		// leads to and the one an earlier version used.
		setUp := func(t *testing.T) (root, configured, target, short string) {
			t.Helper()
			root = t.TempDir()
			root, err := filepath.EvalSymlinks(root) // macOS has a link in it
			if err != nil {
				t.Fatal(err)
			}
			target, short = filepath.Join(root, tc.target), filepath.Join(root, tc.short)
			configured = target
			if err := os.Mkdir(filepath.Dir(target), 0o700); err != nil {
				t.Fatal(err)
			}
			if tc.link != "" {
				configured = filepath.Join(root, tc.link)
				if err := os.Mkdir(filepath.Dir(configured), 0o700); err != nil {
					t.Fatal(err)
				}
				symlink(t, target, configured)
			}
			return root, configured, target, short
		}
		place := func(t *testing.T, path, marker string) {
			t.Helper()
			if err := os.WriteFile(path, backupDB(t, marker), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		// The way out it names must not lead to a file the app deletes.
		assertMessage := func(t *testing.T, what string, status int, message, target, short string) {
			t.Helper()
			if status != http.StatusInternalServerError || !strings.Contains(message, "it is at "+short+" instead of "+target+";") {
				t.Errorf("%s: %d %s, want an error that names %s and %s", what, status, message, short, target)
			}
			if strings.Contains(message, ".restore-") {
				t.Errorf("%s: the message names a staging file: %s", what, message)
			}
		}
		restore := func(t *testing.T, e *restoreEnv) (int, string) {
			t.Helper()
			status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, backupDB(t, "restored@example.org")}))
			return status, resp.Error
		}

		t.Run(name, func(t *testing.T) {
			root, configured, target, short := setUp(t)
			place(t, short, "earlier@example.org")
			if tc.database {
				place(t, target, "other@example.org")
			}
			before := filesBelow(t, root)

			e := newRestoreEnv(t)
			rec := e.switchTo(t, configured)
			assertMessage(t, "switch", rec.Code, rec.Body.String(), target, short)
			if got := e.markers(t); !slices.Equal(got, []string{"current@example.org"}) {
				t.Errorf("users after the refused switch %v", got)
			}
			if after := filesBelow(t, root); !maps.Equal(before, after) {
				t.Errorf("the switch changed files: %q", slices.Sorted(maps.Keys(after)))
			}

			e.closeDB(t)
			e.api.cfg.DatabasePath = configured
			status, message := restore(t, e)
			assertMessage(t, "restore", status, message, target, short)
			if after := filesBelow(t, root); !maps.Equal(before, after) {
				t.Errorf("the restore changed files: %q", slices.Sorted(maps.Keys(after)))
			}
		})

		// The file appeared while the database at the path was in use. The
		// restore must stop before it closes that one, since it could not be
		// opened again.
		if tc.database {
			t.Run(name+", in use", func(t *testing.T) {
				root, configured, target, short := setUp(t)
				place(t, target, "current@example.org")
				e := newRestoreEnv(t)
				e.mustSwitch(t, configured)
				place(t, short, "earlier@example.org")
				before := slices.Sorted(maps.Keys(filesBelow(t, root)))

				status, message := restore(t, e)
				assertMessage(t, "restore", status, message, target, short)
				if got := e.markers(t); !slices.Equal(got, []string{"current@example.org"}) {
					t.Errorf("users after the refused restore %v", got)
				}
				if after := slices.Sorted(maps.Keys(filesBelow(t, root))); !slices.Equal(before, after) {
					t.Errorf("files after the restore %q, want %q", after, before)
				}
			})
		}
	}
}

// filesBelow returns the content of all files below root.
func filesBelow(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			files[path] = string(readFile(t, path))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}
