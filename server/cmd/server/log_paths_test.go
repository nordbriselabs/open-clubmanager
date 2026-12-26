package main

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

// assertNoDirInLog fails if the log names dir: the directory of the database
// usually holds the name of the user (#597).
func assertNoDirInLog(t *testing.T, logs, dir string) {
	t.Helper()
	for _, d := range []string{dir, filepath.ToSlash(dir)} {
		if strings.Contains(logs, d) {
			t.Errorf("log names the directory %s:\n%s", d, logs)
		}
	}
}

// A start that cannot open the database says so in the log, with the name of
// the file but without its directory.
func TestStartLogsNoDirectory(t *testing.T) {
	notADatabase := strings.Repeat("not a database ", 100)
	for name, tc := range map[string]struct {
		// prepare returns the configured path and the directories the log must
		// not name.
		prepare func(t *testing.T) (dbPath string, dirs []string)
		want    string
	}{
		"missing": {func(t *testing.T) (string, []string) {
			dir := t.TempDir()
			return filepath.Join(dir, "club.db"), []string{dir}
		}, "sqlite database club.db is missing"},
		"cannot be looked at": {func(t *testing.T) (string, []string) {
			// A regular file as parent directory: the file is not just missing.
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{"file": ""})
			return filepath.Join(dir, "file", "club.db"), []string{dir}
		}, "failed to stat sqlite database club.db: "},
		"not readable as a database": {func(t *testing.T) (string, []string) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{"club.db": notADatabase})
			return filepath.Join(dir, "club.db"), []string{dir}
		}, "failed to open database: open sqlite club.db: "},
		"with file prefix": {func(t *testing.T) (string, []string) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{"club.db": notADatabase})
			return "file:" + filepath.Join(dir, "club.db"), []string{dir}
		}, "failed to open database: open sqlite club.db: "},
		"not readable behind a link": {func(t *testing.T) (string, []string) {
			if runtime.GOOS == "windows" {
				t.Skip("links need a privilege there")
			}
			dir, target := t.TempDir(), t.TempDir()
			writeFiles(t, target, map[string]string{"data.db": notADatabase})
			link := filepath.Join(dir, "club.db")
			if err := os.Symlink(filepath.Join(target, "data.db"), link); err != nil {
				t.Fatal(err)
			}
			return link, []string{dir, target}
		}, "failed to open database: open sqlite data.db: "},
	} {
		t.Run(name, func(t *testing.T) {
			dbPath, dirs := tc.prepare(t)
			var logged bytes.Buffer
			log.SetOutput(&logged)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })

			port := freePort(t)
			stop, result := start(t, testConfig(t, port, dbPath), 0)
			waitUntilTaken(t, port)
			body, err := setupStatus(port)
			if err != nil {
				t.Errorf("the app does not answer: %v", err)
			}
			stop <- syscall.SIGTERM
			if err := waitFor(t, result); err != nil {
				t.Errorf("run: %v", err)
			}

			logs := logged.String()
			if !strings.Contains(logs, tc.want) {
				t.Errorf("log lacks %q:\n%s", tc.want, logs)
			}
			for _, dir := range dirs {
				assertNoDirInLog(t, logs, dir)
			}
			// No database was put where none could be opened.
			if strings.Contains(tc.want, "missing") || strings.Contains(tc.want, "stat") {
				if _, err := os.Lstat(strings.TrimPrefix(dbPath, "file:")); err == nil {
					t.Error("the start created a database")
				}
				if !strings.Contains(body, `"databaseConfigured":false`) {
					t.Errorf("setup status = %q, want no database", body)
				}
			}
		})
	}
}
