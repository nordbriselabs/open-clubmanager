package db

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"strings"
)

// rollbackJournalMagic starts a rollback journal that SQLite has flushed and
// would roll back (https://www.sqlite.org/fileformat.html, "The Rollback
// Journal"). Until then, zeros are there instead.
const rollbackJournalMagic = "\xd9\xd5\x05\xf9\x20\xa1\x63\xd7"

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
