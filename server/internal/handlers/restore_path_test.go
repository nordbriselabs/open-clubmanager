package handlers

import (
	"context"
	"errors"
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
	root := t.TempDir()
	path, short := filepath.Join(root, "Verein?", "club.db"), filepath.Join(root, "Verein")
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	data := backupDB(t, "earlier@example.org")
	if err := os.WriteFile(short, data, 0o600); err != nil {
		t.Fatal(err)
	}

	assertNothingChanged := func(what string) {
		t.Helper()
		if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != 0 {
			t.Errorf("%s: files at the path: %v, %v", what, entries, err)
		}
		if string(readFile(t, short)) != string(data) {
			t.Errorf("%s: the database changed", what)
		}
	}

	e := newRestoreEnv(t)
	if rec := e.switchTo(t, path); rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), short+" ") {
		t.Errorf("switch: %d %s, want an error naming %s", rec.Code, rec.Body, short)
	}
	if got := e.markers(t); !slices.Equal(got, []string{"current@example.org"}) {
		t.Errorf("users after the refused switch %v", got)
	}
	assertNothingChanged("switch")

	e.closeDB(t)
	e.api.cfg.DatabasePath = path
	status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, backupDB(t, "restored@example.org")}))
	if status != http.StatusInternalServerError || !strings.Contains(resp.Error, short+" ") {
		t.Errorf("restore: %d %s, want an error naming %s", status, resp.Error, short)
	}
	assertNothingChanged("restore")
}
