//go:build !windows

package main

import (
	"net"
	"strconv"
	"testing"
)

// checkPort does not use addrFree on Windows.
func TestAddrFree(t *testing.T) {
	_, taken := occupiedPort(t)
	everywhere, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer everywhere.Close()
	for name, tc := range map[string]struct {
		port int
		want bool
	}{
		"taken":                  {taken, false},
		"taken on all addresses": {everywhere.Addr().(*net.TCPAddr).Port, false},
		"free":                   {freePort(t), true},
	} {
		addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(tc.port))
		// Twice: asking must not take the port for good.
		for range 2 {
			if free, err := addrFree(addr); err != nil || free != tc.want {
				t.Errorf("%s: free = %v, %v; want %v", name, free, err, tc.want)
			}
		}
	}
	// 192.0.2.1 is reserved for documentation, so no computer has it.
	if free, err := addrFree("192.0.2.1:3001"); err != nil || !free {
		t.Errorf("address of another computer: free = %v, %v; want true", free, err)
	}
}
