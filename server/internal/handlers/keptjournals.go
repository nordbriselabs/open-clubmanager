package handlers

import (
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// Kinds of keptJournalNotice.
const (
	// noticeJournalAside: journal files were not put back next to the
	// database, which went on without them (keepJournalsAside). Changes that
	// are only in them are missing.
	noticeJournalAside = "aside"
	// noticeJournalTakenOver: a journal next to a link of the database was
	// taken over into it (dbpkg.TakeOverLinkJournal). If it did not belong to
	// it, the database is wrong now.
	noticeJournalTakenOver = "takenOver"
	// noticeJournalNotKept: journal files are still aside without a time stamp,
	// because they could not be kept with a copy of the database file, for
	// example on a full disk (keepJournalsAside). They may hold the last
	// changes. Every start and every restore tries again.
	noticeJournalNotKept = "notKept"
)

// keptJournalNotice tells the UI about journal files the app has kept under a
// name with a time stamp, with the database file from that moment, or could not
// keep yet (noticeJournalNotKept). Without it only the log would say so, and
// the kept files expire.
type keptJournalNotice struct {
	// ID names the notice without a folder, which can hold the name of a
	// person: the file name of the copy of the database file, with its stamp.
	// The UI remembers under it that the notice was closed. With
	// noticeJournalNotKept there is no copy, and it is the name of the database
	// with asideSuffix.
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Files are absolute paths: the copy of the database file first, then
	// the journal files. With noticeJournalNotKept only the journal files.
	Files []string `json:"files"`
	// DeleteAfter is from when on a start deletes the files. Absent with
	// noticeJournalNotKept: files without a time stamp do not expire.
	DeleteAfter time.Time `json:"deleteAfter,omitzero"`
}

type keptJournalsResponse struct {
	Notices []keptJournalNotice `json:"notices"`
}

// keptJournalNotices lists what the UI has to tell about the database at the
// configured path: first the journal files that could not be kept yet, in one
// notice (unstampedJournals), then the kept ones, oldest first. It reads only
// the names of the files next to the database, and next to its links, so it says
// the same after every start until the files expire.
//
// The copy of the database file always lies next to the database, and its name
// tells the kind: ".restore-aside-" (keepJournalsAside) or ".restore-failed-"
// (dbpkg.TakeOverLinkJournal). The journal files of the same stamp lie next to
// it or, named after the link, next to a link that leads to the database.
//
// A copy of the database file alone is no notice: a start cut off between the
// copy and the renaming leaves one (keepJournalsAside). Journal files with a time
// stamp alone are none either: those are of a restored database that was never in
// use (movePreviousBack), a -journal that did not come back with the previous
// database (keepForeignJournals), or of earlier versions.
func keptJournalNotices(configured string) ([]keptJournalNotice, error) {
	loc, err := dbpkg.Locate(configured)
	if err != nil {
		return nil, err
	}
	copies, err := listCopies(loc.Path, &restoreAsideKind, &restoreFailedKind)
	if err != nil {
		if os.IsNotExist(err) {
			return []keptJournalNotice{}, nil
		}
		return nil, unwrapPathError(err)
	}
	dir := filepath.Dir(loc.Path)
	notices := []keptJournalNotice{}
	notKept := keptJournalNotice{ID: filepath.Base(loc.Path) + asideSuffix, Kind: noticeJournalNotKept}
	for _, path := range placesOfJournals(loc) {
		journals, err := unstampedJournals(path)
		if err != nil {
			return nil, err
		}
		for _, journal := range journals {
			notKept.Files = append(notKept.Files, absPath(journal))
		}
	}
	if len(notKept.Files) > 0 {
		notices = append(notices, notKept)
	}
	for _, c := range copies {
		if len(c.files) == 0 || c.files[len(c.files)-1] != c.name {
			continue // no database file
		}
		n := keptJournalNotice{ID: c.name, Kind: noticeJournalTakenOver, Files: []string{absPath(filepath.Join(dir, c.name))}, DeleteAfter: c.created.Add(preRestoreRetention)}
		suffixes := []string{"-wal"}
		if c.kind == &restoreAsideKind {
			n.Kind, suffixes = noticeJournalAside, dbFileSuffixes[1:]
			for _, suffix := range suffixes {
				if slices.Contains(c.files, c.name+suffix) {
					n.Files = append(n.Files, absPath(filepath.Join(dir, c.name+suffix)))
				}
			}
		}
		for _, link := range loc.Links {
			kept := filepath.Join(filepath.Dir(link), c.kind.fileName(link, c.created))
			for _, suffix := range suffixes {
				if info, err := os.Lstat(kept + suffix); err == nil && info.Mode().IsRegular() {
					n.Files = append(n.Files, absPath(kept+suffix))
				}
			}
		}
		if len(n.Files) > 1 {
			notices = append(notices, n)
		}
	}
	return notices, nil
}

func absPath(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// KeptJournals answers GET /system/kept-journals: the journal files of the
// database that were kept out of the way or taken over, with the copy of the
// database file and the day they are deleted, and those that could not be kept
// yet. Only admins may call it: the answer names folders on this computer.
func (a *API) KeptJournals(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}
	configured := a.databasePath()
	if configured == "" {
		writeJSON(w, http.StatusOK, keptJournalsResponse{Notices: []keptJournalNotice{}})
		return
	}
	notices, err := keptJournalNotices(dbpkg.CleanPath(configured))
	if err != nil {
		log.Printf("kept journals: %v", LogErr(err, configured))
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to look for kept journal files"})
		return
	}
	writeJSON(w, http.StatusOK, keptJournalsResponse{Notices: notices})
}
