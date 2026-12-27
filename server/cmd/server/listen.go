package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"strconv"
	"syscall"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
)

const (
	// shutdownTimeout is how long running requests and the background sync
	// may take together to finish after the app was asked to end.
	shutdownTimeout = 15 * time.Second

	// portWait is how long a start waits for a port in use: after a quick
	// restart, the previous process may hold it until its shutdown is done.
	portWait = shutdownTimeout + 5*time.Second

	portRetryInterval = 200 * time.Millisecond

	// maxPortAttempts limits how often a start follows a changed address.
	maxPortAttempts = 3
)

// heldListener holds the port for as long as this process may change database
// files. The port is what keeps a second instance of the app away from them.
//
// http.Server closes its listener at the beginning of a shutdown, while
// requests such as a restore are still running. Close therefore only ends
// Accept; release gives the port back.
type heldListener struct {
	*net.TCPListener
}

func (l heldListener) Close() error {
	return l.SetDeadline(time.Unix(1, 0))
}

func (l heldListener) release() {
	_ = l.TCPListener.Close()
}

func listenAddr(cfg config.Config) string {
	return net.JoinHostPort(cfg.BindAddress, strconv.Itoa(cfg.Port))
}

// takePort takes the configured port and returns the configuration that applies
// once it is held. While a start waits, the app that holds the port may still
// save another password or database, so what was loaded before only tells which
// port to take. If that one changed too, takePort moves on to the new one.
// wait is the limit for all attempts together.
func takePort(load func() (config.Config, error), wait time.Duration) (config.Config, heldListener, error) {
	deadline := time.Now().Add(wait)
	cfg, err := load()
	if err != nil {
		return config.Config{}, heldListener{}, fmt.Errorf("load config: %w", err)
	}
	for range maxPortAttempts {
		addr := listenAddr(cfg)
		listener, err := listen(addr, time.Until(deadline))
		if err != nil {
			return config.Config{}, heldListener{}, err
		}
		cfg, err = load()
		if err != nil {
			listener.release()
			return config.Config{}, heldListener{}, fmt.Errorf("load config again after taking the port: %w", err)
		}
		if listenAddr(cfg) == addr {
			return cfg, listener, nil
		}
		listener.release()
		log.Printf("the configured address changed from %s to %s during the start", addr, listenAddr(cfg))
	}
	return config.Config{}, heldListener{}, errors.New("the configured address keeps changing; this start changed no database file")
}

// listen takes the port at addr.While it is in use, listen tries again until
// wait is over. From then on the system accepts connections and keeps them
// waiting, but nothing is answered before the listener is served.
func listen(addr string, wait time.Duration) (heldListener, error) {
	deadline := time.Now().Add(wait)
	lc := net.ListenConfig{Control: controlListener}
	for logged := false; ; logged = true {
		l, err := lc.Listen(context.Background(), "tcp", addr)
		if err == nil {
			return heldListener{l.(*net.TCPListener)}, nil
		}
		if !portInUse(err) {
			return heldListener{}, err
		}
		if !time.Now().Before(deadline) {
			return heldListener{}, fmt.Errorf("Open ClubManager is probably already running, or another program uses the port; this start changed no database file: %w", err)
		}
		if !logged {
			log.Printf("%s is in use, waiting up to %s for it", addr, wait.Round(time.Second))
		}
		time.Sleep(portRetryInterval)
	}
}

// wsaEADDRINUSE is what Windows reports for a port in use. There,
// syscall.EADDRINUSE is a made-up number that never matches it.
const wsaEADDRINUSE = syscall.Errno(10048)

func portInUse(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE) || errors.Is(err, wsaEADDRINUSE)
}
