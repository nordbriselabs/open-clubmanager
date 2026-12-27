package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/collab"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Log lines of failures name files without their directory, which usually
// holds the name of the user (#597). The answers to the UI keep the path.

// failOpenSwapped makes the restored database fail to open at its final place,
// with an error that names the file like the errors of dbpkg.Open do.
func failOpenSwapped(t *testing.T, before func()) {
	t.Helper()
	old := openSwapped
	openSwapped = func(_ context.Context, path string) (*sql.DB, error) {
		if before != nil {
			before()
		}
		return nil, fmt.Errorf("open sqlite %s: %w", filepath.Base(path), dbpkg.ErrSchemaTooNew)
	}
	t.Cleanup(func() { openSwapped = old })
}

func TestFailedRestoreLogsNoDirectory(t *testing.T) {
	tests := []struct {
		name string
		// fail is called when the restored database is opened at its place.
		fail      func(t *testing.T, e *restoreEnv)
		wantInLog []string
		// answerNamesPath: the previous database is not back at its place, so
		// the answer says where it is.
		answerNamesPath bool
	}{
		{"rolled back", nil, []string{"switching the database failed", "open sqlite club.db"}, false},
		{"moving back fails", func(t *testing.T, e *restoreEnv) {
			if err := os.Rename(e.dbPath+asideSuffix, filepath.Join(t.TempDir(), "away.db")); err != nil {
				t.Error(err)
			}
		}, []string{"moving the previous database back failed, it should be at club.db.restore-old"}, true},
		{"removing the restored database fails", func(t *testing.T, e *restoreEnv) {
			// A directory that is not empty cannot be removed.
			if err := os.MkdirAll(filepath.Join(e.dbPath+"-wal", "sub"), 0o700); err != nil {
				t.Error(err)
			}
		}, []string{"removing it failed, the previous database is at club.db.restore-old", "remove club.db-wal"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newRestoreEnv(t)
			dir := filepath.Dir(e.dbPath)
			failOpenSwapped(t, func() {
				if tt.fail != nil {
					tt.fail(t, e)
				}
			})
			logs := captureLog(t)

			status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, backupDB(t, "restored@example.org")}))
			wantCode(t, status, resp, http.StatusInternalServerError, "RESTORE_FAILED")
			for _, want := range tt.wantInLog {
				if !strings.Contains(logs.String(), want) {
					t.Errorf("log lacks %q:\n%s", want, logs)
				}
			}
			assertNoDirInLog(t, logs.String(), dir)
			// The user still learns where the previous database is.
			if tt.answerNamesPath && !strings.Contains(resp.Error, e.dbPath+asideSuffix) {
				t.Errorf("the answer no longer names the path: %s", resp.Error)
			}
		})
	}
}

// What swapInRestored returns can still be matched, whatever the log shows.
func TestFailedRestoreKeepsCause(t *testing.T) {
	e := newRestoreEnv(t)
	failOpenSwapped(t, nil)
	staged := e.dbPath + ".restore-1"
	if err := os.WriteFile(staged, backupDB(t, "restored@example.org"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.api.dbMu.Lock()
	err := e.api.swapInRestored(context.Background(), e.dbPath, staged)
	e.api.dbMu.Unlock()
	if !errors.Is(err, dbpkg.ErrSchemaTooNew) {
		t.Errorf("error %v, want ErrSchemaTooNew", err)
	}
}

func TestPreviousSyncStateLogsNoDirectory(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "club.db")
	writeFiles(t, map[string]string{dbPath: strings.Repeat("not a database ", 100)})
	logs := captureLog(t)

	if prev := previousSyncState(context.Background(), dbPath); prev != nil {
		t.Fatalf("sync state %+v of a file that is no database", prev)
	}
	if !strings.Contains(logs.String(), "a restored club stays blocked") {
		t.Errorf("log: %s", logs)
	}
	assertNoDirInLog(t, logs.String(), dir)
}

func TestSwitchDatabaseLogsNoDirectory(t *testing.T) {
	for name, prepare := range map[string]func(t *testing.T, dir string) string{
		"no database": func(t *testing.T, dir string) string {
			path := filepath.Join(dir, "next.db")
			writeFiles(t, map[string]string{path: strings.Repeat("not a database ", 100)})
			return path
		},
		"unreachable": func(t *testing.T, dir string) string {
			// A regular file as parent directory makes opening the database fail.
			blocker := filepath.Join(dir, "file")
			writeFiles(t, map[string]string{blocker: ""})
			return filepath.Join(blocker, "next.db")
		},
		"with file prefix": func(t *testing.T, dir string) string {
			path := filepath.Join(dir, "next.db")
			writeFiles(t, map[string]string{path: strings.Repeat("not a database ", 100)})
			return "file:" + path
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newRestoreEnv(t)
			dir := t.TempDir()
			path := prepare(t, dir)
			logs := captureLog(t)

			rec := httptest.NewRecorder()
			if e.api.switchDatabase(rec, httptest.NewRequest(http.MethodPost, "/api/v2/settings/set-db-path", nil), path, false) {
				t.Fatal("switched to a file that is no database")
			}
			if rec.Code != http.StatusInternalServerError {
				t.Errorf("status %d: %s", rec.Code, rec.Body)
			}
			if !strings.Contains(logs.String(), "switch database to next.db: ") {
				t.Errorf("log: %s", logs)
			}
			assertNoDirInLog(t, logs.String(), dir)
			assertNoDirInLog(t, logs.String(), filepath.Dir(e.dbPath))
		})
	}
}

// LogErr also knows the directory a link leads to, where the database and its
// backups really are.
func TestLogErrFollowsLink(t *testing.T) {
	dir, target := t.TempDir(), t.TempDir()
	link := filepath.Join(dir, "club.db")
	if err := os.Symlink(filepath.Join(target, "data.db"), link); err != nil {
		t.Fatal(err)
	}
	err := fmt.Errorf("backup to %s failed for %s", filepath.Join(target, "data.pre-uuid-1.db"), link)
	if got, want := LogErr(err, "file:"+link, ""), "backup to data.pre-uuid-1.db failed for club.db"; got != want {
		t.Errorf("LogErr() = %q, want %q", got, want)
	}
	if got := LogErr(nil); got != "<nil>" {
		t.Errorf("LogErr(nil) = %q", got)
	}
}

// keyFileError is what the key store returns if the key file of the device
// cannot be read: its path holds the home directory and the device id.
func keyFileError(dir string) error {
	return fmt.Errorf("collab: read device keys: %w",
		&fs.PathError{Op: "open", Path: filepath.Join(dir, "device-0192f3a1.keys"), Err: fs.ErrPermission})
}

func assertNoKeyFileInLog(t *testing.T, logs, dir, wantLine string) {
	t.Helper()
	if !strings.Contains(logs, wantLine) || !strings.Contains(logs, "permission denied") {
		t.Errorf("log lacks %q or the cause:\n%s", wantLine, logs)
	}
	assertNoDirInLog(t, logs, dir)
	if strings.Contains(logs, "0192f3a1") {
		t.Errorf("log names the key file:\n%s", logs)
	}
}

func TestLoginLogsNoKeyFile(t *testing.T) {
	api, h := newSessionTestAPI(t)
	dir := filepath.Join(t.TempDir(), "erika.mustermann", "keys")
	api.unlockKeys = func(context.Context, string) error { return keyFileError(dir) }
	logs := captureLog(t)

	loginToken(t, h, "admin@example.org", "admin-password")
	assertNoKeyFileInLog(t, logs.String(), dir, "collaboration: unlock device keys: ")
}

func TestChangePasswordLogsNoKeyFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "erika.mustermann", "keys")
	const body = `{"currentPassword":"user-password","newPassword":"new-password"}`

	t.Run("re-encrypt", func(t *testing.T) {
		api, h := collabUserTestAPI(t)
		token := loginToken(t, h, "secretary@example.org", "user-password")
		api.rewrapKeys = func(context.Context, string, string) (bool, error) { return false, keyFileError(dir) }
		logs := captureLog(t)
		if code, _ := changePassword(t, h, token, body); code != http.StatusInternalServerError {
			t.Fatalf("change password: %d, want 500", code)
		}
		assertNoKeyFileInLog(t, logs.String(), dir, "change password: re-encrypt collaboration keys: ")
	})
	t.Run("re-encrypt, state unknown", func(t *testing.T) {
		api, h := collabUserTestAPI(t)
		token := loginToken(t, h, "secretary@example.org", "user-password")
		// As collab.ChangePassphrase builds it: the causes are only text after
		// "%v", so nothing in the chain tells the log where the key file is.
		// The collab package drops its path itself
		// (TestChangePassphraseVerifyFailure there).
		api.rewrapKeys = func(context.Context, string, string) (bool, error) {
			return false, fmt.Errorf("%w: verify re-encrypted keys: %v; restore: %v",
				collab.ErrKeysPassphraseUnknown, fs.ErrPermission, fs.ErrPermission)
		}
		logs := captureLog(t)
		if code, ec := changePassword(t, h, token, body); code != http.StatusInternalServerError || ec != "KEYS_PASSWORD_MISMATCH" {
			t.Fatalf("change password: %d %q, want 500 KEYS_PASSWORD_MISMATCH", code, ec)
		}
		assertNoKeyFileInLog(t, logs.String(), dir, "change password: re-encrypt collaboration keys: ")
	})
	t.Run("restore", func(t *testing.T) {
		api, h := collabUserTestAPI(t)
		token := loginToken(t, h, "secretary@example.org", "user-password")
		failPasswordUpdates(t, api)
		calls := 0
		api.rewrapKeys = func(ctx context.Context, oldPassphrase, newPassphrase string) (bool, error) {
			if calls++; calls > 1 {
				return false, keyFileError(dir)
			}
			return api.Collab().ChangePassphrase(ctx, oldPassphrase, newPassphrase)
		}
		logs := captureLog(t)
		if code, ec := changePassword(t, h, token, body); code != http.StatusInternalServerError || ec != "KEYS_PASSWORD_MISMATCH" {
			t.Fatalf("change password: %d %q, want 500 KEYS_PASSWORD_MISMATCH", code, ec)
		}
		assertNoKeyFileInLog(t, logs.String(), dir, "change password: restore collaboration keys: ")
	})
}

func TestResetPasswordLogsNoConfigDirectory(t *testing.T) {
	api, router, _, _ := newResetTestAPI(t)
	const token = "test-reset-token"
	if err := api.store().CreatePasswordResetToken(context.Background(), dbpkg.AdminUserID, token, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	// A regular file as parent directory makes saving the config fail.
	dir := filepath.Join(t.TempDir(), "erika.mustermann")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, map[string]string{filepath.Join(dir, "file"): ""})
	api.cfgFilePath = filepath.Join(dir, "file", "app", "config.json")
	logs := captureLog(t)

	if code := doJSON(t, router, http.MethodPost, "/api/v2/auth/reset-password", resetBody(token, "new-secret-123"), nil); code != http.StatusInternalServerError {
		t.Fatalf("reset: %d, want 500", code)
	}
	if !strings.Contains(logs.String(), "password reset: failed to save config: ") {
		t.Errorf("log: %s", logs)
	}
	assertNoDirInLog(t, logs.String(), dir)
	if got := api.admin().PasswordHash; got != "old-hash" {
		t.Errorf("the password that was not saved stays valid: %q", got)
	}
}
