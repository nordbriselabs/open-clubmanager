package main

import (
	"os"
	"syscall"
)

// soExclusiveAddrUse is SO_EXCLUSIVEADDRUSE of winsock2.h, defined there as
// ~SO_REUSEADDR. The syscall package does not have it.
const soExclusiveAddrUse = ^syscall.SO_REUSEADDR

// controlListener keeps the port to this process. Without the option, Windows
// lets another program with SO_REUSEADDR bind the same address and port and
// take connections meant for this server.
func controlListener(_, _ string, c syscall.RawConn) error {
	var optErr error
	if err := c.Control(func(fd uintptr) {
		optErr = syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, soExclusiveAddrUse, 1)
	}); err != nil {
		return err
	}
	return os.NewSyscallError("setsockopt", optErr)
}

// controlProbe is for addrFree, which checkPort does not use on Windows.
func controlProbe(network, address string, c syscall.RawConn) error {
	return controlListener(network, address, c)
}
