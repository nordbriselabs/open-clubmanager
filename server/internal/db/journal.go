package db

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// ErrForeignJournal: a -journal next to the database would empty it, or it is not
// known whether it would, and it could not be kept out of the way. The database
// must not be opened; it and the journal are as they were.
var ErrForeignJournal = errors.New("a journal file next to the database could empty it and could not be moved out of the way; the database stays closed, and nothing in the files was changed")

// ErrJournalNextToOpenDatabase: the chosen path is another name of the database
// that is open, and a -journal there would empty it, or it is not known whether it
// would.
var ErrJournalNextToOpenDatabase = errors.New("a journal file next to the database could empty it; the open database stays in use, and the journal was left as it is")

// rollbackJournalMagic starts a rollback journal that SQLite has flushed and
// would roll back (https://www.sqlite.org/fileformat.html, "The Rollback
// Journal"). Until then, zeros are there instead.
const rollbackJournalMagic = "\xd9\xd5\x05\xf9\x20\xa1\x63\xd7"

// maxKeptJournalTries bounds the time stamps tried for the name of a journal
// that is kept.
const maxKeptJournalTries = 1000

// foreignJournalMu serialises KeepForeignJournal in this process: once one Open
// has moved the journal away and uses the database, a new journal can have its
// name, which another one that has looked at the old one must not move.
var foreignJournalMu sync.Mutex

// KeepForeignJournal moves a "-journal" out of the way that can only empty the
// database at path. It must run before SQLite opens the database, also only to
// read from it: SQLite rolls such a journal back before it looks at the WAL mode
// or the -wal, cuts the database to 0 bytes and deletes the -wal, without an
// error. path must not be a link (Locate), and this process must not have the
// database open, also not under another name (CheckForeignJournal).
//
// It moves the journal only if all of this is true:
//
//   - The database file has content. Next to an empty file it cannot be told whose
//     journal it is.
//   - The journal says that the database had 0 pages before
//     (JournalEmptiesDatabase).
//   - Nobody uses the journal (journalUnused).
//
// It does not matter whether the header of the database names WAL mode. A
// database may need a journal with pages either way: SQLite also switches to WAL
// mode with one. A journal with 0 pages brings no data back, not even as the
// database's own: it only restores the empty file.
//
// It is the database's own only if creating the database was cut off:
//
//   - The app names WAL mode on the first page already, and the next start goes on
//     with that empty database.
//   - Another program, or a copy (VACUUM INTO), can leave an incomplete file.
//     SQLite would empty it, and the app would begin an empty club without a word.
//     Without the journal, a file that is cut off or has no first page stays as it
//     is, and every start reports an error. One with a gap further back may open
//     damaged; that follows from how SQLite works and was not reproduced.
//
// SQLite deals with every other journal as usual. The one moved gets the name
// "<file name>.restore-failed-<stamp>-journal" and expires after 30 days
// (handlers.RemoveExpiredCopies). Nothing is deleted or overwritten.
//
// If the journal cannot be read or moved, or is in use, the error is an
// ErrForeignJournal, and what is in the files is unchanged. The next call tries
// again.
func KeepForeignJournal(ctx context.Context, path string) error {
	foreignJournalMu.Lock()
	defer foreignJournalMu.Unlock()
	journal := path + "-journal"
	fail := func(err error) error {
		return fmt.Errorf("%w: %s: %w", ErrForeignJournal, filepath.Base(journal), withoutPath(err))
	}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("look at %s: %w", filepath.Base(path), withoutPath(err))
	}
	// SQLite takes a file of one byte for an empty one.
	if !info.Mode().IsRegular() || info.Size() <= 1 {
		return nil // nothing to lose
	}
	empties, err := JournalEmptiesDatabase(journal)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fail(err)
	}
	if !empties {
		return nil
	}
	if err := journalUnused(ctx, path); err != nil {
		// Whoever used it may be done by now.
		if empties, rerr := JournalEmptiesDatabase(journal); errors.Is(rerr, fs.ErrNotExist) || (rerr == nil && !empties) {
			return nil
		}
		return fail(err)
	}
	kept, err := freeKeptJournalName(path)
	if err != nil {
		return fail(err)
	}
	if err := renameJournal(journal, kept+"-journal"); errors.Is(err, fs.ErrNotExist) {
		return nil // someone else moved it
	} else if err != nil {
		return fail(err)
	}
	// If a power loss undoes the renaming, the next start does it again.
	if err := syncBackupDir(filepath.Dir(path)); err != nil {
		log.Printf("db: flush of the directory of the database failed: %v", withoutPath(err))
	}
	log.Printf("db: journal %s would have emptied the database and does not belong to its last state; it is kept as %s",
		filepath.Base(journal), filepath.Base(kept+"-journal"))
	return nil
}

// CheckForeignJournal is for a path that leads to a database this process has
// open. Open must not run then if KeepForeignJournal would move a journal, which
// needs a database this process does not use. If a -journal that would empty the
// database lies there, or one that cannot be read, the error is an
// ErrJournalNextToOpenDatabase. Only the journal is read, and nothing is changed.
func CheckForeignJournal(path string) error {
	loc, err := Locate(path)
	if err != nil {
		return err
	}
	journal := loc.Path + "-journal"
	empties, err := JournalEmptiesDatabase(journal)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrJournalNextToOpenDatabase, filepath.Base(journal), withoutPath(err))
	}
	if empties {
		return fmt.Errorf("%w: %s", ErrJournalNextToOpenDatabase, filepath.Base(journal))
	}
	return nil
}

// journalUnused returns nil only if SQLite would roll back the -journal next to
// the database at path, which it does only if no one holds a lock for writing.
// Someone who does may be writing the database with that journal right now.
//
// SQLite is asked over a read-only connection: it finds the journal, may not
// roll it back, and says so before it reads or changes anything. If someone holds
// a lock but has not written to the file yet, SQLite reads on, which can leave an
// empty -wal and a -shm behind; no content is changed.
func journalUnused(ctx context.Context, path string) error {
	conn, err := OpenExisting(path, readOnly(false))
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	var n int
	err = conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master`).Scan(&n)
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) && sqliteErr.Code() == sqlite3.SQLITE_READONLY_ROLLBACK {
		return nil
	}
	if err == nil {
		return errors.New("another program is using it")
	}
	return fmt.Errorf("another program may be using it: %w", err)
}

// freeKeptJournalName returns the name, without the ending, under which a journal
// of the database at path is kept: with the time stamp now, or the next one with
// which no file of a copy has that name.
func freeKeptJournalName(path string) (string, error) {
	at := now()
	for i := range maxKeptJournalTries {
		kept := path + KeptJournalInfix + at.Add(time.Duration(i)*time.Millisecond).UTC().Format(CopyStampLayout)
		free := true
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			switch err := ensureMissing(kept + suffix); {
			case errors.Is(err, fs.ErrExist):
				free = false
			case err != nil:
				return "", err
			}
		}
		if free {
			return kept, nil
		}
	}
	return "", errors.New("no free name to keep it")
}

// JournalEmptiesDatabase reports whether rolling back the "-journal" file at path
// can only empty the database next to it: its header is valid and says that the
// database had 0 pages before the change (bytes 16 to 19).
//
// SQLite writes such a journal while it creates a database in an empty file. A
// database that already had content never gets one, whether it is in WAL mode or
// not. SQLite does not check that: it cuts the database to 0 bytes, without an
// error. It is up to the caller to look whether the database has content.
//
// A file too short for the header is none. If the journal cannot be read, the
// result is an error, and nothing is known about it. Nothing is changed.
func JournalEmptiesDatabase(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	header := make([]byte, 20)
	if _, err := io.ReadFull(f, header); errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return strings.HasPrefix(string(header), rollbackJournalMagic) && binary.BigEndian.Uint32(header[16:20]) == 0, nil
}

// InWALMode reads from the header of the database file at path whether it is in
// WAL mode (https://www.sqlite.org/fileformat.html, "File format version
// numbers"). This process must not have the database open: on Unix, closing any
// handle of a file drops the locks SQLite holds on it (KeepOpenDatabase).
func InWALMode(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	header := make([]byte, 20)
	if _, err := io.ReadFull(f, header); errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return header[18] == 2, nil
}
