//go:build !windows

// Not on Windows: a lock belongs to the handle there, not to the process.

package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

const tryLockEnv = "OCM_TEST_TRY_LOCK"

// TestTryLockDatabase is the other process of the tests below, which start it;
// by itself it does nothing. It says whether it could lock the database file
// like SQLite does when it closes a database as its last user (the "shared
// bytes" in os.h of SQLite). The package db has the same helper.
func TestTryLockDatabase(t *testing.T) {
	path := os.Getenv(tryLockEnv)
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	lock := syscall.Flock_t{Type: syscall.F_WRLCK, Whence: io.SeekStart, Start: 0x40000002, Len: 510}
	err = syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, &lock)
	switch {
	case err == nil:
		fmt.Println("\nfree")
	case errors.Is(err, syscall.EAGAIN), errors.Is(err, syscall.EACCES):
		fmt.Println("\nlocked")
	default:
		t.Fatal(err)
	}
}

func lockedForOthers(t *testing.T, path string) bool {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestTryLockDatabase$")
	cmd.Env = append(os.Environ(), tryLockEnv+"="+path)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	locked, free := strings.Contains(string(out), "\nlocked"), strings.Contains(string(out), "\nfree")
	if locked == free {
		t.Fatalf("the other process says %q", out)
	}
	return locked
}

// namesIn lists the files in dir. Unlike folderState it does not open them: that
// would drop the locks itself.
func namesIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// pathChecks are the two endpoints that check a database path.
var pathChecks = map[string]struct {
	field string
	serve func(*API, http.ResponseWriter, *http.Request)
}{
	"check-db-path": {"path", (*API).ValidateDbPath},
	"check-db-url":  {"databaseUrl", (*API).ValidateDbUrl},
}

func checkPath(t *testing.T, api *API, endpoint, path string) openapi.ValidationResponse {
	t.Helper()
	check := pathChecks[endpoint]
	body, err := json.Marshal(map[string]string{check.field: path})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	check.serve(api, rec, httptest.NewRequest(http.MethodPost, "/api/v2/validation/"+endpoint, strings.NewReader(string(body))))
	var resp openapi.ValidationResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("status %d, %v: %s", rec.Code, err, rec.Body)
	}
	return resp
}

// The settings check the path in use whenever its field loses focus. That must
// not drop the locks SQLite holds on the open database (#720).
func TestValidatePathKeepsLock(t *testing.T) {
	for endpoint := range pathChecks {
		for name, pathTo := range map[string]func(t *testing.T, dbPath string) string{
			"same path": func(_ *testing.T, dbPath string) string { return dbPath },
			"file: prefix": func(_ *testing.T, dbPath string) string {
				return "file:" + dbPath
			},
			"symbolic link": func(t *testing.T, dbPath string) string {
				link := filepath.Join(t.TempDir(), "link.db")
				symlink(t, dbPath, link)
				return link
			},
			"hard link": func(t *testing.T, dbPath string) string {
				link := filepath.Join(filepath.Dir(dbPath), "other.db")
				if err := os.Link(dbPath, link); err != nil {
					t.Fatal(err)
				}
				return link
			},
		} {
			t.Run(endpoint+"/"+name, func(t *testing.T) {
				e := newRestoreEnv(t)
				path := pathTo(t, e.dbPath)
				if !lockedForOthers(t, e.dbPath) {
					t.Fatal("the test needs a database that SQLite has locked")
				}
				before := namesIn(t, filepath.Dir(e.dbPath))
				if got := checkPath(t, e.api, endpoint, path); !got.Valid {
					t.Errorf("path refused: %v", *got.I18nToken)
				}
				if !lockedForOthers(t, e.dbPath) {
					t.Error("the lock is gone after the check")
				}
				if after := namesIn(t, filepath.Dir(e.dbPath)); !slices.Equal(before, after) {
					t.Errorf("files %v, before %v", after, before)
				}
			})
		}
	}
}

// During a switch both databases are open, but only one of them is known as the
// active one. The check runs without waiting and drops the locks of neither.
func TestValidatePathDuringSwitchKeepsLocks(t *testing.T) {
	e := newRestoreEnv(t)
	previous, chosen := e.dbPath, filepath.Join(t.TempDir(), "chosen.db")
	checked := false
	before := switchStep
	t.Cleanup(func() { switchStep = before })
	switchStep = func(step string) {
		if step != "opened" {
			return
		}
		checked = true
		for _, path := range []string{previous, chosen} {
			if !lockedForOthers(t, path) {
				t.Errorf("%s is not locked; the test needs that", filepath.Base(path))
			}
			// The switch holds a.dbMu and the only connection here.
			done := make(chan openapi.ValidationResponse, 1)
			go func() { done <- validateSQLitePath(path) }()
			select {
			case got := <-done:
				if !got.Valid {
					t.Errorf("%s refused: %v", filepath.Base(path), *got.I18nToken)
				}
			case <-time.After(10 * time.Second):
				t.Errorf("the check of %s waits for the switch", filepath.Base(path))
			}
			if !lockedForOthers(t, path) {
				t.Errorf("the lock on %s is gone after the check", filepath.Base(path))
			}
		}
	}
	e.mustSwitch(t, chosen)
	if !checked {
		t.Error("the switch did not reach the step")
	}
}

// A check while a request uses the database, and a restore or switch holds or
// waits for a.dbMu, does not wait for them.
func TestValidatePathDoesNotWait(t *testing.T) {
	for endpoint := range pathChecks {
		t.Run(endpoint, func(t *testing.T) {
			e := newRestoreEnv(t)
			held, err := e.api.conn.Conn(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer held.Close()
			e.api.dbMu.Lock()
			defer e.api.dbMu.Unlock()
			done := make(chan struct{})
			go func() {
				defer close(done)
				if got := checkPath(t, e.api, endpoint, e.dbPath); !got.Valid {
					t.Errorf("path refused: %v", *got.I18nToken)
				}
			}()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Error("the check waits")
			}
		})
	}
}

// The check gives the answer opening the file would give, also for a file and a
// folder without write permission. (root may write to both.)
func TestValidatePathWithoutWritePermission(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "club.db")
	if err := os.WriteFile(file, []byte("data"), 0o400); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(file, os.O_WRONLY, 0)
	if err == nil {
		f.Close()
	}
	writable := err == nil
	wantAnswer := func(path string) {
		t.Helper()
		got := validateSQLitePath(path)
		if got.Valid != writable {
			t.Errorf("%s: valid %v, want %v", filepath.Base(path), got.Valid, writable)
		} else if !writable && *got.I18nToken != "error.notwritable" {
			t.Errorf("%s: %s, want error.notwritable", filepath.Base(path), *got.I18nToken)
		}
	}
	wantAnswer(file)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	wantAnswer(filepath.Join(dir, "new.db"))
	if names := namesIn(t, dir); len(names) != 1 {
		t.Errorf("files left: %v", names)
	}
	if string(readFile(t, file)) != "data" {
		t.Error("the check changed the file")
	}
}
