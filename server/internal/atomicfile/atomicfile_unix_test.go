//go:build !windows

package atomicfile

import (
	"os"
	"path/filepath"
	"testing"
)

// Unix only: Windows has no POSIX permission bits, so the build constraint
// keeps this test off Windows instead of skipping it at run time.
func TestWriteFileTightensPermissionsOfReplacedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := WriteFile(path, []byte("new")); err != nil {
		t.Fatalf("write: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected 0600 permissions, got %o", perm)
	}
}
