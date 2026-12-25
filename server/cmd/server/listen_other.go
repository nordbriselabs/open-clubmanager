//go:build !windows

package main

import (
	"os"
	"syscall"
)

// controlListener has nothing to do here: only Windows lets another program
// bind an address and port that are already in use.
func controlListener(_, _ string, _ syscall.RawConn) error { return nil }

// controlProbe turns off SO_REUSEADDR, which Go sets for every listener. With
// it, macOS would let the probe bind one address of a port that another program
// holds on all addresses.
func controlProbe(_, _ string, c syscall.RawConn) error {
	var optErr error
	if err := c.Control(func(fd uintptr) {
		optErr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 0)
	}); err != nil {
		return err
	}
	return os.NewSyscallError("setsockopt", optErr)
}
