package handlers

import (
	"errors"
	"log"
	"net/http"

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
	if there, err := nameExists(loc.Path + asideSuffix); err != nil || there {
		return false
	}
	// What an earlier version left next to a link, or the link itself that it
	// moved aside (recoverThroughLink).
	for _, link := range append([]string{dbpkg.CleanPath(saved)}, loc.Links...) {
		if anyDBFileExists(link + asideSuffix) {
			return false
		}
	}
	return true
}

// leadsToSavedDatabase reports whether path names the database of the saved
// path: the same name, or a link to it, or the target of the saved link.
func (a *API) leadsToSavedDatabase(path string) bool {
	saved := a.databasePath()
	if samePath(path, saved) {
		return true
	}
	chosen, err := dbpkg.Locate(path)
	if err != nil {
		return false
	}
	current, err := dbpkg.Locate(saved)
	return err == nil && samePath(chosen.Path, current.Path)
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
