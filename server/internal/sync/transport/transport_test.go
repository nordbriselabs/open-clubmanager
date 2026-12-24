package transport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// conformance runs the behaviour every Transport must have.
func conformance(t *testing.T, tr Transport) {
	ctx := context.Background()
	if err := tr.Create(ctx, "acl/00000001-0123456789abcdef.json", []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := tr.Create(ctx, "acl/00000001-0123456789abcdef.json", []byte("two")); !errors.Is(err, ErrExists) {
		t.Fatalf("second Create: %v", err)
	}
	got, err := tr.Get(ctx, "acl/00000001-0123456789abcdef.json")
	if err != nil || string(got) != "one" {
		t.Fatalf("Get = %q, %v", got, err)
	}
	if _, err := tr.Get(ctx, "acl/missing.json"); !errors.Is(err, ErrNotExist) {
		t.Fatalf("Get missing: %v", err)
	}

	for _, p := range []string{"club.json", "keys/finance/1/root.age", "segments/x/finance/000000000001.seg"} {
		if err := tr.Create(ctx, p, []byte(p)); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := tr.NonDirs(ctx, "acl"); err != nil || !slices.Equal(got, []string{"00000001-0123456789abcdef.json"}) {
		t.Errorf("NonDirs(acl) = %v, %v", got, err)
	}
	for _, dir := range []string{"keys", "keys/finance", "keys/missing", "missing/too"} {
		if got, err := tr.NonDirs(ctx, dir); err != nil || len(got) != 0 {
			t.Errorf("NonDirs(%s) = %v, %v", dir, got, err)
		}
	}
	if _, err := tr.NonDirs(ctx, "club.json"); !errors.Is(err, ErrBlocked) {
		t.Errorf("NonDirs of a file: %v", err)
	}
	paths := func(prefix string) []string {
		files, err := tr.List(ctx, prefix)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, f := range files {
			if strings.Contains(f.Path, TempPrefix) {
				t.Errorf("temp file %s left behind", f.Path)
			}
			out = append(out, f.Path)
		}
		slices.Sort(out)
		return out
	}
	if got := paths("acl/"); !slices.Equal(got, []string{"acl/00000001-0123456789abcdef.json"}) {
		t.Errorf("List(acl/) = %v", got)
	}
	if got := paths(""); len(got) != 4 {
		t.Errorf("List() = %v", got)
	}
	if got := paths("keys/"); !slices.Equal(got, []string{"keys/finance/1/root.age"}) {
		t.Errorf("List(keys/) = %v", got)
	}
	if got := paths("requests/"); len(got) != 0 {
		t.Errorf("List(requests/) = %v", got)
	}

	if err := tr.Delete(ctx, "club.json"); err != nil {
		t.Fatal(err)
	}
	if err := tr.Delete(ctx, "club.json"); err != nil {
		t.Errorf("deleting a missing file: %v", err)
	}
	if _, err := tr.Get(ctx, "club.json"); !errors.Is(err, ErrNotExist) {
		t.Errorf("Get after Delete: %v", err)
	}

	for _, bad := range []string{"../x", "/etc/passwd", "a/../../x", `a\b`, "", ".", "a//b"} {
		if err := tr.Create(ctx, bad, nil); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("Create(%q): %v", bad, err)
		}
		if _, err := tr.Get(ctx, bad); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("Get(%q): %v", bad, err)
		}
	}

	// Concurrent creators of one name: exactly one wins.
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if tr.Create(ctx, "requests/race.json", []byte{byte(i)}) == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Errorf("%d concurrent creates succeeded", wins)
	}

	// GetLimited returns files up to the limit and refuses larger ones.
	if err := tr.Create(ctx, "checkpoints/limit/ten.ckp", []byte("0123456789")); err != nil {
		t.Fatal(err)
	}
	if got, err := tr.GetLimited(ctx, "checkpoints/limit/ten.ckp", 10); err != nil || string(got) != "0123456789" {
		t.Fatalf("GetLimited at the limit = %q, %v", got, err)
	}
	if got, err := tr.GetLimited(ctx, "checkpoints/limit/ten.ckp", 9); !errors.Is(err, ErrTooLarge) || got != nil {
		t.Fatalf("GetLimited beyond the limit = %q, %v", got, err)
	}
	if _, err := tr.GetLimited(ctx, "checkpoints/limit/missing.ckp", 10); !errors.Is(err, ErrNotExist) {
		t.Fatalf("GetLimited missing: %v", err)
	}
	if _, err := tr.GetLimited(ctx, "../escape", 10); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("GetLimited invalid path: %v", err)
	}
	if _, err := tr.GetLimited(ctx, "checkpoints/limit/ten.ckp", -1); err == nil {
		t.Fatal("GetLimited with a negative limit succeeded")
	}
}

// TestLocalFolderGetLimitedStopsReading checks that a file that grew beyond
// the limit is not read further than limit+1 bytes: GetLimited reads from
// the open file, not by its size.
func TestLocalFolderGetLimitedStopsReading(t *testing.T) {
	dir := t.TempDir()
	lf, err := OpenLocalFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	big := make([]byte, 1<<20)
	if err := os.WriteFile(filepath.Join(dir, "big.ckp"), big, 0o600); err != nil {
		t.Fatal(err)
	}
	r := &countingReader{r: bytes.NewReader(big)}
	b, err := readLimited(r, 100)
	if !errors.Is(err, ErrTooLarge) || b != nil {
		t.Fatalf("readLimited = %d bytes, %v", len(b), err)
	}
	if r.n > 101 {
		t.Fatalf("read %d bytes for a limit of 100", r.n)
	}
	if _, err := lf.GetLimited(context.Background(), "big.ckp", 100); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("GetLimited = %v", err)
	}
}

// TestReadLimitedMaxLimit checks that the largest limit does not overflow
// limit+1 into a negative read limit that would return an empty file.
func TestReadLimitedMaxLimit(t *testing.T) {
	b, err := readLimited(bytes.NewReader([]byte("abc")), math.MaxInt64)
	if err != nil || string(b) != "abc" {
		t.Fatalf("readLimited = %q, %v", b, err)
	}
	mem := NewMemory()
	mem.Put("a/b.ckp", []byte("abc"))
	if b, err := mem.GetLimited(context.Background(), "a/b.ckp", math.MaxInt64); err != nil || string(b) != "abc" {
		t.Fatalf("GetLimited = %q, %v", b, err)
	}
}

type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func TestMemory(t *testing.T) { conformance(t, NewMemory()) }

func TestLocalFolder(t *testing.T) {
	dir := t.TempDir()
	lf, err := OpenLocalFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	conformance(t, lf)

	// Symbolic links must not lead out of the sync root.
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret"), []byte("x"), 0o600)
	if err := os.Symlink(outside, filepath.Join(dir, "escape")); err == nil {
		if _, err := lf.Get(context.Background(), "escape/secret"); err == nil {
			t.Error("read through a symlink out of the root")
		}
		if err := lf.Create(context.Background(), "escape/new", []byte("x")); err == nil {
			t.Error("wrote through a symlink out of the root")
		}
	}
}

func TestLocalFolderRenameFallback(t *testing.T) {
	lf, err := OpenLocalFolder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	lf.noLink = true
	ctx := context.Background()
	if err := lf.Create(ctx, "a/b.json", []byte("1")); err != nil {
		t.Fatal(err)
	}
	if err := lf.Create(ctx, "a/b.json", []byte("2")); !errors.Is(err, ErrExists) {
		t.Fatalf("second Create: %v", err)
	}
	got, _ := lf.Get(ctx, "a/b.json")
	files, _ := lf.List(ctx, "a/")
	if string(got) != "1" || len(files) != 1 {
		t.Errorf("content %q, files %v", got, files)
	}
}

// TestLocalFolderRejectsDirectory checks that a directory in place of a file
// is reported like a missing file by Get and GetLimited (issue #431).
func TestLocalFolderRejectsDirectory(t *testing.T) {
	dir := t.TempDir()
	lf, err := OpenLocalFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	if err := os.Mkdir(filepath.Join(dir, "dir.ckp"), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := lf.Get(ctx, "dir.ckp"); !errors.Is(err, ErrNotExist) {
		t.Errorf("Get on a directory = %v, want ErrNotExist", err)
	}
	if _, err := lf.GetLimited(ctx, "dir.ckp", 100); !errors.Is(err, ErrNotExist) {
		t.Errorf("GetLimited on a directory = %v, want ErrNotExist", err)
	}
}

// TestLocalFolderBlockedPath checks what stands in place of a directory or a
// file: reading reports a missing file, and writing names the entry (issue
// #626).
func TestLocalFolderBlockedPath(t *testing.T) {
	ctx := context.Background()
	outside := t.TempDir()
	for name, place := range map[string]func(p string) error{
		"file":        func(p string) error { return os.WriteFile(p, []byte("x"), 0o600) },
		"dead link":   func(p string) error { return os.Symlink("nowhere", p) },
		"link out":    func(p string) error { return os.Symlink(outside, p) },
		"link itself": func(p string) error { return os.Symlink(filepath.Base(p), p) },
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			lf, err := OpenLocalFolder(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer lf.Close()
			if err := lf.Create(ctx, "keys/a/1/x", []byte("x")); err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(place(filepath.Join(dir, "keys", "a", "2")), place(filepath.Join(dir, "keys", "b"))); err != nil {
				t.Fatal(err)
			}
			for _, p := range []string{"keys/a/2/x", "keys/a/2/3/x"} {
				if _, err := lf.Get(ctx, p); !errors.Is(err, ErrNotExist) {
					t.Errorf("Get(%s) = %v", p, err)
				}
				if _, err := lf.GetLimited(ctx, p, 1); !errors.Is(err, ErrNotExist) {
					t.Errorf("GetLimited(%s) = %v", p, err)
				}
			}
			if err := lf.Create(ctx, "keys/a/2/x", nil); !errors.Is(err, ErrBlocked) || !strings.Contains(err.Error(), "keys/a/2") {
				t.Errorf("Create = %v", err)
			}
			if name != "file" {
				if _, err := lf.Get(ctx, "keys/a/2"); !errors.Is(err, ErrNotExist) {
					t.Errorf("Get of the entry = %v", err)
				}
			}
			if err := lf.Create(ctx, "keys/a/2", nil); !errors.Is(err, ErrExists) {
				t.Errorf("Create over the entry = %v", err)
			}
			if got, err := lf.NonDirs(ctx, "keys/a"); err != nil || !slices.Equal(got, []string{"2"}) {
				t.Errorf("NonDirs = %v, %v", got, err)
			}
			if _, err := lf.NonDirs(ctx, "keys/b"); !errors.Is(err, ErrBlocked) {
				t.Errorf("NonDirs of the entry = %v", err)
			}
			if _, err := lf.NonDirs(ctx, "keys/b/c"); !errors.Is(err, ErrBlocked) || !strings.Contains(err.Error(), "keys/b") {
				t.Errorf("NonDirs below the entry = %v", err)
			}
		})
	}
}

// TestLocalFolderNamesDeniedEntry checks that an error about permissions names
// the entry (issue #626). Where permissions do not bind the user of the test, as
// for root and on Windows, only the naming itself is checked.
func TestLocalFolderNamesDeniedEntry(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	lf, err := OpenLocalFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	if err := lf.Create(ctx, "keys/a/2/x", []byte("x")); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{"keys/a/2": "keys/a/2", "keys/a/3/b": "keys/a", "other/b": "."} {
		if got := lf.existing(p); got != want {
			t.Errorf("existing(%s) = %s, want %s", p, got, want)
		}
	}
	var at *EntryError
	if err := denied("keys/a", fs.ErrPermission); !errors.As(err, &at) || at.Path != "keys/a" || !errors.Is(err, ErrDenied) || !errors.Is(err, fs.ErrPermission) {
		t.Errorf("denied = %v", err)
	}
	if err := denied("keys/a", io.ErrUnexpectedEOF); err != io.ErrUnexpectedEOF {
		t.Errorf("another error = %v", err)
	}

	locked := filepath.Join(dir, "keys", "a", "2")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0o700)
	if _, err := os.ReadDir(locked); err == nil {
		t.Log("permissions do not bind this user")
		return
	}
	_, listErr := lf.List(ctx, "keys/a/")
	_, dirErr := lf.NonDirs(ctx, "keys/a/2")
	for name, err := range map[string]error{"List": listErr, "NonDirs": dirErr, "Create": lf.Create(ctx, "keys/a/2/y", nil)} {
		if !errors.As(err, &at) || !errors.Is(err, ErrDenied) || at.Path != "keys/a/2" {
			t.Errorf("%s = %v", name, err)
		}
	}
	if _, err := lf.Get(ctx, "keys/a/2/x"); !errors.As(err, &at) || at.Path != "keys/a/2/x" {
		t.Errorf("Get = %v", err)
	}
}

// TestLocalFolderDeadLinkAboveNewDirectories checks that Create does not make
// the target of a dead link when more directories are missing below it
// (issue #626). A link to a directory of the folder still works.
func TestLocalFolderDeadLinkAboveNewDirectories(t *testing.T) {
	ctx := context.Background()
	for link, p := range map[string]string{"keys": "keys/a/1/x", "keys/a": "keys/a/1/x", "segments": "segments/d/s/x"} {
		t.Run(link, func(t *testing.T) {
			dir := t.TempDir()
			lf, err := OpenLocalFolder(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer lf.Close()
			full := filepath.Join(dir, filepath.FromSlash(link))
			target := filepath.Join(filepath.Dir(full), "elsewhere")
			if err := errors.Join(os.MkdirAll(filepath.Dir(full), 0o700), os.Symlink("elsewhere", full)); err != nil {
				t.Fatal(err)
			}
			var at *EntryError
			if err := lf.Create(ctx, p, []byte("x")); !errors.As(err, &at) || !errors.Is(err, ErrBlocked) || at.Path != link {
				t.Errorf("Create = %v", err)
			}
			if _, err := os.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the target exists: %v", err)
			}
			if err := os.Mkdir(target, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := lf.Create(ctx, p, []byte("x")); err != nil {
				t.Errorf("Create through a link = %v", err)
			}
		})
	}
}

// TestLocalFolderFollowsInnerLink checks that a link to another directory of
// the folder can still be used, but is reported.
func TestLocalFolderFollowsInnerLink(t *testing.T) {
	dir := t.TempDir()
	lf, err := OpenLocalFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	ctx := context.Background()
	if err := lf.Create(ctx, "a/x", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a", filepath.Join(dir, "b")); err != nil {
		t.Fatal(err)
	}
	if got, err := lf.Get(ctx, "b/x"); err != nil || string(got) != "x" {
		t.Errorf("Get = %q, %v", got, err)
	}
	if err := lf.Create(ctx, "b/x", nil); !errors.Is(err, ErrExists) {
		t.Errorf("Create = %v", err)
	}
	if _, err := lf.Get(ctx, "b/y"); !errors.Is(err, ErrNotExist) {
		t.Errorf("Get missing = %v", err)
	}
	if got, err := lf.NonDirs(ctx, "."); err == nil {
		t.Errorf("NonDirs of the folder itself = %v", got)
	}
}

func TestLocalFolderMissingDir(t *testing.T) {
	if _, err := OpenLocalFolder(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Error("opened a missing folder")
	}
}
