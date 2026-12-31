//go:build !windows

package db

import (
	"errors"
	"io"
	"os"
	"syscall"
)

// lockBytes locks length bytes of f from start on for this process alone, also if
// they are behind the end of the file. It does not wait: if another process has a
// lock there, the error is errDatabaseOpen. Closing any handle this process has
// of the file drops the lock.
func lockBytes(f *os.File, start, length uint32) error {
	lock := syscall.Flock_t{Type: syscall.F_WRLCK, Whence: io.SeekStart, Start: int64(start), Len: int64(length)}
	err := syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, &lock)
	if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EACCES) {
		return errDatabaseOpen
	}
	return err
}
