//go:build !windows

package main

import "syscall"

// controlListener has nothing to do here: only Windows lets another program
// bind an address and port that are already in use.
func controlListener(_, _ string, _ syscall.RawConn) error { return nil }
