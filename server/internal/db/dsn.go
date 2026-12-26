package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"runtime"
	"strings"
	"unicode/utf8"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// The SQLite driver takes the path and the options of a database in one text
// and cuts a plain path off at the first '?'. A '?' can be in a file or folder
// name (Linux, macOS) and is in the Windows prefix `\\?\`. DSN is the one place
// that builds this text, so that every part of the app opens exactly the file
// at the path.

// ErrUnsafePath: SQLite would open another file than the one at the path. It
// is not opened.
var ErrUnsafePath = errors.New("SQLite cannot open exactly this path, nothing was opened or created")

// ErrMisplacedDatabase: an earlier version kept the database for a path with a
// '?' in the file whose name ends before the '?'. No database may be opened or
// created at the path until that file is out of the way.
var ErrMisplacedDatabase = errors.New("an earlier version of the app kept the database under a shortened name, nothing was opened or created")

// DSN returns the name under which the driver "sqlite" opens the database file
// at path, with the options q: those of SQLite (mode, immutable) and of the
// driver (_pragma, _txlock). The error is an ErrUnsafePath.
func DSN(path string, q url.Values) (string, error) {
	uri, err := pathURI(path, runtime.GOOS == "windows")
	if err != nil {
		return "", err
	}
	return uri + "?" + q.Encode(), nil
}

// OpenExisting opens the database file at path with the options q. Unlike the
// driver by itself, it never creates a file: if there is none, the first use of
// the connection fails.
func OpenExisting(path string, q url.Values) (*sql.DB, error) {
	if !q.Has("mode") {
		q.Set("mode", "rw")
	}
	dsn, err := DSN(path, q)
	if err != nil {
		return nil, err
	}
	return sql.Open("sqlite", dsn)
}

// pathURI turns a file-system path into an SQLite "file:" URI. SQLite decodes
// the URI and passes the path on as it is, so the characters it would read as
// part of the URI ('%', '?', '#') are percent-encoded and nothing else is
// changed. A Unix path starting with "/" gets an empty authority so that it is
// not taken for a host.
//
// On Windows the path goes to GetFullPathNameW and CreateFileW. They take the
// prefix `\\?\` literally only with backslashes, and then the path is not
// changed any further. So all separators are backslashes, and the prefix is
// kept: without it, `\\?\Volume{…}\club.db` would be a relative path, and names
// ending in a dot or a space would lead to another file.
func pathURI(path string, windows bool) (string, error) {
	switch {
	case path == "":
		return "", fmt.Errorf("%w: it is empty", ErrUnsafePath)
	case strings.ContainsRune(path, 0):
		return "", fmt.Errorf("%w: it contains a null character", ErrUnsafePath)
	case path == ":memory:":
		return "", fmt.Errorf("%w: SQLite would keep the database %s in memory only", ErrUnsafePath, path)
	case windows && !utf8.ValidString(path):
		// Go keeps half a UTF-16 character that way; SQLite would replace it.
		return "", fmt.Errorf("%w: it contains an invalid character", ErrUnsafePath)
	}
	path = strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(path)
	if windows {
		return "file:" + strings.ReplaceAll(path, "/", `\`), nil
	}
	if strings.HasPrefix(path, "/") {
		return "file://" + path, nil
	}
	return "file:" + path, nil
}

// CheckMisplaced returns an ErrMisplacedDatabase if an earlier version kept the
// database of the configured path p, or of a file it links to, somewhere else.
// Those versions gave the driver the plain path, and with "/x/Club?/club.db" it
// created and used "/x/Club". The error names that file. Nothing is moved or
// deleted: which file holds the current data is for the user to decide.
func CheckMisplaced(p string) error {
	loc, err := Locate(p)
	if err != nil {
		return err
	}
	return checkMisplaced(loc, runtime.GOOS == "windows")
}

func checkMisplaced(loc Location, windows bool) error {
	if windows {
		return nil // no name contains a '?', only the prefix `\\?\`
	}
	for _, path := range append([]string{loc.Path}, loc.Links...) {
		short, _, cut := strings.Cut(path, "?")
		if !cut || short == "" || SameFile(short, loc.Path) {
			continue
		}
		there, err := holdsDatabase(short)
		if err != nil {
			return fmt.Errorf("%w: look at %s: %w", ErrMisplacedDatabase, short, withoutPath(err))
		}
		if there {
			return fmt.Errorf("%w: it is at %s instead of %s; quit the app, move any file at the second path away, "+
				"then move the first one there, together with the files of the same name ending in -wal, -shm and -journal",
				ErrMisplacedDatabase, short, loc.Path)
		}
	}
	return nil
}

// holdsDatabase reports whether the file at path is an SQLite database. It may
// be empty if everything is still in its -wal.
func holdsDatabase(path string) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return false, err
	}
	if info.Size() == 0 {
		wal, err := os.Stat(path + "-wal")
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return err == nil && wal.Size() > 0, err
	}
	return readsAsDatabase(path)
}

// readsAsDatabase reports whether the file at path, which is not empty, is an
// SQLite database, also a damaged one. The file can be the open database, so it
// is not opened directly (checkHeader) but through SQLite, which knows the locks
// this process holds on a file and closes it only once they are gone. With
// immutable=1 it takes no locks, creates no files and does not look at the
// journal, which does not matter here.
//
// Only a file SQLite cannot read as a database, so not the open one, is opened
// directly: its header can be damaged after the part that names SQLite.
func readsAsDatabase(path string) (bool, error) {
	conn, err := OpenExisting(path, readOnly(true))
	if err != nil {
		return false, err
	}
	defer conn.Close()
	var version int64
	err = conn.QueryRow(`PRAGMA schema_version`).Scan(&version)
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) {
		switch sqliteErr.Code() & 0xff { // without the extended part
		case sqlite3.SQLITE_NOTADB:
			if err = checkHeader(path); errors.Is(err, ErrNotSQLite) {
				return false, nil
			}
		case sqlite3.SQLITE_CORRUPT:
			return true, nil
		}
	}
	return err == nil, err
}

// readSchemaVersion checks the schema version of the database at path over a
// connection with the options q.
func readSchemaVersion(ctx context.Context, path string, q url.Values) error {
	conn, err := OpenExisting(path, q)
	if err != nil {
		return err
	}
	conn.SetMaxOpenConns(1)
	err = checkSchemaVersion(ctx, conn)
	if cerr := conn.Close(); cerr != nil && err == nil {
		err = cerr
	}
	return err
}
