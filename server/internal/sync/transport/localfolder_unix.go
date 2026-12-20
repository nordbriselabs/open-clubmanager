//go:build unix

package transport

import "syscall"

// openNonblock keeps open from waiting for a writer when the path is a named
// pipe. It has no effect on reads of regular files.
const openNonblock = syscall.O_NONBLOCK
