package handlers

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// A copy of the database gets its time stamp from the clock of the computer.
// If that was ahead, the copy would stay on disk until the time in its name, so
// RemoveExpiredCopies gives it the current time (restampCopies).

// maxStampAhead is how far the time stamp of a copy may lie in the future and
// still count as right.
const maxStampAhead = 24 * time.Hour

// restampInfix makes up the name of a note: "<copy>.restamp-<new time stamp>",
// an empty file. It is there while the files of a copy get a new time stamp, so
// that a start after a crash knows which files belong together.
const restampInfix = ".restamp-"

// restamp is a renaming that has begun, as its note tells.
type restamp struct {
	kind     *copyKind // of the new name
	note     string    // file name
	from, to string    // main file names of the copy
	created  time.Time
	undated  bool // the copy had no deadline and was getting one
}

// listRestamps finds the notes of cut-off renamings next to dbPath.
func listRestamps(dbPath string, kinds ...*copyKind) ([]restamp, error) {
	dir := filepath.Dir(dbPath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var found []restamp
	for _, e := range entries {
		i := strings.LastIndex(e.Name(), restampInfix)
		if i < 0 || !e.Type().IsRegular() {
			continue
		}
		from, stamp := e.Name()[:i], e.Name()[i+len(restampInfix):]
		for _, kind := range kinds {
			if _, ok := kind.created(dbPath, from); !ok {
				continue
			}
			// The stamp tells whether the copy gets or loses its deadline.
			newKind := kind
			created, ok := newKind.parseStamp(stamp)
			for _, other := range []*copyKind{kind.dated, kind.undated} {
				if !ok && other != nil {
					newKind = other
					created, ok = newKind.parseStamp(stamp)
				}
			}
			if !ok {
				break
			}
			info, err := e.Info()
			if err != nil {
				return nil, err
			}
			to := newKind.fileName(dbPath, created)
			if info.Size() == 0 && from != to &&
				!isDatabaseFile(filepath.Join(dir, from), dbPath) && !isDatabaseFile(filepath.Join(dir, to), dbPath) {
				found = append(found, restamp{kind: newKind, note: e.Name(), from: from, to: to, created: created, undated: newKind == kind.dated})
			}
			break
		}
	}
	return found, nil
}

// inRestamp reports whether files of the copy with this main file name are part
// of a renaming that has begun. Such a copy may be incomplete.
func inRestamp(restamps []restamp, name string) bool {
	return slices.ContainsFunc(restamps, func(r restamp) bool { return r.from == name || r.to == name })
}

// restampCopies finishes the renamings begun, and then gives the copies future,
// oldest first, the time stamp now, and the name of their new kind if they get
// one (dbCopy.to). Copies of one kind keep their order: the new time stamps
// follow each other and those in copies, all copies there are. If one cannot be
// renamed, later ones of its kind wait for the next start too. Failures are
// logged with file names only.
//
// A copy that was getting its deadline when the renaming was cut off gets its old
// name back instead, and then, with giveDeadline, a new deadline: the one begun may
// be long over.
func restampCopies(dbPath string, begun []restamp, future, copies []dbCopy, now time.Time, giveDeadline bool) {
	dir := filepath.Dir(dbPath)
	newest := map[*copyKind]time.Time{}
	seen := func(kind *copyKind, created time.Time) {
		if !stampedAhead(created, now) && created.After(newest[kind]) {
			newest[kind] = created
		}
	}
	for _, c := range copies {
		seen(c.kind, c.created)
	}
	failed := map[*copyKind]bool{}
	fail := func(kind *copyKind, name string, err error) {
		failed[kind] = true
		log.Printf("cleanup: could not give the %s %s the current time: %v", kind.what, name, unwrapPathError(err))
	}
	var undone []dbCopy
	for _, r := range begun {
		if r.undated {
			if err := undoRestamp(dir, r); err != nil {
				fail(r.kind, r.from, err)
			} else if giveDeadline && anyDBFileExists(filepath.Join(dir, r.from)) {
				undone = append(undone, dbCopy{kind: r.kind.undated, name: r.from, to: r.kind})
			}
			continue
		}
		seen(r.kind, r.created)
		if err := finishRestamp(dir, r); err != nil {
			fail(r.kind, r.from, err)
		}
	}
	// The renamings cut off had begun with the oldest copy.
	for _, c := range slices.Concat(undone, future) {
		kind := c.newKind()
		if failed[kind] {
			continue
		}
		at := now
		if last := newest[kind]; !at.Truncate(kind.step()).After(last) {
			at = last.Add(kind.step())
		}
		path, err := freeCopyPath(dbPath, kind, at)
		if err != nil {
			fail(kind, c.name, err)
			continue
		}
		to := filepath.Base(path)
		created, _ := kind.created(dbPath, to)
		r := restamp{kind: kind, from: c.name, to: to, created: created}
		r.note = r.from + restampInfix + created.Format(kind.layout)
		if err := beginRestamp(dir, r); err != nil {
			fail(kind, c.name, err)
			continue
		}
		newest[kind] = created
	}
}

// beginRestamp renames the files of a copy to names no file has yet. It first
// puts a note on disk, so that the next start can finish this if it is cut off.
// A single file needs none.
func beginRestamp(dir string, r restamp) error {
	present, err := restampFiles(dir, r)
	if err != nil {
		return err
	}
	if len(present) > 1 {
		f, err := os.OpenFile(filepath.Join(dir, r.note), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return fmt.Errorf("create %s: %w", r.note, unwrapPathError(err))
		}
		if err = f.Close(); err == nil {
			err = syncDir(dir)
		}
		if err != nil {
			removeNote(dir, r)
			return fmt.Errorf("write %s: %w", r.note, unwrapPathError(err))
		}
	}
	return finishRestamp(dir, r)
}

// finishRestamp renames the files of a copy that still have their old name, the
// main file last, and deletes the note. If one cannot be renamed, those renamed
// here go back. The note stays as long as the copy has files under both names.
func finishRestamp(dir string, r restamp) error {
	present, err := restampFiles(dir, r)
	if err != nil {
		return err
	}
	if len(present) > 0 {
		if err := moveTogether(filepath.Join(dir, r.from), filepath.Join(dir, r.to), present); err != nil {
			if !anyDBFileExists(filepath.Join(dir, r.to)) {
				removeNote(dir, r)
			}
			return err
		}
		log.Printf("cleanup: renamed the %s %s to %s", r.kind.what, r.from, r.to)
	}
	if err := syncDir(dir); err != nil {
		return fmt.Errorf("flush the directory: %w", unwrapPathError(err))
	}
	removeNote(dir, r)
	return nil
}

// undoRestamp gives the files of a copy that already have their new name the old
// one back, the main file last, and deletes the note. If one cannot be renamed, the
// note stays: without it, the copy would keep the deadline it was getting.
func undoRestamp(dir string, r restamp) error {
	present, err := restampFiles(dir, restamp{from: r.to, to: r.from})
	if err != nil {
		return err
	}
	if len(present) > 0 {
		if err := moveTogether(filepath.Join(dir, r.to), filepath.Join(dir, r.from), present); err != nil {
			return err
		}
	}
	if err := syncDir(dir); err != nil {
		return fmt.Errorf("flush the directory: %w", unwrapPathError(err))
	}
	removeNote(dir, r)
	return nil
}

// restampFiles returns the suffixes of the files of a copy that still have their
// old name, the main file last. It is an error if one of them is not a regular
// file or if its new name is taken: nothing is ever overwritten.
func restampFiles(dir string, r restamp) ([]string, error) {
	var present []string
	for _, suffix := range dbFileSuffixesMainLast {
		info, err := os.Lstat(filepath.Join(dir, r.from+suffix))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("look at %s: %w", r.from+suffix, unwrapPathError(err))
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a file", r.from+suffix)
		}
		if there, err := nameExists(filepath.Join(dir, r.to+suffix)); err != nil {
			return nil, fmt.Errorf("look for %s: %w", r.to+suffix, unwrapPathError(err))
		} else if there {
			return nil, fmt.Errorf("%s exists", r.to+suffix)
		}
		present = append(present, suffix)
	}
	return present, nil
}

// removeNote deletes the note of a renaming. If it stays, the next start deletes
// it.
func removeNote(dir string, r restamp) {
	if err := removeFile(filepath.Join(dir, r.note)); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("cleanup: could not delete %s: %v", r.note, unwrapPathError(err))
	}
}

// stampedAhead reports whether a copy with the time stamp created was made while
// the clock was ahead.
func stampedAhead(created, now time.Time) bool {
	return created.After(now.Add(maxStampAhead))
}

// waitsForMainFile reports whether c is a part of the database that is still
// aside: journal files keepLeftovers has renamed before it was cut off. The next
// start finds them by their time stamp (cutOffCopy), so they keep it.
func waitsForMainFile(dbPath string, c dbCopy) bool {
	if c.kind != &restoreOldKind || slices.Contains(c.files, c.name) {
		return false
	}
	there, err := nameExists(dbPath + asideSuffix)
	return there || err != nil
}
