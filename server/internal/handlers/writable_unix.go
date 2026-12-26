//go:build !windows

package handlers

import (
	"os"
	"syscall"
)

// accessWrite is W_OK of access(2).
const accessWrite = 2

// checkWritable returns an error if the app may not write to the existing file
// at path. It asks the system and does not open the file: closing it would drop
// the locks SQLite holds on it if it is the open database (validateSQLitePath).
func checkWritable(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return &os.PathError{Op: "access", Path: path, Err: syscall.EISDIR}
	}
	if err := syscall.Access(path, accessWrite); err != nil {
		return &os.PathError{Op: "access", Path: path, Err: err}
	}
	return nil
}
