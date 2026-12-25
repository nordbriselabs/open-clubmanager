package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
)

// Before the UI sends a password or a token, it has to know that its own
// server holds the port and not another program (#600). The page cannot find
// that out itself, so the desktop shell starts this binary with checkPortArg.
// That process reads the same config directory as the server and asks whatever
// answers at the port for a proof that only a holder of the JWT secret can
// give. The secret never goes over the connection.
//
// This does not stop a program that may read the config directory, that is, one
// that runs under the same user account. Nor does it cover a program that takes
// the port after the check, or one that holds a connection of the webview from
// earlier: the check uses a connection of its own, and the webview may go on
// using an open one. See docs/adr/0013-proof-of-the-own-server.md.

const (
	identityPath = "/api/v2/system/identity"

	checkPortArg = "check-port"

	// Exit codes of the check. Any other code means that nobody can tell.
	exitOwnServer     = 0
	exitForeignServer = 3
	exitUnknownServer = 4

	challengeBytes = 32

	// identityTimeout is how long an answer may take. A server that is still
	// starting or ending holds the port but does not answer.
	identityTimeout = 3 * time.Second

	// ipv6Timeout is short because Windows takes about two seconds to report
	// that nothing listens, while the system normally accepts for a listener
	// on this computer at once.
	ipv6Timeout = 300 * time.Millisecond
)

// portProbe is how checkPort looks at a port. Tests replace parts of it.
type portProbe struct {
	dial func(network, addr string, timeout time.Duration) (net.Conn, error)
	free func(addr string) (bool, error)
}

var systemProbe = portProbe{dial: net.DialTimeout, free: addrFree}

// addrFree reports whether no program listens at addr, by taking it for a
// moment.
func addrFree(addr string) (bool, error) {
	lc := net.ListenConfig{Control: controlProbe}
	l, err := lc.Listen(context.Background(), "tcp", addr)
	switch {
	case err == nil:
		return true, l.Close()
	case portInUse(err):
		return false, nil
	case errors.Is(err, syscall.EADDRNOTAVAIL), errors.Is(err, syscall.EAFNOSUPPORT):
		return true, nil // this computer does not have the address
	}
	return false, err
}

// identityProof is the answer to challenge at the local address addr. The
// address is part of it so that a program cannot pass the challenge on to the
// own server at another port and use its answer.
func identityProof(secret, challenge, addr string) string {
	// A key of its own: these answers go to anyone who asks, and the secret
	// also signs the login tokens.
	key := hmac.New(sha256.New, []byte(secret))
	key.Write([]byte("open-clubmanager server identity key v1"))
	mac := hmac.New(sha256.New, key.Sum(nil))
	mac.Write([]byte(challenge + "\n" + addr))
	return hex.EncodeToString(mac.Sum(nil))
}

// identityHandler proves to a caller without a login that this server knows
// secret.
func identityHandler(secret string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		challenge := r.URL.Query().Get("challenge")
		if raw, err := hex.DecodeString(challenge); err != nil || len(raw) != challengeBytes {
			http.Error(w, "invalid challenge", http.StatusBadRequest)
			return
		}
		addr, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
		if !ok {
			http.Error(w, "unknown local address", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, identityProof(secret, challenge, addr.String()))
	}
}

// checkPortCommand runs the check if args ask for it and returns its exit code.
func checkPortCommand(args []string, load func() (config.Config, error)) (code int, asked bool) {
	if len(args) == 0 || args[0] != checkPortArg {
		return 0, false
	}
	if len(args) != 2 {
		log.Printf("usage: %s <port>", checkPortArg)
		return exitUnknownServer, true
	}
	port, err := strconv.ParseUint(args[1], 10, 16)
	if err != nil {
		log.Printf("%s: %v", checkPortArg, err)
		return exitUnknownServer, true
	}
	code, err = checkPort(int(port), load, systemProbe)
	if err != nil {
		log.Printf("%s: %v", checkPortArg, err)
	}
	return code, true
}

// checkPort finds out who answers at http://localhost:port, the address the UI
// uses.
func checkPort(port int, load func() (config.Config, error), probe portProbe) (int, error) {
	// A browser tries ::1 for localhost too, and first. The own server never
	// listens there, so whoever does would get what the UI sends.
	ipv6 := net.JoinHostPort("::1", strconv.Itoa(port))
	conn, err := probe.dial("tcp", ipv6, ipv6Timeout)
	if err == nil {
		conn.Close()
		return exitForeignServer, errors.New("another program listens on ::1")
	}
	// Windows is slow to say that nothing listens, so there a timeout has to
	// count as that. A listener that does not accept in time goes unnoticed.
	// Elsewhere a timeout means a firewall that drops the packets, which must
	// not keep the user out forever, or a listener that does not accept.
	if isTimeout(err) && runtime.GOOS != "windows" {
		free, err := probe.free(ipv6)
		if err != nil {
			return exitUnknownServer, fmt.Errorf("no answer on ::1, and it cannot be taken: %w", err)
		}
		if !free {
			return exitForeignServer, errors.New("another program holds ::1 without accepting")
		}
	}

	addr := net.JoinHostPort(config.DefaultBindAddress, strconv.Itoa(port))
	conn, err = probe.dial("tcp", addr, identityTimeout)
	if err != nil {
		return exitUnknownServer, err
	}
	conn.Close()

	// Only now: a server that holds the port has created the secret already.
	// Loading earlier could get in its way on the very first start.
	cfg, err := load()
	if err != nil {
		return exitUnknownServer, fmt.Errorf("load config: %w", err)
	}
	return askForProof(addr, cfg.JWTSecret)
}

func askForProof(addr, secret string) (int, error) {
	raw := make([]byte, challengeBytes)
	if _, err := rand.Read(raw); err != nil {
		return exitUnknownServer, err
	}
	challenge := hex.EncodeToString(raw)

	client := http.Client{
		Timeout: identityTimeout,
		// No proxy from the environment, and no connection left open.
		Transport: &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	res, err := client.Get("http://" + addr + identityPath + "?challenge=" + challenge)
	if err != nil {
		if isTimeout(err) {
			return exitUnknownServer, err
		}
		return exitForeignServer, err
	}
	defer res.Body.Close()
	want := identityProof(secret, challenge, addr)
	got, err := io.ReadAll(io.LimitReader(res.Body, int64(len(want))+1))
	if err != nil && isTimeout(err) {
		return exitUnknownServer, err
	}
	if err != nil || res.StatusCode != http.StatusOK || !hmac.Equal(got, []byte(want)) {
		return exitForeignServer, errors.New("the program at the port is not the own server")
	}
	return exitOwnServer, nil
}

func isTimeout(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}
