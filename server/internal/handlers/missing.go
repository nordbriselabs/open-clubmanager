package handlers

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// After the setup, a database file that is missing at the saved path is often
// on a drive that is not connected, while the folder for it exists and is
// empty. A database created there, or a backup restored there, would put
// member and bank data on another disk, maybe an unencrypted one, and be hidden
// as soon as the drive is connected again. Whether a folder is such a drive
// cannot be told on every system, so the app asks first (#606): without a
// confirmation in the request, nothing is created at that path.

// codeDatabaseFileMissing tells the client that the setup is done, but there is
// no database file at the saved path: 503 on data requests, 409 when the same
// path is saved again or a backup is restored there without a confirmation.
const codeDatabaseFileMissing = "DATABASE_FILE_MISSING"

// confirmMissingParam is the query parameter of a restore that confirms writing
// to a saved path without a database file; only "true" does. The requests that
// save a path carry the field confirmMissing instead.
const confirmMissingParam = "confirmMissing"

// errDatabaseFileMissing: the database file is missing at the saved path, and
// the request did not confirm creating one there.
var errDatabaseFileMissing = errors.New("there is no database file at the saved path")

// namesFoldCase reports whether file names that differ only in case usually
// name the same file here; a variable so tests can set it.
var namesFoldCase = runtime.GOOS == "windows" || runtime.GOOS == "darwin"

// ErrEmptyWithJournal: the file at the database path is empty, but a journal
// file is next to it. Whose journal that is cannot be told, and SQLite would
// delete it, so no database may be opened there.
var ErrEmptyWithJournal = errors.New("the database file is empty, but there is a journal file next to it")

// errMissingWithJournal: there is no file at the database path, or at the
// target of the link there, but a journal file that may hold changes is next to
// it or to the link.
var errMissingWithJournal = errors.New("there is no database file, but there is a journal file next to its path")

// codeEmptyWithJournal tells the client that no database may be created or
// restored at a path, confirmed or not (409): there is none, but a journal file
// next to it (journalWithoutDatabase).
const codeEmptyWithJournal = "DATABASE_EMPTY_WITH_JOURNAL"

// journalWithoutDatabase returns an error if there is no database at the
// configured path, or at its target if it is a link, but a journal file that
// may be the last trace of one (#793). Nothing may be created or restored there
// then, whatever the request confirms: SQLite deletes a journal next to an
// empty or missing database file, and a restore would replace both. Whose
// journal it is cannot be told, and put aside it would expire. The error is an
//
//   - ErrEmptyWithJournal for an empty file with any journal file, also an
//     empty one, like on start (databaseExists), or with a -wal or -journal
//     that a cut-off restore left aside without its main file;
//   - errMissingWithJournal for a -wal or -journal with content next to a
//     missing file, or next to a link whose target is empty or missing.
//
// If it cannot be told, the error is that of the file. It is nil while a
// previous database is aside, which is moved back or has an error of its own
// (recoverMissing), and if the link cannot be followed. It changes nothing, and
// its errors name files without their directory.
func journalWithoutDatabase(configured string) error {
	loc, err := dbpkg.Locate(configured)
	if err != nil {
		return nil // whoever opens or replaces the database reports it
	}
	if there, err := nameExists(loc.Path + asideSuffix); err == nil && there {
		return nil
	}
	there, err := databaseExists(loc.Path)
	if errors.Is(err, ErrEmptyWithJournal) || (err == nil && there) {
		return err
	}
	if err != nil {
		return fmt.Errorf("look for %s: %w", filepath.Base(loc.Path), unwrapPathError(err))
	}
	empty, err := fileExists(loc.Path)
	if err != nil {
		return fmt.Errorf("look for %s: %w", filepath.Base(loc.Path), unwrapPathError(err))
	}
	reason, places := errMissingWithJournal, append([]string{loc.Path}, loc.Links...)
	if empty {
		reason, places = ErrEmptyWithJournal, append(places, loc.Path+asideSuffix)
	}
	for _, place := range places {
		for _, suffix := range []string{"-wal", "-journal"} {
			if holds, err := holdsContent(place + suffix); err != nil {
				return fmt.Errorf("look for %s: %w", filepath.Base(place+suffix), unwrapPathError(err))
			} else if holds {
				return fmt.Errorf("%w: %s", reason, filepath.Base(place+suffix))
			}
		}
	}
	return nil
}

// isJournalWithoutDatabase reports whether err says that a journal file is
// there without a database.
func isJournalWithoutDatabase(err error) bool {
	return errors.Is(err, ErrEmptyWithJournal) || errors.Is(err, errMissingWithJournal)
}

// holdsContent reports whether there is a regular file with content at path, or
// at its target if it is a link.
func holdsContent(path string) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil && info.Mode().IsRegular() && info.Size() > 0, err
}

// writeJournalWithoutDatabase answers a switch or a restore that was refused
// for the journal file err is about. Nothing was changed. The answer names the
// file, but no folder.
func writeJournalWithoutDatabase(w http.ResponseWriter, err error) {
	code := codeEmptyWithJournal
	writeJSON(w, http.StatusConflict, openapi.ErrorResponse{Code: &code,
		Error: err.Error() + "; it may hold data, so nothing was changed. Quit the app, copy all files of the folder, and then move the journal files, together with the empty database file if there is one, to another folder"})
}

// DatabaseExists reports whether there is a database at the configured path, or
// at its target if it is a link. An empty file is none (databaseExists). The
// start and the requests share this check, so that neither makes a database of
// a file the other calls missing (#785). It changes nothing.
func DatabaseExists(configured string) (bool, error) {
	loc, err := dbpkg.Locate(configured)
	if err != nil {
		return false, err
	}
	return databaseExists(loc.Path)
}

// savedDatabaseMissing reports whether the setup is done and there is no
// database at the saved path, which may be a link to it. It is not missing
// while a cut-off restore has the previous one aside, which is moved back
// without a question (recoverMissing), and not if that cannot be told: a link
// that cannot be followed and a file that cannot be looked at have errors of
// their own. It reads only file names and changes nothing.
//
// It does not use setupPending, whose lock comes before those its callers
// hold.
func (a *API) savedDatabaseMissing() bool {
	saved := a.databasePath()
	if saved == "" || a.admin().PasswordHash == "" {
		return false
	}
	loc, err := dbpkg.Locate(saved)
	if err != nil {
		return false
	}
	if there, err := databaseExists(loc.Path); err != nil || there {
		return false
	}
	// Only the main file aside comes back, or the link itself that an earlier
	// version moved aside (recoverThroughLink). Journal files aside alone bring
	// no database back.
	if there, err := nameExists(loc.Path + asideSuffix); err != nil || there {
		return false
	}
	// What an earlier version left next to a link has an error of its own
	// (previousBesideLink).
	for _, link := range loc.Links {
		if anyDBFileExists(link + asideSuffix) {
			return false
		}
	}
	return true
}

// previousBesideLink reports, as an ErrPreviousDatabaseAside, that there is no
// database at the target of the saved link while an earlier version left the
// previous one, or its journal, aside next to a link. That may be the only
// copy, and nothing may be created or written at the target, confirmed or not.
// It is the state recoverBesideLinks refuses, told without moving anything, so
// that a restore can refuse before it receives the upload. nil if a previous
// database aside at the target comes back first (recoverMissing). If it cannot
// be told whether one is aside there, while no database is at the target, the
// error is an ErrPreviousDatabaseAside too: recoverMissing refuses then as
// well, after the upload.
func previousBesideLink(loc dbpkg.Location) error {
	if len(loc.Links) == 0 {
		return nil
	}
	there, err := databaseExists(loc.Path)
	if err == nil && there {
		return nil
	}
	if aside, asideErr := nameExists(loc.Path + asideSuffix); asideErr != nil {
		return fmt.Errorf("%w: look for %s: %w", ErrPreviousDatabaseAside, filepath.Base(loc.Path+asideSuffix), unwrapPathError(asideErr))
	} else if aside {
		return nil
	}
	for _, link := range loc.Links {
		aside := link + asideSuffix
		if !anyDBFileExists(aside) || dbpkg.SameFile(aside, loc.Path) {
			continue
		}
		if err != nil {
			return fmt.Errorf("%w: look for %s: %w", ErrPreviousDatabaseAside, filepath.Base(loc.Path), unwrapPathError(err))
		}
		return fmt.Errorf("%w: there is no database at the target of the link, but files at %s", ErrPreviousDatabaseAside, filepath.Base(aside))
	}
	return nil
}

// leadsToSavedDatabase reports whether path names the database of the saved
// path: the same name, or a link to it, or the target of the saved link, also
// if its folder is reached under another name (sameDatabaseFile).
func (a *API) leadsToSavedDatabase(path string) bool {
	saved := a.databasePath()
	if sameDatabaseFile(path, saved) {
		return true
	}
	chosen, err := dbpkg.Locate(path)
	if err != nil {
		return false
	}
	current, err := dbpkg.Locate(saved)
	return err == nil && sameDatabaseFile(chosen.Path, current.Path)
}

// sameDatabaseFile reports whether two database paths name the same file,
// which need not exist: the same name (samePath), or the same file name in
// folders that are the same existing one for the system. So the empty folder
// of a drive that is not connected is known again through a link or a junction
// to it, in another spelling, under its short name on Windows or as a UNC
// path. File names that differ only in case count as the same on Windows and
// macOS; on a volume there that tells them apart, this asks once too often.
func sameDatabaseFile(a, b string) bool {
	if samePath(a, b) {
		return true
	}
	if a == "" || b == "" {
		return false
	}
	a, b = dbpkg.CleanPath(a), dbpkg.CleanPath(b)
	nameA, nameB := filepath.Base(a), filepath.Base(b)
	if nameA != nameB && !(namesFoldCase && strings.EqualFold(nameA, nameB)) {
		return false
	}
	return dbpkg.SameFile(filepath.Dir(a), filepath.Dir(b))
}

// writeDatabaseFileMissing answers with the given status and
// DATABASE_FILE_MISSING. The answer names no path.
func writeDatabaseFileMissing(w http.ResponseWriter, status int, msg string) {
	code := codeDatabaseFileMissing
	writeJSON(w, status, openapi.ErrorResponse{Code: &code, Error: msg})
}

// refuseMissing answers a switch or a restore that would create a database at
// the saved path without a confirmation. Nothing was created.
func refuseMissing(w http.ResponseWriter, what string) {
	log.Printf("%s: there is no database file at the saved path and the request did not confirm creating one, nothing was changed", what)
	writeDatabaseFileMissing(w, http.StatusConflict,
		"there is no database file at the saved path, nothing was changed; if it is on a drive that is not connected, connect the drive and restart the app, otherwise repeat the request with confirmMissing")
}
