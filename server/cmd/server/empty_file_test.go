package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
)

// Tests of a start with an empty file at the saved database path (#785).
// Earlier versions left such files when they checked a path, maybe in the empty
// folder of a drive that is not connected.

const (
	codeMissing   = "DATABASE_FILE_MISSING"
	adminPassword = "correct horse battery"
)

// withAdmin is load for an app whose setup is done.
func withAdmin(t *testing.T, load loadFunc) loadFunc {
	t.Helper()
	cfg, err := load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.AdminEmail = "admin@example.org"
	cfg.AdminPassword = passwordHash(t, adminPassword)
	return func() (config.Config, error) { return cfg, nil }
}

// startUntilEnd starts the server and returns a function that ends it, which
// also runs when the test ends.
func startUntilEnd(t *testing.T, port int, load loadFunc) (end func()) {
	t.Helper()
	stop, result := start(t, load, 0)
	ended := false
	end = func() {
		if ended {
			return
		}
		ended = true
		stop <- syscall.SIGTERM
		if err := waitFor(t, result); err != nil {
			t.Errorf("run: %v", err)
		}
	}
	t.Cleanup(end)
	waitUntilTaken(t, port)
	return end
}

// request sends a JSON body, if any, and returns the status and the answer.
func request(t *testing.T, port int, method, path, token, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d/api/v2%s", port, path), strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := http.Client{Timeout: testTimeout, Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	content, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	var answer map[string]any
	_ = json.Unmarshal(content, &answer) // a list has no fields to look at
	return res.StatusCode, answer
}

func login(t *testing.T, port int) string {
	t.Helper()
	status, answer := request(t, port, http.MethodPost, "/auth/login", "",
		fmt.Sprintf(`{"email":"admin@example.org","password":%q}`, adminPassword))
	token, _ := answer["accessToken"].(string)
	if status != http.StatusOK || token == "" {
		t.Fatalf("login: status %d, %v", status, answer)
	}
	return token
}

func saveSamePath(t *testing.T, port int, token, path string, confirm bool) (int, map[string]any) {
	t.Helper()
	return request(t, port, http.MethodPost, "/setup/configure-database", token,
		fmt.Sprintf(`{"mode":"sqlite-local","databaseUrl":%q,"confirmMissing":%t}`, path, confirm))
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &logged
}

// eachSavedPath runs test for a saved path that is the file club.db in folder
// itself, and for one that is a link to it.
func eachSavedPath(t *testing.T, test func(t *testing.T, saved, folder string)) {
	t.Run("file", func(t *testing.T) {
		folder := t.TempDir()
		test(t, filepath.Join(folder, "club.db"), folder)
	})
	t.Run("link", func(t *testing.T) {
		folder := t.TempDir()
		link := filepath.Join(t.TempDir(), "link.db")
		if err := os.Symlink(filepath.Join(folder, "club.db"), link); err != nil {
			t.Fatal(err)
		}
		test(t, link, folder)
		if entries, err := os.ReadDir(filepath.Dir(link)); err != nil || len(entries) != 1 {
			t.Errorf("files next to the link: %v, %v; want only the link", entries, err)
		}
	})
}

// The start treats the empty file like a missing one: it creates no database
// there until the user confirms it, and opens that one from then on.
func TestStartMakesNoDatabaseOfAnEmptyFile(t *testing.T) {
	eachSavedPath(t, func(t *testing.T, saved, folder string) {
		files := map[string]string{"club.db": ""}
		writeFiles(t, folder, files)
		logged := captureLog(t)
		port := freePort(t)
		load := withAdmin(t, testConfig(t, port, saved))
		end := startUntilEnd(t, port, load)

		token := login(t, port)
		if status, answer := request(t, port, http.MethodGet, "/members", token, ""); status != http.StatusServiceUnavailable || answer["code"] != codeMissing {
			t.Errorf("members: status %d, %v; want 503 %s", status, answer, codeMissing)
		}
		if _, answer := request(t, port, http.MethodGet, "/setup/status", "", ""); answer["databaseConfigured"] != false || answer["setupRequired"] != false {
			t.Errorf("setup status %v, want no database and the setup done", answer)
		}
		if status, answer := saveSamePath(t, port, token, saved, false); status != http.StatusConflict || answer["code"] != codeMissing {
			t.Errorf("same path: status %d, %v; want 409 %s", status, answer, codeMissing)
		}
		if got := readFiles(t, folder); !maps.Equal(got, files) {
			t.Fatalf("the start changed files: %s", describe(files, got))
		}

		if status, answer := saveSamePath(t, port, token, saved, true); status != http.StatusOK {
			t.Fatalf("confirmed: status %d, %v", status, answer)
		}
		if status, answer := request(t, port, http.MethodGet, "/members", token, ""); status != http.StatusOK {
			t.Errorf("members after the confirmation: status %d, %v", status, answer)
		}
		end()

		if want := "sqlite database " + filepath.Base(saved) + " is missing"; !strings.Contains(logged.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, logged)
		}
		assertNoDirInLog(t, logged.String(), folder)
		assertNoDirInLog(t, logged.String(), filepath.Dir(saved))

		startUntilEnd(t, port, load)
		if status, answer := request(t, port, http.MethodGet, "/members", login(t, port), ""); status != http.StatusOK {
			t.Errorf("members after the next start: status %d, %v", status, answer)
		}
	})
}

// With a journal next to the empty file, nobody can tell what belongs there.
// That is an error of its own, not a missing file: SQLite would delete the
// journal.
func TestStartKeepsAJournalNextToAnEmptyFile(t *testing.T) {
	for _, suffix := range []string{"-wal", "-journal", "-shm"} {
		t.Run(suffix, func(t *testing.T) {
			eachSavedPath(t, func(t *testing.T, saved, folder string) {
				files := map[string]string{"club.db": "", "club.db" + suffix: "last changes"}
				writeFiles(t, folder, files)
				logged := captureLog(t)
				port := freePort(t)
				end := startUntilEnd(t, port, withAdmin(t, testConfig(t, port, saved)))

				token := login(t, port)
				wantClosed := func(when string) {
					t.Helper()
					status, answer := request(t, port, http.MethodGet, "/members", token, "")
					if status != http.StatusServiceUnavailable || answer["code"] != nil {
						t.Errorf("members %s: status %d, %v; want 503 without a code", when, status, answer)
					}
				}
				wantClosed("after the start")
				if _, answer := request(t, port, http.MethodGet, "/setup/status", "", ""); answer["databaseConfigured"] != false {
					t.Errorf("setup status %v, want no database", answer)
				}
				// Saving the same path does not get around that (#793).
				for _, confirm := range []bool{false, true} {
					if status, answer := saveSamePath(t, port, token, saved, confirm); status != http.StatusConflict || answer["code"] != "DATABASE_EMPTY_WITH_JOURNAL" {
						t.Errorf("same path, confirmed %t: status %d, %v; want 409 DATABASE_EMPTY_WITH_JOURNAL", confirm, status, answer)
					}
				}
				if got := readFiles(t, folder); !maps.Equal(got, files) {
					t.Errorf("the start or the refused switch changed files: %s", describe(files, got))
				}
				// The API knows the error of the start and does not look for
				// the file again.
				if err := os.Remove(filepath.Join(folder, "club.db"+suffix)); err != nil {
					t.Fatal(err)
				}
				wantClosed("without the journal")
				end()

				if logs := logged.String(); !strings.Contains(logs, "stays closed") || !strings.Contains(logs, "club.db"+suffix) {
					t.Errorf("the log does not name the journal:\n%s", logs)
				}
				assertNoDirInLog(t, logged.String(), folder)
				assertNoDirInLog(t, logged.String(), filepath.Dir(saved))
			})
		})
	}
}

// Before the setup is done, an empty file at the path does not get in its way
// and needs no confirmation.
func TestFirstSetupWithAnEmptyFileAtThePath(t *testing.T) {
	eachSavedPath(t, func(t *testing.T, saved, folder string) {
		writeFiles(t, folder, map[string]string{"club.db": ""})
		port := freePort(t)
		startUntilEnd(t, port, testConfig(t, port, saved))

		if _, answer := request(t, port, http.MethodGet, "/setup/status", "", ""); answer["databaseConfigured"] != false || answer["setupRequired"] != true {
			t.Errorf("setup status %v, want no database and the setup to do", answer)
		}
		if status, answer := saveSamePath(t, port, "", saved, false); status != http.StatusOK {
			t.Fatalf("choose the path: status %d, %v", status, answer)
		}
		if status, answer := request(t, port, http.MethodPost, "/setup/initialize", "",
			fmt.Sprintf(`{"email":"admin@example.org","password":%q}`, adminPassword)); status != http.StatusCreated {
			t.Fatalf("create the admin: status %d, %v", status, answer)
		}
		if status, answer := request(t, port, http.MethodGet, "/members", login(t, port), ""); status != http.StatusOK {
			t.Errorf("members: status %d, %v", status, answer)
		}
	})
}
