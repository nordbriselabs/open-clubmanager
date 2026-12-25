package main

import (
	"context"
	"net"
	"os"
	"syscall"
	"testing"
)

// SO_REUSEADDR must not get another program onto the port of the server (#600).
func TestPortCannotBeSharedOnWindows(t *testing.T) {
	l, err := listen("127.0.0.1:0", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer l.release()

	reuse := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var optErr error
		if err := c.Control(func(fd uintptr) {
			optErr = syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
		}); err != nil {
			return err
		}
		return os.NewSyscallError("setsockopt", optErr)
	}}
	if other, err := reuse.Listen(context.Background(), "tcp", l.Addr().String()); err == nil {
		other.Close()
		t.Error("another program could bind the port of the server")
	}
}
