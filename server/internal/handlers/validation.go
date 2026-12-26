package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// ValidateDbPath checks whether a given file system path can be used as a
// SQLite database (parent directory must exist and the path must be writable).
func (a *API) ValidateDbPath(w http.ResponseWriter, r *http.Request) {
	var req openapi.ValidationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid request payload"})
		return
	}

	writeJSON(w, http.StatusOK, validateSQLitePath(req.Path))
}

// validateSQLitePath checks that path can hold a SQLite database: the parent
// directory must exist and the file must be creatable/writable. It never leaves
// a file at path: next to a database that a cut-off restore moved aside, the
// next start could take an empty one for the finished restore.
//
// The file of the open database must never be opened and closed directly: on
// Unix that drops the locks SQLite holds on it, and another program could then
// delete its -wal (dbpkg.KeepOpenDatabase). So no existing file is opened here
// (checkWritable), whichever it is. Unlike a comparison with the open database,
// this needs no lock and leaves no gap in which a switch or restore could
// exchange it.
func validateSQLitePath(raw string) openapi.ValidationResponse {
	invalid := func(token string) openapi.ValidationResponse {
		return openapi.ValidationResponse{Valid: false, I18nToken: &token}
	}
	if strings.TrimSpace(raw) == "" {
		return invalid("error.emptypath")
	}
	// The database is at the target of a link.
	loc, err := dbpkg.Locate(strings.TrimSpace(raw))
	if errors.Is(err, os.ErrNotExist) {
		return invalid("error.parentdirnotfound")
	} else if err != nil {
		return invalid("error.notwritable")
	}
	path := loc.Path

	if _, err := os.Stat(filepath.Dir(path)); os.IsNotExist(err) {
		return invalid("error.parentdirnotfound")
	}

	// If there is no file, create another one next to it to verify write
	// permission.
	err = checkWritable(path)
	if errors.Is(err, os.ErrNotExist) {
		var f *os.File
		if f, err = os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".check-*"); err == nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}
	if err != nil {
		return invalid("error.notwritable")
	}
	return openapi.ValidationResponse{Valid: true}
}

// ValidateDbUrl validates a database location. Only local SQLite files are
// supported, so this applies the same checks as ValidateDbPath.
func (a *API) ValidateDbUrl(w http.ResponseWriter, r *http.Request) {
	var req openapi.ValidationDatabaseUrlRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid request payload"})
		return
	}
	writeJSON(w, http.StatusOK, validateSQLitePath(req.DatabaseUrl))
}
