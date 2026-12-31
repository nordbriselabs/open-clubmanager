package db

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

var lockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

const (
	lockfileFailImmediately = 0x1
	lockfileExclusiveLock   = 0x2

	errorLockViolation = syscall.Errno(33)
	errorIOPending     = syscall.Errno(997)
)

// lockBytes locks length bytes of f from start on for this handle alone, also if
// they are behind the end of the file. It does not wait: if another handle has a
// lock there, the error is errDatabaseOpen. Closing f drops the lock.
func lockBytes(f *os.File, start, length uint32) error {
	at := syscall.Overlapped{Offset: start}
	ok, _, err := lockFileEx.Call(f.Fd(), lockfileFailImmediately|lockfileExclusiveLock, 0,
		uintptr(length), 0, uintptr(unsafe.Pointer(&at)))
	if ok != 0 {
		return nil
	}
	if errors.Is(err, errorLockViolation) || errors.Is(err, errorIOPending) {
		return errDatabaseOpen
	}
	return err
}
