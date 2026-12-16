package handlers

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

// preRestoreRetention is how long the copy a restore keeps of the previous
// database stays on disk. It is unencrypted and out of reach of deletions in
// the app, so it is not kept for good.
const preRestoreRetention = 30 * 24 * time.Hour

// preRestoreStampLayout is the time stamp in the name of a pre-restore copy.
const preRestoreStampLayout = "20060102-150405.000"

// removeFile deletes one file; a variable so tests can make it fail.
var removeFile = os.Remove

// preRestoreCopy is a copy of a previous database next to the active one,
// with the files that make it up.
type preRestoreCopy struct {
	name    string    // main file name, e.g. "club.pre-restore-20261215-101500.123.db"
	created time.Time // from the name
	files   []string  // file names present: journal files first, main file last
}

// preRestoreCopyTime reports whether name is exactly the name preRestorePath
// gives a copy of the database at dbPath, and when the copy was made.
func preRestoreCopyTime(dbPath, name string) (time.Time, bool) {
	base := filepath.Base(dbPath)
	ext := filepath.Ext(base)
	rest, ok := strings.CutPrefix(name, strings.TrimSuffix(base, ext)+".pre-restore-")
	if !ok {
		return time.Time{}, false
	}
	stamp, ok := strings.CutSuffix(rest, ext)
	if !ok || len(stamp) != len(preRestoreStampLayout) {
		return time.Time{}, false
	}
	created, err := time.ParseInLocation(preRestoreStampLayout, stamp, time.UTC)
	if err != nil || created.Format(preRestoreStampLayout) != stamp {
		return time.Time{}, false
	}
	return created, true
}

// listPreRestoreCopies finds the pre-restore copies next to dbPath, oldest
// first. Only regular files named exactly like a copy or one of its journal
// files count; the active database never does.
func listPreRestoreCopies(dbPath string) ([]preRestoreCopy, error) {
	dir := filepath.Dir(dbPath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	active := filepath.Base(dbPath)
	byName := map[string]*preRestoreCopy{}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		name := e.Name()
		main := name
		for _, suffix := range dbFileSuffixes[1:] {
			if trimmed, ok := strings.CutSuffix(name, suffix); ok {
				main = trimmed
				break
			}
		}
		if main == active {
			continue
		}
		created, ok := preRestoreCopyTime(dbPath, main)
		if !ok {
			continue
		}
		c := byName[main]
		if c == nil {
			c = &preRestoreCopy{name: main, created: created}
			byName[main] = c
		}
		c.files = append(c.files, name)
	}
	copies := make([]preRestoreCopy, 0, len(byName))
	for _, c := range byName {
		// Main file last: if removing is cut off, no journal file is left
		// without its main file.
		sort.Slice(c.files, func(i, j int) bool {
			if (c.files[i] == c.name) != (c.files[j] == c.name) {
				return c.files[j] == c.name
			}
			return c.files[i] < c.files[j]
		})
		copies = append(copies, *c)
	}
	sort.Slice(copies, func(i, j int) bool {
		if !copies[i].created.Equal(copies[j].created) {
			return copies[i].created.Before(copies[j].created)
		}
		return copies[i].name < copies[j].name
	})
	return copies, nil
}

// removePreRestoreCopy deletes the files of one copy, the main file last. It
// stops at the first failure, so a main file is never left without its
// journal files; the next start tries again. Failures are logged with the
// file name only: the directory may hold the name of a person.
func removePreRestoreCopy(dir string, c preRestoreCopy, why string) error {
	for _, name := range c.files {
		if err := removeFile(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("restore: could not delete the pre-restore copy file %s (%s): %v", name, why, unwrapPathError(err))
			return err
		}
	}
	log.Printf("restore: deleted the pre-restore copy %s (%s)", c.name, why)
	return nil
}

// removeOtherPreRestoreCopies deletes every pre-restore copy next to dbPath
// except the one at keepPath, so that a restore leaves only its own copy.
func removeOtherPreRestoreCopies(dbPath, keepPath string) error {
	copies, err := listPreRestoreCopies(dbPath)
	if err != nil {
		return err
	}
	keep := filepath.Base(keepPath)
	var errs []error
	for _, c := range copies {
		if c.name == keep {
			continue
		}
		if err := removePreRestoreCopy(filepath.Dir(dbPath), c, "replaced by a newer copy"); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// syncBlocked reads why sync of a database is blocked after a restore; a
// variable so tests can make it fail.
var syncBlocked = club.SyncBlocked

// previousSyncBlocked reports whether sync of the database open as conn is
// blocked after a restore, or whether that is unknown (no open database, or
// the state cannot be read). Pre-restore copies are never deleted then: the
// copy whose marks lift the block (docs/sync-protocol.md §8.4) is the one made
// before the block, not necessarily the newest one, and the copies cannot be
// told apart without opening them.
func previousSyncBlocked(ctx context.Context, conn *sql.DB) bool {
	if conn == nil {
		return true
	}
	reason, err := syncBlocked(ctx, conn)
	if err != nil {
		log.Printf("restore: could not read whether sync is blocked, keeping all pre-restore copies: %v", err)
		return true
	}
	return reason != ""
}

// RemoveExpiredPreRestoreCopies deletes the pre-restore copies next to dbPath
// that are older than preRestoreRetention. It runs on start once the database
// at dbPath is open as conn. While sync is blocked after a restore, or that
// cannot be read, no copy is deleted: restoring the copy made before the block
// is the way to lift it (docs/sync-protocol.md §8.4), and that need not be
// the newest one, nor the one with the newest time stamp, since the clock may
// have been ahead once. Failures are logged and never stop the start.
func RemoveExpiredPreRestoreCopies(ctx context.Context, conn *sql.DB, dbPath string, now time.Time) {
	copies, err := listPreRestoreCopies(dbPath)
	if err != nil {
		log.Printf("restore: could not look for expired pre-restore copies: %v", unwrapPathError(err))
		return
	}
	var due []preRestoreCopy
	for _, c := range copies {
		if expired(c, now) {
			due = append(due, c)
		}
	}
	if len(due) == 0 {
		return
	}
	if previousSyncBlocked(ctx, conn) {
		log.Printf("restore: keeping %d expired pre-restore copies while sync is blocked", len(due))
		return
	}
	for _, c := range due {
		_ = removePreRestoreCopy(filepath.Dir(dbPath), c, "older than 30 days")
	}
}

func expired(c preRestoreCopy, now time.Time) bool {
	return !now.Before(c.created.Add(preRestoreRetention))
}

func unwrapPathError(err error) error {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err
	}
	return err
}
