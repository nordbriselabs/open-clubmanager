// Package logsafe prepares errors and paths for the log. A path like
// /home/first.last/club.db usually holds a name, so log lines name files
// without their directory: whoever passes a log on must not give away names
// with it.
//
// Only the text for the log is changed. The errors themselves keep their paths
// for answers to the UI, where the user needs them to find a file.
package logsafe

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Path returns the file name of path without its directory, or "" for "".
func Path(path string) string {
	if path == "" {
		return ""
	}
	return filepath.Base(path)
}

// Err returns the text of err with every file named without its directory.
// It finds the paths of the file errors in the chain of err (*fs.PathError,
// *os.LinkError) itself. Paths that are only part of a text, as in
// fmt.Errorf("open %s", path) or after a "%v", must be given in paths; files
// next to them are covered too, since their directory is cut wherever it
// occurs.
func Err(err error, paths ...string) string {
	if err == nil {
		return "<nil>"
	}
	return cutDirs(err.Error(), append(chainPaths(err, nil), paths...))
}

// ErrWithoutFiles is Err for files whose names say something too, like the
// key file of a device, which is named after the device id: the file errors
// in the chain of err lose their paths altogether ("open: permission
// denied"). Paths that are only part of a text keep their file name, as in Err.
func ErrWithoutFiles(err error, paths ...string) string {
	if err == nil {
		return "<nil>"
	}
	msg := err.Error()
	inChain := chainPaths(err, nil)
	// The longest first: one path may be the start of another.
	sort.Slice(inChain, func(i, j int) bool { return len(inChain[i]) > len(inChain[j]) })
	for _, p := range inChain {
		if p != "" {
			// A file error reads "<op> <path>: <cause>".
			msg = strings.ReplaceAll(msg, " "+p, "")
		}
	}
	return cutDirs(msg, append(inChain, paths...))
}

// cutDirs removes the directories of the paths known wherever msg names them.
func cutDirs(msg string, known []string) string {
	seen := map[string]bool{}
	var dirs []string
	for _, p := range known {
		if p == "" {
			continue
		}
		// The directory as it is written in p, and as file functions clean it.
		written := strings.TrimSuffix(p, filepath.Base(p))
		cleaned := filepath.Dir(p) + string(filepath.Separator)
		for _, prefix := range []string{written, cleaned, filepath.ToSlash(written), filepath.ToSlash(cleaned)} {
			// The root holds no name, and cutting it would cut every separator.
			// "./" is no directory worth hiding either.
			if len(prefix) <= len(filepath.VolumeName(prefix))+1 || filepath.Clean(prefix) == "." || seen[prefix] {
				continue
			}
			seen[prefix] = true
			dirs = append(dirs, prefix)
		}
	}
	// The longest first, so that a directory inside another one goes as a whole.
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, prefix := range dirs {
		msg = strings.ReplaceAll(msg, prefix, "")
	}
	return msg
}

// chainPaths appends the paths of all file errors err wraps, also below an
// errors.Join.
func chainPaths(err error, paths []string) []string {
	for err != nil {
		switch e := err.(type) {
		case *fs.PathError:
			paths = append(paths, e.Path)
		case *os.LinkError:
			paths = append(paths, e.Old, e.New)
		}
		switch e := err.(type) {
		case interface{ Unwrap() []error }:
			for _, inner := range e.Unwrap() {
				paths = chainPaths(inner, paths)
			}
			return paths
		case interface{ Unwrap() error }:
			err = e.Unwrap()
		default:
			return paths
		}
	}
	return paths
}
