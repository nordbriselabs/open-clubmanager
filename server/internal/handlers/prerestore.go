package handlers

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

// preRestoreRetention is how long the unencrypted copies of the database that
// the app leaves next to it stay on disk: the copy a restore keeps of the
// previous database, the files of an interrupted, failed or rolled-back
// restore and the copy of a pre-UUID database. They are out of reach of
// deletions in the app, so they are not kept for good.
const preRestoreRetention = 30 * 24 * time.Hour

// copyStampLayout is the time stamp in the names of pre-restore copies and of
// the files an interrupted or failed restore keeps.
const copyStampLayout = dbpkg.CopyStampLayout

// removeFile deletes one file; a variable so tests can make it fail.
var removeFile = os.Remove

// renameFile renames one file; a variable so tests can make it fail.
var renameFile = os.Rename

// copyKind is one kind of unencrypted copy of the database that the app
// leaves next to it. Its name is the database name, an infix, a time stamp in
// UTC and, unless fullName is set, the extension of the database:
// "club.pre-restore-<stamp>.db" or, with fullName, "club.db.restore-old-<stamp>".
type copyKind struct {
	what     string // for logs
	infix    string
	fullName bool   // the infix follows the full file name, extension included
	layout   string // of the time stamp
	ext      string // instead of the extension of the database
	// dated is set for a kind whose copies have no deadline, however old they
	// are: the kind they become to get one. undated is the way back.
	dated, undated *copyKind
}

var (
	// preRestoreKind: the copy a restore keeps of the previous database
	// (preRestorePath).
	preRestoreKind = copyKind{what: "pre-restore copy", infix: ".pre-restore-", layout: copyStampLayout}
	// restoreOldKind: the files of a previous database that a restore had
	// moved aside and replaced, but not deleted (keepLeftovers).
	restoreOldKind = copyKind{what: "previous database left by a restore", infix: asideSuffix + "-", fullName: true, layout: copyStampLayout}
	// restoreFailedKind: journal files without a copy of the database: those of
	// a restored database whose switch was cut off (movePreviousBack), a
	// -journal that did not come back with the previous database
	// (keepForeignJournals), a -shm alone that was not put back
	// (keepJournalsAside, or keepLeftovers in a restore), and those aside
	// without a main file in a restore that found no database to copy
	// (keepLeftovers). Also a journal found next to a link and taken over,
	// with the database file from before that (dbpkg.TakeOverLinkJournal). All
	// others that are aside without a main file are of the restoreAsideKind.
	restoreFailedKind = copyKind{what: "files kept out of the way", infix: dbpkg.KeptJournalInfix, fullName: true, layout: copyStampLayout}
	// restoreAsideKind: journal files that were aside without a database and
	// were not put back next to the one in use, and the copy of that database
	// from this moment (keepJournalsAside). The name tells the pair apart from
	// a journal that was taken over (restoreFailedKind): the UI says something
	// else about it (keptJournalNotices).
	restoreAsideKind = copyKind{what: "journal files not put back, with the database from then", infix: ".restore-aside-", fullName: true, layout: copyStampLayout}
	// restoreDiscardedKind: the copy of a restored database from before its
	// migration (restoredBackupPath). It keeps this name if the restore
	// failed or was cut off before its switch was final.
	restoreDiscardedKind = copyKind{what: "backup of a restore that was not finished", infix: ".discarded-restore-", fullName: true, layout: copyStampLayout}
	// preUUIDKind: the copy of a database in the pre-UUID schema written
	// before its data was carried over (db.Open).
	preUUIDKind = copyKind{what: "copy of the pre-UUID database", infix: dbpkg.LegacyBackupInfix, layout: dbpkg.LegacyBackupStampLayout}
	// joinKind and createKind: the copies from before a join or a recovery, and
	// from before an unfinished club was undone (dbpkg.NewClubCopy).
	joinKind   = copyKind{what: joinWhat, infix: string(dbpkg.JoinCopy), layout: copyStampLayout, undated: &undatedJoinKind}
	createKind = copyKind{what: createWhat, infix: string(dbpkg.CreateCopy), layout: copyStampLayout, undated: &undatedCreateKind}
	// undatedJoinKind and undatedCreateKind: the same copies without a deadline,
	// as earlier versions named them all, and as a recovery or a slow clock still
	// makes them.
	undatedJoinKind   = copyKind{what: joinWhat, infix: string(dbpkg.JoinCopy), layout: dbpkg.UndatedCopyStampLayout, ext: dbpkg.UndatedCopyExt}
	undatedCreateKind = copyKind{what: createWhat, infix: string(dbpkg.CreateCopy), layout: dbpkg.UndatedCopyStampLayout, ext: dbpkg.UndatedCopyExt}

	// expiringKinds are the copies RemoveExpiredCopies deletes after
	// preRestoreRetention. Pre-migration backups are not among them.
	expiringKinds = []*copyKind{&preRestoreKind, &restoreOldKind, &restoreFailedKind, &restoreAsideKind, &restoreDiscardedKind, &preUUIDKind, &joinKind, &createKind}
	// undatedKinds are the copies RemoveExpiredCopies never deletes, but gives a
	// deadline.
	undatedKinds = []*copyKind{&undatedJoinKind, &undatedCreateKind}
)

const (
	joinWhat   = "copy from before joining a club"
	createWhat = "copy from before undoing a club"
)

func init() {
	// Not above, where the kinds would refer to each other.
	undatedJoinKind.dated, undatedCreateKind.dated = &joinKind, &createKind
}

// around returns what stands before and after the time stamp in the name of a
// copy of this kind of the database at dbPath.
func (k *copyKind) around(dbPath string) (before, after string) {
	head, tail := filepath.Base(dbPath), ""
	if !k.fullName {
		tail = filepath.Ext(head)
		head = strings.TrimSuffix(head, tail)
	}
	if k.ext != "" {
		tail = k.ext
	}
	return head + k.infix, tail
}

// fileName returns the main file name of a copy of this kind of the database at
// dbPath made at the given time.
func (k *copyKind) fileName(dbPath string, created time.Time) string {
	before, after := k.around(dbPath)
	return before + created.UTC().Format(k.layout) + after
}

// step is the smallest difference between two time stamps of this kind.
func (k *copyKind) step() time.Duration {
	if strings.HasSuffix(k.layout, ".000") {
		return time.Millisecond
	}
	return time.Second
}

// created reports whether name is exactly the name of a copy of this kind of
// the database at dbPath, and when the copy was made.
func (k *copyKind) created(dbPath, name string) (time.Time, bool) {
	before, after := k.around(dbPath)
	rest, ok := strings.CutPrefix(name, before)
	if !ok {
		return time.Time{}, false
	}
	stamp, ok := strings.CutSuffix(rest, after)
	if !ok {
		return time.Time{}, false
	}
	return k.parseStamp(stamp)
}

// parseStamp reads a time stamp that is written exactly like those of this kind.
func (k *copyKind) parseStamp(stamp string) (time.Time, bool) {
	if len(stamp) != len(k.layout) {
		return time.Time{}, false
	}
	created, err := time.ParseInLocation(k.layout, stamp, time.UTC)
	if err != nil || created.Format(k.layout) != stamp {
		return time.Time{}, false
	}
	return created, true
}

// dbCopy is a copy of a database next to the active one, with the files that
// make it up.
type dbCopy struct {
	kind    *copyKind
	name    string    // main file name, e.g. "club.pre-restore-20261215-101500.123.db"; it may be missing
	created time.Time // from the name
	files   []string  // file names present: journal files first, main file last
	to      *copyKind // the kind restampCopies renames it to; nil for its own
}

// newKind returns the kind restampCopies renames c to.
func (c dbCopy) newKind() *copyKind {
	if c.to != nil {
		return c.to
	}
	return c.kind
}

// preRestoreCopyTime reports whether name is exactly the name preRestorePath
// gives a copy of the database at dbPath, and when the copy was made.
func preRestoreCopyTime(dbPath, name string) (time.Time, bool) {
	return preRestoreKind.created(dbPath, name)
}

// listCopies finds the copies of the given kinds next to dbPath, oldest
// first. Only regular files named exactly like a copy or one of its journal
// files count; the active database never does.
func listCopies(dbPath string, kinds ...*copyKind) ([]dbCopy, error) {
	dir := filepath.Dir(dbPath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	active := filepath.Base(dbPath)
	byName := map[string]*dbCopy{}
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
		c := byName[main]
		if c == nil {
			for _, kind := range kinds {
				if created, ok := kind.created(dbPath, main); ok {
					c = &dbCopy{kind: kind, name: main, created: created}
					break
				}
			}
			if c == nil || isDatabaseFile(filepath.Join(dir, main), dbPath) {
				continue
			}
			byName[main] = c
		}
		c.files = append(c.files, name)
	}
	copies := make([]dbCopy, 0, len(byName))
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

// listPreRestoreCopies finds the pre-restore copies next to dbPath, oldest
// first.
func listPreRestoreCopies(dbPath string) ([]dbCopy, error) {
	return listCopies(dbPath, &preRestoreKind)
}

// removeCopy deletes the files of one copy, the main file last. It stops at
// the first failure, so a main file is never left without its journal files;
// the next start tries again. Failures are logged with the file name only:
// the directory may hold the name of a person.
func removeCopy(dir string, c dbCopy, why string) error {
	for _, name := range c.files {
		if err := removeFile(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("cleanup: could not delete the %s file %s (%s): %v", c.kind.what, name, why, unwrapPathError(err))
			return err
		}
	}
	log.Printf("cleanup: deleted the %s %s (%s)", c.kind.what, c.name, why)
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
		if err := removeCopy(filepath.Dir(dbPath), c, "replaced by a newer copy"); err != nil {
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
// the state cannot be read). Copies are never deleted then: the copy whose
// marks lift the block (docs/sync-protocol.md §8.4) is the one made before
// the block, not necessarily the newest one, and the copies cannot be told
// apart without opening them.
func previousSyncBlocked(ctx context.Context, conn *sql.DB) bool {
	if conn == nil {
		return true
	}
	reason, err := syncBlocked(ctx, conn)
	if err != nil {
		log.Printf("cleanup: could not read whether sync is blocked, keeping all copies of the database: %v", err)
		return true
	}
	return reason != ""
}

// legacySchema reads whether a database still has the pre-UUID schema; a
// variable so tests can make it fail.
var legacySchema = dbpkg.HasLegacySchema

// migratedFromLegacy reports whether the database open as conn no longer has
// the pre-UUID schema, so its .pre-uuid- copies are no longer the only copy
// of that data. If that cannot be read, it reports false.
func migratedFromLegacy(ctx context.Context, conn *sql.DB) bool {
	legacy, err := legacySchema(ctx, conn)
	if err != nil {
		log.Printf("cleanup: could not read the schema of the database, keeping its .pre-uuid- copies: %v", err)
		return false
	}
	if legacy {
		log.Printf("cleanup: keeping the .pre-uuid- copies, the database is not migrated yet")
	}
	return !legacy
}

// RemoveExpiredCopies deletes the unencrypted copies of the database next to
// dbPath (expiringKinds) whose time stamp is older than preRestoreRetention,
// with their journal files. It runs on start once the database at dbPath is
// open as conn. While sync is blocked after a restore, or that cannot be
// read, nothing is deleted: restoring the copy made before the block is the
// way to lift it (docs/sync-protocol.md §8.4), and that need not be the
// newest one, nor the one with the newest time stamp, since the clock may
// have been ahead once. A .pre-uuid- copy is deleted only once the database
// is known to be migrated. Failures are logged and never stop the start.
//
// A copy whose time stamp lies more than maxStampAhead in the future is renamed
// to the time now under the same conditions, so that it expires too
// (restampCopies), unless now itself is before dbpkg.EarliestRightClock.
//
// The copies from before a join, a recovery or undoing a club may be all there is
// of the former data, and a recovery can stay open for long. A start while one is
// takes their deadline: it renames them to their undated kind. The first start
// after the recovery renames those without a deadline, also of earlier versions, to the
// time now, and they expire from then on. So no start deletes a copy it finds
// without a deadline. One that cannot be renamed keeps its name, and so does each
// that can be from another database in the folder (otherDatabase).
//
// If dbPath is a link, the copies are those next to its target, and those earlier
// versions left next to the link. Next to the other links of a chain, only
// journal files are deleted that were taken over from there
// (dbpkg.TakeOverLinkJournal).
func RemoveExpiredCopies(ctx context.Context, conn *sql.DB, dbPath string, now time.Time) {
	loc, err := dbpkg.Locate(dbPath)
	if err != nil {
		log.Printf("cleanup: could not look for expired copies of the database: %v", err)
		return
	}
	all := slices.Concat(expiringKinds, undatedKinds)
	removeExpiredCopiesAt(ctx, conn, loc.Path, now, all)
	for i, link := range loc.Links {
		kinds := all
		if i > 0 {
			kinds = []*copyKind{&restoreFailedKind}
		}
		removeExpiredCopiesAt(ctx, conn, link, now, kinds)
	}
}

func removeExpiredCopiesAt(ctx context.Context, conn *sql.DB, dbPath string, now time.Time, kinds []*copyKind) {
	copies, err := listCopies(dbPath, kinds...)
	if err != nil {
		log.Printf("cleanup: could not look for expired copies of the database: %v", unwrapPathError(err))
		return
	}
	begun, err := listRestamps(dbPath, kinds...)
	if err != nil {
		log.Printf("cleanup: could not look for copies of the database renamed half-way: %v", unwrapPathError(err))
		return
	}
	restrictClubCopies(dbPath, copies)
	open, known := false, true
	if slices.ContainsFunc(copies, func(c dbCopy) bool { return c.kind.ofClub() }) {
		open, known = recoveryOpen(ctx, conn)
	}
	// Copies without a deadline, and those that were getting one, stay as they are
	// if they can be from another database.
	undatedHere := func(c dbCopy) bool { return c.kind.dated != nil }
	begins := func(r restamp) bool { return r.undated }
	unclear := false
	if slices.ContainsFunc(copies, undatedHere) || slices.ContainsFunc(begun, begins) {
		other, err := otherDatabase(dbPath)
		if err != nil {
			log.Printf("cleanup: could not look for other databases, keeping the copies without a deadline: %v", unwrapPathError(err))
		} else if other != "" {
			log.Printf("cleanup: keeping the copies without a deadline: because of %s, they can be from another database", other)
		}
		unclear = err != nil || other != ""
	}
	var due, future []dbCopy // future: to be renamed
	for _, c := range copies {
		switch {
		case inRestamp(begun, c.name): // maybe only a part of a copy
		case c.kind.ofClub() && !known:
		case c.kind.undated != nil && open:
			c.to = c.kind.undated
			future = append(future, c)
		case c.kind.dated != nil:
			if !open && !unclear {
				c.to = c.kind.dated
				future = append(future, c)
			}
		case expired(c, now):
			due = append(due, c)
		case stampedAhead(c.created, now) && !waitsForMainFile(dbPath, c):
			future = append(future, c)
		}
	}
	if unclear {
		begun = slices.DeleteFunc(begun, begins)
	}
	if now.Before(dbpkg.EarliestRightClock) && len(begun)+len(future) > 0 {
		log.Printf("cleanup: the clock of the computer is slow, keeping the time stamps of the copies of the database")
		begun, future = nil, nil
	}
	if len(due)+len(begun)+len(future) == 0 {
		return
	}
	if previousSyncBlocked(ctx, conn) {
		log.Printf("cleanup: keeping %d expired copies of the database and the names of %d others while sync is blocked", len(due), len(begun)+len(future))
		return
	}
	restampCopies(dbPath, begun, future, copies, now, known && !open)
	keepPreUUID := false
	for _, c := range due {
		if c.kind == &preUUIDKind {
			keepPreUUID = !migratedFromLegacy(ctx, conn)
			break
		}
	}
	for _, c := range due {
		if keepPreUUID && c.kind == &preUUIDKind {
			continue
		}
		_ = removeCopy(filepath.Dir(dbPath), c, "older than 30 days")
	}
}

// ofClub reports whether copies of this kind stay while a recovery is open.
func (k *copyKind) ofClub() bool { return k.dated != nil || k.undated != nil }

// recoveryOpen reports whether a recovery with the recovery kit was started but
// did not end in the database open as conn, and whether that is known.
func recoveryOpen(ctx context.Context, conn *sql.DB) (open, known bool) {
	if conn == nil {
		return false, false
	}
	open, err := club.RecoveryPending(ctx, conn)
	if err != nil {
		log.Printf("cleanup: could not read whether a recovery is open, keeping the copies from before it: %v", err)
		return false, false
	}
	return open, true
}

// restrictClubCopies takes the access to the copies from before a join, a
// recovery or undoing a club from everybody but the owner: earlier versions
// created them with the default mode. Failures are logged.
func restrictClubCopies(dbPath string, copies []dbCopy) {
	if runtime.GOOS == "windows" {
		return // no such modes; the folder decides who may read
	}
	for _, c := range copies {
		if !c.kind.ofClub() {
			continue
		}
		for _, name := range c.files {
			path := filepath.Join(filepath.Dir(dbPath), name)
			info, err := os.Lstat(path)
			if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o077 != 0 {
				err = os.Chmod(path, info.Mode().Perm()&^0o077)
			}
			if err != nil {
				log.Printf("cleanup: could not make the %s %s private: %v", c.kind.what, name, unwrapPathError(err))
			}
		}
	}
}

func expired(c dbCopy, now time.Time) bool {
	return !now.Before(c.created.Add(preRestoreRetention))
}

// unwrapPathError returns the cause of a file error without the paths it
// names (os.PathError, and os.LinkError from a rename).
func unwrapPathError(err error) error {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err
	}
	var linkErr *os.LinkError
	if errors.As(err, &linkErr) {
		return linkErr.Err
	}
	return err
}
