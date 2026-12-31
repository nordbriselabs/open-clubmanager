package db

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// The configured database path can be a symbolic link. The app then works with
// the file at its target: SQLite keeps the journal there (except on Windows,
// if it is given the link), and a restore must replace that file, not the
// link. Locate is the one place that follows the link; only the path the user
// chose is saved.

// ErrLink: the database path is a link that cannot be followed. No database may
// be opened or created, and no file moved.
var ErrLink = errors.New("the link at the database path cannot be followed")

// ErrLinkJournal: journal files next to the link may hold the last changes of
// the database and could not be safely taken over. The database must not be
// opened without them.
var ErrLinkJournal = errors.New("journal files next to the link of the database could not be taken over; the database and all files that may hold changes stay as they were")

// maxLinks bounds how many links in a row Locate follows, like Linux does.
const maxLinks = 40

// Location is where a configured database path leads.
type Location struct {
	// Path is the database file itself, whether it exists or not.
	Path string
	// Links are the links that lead to it, the configured one first. Empty if
	// the configured path is not a link.
	Links []string
}

// Locate follows the link at the configured path p, also to a file that does
// not exist yet. A path that is not a link itself stays as CleanPath returns
// it, whatever its folders are. The error is an ErrLink, which wraps
// fs.ErrNotExist if a folder is missing; it names files without their
// directory.
func Locate(p string) (Location, error) {
	loc := Location{Path: CleanPath(p)}
	for {
		info, err := os.Lstat(loc.Path)
		if err != nil && len(loc.Links) > 0 && !errors.Is(err, fs.ErrNotExist) {
			return Location{}, fmt.Errorf("%w: %s: %w", ErrLink, filepath.Base(loc.Path), withoutPath(err))
		}
		if err != nil || info.Mode()&fs.ModeSymlink == 0 {
			return loc, nil
		}
		link := loc.Path
		if len(loc.Links) == maxLinks {
			return Location{}, fmt.Errorf("%w: %s leads in a circle", ErrLink, filepath.Base(loc.Links[0]))
		}
		loc.Links = append(loc.Links, link)
		if loc.Path, err = followLink(link); err != nil {
			return Location{}, fmt.Errorf("%w: %s: %w", ErrLink, filepath.Base(link), withoutPath(err))
		}
	}
}

// evalSymlinks is a variable so tests can make it fail as on Windows.
var evalSymlinks = filepath.EvalSymlinks

// followLink returns where the link at path leads. The folder must exist, the
// file need not.
func followLink(path string) (string, error) {
	to, err := os.Readlink(path)
	if err != nil {
		return "", err
	}
	// Not filepath.Join: it would drop "folder/.." although folder may be a
	// link. EvalSymlinks follows the parts one by one.
	switch {
	case filepath.IsAbs(to):
	case to != "" && os.IsPathSeparator(to[0]): // Windows: on the same drive
		to = filepath.VolumeName(path) + to
	default:
		to = filepath.Dir(path) + string(filepath.Separator) + to
	}
	dir, name := filepath.Split(to)
	if name == "" || name == "." || name == ".." {
		return "", errors.New("it leads to a folder")
	}
	if dir, err = resolveFolder(dir); err != nil {
		return "", fmt.Errorf("folder of its target: %w", withoutPath(err))
	}
	return filepath.Join(dir, name), nil
}

// resolveFolder returns the existing folder dir without links in its path. If
// EvalSymlinks cannot follow the path but the system can open it, it returns
// the path as it is, only without "." and "..": on Windows, a folder in which a
// drive is mounted and a junction are neither a link nor a folder for Go, and
// EvalSymlinks fails with "not a directory" (#605).
func resolveFolder(dir string) (string, error) {
	resolved, evalErr := evalSymlinks(dir)
	if evalErr != nil {
		var err error
		if resolved, err = withoutDots(dir); err == nil {
			err = checkFolder(resolved)
		}
		// If a folder is missing, evalErr tells more. On Windows, ENOTDIR
		// counts as fs.ErrNotExist too, but does not mean that: then err tells
		// more, also if a folder is missing.
		if err != nil && errors.Is(evalErr, fs.ErrNotExist) && !errors.Is(evalErr, syscall.ENOTDIR) {
			err = evalErr
		}
		return resolved, err
	}
	return resolved, checkFolder(resolved)
}

// checkFolder checks that the system can open dir and that it is a folder.
func checkFolder(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("it is a file")
	}
	return nil
}

// withoutDots removes "." and ".." from path without following links. Going up
// from a link, a junction or a mounted drive is an error: whether that leads to
// the folder it is in or to the one above its target depends on who follows the
// path.
func withoutDots(path string) (string, error) {
	rest := path[len(filepath.VolumeName(path)):]
	done := path[:len(path)-len(rest)]
	if rest != "" && os.IsPathSeparator(rest[0]) {
		done += string(filepath.Separator)
	}
	for _, part := range strings.Split(filepath.ToSlash(rest), "/") {
		if part == ".." {
			info, err := os.Lstat(filepath.Clean(done))
			if err != nil {
				return "", err
			}
			if !info.IsDir() {
				return "", errors.New("it cannot go up from something that is not an ordinary folder")
			}
		}
		done = filepath.Join(done, part) // drops an empty part and "."
	}
	return filepath.Clean(done), nil
}

// KeptJournalInfix and CopyStampLayout make up the name under which a journal
// file is kept out of the way: "<database file name>.restore-failed-<stamp>"
// and the ending of the journal. Without an ending it is the database file from
// before a journal was taken over. The app deletes them after 30 days
// (handlers.RemoveExpiredCopies).
const (
	KeptJournalInfix = ".restore-failed-"
	CopyStampLayout  = "20060102-150405.000"
)

// renameJournal renames a journal that is kept, next to a link or next to the
// database (KeepForeignJournal); a variable so tests can make it fail.
var renameJournal = os.Rename

// dropEmptyWAL removes the empty -wal of a database; a variable so tests can
// make it fail.
var dropEmptyWAL = removeUnusedWAL

// removeAgain removes what takeOverWAL has written, after an error; a variable so
// tests can make it fail.
var removeAgain = os.Remove

// lockRange locks bytes of the database file; a variable so tests can replace the
// file in that moment.
var lockRange = lockBytes

// TakeOverLinkJournal moves the changes of a journal file that lies next to a
// link of loc to the database at the target. On Windows, SQLite puts the
// journal next to the link if it is given the link, as earlier versions did, so
// after a crash the last changes are only there. The database must not be open.
//
// It takes over a -wal only if every link is older than it, so that it was not
// written while the link led elsewhere, and if the database has none of its
// own, together with it is intact, and is older than it, or already holds
// everything in it. An empty regular -wal does not count as the database's own:
// it holds no changes, a start empties the -wal, and a kill leaves it there.
//
// All this makes a -wal of another state of the database unlikely, but cannot
// rule it out. So the database file is copied first, as it is, to a name with a
// time stamp next to it. Then an empty -wal of the database is removed, the
// journal is copied next to the database, flushed, and only then renamed to a
// name with the same time stamp next to its link. Both kept files expire. In all
// other cases, also for a rollback journal, the error is an ErrLinkJournal, and
// the database and all files that may hold changes stay as they were; only the
// empty -wal, with its index, can be gone if a step after its removal fails.
//
// The -wal of an open database can be empty, too, and must not be replaced. If
// anyone has the database open, also another process, SQLite keeps the -wal, and
// that is an ErrLinkJournal as well (removeUnusedWAL).
//
// From before the journal gets its place until all is done, the database is
// locked (lockDatabase). So if a step fails after that, nobody has used the
// journal at the target, and it can be removed again. It stays if the one next to
// the link is gone or the database file was replaced (journalUnneeded).
func TakeOverLinkJournal(ctx context.Context, loc Location) error {
	link, err := journalNextToLink(loc)
	if err != nil || link == "" {
		return err
	}
	if err = linksOlderThan(loc.Links, link+"-wal"); err == nil {
		err = takeOverWAL(ctx, link, loc.Path)
	}
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrLinkJournal, filepath.Base(link+"-wal"), withoutPath(err))
	}
	return nil
}

// CheckLinkJournal is for a path that leads to a database that is open. No
// journal can be taken over then, since it would replace the -wal in use. If
// one that may hold changes lies next to a link, the error is an
// ErrLinkJournal. Nothing is changed.
func CheckLinkJournal(path string) error {
	loc, err := Locate(path)
	if err != nil {
		return err
	}
	link, err := journalNextToLink(loc)
	if err == nil && link != "" {
		err = fmt.Errorf("%w: %s: the database is open", ErrLinkJournal, filepath.Base(link+"-wal"))
	}
	return err
}

// journalNextToLink returns the link of loc with a -wal next to it that may hold
// changes, or "" if there is none. More than one, and any other journal that may
// hold changes, is an ErrLinkJournal.
func journalNextToLink(loc Location) (string, error) {
	var found []string // links with a journal that may hold changes
	for _, link := range loc.Links {
		for _, suffix := range []string{"-wal", "-journal"} {
			info, err := os.Lstat(link + suffix)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return "", fmt.Errorf("%w: %s: %w", ErrLinkJournal, filepath.Base(link+suffix), withoutPath(err))
			}
			if SameFile(link+suffix, loc.Path+suffix) || isEmptyFile(info) {
				continue // the journal at the target itself, or nothing in it
			}
			if suffix == "-journal" || !info.Mode().IsRegular() {
				return "", fmt.Errorf("%w: %s", ErrLinkJournal, filepath.Base(link+suffix))
			}
			found = append(found, link)
		}
	}
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		return found[0], nil
	default:
		return "", fmt.Errorf("%w: there is more than one", ErrLinkJournal)
	}
}

// linksOlderThan checks that all links were made before the file wal. If one was
// not, it may have led to another database when wal was written. Lstat gives the
// time of the link itself, also on Windows, not that of its target. Equal times
// count as newer, since the times of a file system can be coarse.
func linksOlderThan(links []string, wal string) error {
	journal, err := os.Lstat(wal)
	if err != nil {
		return err
	}
	for _, link := range links {
		info, err := os.Lstat(link)
		if err != nil {
			return err
		}
		if !info.ModTime().Before(journal.ModTime()) {
			return fmt.Errorf("the link %s is not older", filepath.Base(link))
		}
	}
	return nil
}

func takeOverWAL(ctx context.Context, link, path string) error {
	source, dest := link+"-wal", path+"-wal"
	// Not with the stamp of a journal that KeepForeignJournal has just kept: it
	// would empty the copy of the database if that one is opened.
	at := now()
	for exists(path + KeptJournalInfix + at.UTC().Format(CopyStampLayout) + "-journal") {
		at = at.Add(time.Millisecond)
	}
	stamp := KeptJournalInfix + at.UTC().Format(CopyStampLayout)
	kept, keptDatabase := link+stamp, path+stamp
	if err := ensureMissing(kept + "-wal"); err != nil {
		return err
	}
	copied, err := journalCopied(source, path)
	if err != nil {
		return err
	}
	if !copied {
		if err := checkWALFits(ctx, path, source); err != nil {
			return err
		}
	}
	// The checks cannot prove that the two belong together: a WAL file does not
	// name its database.
	if err := KeepDatabase(path, keptDatabase); err != nil {
		return fmt.Errorf("keep the database: %w", err)
	}
	var locked *os.File
	placed := false // by this call, not by an earlier start
	if copied {
		locked, err = lockCopied(source, path)
	} else {
		locked, placed, err = copyWAL(ctx, source, dest, path, keptDatabase)
	}
	if locked != nil {
		defer locked.Close()
	}
	if err == nil {
		err = renameJournal(source, kept+"-wal")
	}
	if err != nil {
		// If an earlier start put dest there, it stays, and so does the copy from
		// that start.
		added := []string{keptDatabase}
		if placed {
			if uerr := journalUnneeded(locked, source, path); uerr != nil {
				log.Printf("db: %s and %s stay: %v", filepath.Base(dest), filepath.Base(keptDatabase), withoutPath(uerr))
				return err
			}
			// The copy of the database last, and only without the journal.
			added = []string{dest, keptDatabase}
		}
		for _, file := range added {
			if rerr := removeAgain(file); rerr != nil {
				log.Printf("db: could not remove %s again: %v", filepath.Base(file), withoutPath(rerr))
				break
			}
		}
		return err
	}
	// Only an index, which SQLite builds again.
	_ = renameJournal(link+"-shm", kept+"-shm")
	if err := syncBackupDir(filepath.Dir(link)); err != nil {
		log.Printf("db: flush of the directory of the link failed: %v", withoutPath(err))
	}
	log.Printf("db: journal %s next to the link taken over to the database; the old file is kept as %s, the database from before as %s",
		filepath.Base(source), filepath.Base(kept+"-wal"), filepath.Base(keptDatabase))
	return nil
}

// KeepDatabase copies the database file at path, without its journal, to kept,
// flushed to disk, and checks that the copy is the same. An existing kept is an
// error. On an error no copy is left behind. Until it is complete, the copy is
// a staging file, which the next start deletes after a crash
// (handlers.RemoveRestoreStaging).
func KeepDatabase(path, kept string) error {
	source, err := os.Open(path)
	if err != nil {
		return err
	}
	defer source.Close()
	return keepDatabase(source, path, kept)
}

// KeepOpenDatabase is KeepDatabase for a database that this process has open.
// The caller calls release only once the database is closed, also after an
// error: on Unix, closing any handle of a file drops the locks SQLite holds on
// it (https://www.sqlite.org/howtocorrupt.html, "Posix advisory locks canceled
// by a separate thread doing close()"). Another program with an older SQLite that
// opens and closes the database could then take itself for the last user and
// delete the -wal, and what the app writes after that would be lost. (3.55 also
// looks at the lock on the -shm.) On Windows, where locks belong to a handle,
// nothing is held: an open handle would keep the file from being renamed.
//
// What is still in the -wal of the database is not in the copy. If the main file
// changes meanwhile, the copy differs, and that is an error.
func KeepOpenDatabase(path, kept string) (release func(), err error) {
	source, err := os.Open(path)
	if err != nil {
		return func() {}, err
	}
	err = keepDatabase(source, path, kept)
	if runtime.GOOS == "windows" {
		_ = source.Close()
		return func() {}, err
	}
	return func() { _ = source.Close() }, err
}

// keepDatabase copies the database at path, open as source, to kept. source is
// not closed, and path is not opened again.
func keepDatabase(source *os.File, path, kept string) error {
	tmp, err := fillTemp(path, source)
	if err != nil {
		return err
	}
	if err := placeCopy(tmp, kept); err != nil {
		return err
	}
	same, err := sameAsFile(source, kept)
	if err == nil && !same {
		err = errors.New("the copy differs")
	}
	if err != nil {
		_ = os.Remove(kept)
	}
	return err
}

// copyWAL copies the WAL file at source to dest next to the database at path,
// flushed to disk and under that name only when it is complete. An existing dest
// is an error, except for an empty file. That one is removed only once the copy
// is written, and only if nobody uses it. After that the database must still be
// as in its copy keptDatabase.
//
// placed says that dest is there, also if flushing the directory failed: the
// caller then removes it. For that, the database is locked (lockDatabase) before
// dest gets its name. The caller closes locked, if it is not nil, once dest stays
// or is gone.
func copyWAL(ctx context.Context, source, dest, path, keptDatabase string) (locked *os.File, placed bool, err error) {
	tmp, err := copyToTemp(source, path)
	if err != nil {
		return nil, false, err
	}
	if err = dropEmptyWAL(ctx, path); err == nil { // before the lock: SQLite opens the database
		locked, err = lockDatabase(path)
	}
	if err == nil {
		var same bool
		if same, err = sameAsFile(locked, keptDatabase); err == nil && !same {
			err = errors.New("the database was changed in the meantime")
		}
	}
	if err == nil {
		// If source is gone, someone else has taken it over in the meantime.
		err = journalUnneeded(locked, source, path)
	}
	if err == nil {
		err = moveNoReplace(tmp, dest)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return locked, false, err
	}
	return locked, true, syncBackupDir(filepath.Dir(dest))
}

// lockCopied is for a journal that an earlier take-over has copied next to the
// database at path. That one may still be running, and removes the copy again if
// it fails. So this keeps out other take-overs (lockTakeOver) and then looks
// again whether the copy is there. The caller closes locked, if it is not nil,
// once source is renamed.
func lockCopied(source, path string) (locked *os.File, err error) {
	if locked, err = lockTakeOver(path); err != nil {
		return nil, err
	}
	copied, err := journalCopied(source, path)
	if err == nil && !copied {
		err = errors.New("its copy next to the database was removed in the meantime")
	}
	if err == nil {
		err = checkLocked(locked, path)
	}
	return locked, err
}

// journalUnneeded returns nil only if the database can do without a copy of
// source next to it: source itself is still there, and the lock is on the file at
// path, so that nobody uses the copy.
func journalUnneeded(locked *os.File, source, path string) error {
	if _, err := os.Lstat(source); err != nil {
		return err
	}
	return checkLocked(locked, path)
}

// checkLocked checks that locked is still the database file at path. A program
// that syncs files may have put another file there, and the lock says nothing
// about that one. The file is not opened: closing it would drop the lock.
func checkLocked(locked *os.File, path string) error {
	mine, err := locked.Stat()
	if err != nil {
		return err
	}
	there, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(mine, there) {
		return errors.New("the database was replaced in the meantime")
	}
	return nil
}

// The bytes of a database file that SQLite locks: PENDING_BYTE, RESERVED_BYTE and
// SHARED_SIZE "shared bytes" (os.h of SQLite).
const (
	sqliteLockStart    = 0x40000000
	sqliteReservedByte = sqliteLockStart + 1
	sqliteLockLength   = 2 + 510
)

// errDatabaseOpen: another program has the database open.
var errDatabaseOpen = errors.New("another program has the database open")

// lockDatabase locks the database file at path like SQLite does for its EXCLUSIVE
// lock, until the returned file is closed. SQLite holds at least a SHARED lock
// while it has a database in WAL mode open, and gets it before it looks for a
// -wal. So if this returns no error, no other program uses the -wal, and none
// can begin to: it is told that the database is busy (SQLITE_BUSY).
//
// It does not keep out this process, which must not have the database open. Until
// the file is closed, this process must not open the database in any way either:
// on Unix, closing it drops the lock (KeepOpenDatabase).
func lockDatabase(path string) (*os.File, error) {
	return openLocked(path, sqliteLockStart, sqliteLockLength)
}

// lockTakeOver is lockDatabase, but keeps out only other take-overs and whoever
// writes without WAL mode: it locks just RESERVED_BYTE, which SQLite does not use
// in WAL mode. For a journal that is already next to the database, that is
// enough, since this call does not remove it. With the whole lock, a program that
// has the database open would keep the app from starting, and once it has changed
// the database, the journal next to the link would never fit again.
func lockTakeOver(path string) (*os.File, error) {
	return openLocked(path, sqliteReservedByte, 1)
}

func openLocked(path string, start, length uint32) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	if err := lockRange(f, start, length); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// removeUnusedWAL removes the empty -wal of the database at path, if there is
// one. It is an error if the -wal is not an empty regular file, or if someone
// has the database open, also another process: the -wal is in use then.
//
// SQLite decides that under its locks: only the last connection to a database
// removes the -wal (and the -shm) when it closes. So this opens the database,
// reads from it and closes it. With an empty -wal that writes nothing to the
// database file. If the -wal is still there after that, it is in use.
func removeUnusedWAL(ctx context.Context, path string) error {
	wal := path + "-wal"
	info, err := os.Lstat(wal)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !isEmptyFile(info) {
		return errOwnJournal
	}
	conn, err := OpenExisting(path, url.Values{"_pragma": {"trusted_schema(0)"}})
	if err != nil {
		return err
	}
	conn.SetMaxOpenConns(1)
	var n int
	err = conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master`).Scan(&n)
	if cerr := conn.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := ensureMissing(wal); errors.Is(err, fs.ErrExist) {
		return errDatabaseOpen
	} else if err != nil {
		return err
	}
	return nil
}

// isEmptyFile reports whether info, which must be from Lstat, is that of an
// empty regular file.
func isEmptyFile(info fs.FileInfo) bool {
	return info.Mode().IsRegular() && info.Size() == 0
}

// errOwnJournal: the database has a journal that may hold changes.
var errOwnJournal = errors.New("the database has a journal of its own")

// journalCopied reports whether an earlier takeOverWAL already copied source
// next to the database at path and was cut off then. Any other journal file of
// the database is an error, except for an empty regular -wal: it holds no
// changes and counts as missing. A -journal counts also if it is empty, and so
// does a -wal that is not a regular file.
func journalCopied(source, path string) (bool, error) {
	if exists(path + "-journal") {
		return false, errOwnJournal
	}
	info, err := os.Lstat(path + "-wal")
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if isEmptyFile(info) {
		return false, nil // copyWAL replaces it
	}
	if !info.Mode().IsRegular() {
		return false, errOwnJournal
	}
	same, err := sameContent(source, path+"-wal")
	if err != nil {
		return false, err
	}
	if !same {
		return false, errOwnJournal
	}
	return true, nil
}

// checkWALFits checks on a copy that the database at path with the WAL file wal
// is intact. If the database is not older than wal, it must already hold all of
// it: a WAL file from before its last changes would undo them.
func checkWALFits(ctx context.Context, path, wal string) error {
	main, err := os.Stat(path)
	if err != nil {
		return err
	}
	if err := checkHeader(path); err != nil {
		return err
	}
	journal, err := os.Stat(wal)
	if err != nil {
		return err
	}
	// The name is that of a staging file of a restore, which the next start
	// deletes after a crash (handlers.RemoveRestoreStaging).
	tmp, err := copyToTemp(path, path)
	if err != nil {
		return err
	}
	defer removeBackup(tmp)
	if err := copyInto(wal, tmp+"-wal", os.O_CREATE|os.O_EXCL); err != nil {
		return err
	}
	if err := foldWAL(ctx, tmp); err != nil {
		return err
	}
	if main.ModTime().Before(journal.ModTime()) {
		return nil
	}
	same, err := sameContent(path, tmp)
	if err != nil {
		return err
	}
	if !same {
		return errors.New("the database was changed without it")
	}
	return nil
}

// foldWAL writes the WAL of the database copy at path into it and checks that
// the result is intact.
func foldWAL(ctx context.Context, path string) error {
	q := url.Values{}
	q.Add("_pragma", "trusted_schema(0)")
	q.Add("_pragma", "cell_size_check(1)")
	conn, err := OpenExisting(path, q)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	if err := checkIntegrity(ctx, conn); err != nil {
		return err
	}
	if err := CheckpointWAL(ctx, conn); err != nil {
		return err
	}
	return conn.Close()
}

// placeCopy gives the finished staging file tmp the name dest and flushes the
// directory. An existing dest is an error and stays. On an error no copy is left
// behind.
func placeCopy(tmp, dest string) error {
	if err := moveNoReplace(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := syncBackupDir(filepath.Dir(dest)); err != nil {
		_ = os.Remove(dest)
		return err
	}
	return nil
}

// copyToTemp copies the file at source to a new staging file of the database
// at path and flushes it.
func copyToTemp(source, path string) (string, error) {
	in, err := os.Open(source)
	if err != nil {
		return "", err
	}
	defer in.Close()
	return fillTemp(path, in)
}

// fillTemp writes what is in in to a new staging file of the database at path,
// which the next start deletes after a crash, and flushes it.
func fillTemp(path string, in io.Reader) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".restore-*")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	if err = f.Close(); err == nil {
		err = writeInto(in, tmp, os.O_TRUNC)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return tmp, nil
}

func copyInto(source, dest string, flags int) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeInto(in, dest, flags)
}

func writeInto(in io.Reader, dest string, flags int) error {
	out, err := os.OpenFile(dest, os.O_WRONLY|flags, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

func sameContent(a, b string) (bool, error) {
	fa, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer fa.Close()
	return sameAsFile(fa, b)
}

// sameAsFile reports whether fa, read from its start, holds the same as the
// file at b.
func sameAsFile(fa *os.File, b string) (bool, error) {
	if _, err := fa.Seek(0, io.SeekStart); err != nil {
		return false, err
	}
	fb, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer fb.Close()
	bufA, bufB := make([]byte, 64<<10), make([]byte, 64<<10)
	for {
		na, errA := io.ReadFull(fa, bufA)
		nb, errB := io.ReadFull(fb, bufB)
		if !bytes.Equal(bufA[:na], bufB[:nb]) {
			return false, nil
		}
		endA, endB := isEOF(errA), isEOF(errB)
		if errA != nil && !endA {
			return false, errA
		}
		if errB != nil && !endB {
			return false, errB
		}
		if endA || endB {
			return endA && endB, nil
		}
	}
}

func isEOF(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// rotateBesideLink rotates the pre-migration backups that earlier versions
// wrote next to link instead of next to the database at path, as if the backup
// written, which was just made there, were next to the link too.
func rotateBesideLink(link, path, written string) {
	ext := filepath.Ext(path)
	rest, ok := strings.CutPrefix(filepath.Base(written), strings.TrimSuffix(filepath.Base(path), ext))
	if !ok {
		return
	}
	linkExt := filepath.Ext(link)
	rotatePreMigrationBackups(link, strings.TrimSuffix(link, linkExt)+strings.TrimSuffix(rest, ext)+linkExt)
}
