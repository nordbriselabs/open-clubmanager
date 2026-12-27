package logsafe

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var errSentinel = errors.New("schema too new")

func TestErr(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "erika.mustermann")
	db := filepath.Join(dir, "club.db")
	other := filepath.Join(t.TempDir(), "max.muster", "keys", "device.key")
	pathErr := &fs.PathError{Op: "open", Path: db, Err: fs.ErrPermission}
	linkErr := &os.LinkError{Op: "rename", Old: db + ".restore-old", New: other, Err: fs.ErrExist}

	tests := []struct {
		name  string
		err   error
		paths []string
		want  string
	}{
		{"nil", nil, nil, "<nil>"},
		{"plain", errors.New("database is locked"), nil, "database is locked"},
		{"path error", pathErr, nil, "open club.db: permission denied"},
		{"wrapped path error", fmt.Errorf("read keys: %w", pathErr), nil, "read keys: open club.db: permission denied"},
		{"link error", linkErr, nil, "rename club.db.restore-old device.key: file already exists"},
		{"joined", errors.Join(pathErr, fmt.Errorf("again: %w", linkErr)), nil,
			"open club.db: permission denied\nagain: rename club.db.restore-old device.key: file already exists"},
		{"path in the text", fmt.Errorf("open sqlite %s: %w", db, errSentinel), []string{db}, "open sqlite club.db: schema too new"},
		{"sibling of a given path", fmt.Errorf("the previous database is at %s", db+".restore-old"), []string{db},
			"the previous database is at club.db.restore-old"},
		{"flattened path error", fmt.Errorf("move back: %v", pathErr), []string{db}, "move back: open club.db: permission denied"},
		{"two directories", fmt.Errorf("it is at %s instead of %s", other, db), []string{other, db}, "it is at device.key instead of club.db"},
		{"empty path", pathErr, []string{""}, "open club.db: permission denied"},
		{"bare name", fmt.Errorf("open sqlite %s: failed", "club.db"), []string{"club.db"}, "open sqlite club.db: failed"},
		{"path not cleaned", fmt.Errorf("open sqlite %s: failed", "file:"+dir+"//club.db"), []string{"file:" + dir + "//club.db"},
			"open sqlite club.db: failed"},
		{"current directory", fmt.Errorf("open sqlite ./club.db: ./x failed"), []string{"./club.db"}, "open sqlite ./club.db: ./x failed"},
		{"directory itself", &fs.PathError{Op: "mkdir", Path: dir, Err: fs.ErrPermission}, nil, "mkdir erika.mustermann: permission denied"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Err(tt.err, tt.paths...)
			if got != tt.want {
				t.Errorf("Err() = %q, want %q", got, tt.want)
			}
			for _, d := range []string{dir, filepath.Dir(other)} {
				if strings.Contains(got, d) {
					t.Errorf("Err() = %q names the directory %s", got, d)
				}
			}
		})
	}
}

// The error itself is not changed: callers still match it and may show the
// full path to the user.
func TestErrLeavesTheErrorAlone(t *testing.T) {
	db := filepath.Join(t.TempDir(), "club.db")
	err := fmt.Errorf("open sqlite %s: %w", db, errSentinel)
	before := err.Error()
	_ = Err(err, db)
	if err.Error() != before || !errors.Is(err, errSentinel) {
		t.Errorf("error changed: %v", err)
	}
}

func TestErrWithoutFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "erika.mustermann")
	key := filepath.Join(dir, "device-0192.keys")
	pathErr := &fs.PathError{Op: "open", Path: key, Err: fs.ErrPermission}
	linkErr := &os.LinkError{Op: "rename", Old: key + ".tmp", New: key, Err: fs.ErrPermission}
	db := filepath.Join(dir, "club.db")

	for name, tt := range map[string]struct {
		err   error
		paths []string
		want  string
	}{
		"nil":        {nil, nil, "<nil>"},
		"plain":      {errors.New("wrong password"), nil, "wrong password"},
		"path error": {fmt.Errorf("read device keys: %w", pathErr), nil, "read device keys: open: permission denied"},
		"link error": {fmt.Errorf("replace device keys: %w", linkErr), nil, "replace device keys: rename: permission denied"},
		"joined":     {errors.Join(pathErr, linkErr), nil, "open: permission denied\nrename: permission denied"},
		"path in the text": {fmt.Errorf("%w; the database is at %s", pathErr, db), []string{db},
			"open: permission denied; the database is at club.db"},
		"quoted": {fmt.Errorf("read %q: %w", key, pathErr), nil, `read "device-0192.keys": open: permission denied`},
	} {
		t.Run(name, func(t *testing.T) {
			got := ErrWithoutFiles(tt.err, tt.paths...)
			if got != tt.want {
				t.Errorf("ErrWithoutFiles() = %q, want %q", got, tt.want)
			}
			if strings.Contains(got, dir) {
				t.Errorf("ErrWithoutFiles() = %q names the directory", got)
			}
		})
	}
}

func TestErrRootDirectory(t *testing.T) {
	root := filepath.VolumeName(os.TempDir()) + string(filepath.Separator)
	db := root + "club.db"
	err := fmt.Errorf("open sqlite %s: a/b and %s", db, filepath.Join("x", "y"))
	want := err.Error() // the root holds no name, and its separator is everywhere
	if got := Err(err, db); got != want {
		t.Errorf("Err() = %q, want %q", got, want)
	}
}

func TestPath(t *testing.T) {
	for in, want := range map[string]string{
		"":                                 "",
		"club.db":                          "club.db",
		filepath.Join("a", "b", "club.db"): "club.db",
	} {
		if got := Path(in); got != want {
			t.Errorf("Path(%q) = %q, want %q", in, got, want)
		}
	}
}
