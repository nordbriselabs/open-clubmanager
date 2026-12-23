package main

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
)

// configFile makes config.Load read a config file of the test and returns a
// function that replaces it, as a running app does when it saves.
func configFile(t *testing.T) (save func(config.Config)) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("SERVER_CONFIG_FILE", path)
	for _, name := range []string{
		"PORT", "BIND_ADDRESS", "DATABASE_PATH", "JWT_SECRET", "JWT_ACCESS_SECRET",
		"JWT_SECRET_FILE", "ADMIN_EMAIL", "ADMIN_PASSWORD_HASH",
	} {
		t.Setenv(name, "")
	}
	return func(cfg config.Config) {
		t.Helper()
		if err := config.Save(cfg, path); err != nil {
			t.Fatal(err)
		}
	}
}

// signalFirstLoad returns config.Load and a channel that is closed after its
// first call.
func signalFirstLoad() (loadFunc, <-chan struct{}) {
	loaded := make(chan struct{})
	var once sync.Once
	return func() (config.Config, error) {
		defer once.Do(func() { close(loaded) })
		return config.Load()
	}, loaded
}

func passwordHash(t *testing.T, password string) string {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return string(hash)
}

func loginStatus(t *testing.T, port int, password string) int {
	t.Helper()
	client := http.Client{Timeout: testTimeout, Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := client.Post(fmt.Sprintf("http://127.0.0.1:%d/api/v2/auth/login", port), "application/json",
		strings.NewReader(fmt.Sprintf(`{"email":"admin@example.org","password":%q}`, password)))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// While a start waits for the port, the running app may still save another
// password or database. Only what is saved when the port is free counts.
func TestStartUsesTheConfigSavedWhileItWaited(t *testing.T) {
	db := databaseBytes(t)
	files := map[string]string{"club.db": db, "club.db.restore-1234": "upload"}
	oldDir, newDir := t.TempDir(), t.TempDir()
	writeFiles(t, oldDir, files)
	writeFiles(t, newDir, files)
	previous, port := occupiedPort(t)

	save := configFile(t)
	cfg := config.Config{
		Port:          port,
		DatabasePath:  filepath.Join(oldDir, "club.db"),
		JWTSecret:     "old-secret",
		AdminEmail:    "admin@example.org",
		AdminPassword: passwordHash(t, "old-password"),
	}
	save(cfg)
	load, loaded := signalFirstLoad()
	stop, result := start(t, load, testTimeout)
	<-loaded

	cfg.DatabasePath = filepath.Join(newDir, "club.db")
	cfg.JWTSecret = "new-secret"
	cfg.AdminPassword = passwordHash(t, "new-password")
	save(cfg)
	previous.Close()
	waitUntilTaken(t, port)

	if body, err := setupStatus(port); err != nil || !strings.Contains(body, `"databaseConfigured":true`) {
		t.Errorf("setup status = %q, %v; want the database open", body, err)
	}
	if got := loginStatus(t, port, "old-password"); got != http.StatusUnauthorized {
		t.Errorf("login with the old password = %d, want 401", got)
	}
	if got := loginStatus(t, port, "new-password"); got != http.StatusOK {
		t.Errorf("login with the new password = %d, want 200", got)
	}
	stop <- syscall.SIGTERM
	if err := waitFor(t, result); err != nil {
		t.Errorf("run: %v", err)
	}
	if got := readFiles(t, oldDir); !maps.Equal(got, files) {
		t.Errorf("the start changed files of the old database: %s", describe(files, got))
	}
	// A start removes what a restore left behind next to its database.
	if _, ok := readFiles(t, newDir)["club.db.restore-1234"]; ok {
		t.Error("the new database was not opened")
	}
}

// A port changed while the start waited is taken instead of the old one.
func TestStartMovesToTheChangedPort(t *testing.T) {
	previous, oldPort := occupiedPort(t)
	newPort := freePort(t)
	save := configFile(t)
	cfg := config.Config{Port: oldPort, DatabasePath: filepath.Join(t.TempDir(), "club.db"), JWTSecret: "test-secret"}
	save(cfg)
	load, loaded := signalFirstLoad()
	stop, result := start(t, load, testTimeout)
	<-loaded

	cfg.Port = newPort
	save(cfg)
	previous.Close()
	waitUntilTaken(t, newPort)
	if _, err := setupStatus(newPort); err != nil {
		t.Errorf("request on the new port: %v", err)
	}
	if l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", oldPort)); err != nil {
		t.Errorf("the start kept the old port: %v", err)
	} else {
		l.Close()
	}
	stop <- syscall.SIGTERM
	if err := waitFor(t, result); err != nil {
		t.Errorf("run: %v", err)
	}
}

// The start ends without touching a file and gives the port back if it cannot
// settle on the configuration that applies once the port is taken.
func TestStartEndsWithoutACurrentConfig(t *testing.T) {
	for name, tc := range map[string]struct {
		next func(first config.Config, call int) (config.Config, error)
		want string
	}{
		"second load fails": {
			next: func(first config.Config, _ int) (config.Config, error) {
				return first, errors.New("config is broken")
			},
			want: "config is broken",
		},
		// 192.0.2.1 is reserved for documentation, so no computer has it.
		"changed address cannot be used": {
			next: func(first config.Config, _ int) (config.Config, error) {
				first.BindAddress = "192.0.2.1"
				return first, nil
			},
			want: "192.0.2.1",
		},
		"address changes again and again": {
			next: func(first config.Config, call int) (config.Config, error) {
				if call%2 == 0 {
					first.BindAddress = "localhost"
				}
				return first, nil
			},
			want: "keeps changing",
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{"club.db": databaseBytes(t), "club.db.restore-1234": "upload"}
			writeFiles(t, dir, files)
			port := freePort(t)
			first, err := testConfig(t, port, filepath.Join(dir, "club.db"))()
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			stop, result := start(t, func() (config.Config, error) {
				if calls++; calls == 1 {
					return first, nil
				}
				return tc.next(first, calls)
			}, 0)
			defer close(stop)

			if err := waitFor(t, result); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want %q", err, tc.want)
			}
			if got := readFiles(t, dir); !maps.Equal(got, files) {
				t.Errorf("the start changed files: %s", describe(files, got))
			}
			l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
			if err != nil {
				t.Fatalf("the port was not given back: %v", err)
			}
			l.Close()
		})
	}
}
