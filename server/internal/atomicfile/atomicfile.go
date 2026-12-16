// Package atomicfile replaces files so that a crash or power loss leaves
// either the complete old or the complete new content on disk, never a
// truncated or half-written file.
package atomicfile

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
)

// tempFile is the part of *os.File that WriteFile uses.
type tempFile interface {
	io.Writer
	Sync() error
	Close() error
	Name() string
}

// Injection points for tests.
var (
	createTemp = func(dir, pattern string) (tempFile, error) { return os.CreateTemp(dir, pattern) }
	rename     = os.Rename
	syncDir    = syncDirectory
)

// WriteFile writes data to path with 0600 permissions. It writes a temp file
// in the same directory, syncs and closes it, renames it over path and then
// syncs the directory. On any error before the rename, path is left
// unchanged and the temp file is removed. The directory must exist.
func WriteFile(path string, data []byte) (err error) {
	dir := filepath.Dir(path)
	f, err := createTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	closed, renamed := false, false
	defer func() {
		if err != nil && !renamed {
			if !closed {
				_ = f.Close()
			}
			_ = os.Remove(tmp)
		}
	}()

	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	closed = true
	if err = f.Close(); err != nil {
		return err
	}
	// os.CreateTemp already uses 0600; set it explicitly so the guarantee
	// does not depend on that detail.
	if err = os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	if err = rename(tmp, path); err != nil {
		return err
	}
	renamed = true
	// The new content is in place; a failed directory sync only means the
	// rename may not survive a crash yet. Report it, but there is no temp
	// file left to remove.
	if dirErr := syncDir(dir); dirErr != nil {
		return dirErr
	}
	return nil
}

// syncDirectory flushes the directory entry so the rename is durable.
// Windows cannot open directories for syncing, and some file systems reject
// fsync on directories (EINVAL); both are treated as nothing to do.
func syncDirectory(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	err = d.Sync()
	closeErr := d.Close()
	if err != nil && !errors.Is(err, syscall.EINVAL) {
		return err
	}
	return closeErr
}
