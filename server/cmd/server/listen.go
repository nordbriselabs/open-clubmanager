package main

import (
	"errors"
	"fmt"
	"log"
	"net"
	"syscall"
	"time"
)

const (
	// shutdownTimeout is how long running requests may take to finish after
	// the app was asked to end.
	shutdownTimeout = 15 * time.Second

	// portWait is how long a start waits for a port in use: after a quick
	// restart, the previous process may hold it until its shutdown is done.
	portWait = shutdownTimeout + 5*time.Second

	portRetryInterval = 200 * time.Millisecond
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

// listen takes the port at addr. While it is in use, listen tries again until
// wait is over. From then on the system accepts connections and keeps them
// waiting, but nothing is answered before the listener is served.
func listen(addr string, wait time.Duration) (heldListener, error) {
	deadline := time.Now().Add(wait)
	for logged := false; ; logged = true {
		l, err := net.Listen("tcp", addr)
		if err == nil {
			return heldListener{l.(*net.TCPListener)}, nil
		}
		if !portInUse(err) {
			return heldListener{}, err
		}
		if !time.Now().Before(deadline) {
			return heldListener{}, fmt.Errorf("Open ClubManager is probably already running; this start changed no database file: %w", err)
		}
		if !logged {
			log.Printf("%s is in use, waiting up to %s for it", addr, wait)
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
