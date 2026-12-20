//go:build unix

package transport

import (
	"context"
	"errors"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestLocalFolderRejectsFIFO checks that a named pipe without a writer in the
// sync folder makes Get and GetLimited fail at once instead of blocking in
// open (issue #431).
func TestLocalFolderRejectsFIFO(t *testing.T) {
	dir := t.TempDir()
	lf, err := OpenLocalFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe.ckp"), 0o600); err != nil {
		t.Skipf("cannot create a FIFO here: %v", err)
	}
	ctx := context.Background()
	for name, read := range map[string]func() error{
		"Get": func() error {
			_, err := lf.Get(ctx, "pipe.ckp")
			return err
		},
		"GetLimited": func() error {
			_, err := lf.GetLimited(ctx, "pipe.ckp", 100)
			return err
		},
	} {
		done := make(chan error, 1)
		go func() { done <- read() }()
		select {
		case err := <-done:
			if !errors.Is(err, ErrNotExist) {
				t.Errorf("%s on a FIFO = %v, want ErrNotExist", name, err)
			}
		case <-time.After(5 * time.Second):
			// The goroutine stays blocked; the test binary ends anyway.
			t.Fatalf("%s blocked on a FIFO", name)
		}
	}
}
