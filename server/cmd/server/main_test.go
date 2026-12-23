package main

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

const testTimeout = 20 * time.Second

// occupiedPort listens on a free port like a running instance of the app.
func occupiedPort(t *testing.T) (net.Listener, int) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l, l.Addr().(*net.TCPAddr).Port
}

func freePort(t *testing.T) int {
	t.Helper()
	l, port := occupiedPort(t)
	l.Close()
	return port
}

// loadFunc is how run gets its configuration, see config.Load.
type loadFunc = func() (config.Config, error)

func testConfig(t *testing.T, port int, dbPath string) loadFunc {
	t.Helper()
	// Nothing may reach the real config file of the user.
	t.Setenv("SERVER_CONFIG_FILE", filepath.Join(t.TempDir(), "config.json"))
	cfg := config.Config{
		Port:         port,
		BindAddress:  config.DefaultBindAddress,
		DatabasePath: dbPath,
		JWTSecret:    "test-secret",
	}
	return func() (config.Config, error) { return cfg, nil }
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func readFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, e := range entries {
		content, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[e.Name()] = string(content)
	}
	return files
}

// databaseBytes returns the content of a current, closed club database.
func databaseBytes(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "club.db")
	conn, err := dbpkg.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// start runs the server in the background. A signal on stop asks it to end;
// result gets what run returned.
func start(t *testing.T, load loadFunc, wait time.Duration) (stop chan os.Signal, result chan error) {
	t.Helper()
	stop = make(chan os.Signal, 1)
	result = make(chan error, 1)
	go func() { result <- run(load, wait, stop) }()
	return stop, result
}

func waitFor(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(testTimeout):
		t.Fatal("the server did not end in time")
		return nil
	}
}

func setupStatus(port int) (string, error) {
	client := http.Client{Timeout: testTimeout, Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/v2/setup/status", port))
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	return string(body), err
}

// waitUntilTaken returns once something listens on port.
func waitUntilTaken(t *testing.T, port int) {
	t.Helper()
	for deadline := time.Now().Add(testTimeout); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
		if err == nil {
			conn.Close()
			return
		}
	}
	t.Fatal("the server did not take its port")
}

// A second start while the app runs must not touch the files of a restore the
// first instance is working on (#594).
func TestSecondStartChangesNoFile(t *testing.T) {
	db := databaseBytes(t)
	for name, files := range map[string]map[string]string{
		"previous database aside, restored one not in place yet": {
			"club.db.restore-old":     db,
			"club.db.restore-old-wal": "last changes",
			"club.db.restore-1234":    "prepared backup",
		},
		"restored database in place, previous one still aside": {
			"club.db":              db,
			"club.db.restore-old":  "previous database",
			"club.db.restore-1234": "upload",
			"club.pre-restore-20200101-000000.000.db": "expired copy",
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, files)
			_, port := occupiedPort(t)

			stop, result := start(t, testConfig(t, port, filepath.Join(dir, "club.db")), 0)
			defer close(stop)
			err := waitFor(t, result)

			if err == nil || !strings.Contains(err.Error(), "already running") || !strings.Contains(err.Error(), "another program") {
				t.Errorf("error = %v, want a hint that the app or another program uses the port", err)
			}
			if got := readFiles(t, dir); !maps.Equal(got, files) {
				t.Errorf("the second start changed files: %s", describe(files, got))
			}
		})
	}
}

func describe(want, got map[string]string) string {
	var b strings.Builder
	for name, content := range want {
		if other, ok := got[name]; !ok {
			fmt.Fprintf(&b, "%s is gone; ", name)
		} else if other != content {
			fmt.Fprintf(&b, "%s has other content; ", name)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			fmt.Fprintf(&b, "%s is new; ", name)
		}
	}
	return b.String()
}

// After a quick restart the previous process may still hold the port. The
// start waits for it without touching a file and then goes on as usual.
func TestStartWaitsForThePort(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"club.db.restore-old":  databaseBytes(t),
		"club.db.restore-1234": "prepared backup",
	}
	writeFiles(t, dir, files)
	previous, port := occupiedPort(t)

	stop, result := start(t, testConfig(t, port, filepath.Join(dir, "club.db")), testTimeout)
	time.Sleep(3 * portRetryInterval)
	if got := readFiles(t, dir); !maps.Equal(got, files) {
		t.Errorf("the start changed files while waiting for the port: %s", describe(files, got))
	}
	select {
	case err := <-result:
		t.Fatalf("the start did not wait for the port: %v", err)
	default:
	}

	previous.Close()
	waitUntilTaken(t, port)
	if body, err := setupStatus(port); err != nil || !strings.Contains(body, `"databaseConfigured":true`) {
		t.Errorf("setup status = %q, %v; want the database moved back and open", body, err)
	}
	stop <- syscall.SIGTERM
	if err := waitFor(t, result); err != nil {
		t.Errorf("run: %v", err)
	}
}

// The configured path is a link (#595): the start works at its target, and if
// it cannot follow the link, it creates and changes nothing.
func TestStartThroughLink(t *testing.T) {
	for name, tc := range map[string]struct {
		target string // of the link, relative to its folder
		opens  bool
	}{
		"previous database aside at the target": {filepath.Join("data", "club.db"), true},
		"circle":                                {"club.db", false},
		"folder of the target missing":          {filepath.Join("missing", "club.db"), false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			data := filepath.Join(dir, "data")
			if err := os.Mkdir(data, 0o700); err != nil {
				t.Fatal(err)
			}
			files := map[string]string{"club.db.restore-old": databaseBytes(t)}
			writeFiles(t, data, files)
			link := filepath.Join(dir, "club.db")
			if err := os.Symlink(tc.target, link); err != nil {
				t.Fatal(err)
			}

			port := freePort(t)
			stop, result := start(t, testConfig(t, port, link), 0)
			waitUntilTaken(t, port)
			body, err := setupStatus(port)
			if err != nil || strings.Contains(body, `"databaseConfigured":true`) != tc.opens {
				t.Errorf("setup status = %q, %v; want the database open: %v", body, err, tc.opens)
			}
			stop <- syscall.SIGTERM
			if err := waitFor(t, result); err != nil {
				t.Errorf("run: %v", err)
			}

			if to, err := os.Readlink(link); err != nil || to != tc.target {
				t.Errorf("link = %q, %v; want %q", to, err, tc.target)
			}
			if tc.opens {
				if _, err := os.Stat(filepath.Join(data, "club.db")); err != nil {
					t.Errorf("the previous database was not moved back: %v", err)
				}
				return
			}
			if got := readFiles(t, data); !maps.Equal(got, files) {
				t.Errorf("the start changed files: %s", describe(files, got))
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 2 {
				t.Errorf("files next to the link: %v, %v; want only the link and the folder", entries, err)
			}
		})
	}
}

// An earlier version kept the database for "Verein?/club.db" in "Verein" (#616).
// The start names that file and puts nothing at the path.
func TestStartNamesMisplacedDatabase(t *testing.T) {
	if runtime.GOOS == "windows" {
		return // no such names there
	}
	for name, atPath := range map[string]map[string]string{
		"nothing at the path":       {},
		"an empty file at the path": {"club.db": ""},
	} {
		t.Run(name, func(t *testing.T) {
			var logged bytes.Buffer
			log.SetOutput(&logged)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })
			root := t.TempDir()
			folder, short := filepath.Join(root, "Verein?"), filepath.Join(root, "Verein")
			if err := os.Mkdir(folder, 0o700); err != nil {
				t.Fatal(err)
			}
			writeFiles(t, folder, atPath)
			database := databaseBytes(t)
			writeFiles(t, root, map[string]string{"Verein": database})

			port := freePort(t)
			stop, result := start(t, testConfig(t, port, filepath.Join(folder, "club.db")), 0)
			waitUntilTaken(t, port)
			if _, err := setupStatus(port); err != nil {
				t.Errorf("the app does not answer: %v", err)
			}
			stop <- syscall.SIGTERM
			if err := waitFor(t, result); err != nil {
				t.Errorf("run: %v", err)
			}

			if !strings.Contains(logged.String(), "stays closed") || !strings.Contains(logged.String(), short+" ") {
				t.Errorf("the log does not name %s:\n%s", short, logged.String())
			}
			if got := readFiles(t, folder); !maps.Equal(got, atPath) {
				t.Errorf("the start changed files: %s", describe(atPath, got))
			}
			if got, err := os.ReadFile(short); err != nil || string(got) != database {
				t.Errorf("the database changed (%v)", err)
			}
		})
	}
}

// The port is taken before the database is opened, but a request that arrives
// in between is only answered when the start is finished.
func TestRequestsWaitForTheStart(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "club.db")
	writeFiles(t, filepath.Dir(dbPath), map[string]string{"club.db": databaseBytes(t)})
	// Another connection locks the database, so opening it takes a while.
	locker, err := sql.Open("sqlite", dbPath+"?_pragma=locking_mode(EXCLUSIVE)&_txlock=exclusive")
	if err != nil {
		t.Fatal(err)
	}
	defer locker.Close()
	tx, err := locker.Begin()
	if err != nil {
		t.Fatal(err)
	}

	port := freePort(t)
	stop, result := start(t, testConfig(t, port, dbPath), 0)
	waitUntilTaken(t, port)
	answered := make(chan error, 1)
	go func() {
		_, err := setupStatus(port)
		answered <- err
	}()
	select {
	case err := <-answered:
		t.Errorf("a request was answered during the start (error: %v)", err)
	case <-time.After(500 * time.Millisecond):
	}

	if err := errors.Join(tx.Rollback(), locker.Close()); err != nil {
		t.Fatal(err)
	}
	if err := waitFor(t, answered); err != nil {
		t.Errorf("request after the start: %v", err)
	}
	stop <- syscall.SIGTERM
	if err := waitFor(t, result); err != nil {
		t.Errorf("run: %v", err)
	}
}

// While a shutdown waits for a running request, which may be a restore, the
// port stays taken, so the next start cannot touch its files.
func TestShutdownHoldsThePortUntilRequestsAreDone(t *testing.T) {
	port := freePort(t)
	stop, result := start(t, testConfig(t, port, filepath.Join(t.TempDir(), "club.db")), 0)
	waitUntilTaken(t, port)

	addr := fmt.Sprintf("127.0.0.1:%d", port)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(testTimeout))
	fmt.Fprintf(conn, "POST /api/v2/setup/configure-database HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: 2\r\nExpect: 100-continue\r\n\r\n", addr)
	// The answer "100 Continue" shows that the handler is reading the body.
	reader := bufio.NewReader(conn)
	if line, err := reader.ReadString('\n'); err != nil || !strings.Contains(line, "100 Continue") {
		t.Fatalf("answer = %q, %v; want 100 Continue", line, err)
	}

	stop <- syscall.SIGTERM
	for end := time.Now().Add(500 * time.Millisecond); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if l, err := net.Listen("tcp", addr); err == nil {
			l.Close()
			t.Fatal("the port was free while a request was still running")
		}
	}

	fmt.Fprint(conn, "{}")
	if err := waitFor(t, result); err != nil {
		t.Errorf("run: %v", err)
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("the port is not free after the shutdown: %v", err)
	}
	l.Close()
}

func TestListenReportsOtherErrorsAtOnce(t *testing.T) {
	// 192.0.2.1 is reserved for documentation, so no computer has it.
	begin := time.Now()
	_, err := listen("192.0.2.1:3001", testTimeout)
	if err == nil || strings.Contains(err.Error(), "already running") {
		t.Errorf("error = %v, want the plain error of the system", err)
	}
	if waited := time.Since(begin); waited > testTimeout/2 {
		t.Errorf("waited %s for an address that can never be used", waited)
	}
}

func TestPortInUse(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{syscall.EADDRINUSE, true},
		{syscall.Errno(10048), true}, // Windows
		{syscall.EADDRNOTAVAIL, false},
		{syscall.EACCES, false},
	} {
		err := &net.OpError{Op: "listen", Err: os.NewSyscallError("bind", tc.err)}
		if got := portInUse(err); got != tc.want {
			t.Errorf("portInUse(%v) = %v, want %v", err, got, tc.want)
		}
	}
}
