package db

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// windowsNotDir is what EvalSymlinks returns on Windows for a part of the path
// that is no folder: ENOTDIR is ERROR_PATH_NOT_FOUND there, which also counts as
// fs.ErrNotExist.
type windowsNotDir struct{}

func (windowsNotDir) Error() string { return "The system cannot find the path specified." }

func (windowsNotDir) Is(target error) bool {
	return target == syscall.ENOTDIR || target == fs.ErrNotExist
}

// MountedFolders makes EvalSymlinks fail for paths through folders with these
// names, as it does on Windows if a drive is mounted in the folder or it is a
// junction (#605). In the tests such a folder is a symbolic link: like on
// Windows, the system opens it, but Lstat says that it is no folder. It is
// exported for the tests in package db_test, which use the whole app.
func MountedFolders(t *testing.T, names ...string) {
	t.Helper()
	replaceHook(t, &evalSymlinks, func(path string) (string, error) {
		for _, part := range strings.Split(filepath.ToSlash(path), "/") {
			if slices.Contains(names, part) {
				return "", windowsNotDir{}
			}
		}
		return filepath.EvalSymlinks(path)
	})
}

// newMountedFolder creates the folders links, folder and volume, with
// volume/data in it, and mounts volume at the folder mounted.
func newMountedFolder(t *testing.T) (at func(names ...string) string) {
	t.Helper()
	root := realTempDir(t)
	at = func(names ...string) string { return filepath.Join(append([]string{root}, names...)...) }
	for _, dir := range []string{at("links"), at("folder"), at("volume"), at("volume", "data")} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	symlink(t, at("volume"), at("mounted"))
	MountedFolders(t, "mounted")
	return at
}

func slashed(parts ...string) string { return strings.Join(parts, string(filepath.Separator)) }

func TestLocateInMountedFolder(t *testing.T) {
	at := newMountedFolder(t)
	writeFiles(t, at("volume"), "club.db")
	writeFiles(t, at("volume", "data"), "deep.db")
	symlink(t, at("mounted", "club.db"), at("links", "absolute.db"))
	symlink(t, slashed("..", "mounted", "club.db"), at("links", "relative.db"))
	symlink(t, slashed("..", "mounted", "data", "new.db"), at("links", "missing.db"))
	symlink(t, slashed("data", "deep.db"), at("volume", "next.db"))
	symlink(t, slashed("..", "mounted", "next.db"), at("links", "second.db"))
	symlink(t, "second.db", at("links", "chain.db"))
	symlink(t, slashed("..", "club.db"), at("volume", "data", "up.db"))
	symlink(t, at("mounted", "data", "up.db"), at("links", "up.db"))

	for name, tc := range map[string]struct {
		in, path string
		links    []string
	}{
		"absolute":       {at("links", "absolute.db"), at("mounted", "club.db"), []string{at("links", "absolute.db")}},
		"relative":       {at("links", "relative.db"), at("mounted", "club.db"), []string{at("links", "relative.db")}},
		"target missing": {at("links", "missing.db"), at("mounted", "data", "new.db"), []string{at("links", "missing.db")}},
		"chain": {at("links", "chain.db"), at("mounted", "data", "deep.db"),
			[]string{at("links", "chain.db"), at("links", "second.db"), at("mounted", "next.db")}},
		"up from an ordinary folder": {at("links", "up.db"), at("mounted", "club.db"),
			[]string{at("links", "up.db"), at("mounted", "data", "up.db")}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Locate(tc.in)
			if err != nil || got.Path != tc.path || !slices.Equal(got.Links, tc.links) {
				t.Errorf("Locate = %+v, %v; want %s, %v", got, err, tc.path, tc.links)
			}
			if name != "target missing" && !SameFile(got.Path, tc.in) {
				t.Error("the path does not lead to the file the system opens")
			}
		})
	}

	// A relative path stays relative.
	t.Chdir(at("links"))
	if got, err := Locate("chain.db"); err != nil || got.Path != filepath.Join("..", "mounted", "data", "deep.db") {
		t.Errorf("Locate = %+v, %v; want a relative path", got, err)
	}
}

func TestLocateInMountedFolderRefuses(t *testing.T) {
	at := newMountedFolder(t)
	writeFiles(t, at("volume"), "file")
	symlink(t, at("folder"), at("links", "folder"))
	// Everything here exists, so that a wrong way up would find a file.
	for _, dir := range []string{at(), at("links"), at("folder"), at("volume")} {
		writeFiles(t, dir, "x.db")
	}
	symlink(t, slashed("..", "x.db"), at("volume", "up.db"))
	symlink(t, "a.db", at("volume", "b.db"))
	symlink(t, "b.db", at("volume", "a.db"))
	for name, tc := range map[string]struct {
		target        string
		folderMissing bool
	}{
		"up from the mounted folder":          {slashed("..", "mounted", "..", "x.db"), false},
		"up from the mounted folder, no link": {at("mounted", "up.db"), false},
		"up from a linked folder":             {slashed("folder", "..", "mounted", "x.db"), false},
		"up from a missing folder":            {slashed("none", "..", "..", "mounted", "x.db"), true},
		"folder missing":                      {at("mounted", "none", "x.db"), true},
		"folder missing, not mounted":         {at("none", "x.db"), true},
		"folder missing after a linked one":   {slashed("folder", "..", "none", "x.db"), true},
		"folder is a file":                    {at("mounted", "file", "x.db"), false},
		"circle":                              {at("mounted", "a.db"), false},
	} {
		t.Run(name, func(t *testing.T) {
			link := at("links", "club.db")
			symlink(t, tc.target, link)
			defer os.Remove(link)
			loc, err := Locate(link)
			if !errors.Is(err, ErrLink) || errors.Is(err, fs.ErrNotExist) != tc.folderMissing {
				t.Errorf("Locate = %+v, %v; want ErrLink, missing folder: %v", loc, err, tc.folderMissing)
			}
			if err != nil && strings.Contains(err.Error(), at()) {
				t.Errorf("the error names the directory: %v", err)
			}
		})
	}
}
