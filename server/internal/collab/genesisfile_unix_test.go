//go:build unix

package collab

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// TestFolderPickerNamedPipe: a named pipe in place of club.json or its signature does not
// keep the folder picker waiting for a writer, and the other clubs are found.
func TestFolderPickerNamedPipe(t *testing.T) {
	for _, file := range []string{layout.Genesis, layout.GenesisSig} {
		t.Run(file, func(t *testing.T) {
			shared := t.TempDir()
			made, err := newNode(t).newClub(context.Background(), shared, "TSV", "Petra", "Laptop", "pw")
			if err != nil {
				t.Fatal(err)
			}
			trap := filepath.Join(shared, "trap")
			if err := os.CopyFS(trap, os.DirFS(made.Path)); err != nil {
				t.Fatal(err)
			}
			pipe := filepath.Join(trap, file)
			if err := os.Remove(pipe); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(pipe, 0o600); err != nil {
				t.Fatal(err)
			}

			type result struct {
				info *FolderInfo
				err  error
			}
			done := make(chan result, 1)
			go func() {
				info, err := CheckFolder(shared)
				done <- result{info, err}
			}()
			select {
			case r := <-done:
				if r.err != nil || len(r.info.ClubsInside) != 1 || r.info.ClubsInside[0].Path != made.Path {
					t.Errorf("%+v, %v", r.info, r.err)
				}
			case <-time.After(10 * time.Second):
				t.Error("the folder picker hangs")
				// Lets the reader go on.
				if w, err := os.OpenFile(pipe, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
					w.Close()
				}
				<-done
			}
		})
	}
}
