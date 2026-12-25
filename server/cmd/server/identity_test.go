package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
)

// checkAs checks port like the UI of an app whose secret is secret.
func checkAs(t *testing.T, port int, secret string) int {
	t.Helper()
	code, asked := checkPortCommand([]string{checkPortArg, strconv.Itoa(port)}, func() (config.Config, error) {
		return config.Config{JWTSecret: secret}, nil
	})
	if !asked {
		t.Fatal("the check did not run")
	}
	return code
}

// startServer runs the real server until the test ends.
func startServer(t *testing.T) int {
	t.Helper()
	port := freePort(t)
	stop, result := start(t, testConfig(t, port, filepath.Join(t.TempDir(), "club.db")), 0)
	t.Cleanup(func() {
		stop <- syscall.SIGTERM
		if err := waitFor(t, result); err != nil {
			t.Errorf("run: %v", err)
		}
	})
	waitUntilTaken(t, port)
	return port
}

// serveForeign lets another program answer on l.
func serveForeign(t *testing.T, l net.Listener, h http.HandlerFunc) {
	t.Helper()
	srv := &http.Server{Handler: h}
	t.Cleanup(func() { srv.Close() })
	go func() { _ = srv.Serve(l) }()
}

// Also what a second instance of the app sees: it has the same config
// directory, and the first instance holds the port.
func TestCheckRecognisesTheOwnServer(t *testing.T) {
	port := startServer(t)
	if code := checkAs(t, port, "test-secret"); code != exitOwnServer {
		t.Errorf("code = %d, want %d", code, exitOwnServer)
	}
}

func TestCheckRejectsAServerWithAnotherSecret(t *testing.T) {
	port := startServer(t)
	if code := checkAs(t, port, "other-secret"); code != exitForeignServer {
		t.Errorf("code = %d, want %d", code, exitForeignServer)
	}
}

func TestCheckRejectsForeignPrograms(t *testing.T) {
	own := startServer(t)
	replayed := identityProof("test-secret", strings.Repeat("00", challengeBytes), "127.0.0.1:1")
	for name, handler := range map[string]http.HandlerFunc{
		"answers everything with ok": func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "ok") },
		"empty answer":               func(http.ResponseWriter, *http.Request) {},
		"older version of the app": func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		},
		"repeats the challenge": func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, r.URL.Query().Get("challenge"))
		},
		"repeats an earlier proof": func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, replayed) },
		"redirects to the own server": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, fmt.Sprintf("http://127.0.0.1:%d%s", own, r.URL), http.StatusTemporaryRedirect)
		},
		"passes the challenge on to the own server": func(w http.ResponseWriter, r *http.Request) {
			res, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d%s", own, r.URL))
			if err != nil {
				return
			}
			defer res.Body.Close()
			_, _ = io.Copy(w, res.Body)
		},
		"closes the connection": func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
	} {
		t.Run(name, func(t *testing.T) {
			l, port := occupiedPort(t)
			serveForeign(t, l, handler)
			if code := checkAs(t, port, "test-secret"); code != exitForeignServer {
				t.Errorf("code = %d, want %d", code, exitForeignServer)
			}
		})
	}
}

// The own server holds 127.0.0.1, but the UI asks for localhost, and that is
// ::1 first. Not every computer has IPv6, so the connection to ::1 is led to a
// real listener of another program at a free IPv4 port.
func TestCheckRejectsAnotherProgramOnIPv6(t *testing.T) {
	port := startServer(t)
	foreign, _ := occupiedPort(t)
	onIPv6 := net.JoinHostPort("::1", strconv.Itoa(port))

	check := func() int {
		return checkWith(port, portProbe{free: addrFree, dial: func(network, addr string, timeout time.Duration) (net.Conn, error) {
			if addr == onIPv6 {
				addr = foreign.Addr().String()
			}
			return net.DialTimeout(network, addr, timeout)
		}})
	}
	if code := check(); code != exitForeignServer {
		t.Errorf("code = %d, want %d", code, exitForeignServer)
	}
	// Without the other program, the same check finds the own server.
	foreign.Close()
	if code := check(); code != exitOwnServer {
		t.Errorf("after the other program ended: code = %d, want %d", code, exitOwnServer)
	}
}

// checkWith checks port with probe and the secret of startServer.
func checkWith(port int, probe portProbe) int {
	code, _ := checkPort(port, func() (config.Config, error) {
		return config.Config{JWTSecret: "test-secret"}, nil
	}, probe)
	return code
}

// A firewall may drop packets to ::1 without a word. That must not keep the
// user out, but a program there that only does not accept stays foreign.
func TestCheckWithoutAnswerOnIPv6(t *testing.T) {
	port := startServer(t)
	onIPv6 := net.JoinHostPort("::1", strconv.Itoa(port))
	dial := func(network, addr string, timeout time.Duration) (net.Conn, error) {
		if addr == onIPv6 {
			return nil, &net.OpError{Op: "dial", Net: network, Err: os.ErrDeadlineExceeded}
		}
		return net.DialTimeout(network, addr, timeout)
	}
	inUse, cannotTell := exitForeignServer, exitUnknownServer
	if runtime.GOOS == "windows" {
		// A timeout is the usual answer there when nothing listens.
		inUse, cannotTell = exitOwnServer, exitOwnServer
	}
	for name, tc := range map[string]struct {
		free func(string) (bool, error)
		want int
	}{
		"nobody there, asked of the system": {addrFree, exitOwnServer},
		"another program there":             {func(string) (bool, error) { return false, nil }, inUse},
		"system does not tell":              {func(string) (bool, error) { return false, syscall.EACCES }, cannotTell},
	} {
		t.Run(name, func(t *testing.T) {
			var asked string
			code := checkWith(port, portProbe{dial: dial, free: func(addr string) (bool, error) {
				asked = addr
				return tc.free(addr)
			}})
			if code != tc.want {
				t.Errorf("code = %d, want %d", code, tc.want)
			}
			if runtime.GOOS != "windows" && asked != onIPv6 {
				t.Errorf("asked for %q, want %q", asked, onIPv6)
			}
		})
	}
}

func TestCheckCannotTell(t *testing.T) {
	_, silent := occupiedPort(t) // accepts, but never answers, like a server that is starting
	for name, port := range map[string]int{
		"nothing at the port": freePort(t),
		"no answer":           silent,
	} {
		t.Run(name, func(t *testing.T) {
			if code := checkAs(t, port, "test-secret"); code != exitUnknownServer {
				t.Errorf("code = %d, want %d", code, exitUnknownServer)
			}
		})
	}
	t.Run("config not readable", func(t *testing.T) {
		// The right secret comes along, so only the error can decide.
		code, _ := checkPortCommand([]string{checkPortArg, strconv.Itoa(startServer(t))}, func() (config.Config, error) {
			return config.Config{JWTSecret: "test-secret"}, errors.New("not readable")
		})
		if code != exitUnknownServer {
			t.Errorf("code = %d, want %d", code, exitUnknownServer)
		}
	})
	for _, args := range [][]string{{checkPortArg}, {checkPortArg, "0x1"}, {checkPortArg, "70000"}, {checkPortArg, "1", "2"}} {
		if code, asked := checkPortCommand(args, nil); !asked || code != exitUnknownServer {
			t.Errorf("%v: code = %d, asked = %v; want %d", args, code, asked, exitUnknownServer)
		}
	}
	if _, asked := checkPortCommand(nil, nil); asked {
		t.Error("a normal start ran the check")
	}
}

func TestIdentityNeedsAChallenge(t *testing.T) {
	port := startServer(t)
	for _, challenge := range []string{"", "00", strings.Repeat("zz", challengeBytes), strings.Repeat("00", challengeBytes+1)} {
		res, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d%s?challenge=%s", port, identityPath, challenge))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusBadRequest {
			t.Errorf("challenge %q: status = %d, want 400", challenge, res.StatusCode)
		}
	}
}
