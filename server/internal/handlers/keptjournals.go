package handlers

import (
	"log"
	"net/http"
	"os"
	"path/filepath"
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
)

// keptJournalNotice tells the UI about journal files the app has kept under a
// name with a time stamp, with the database file from that moment. Until then
// only the log said so, and the files expire.
type keptJournalNotice struct {
	Kind string `json:"kind"`
	// Files are absolute paths: the copy of the database file first, then
	// the journal files.
	Files []string `json:"files"`
	// DeleteAfter is from when on a start deletes the files.
	DeleteAfter time.Time `json:"deleteAfter"`
}

type keptJournalsResponse struct {
	Notices []keptJournalNotice `json:"notices"`
}

// keptJournalNotices lists what the UI has to tell about the database at the
// configured path, oldest first. It reads only the names of the files next to
// the database, and next to its links, so it says the same after every start
// until the files expire.
//
// A copy of the database file alone is no notice: a start cut off between the
// copy and the renaming leaves one (keepJournalsAside). Journal files alone
// are none either: those are of a restored database that was never in use
// (movePreviousBack), or of earlier versions.
func keptJournalNotices(configured string) ([]keptJournalNotice, error) {
	loc, err := dbpkg.Locate(configured)
	if err != nil {
		return nil, err
	}
	copies, err := listCopies(loc.Path, &restoreFailedKind)
	if err != nil {
		if os.IsNotExist(err) {
			return []keptJournalNotice{}, nil
		}
		return nil, unwrapPathError(err)
	}
	dir := filepath.Dir(loc.Path)
	notices := []keptJournalNotice{}
	for _, c := range copies {
		if len(c.files) == 0 || c.files[len(c.files)-1] != c.name {
			continue // no database file
		}
		n := keptJournalNotice{Kind: noticeJournalAside, Files: []string{absPath(filepath.Join(dir, c.name))}, DeleteAfter: c.created.Add(preRestoreRetention)}
		for _, suffix := range dbFileSuffixes[1:] {
			for _, name := range c.files {
				if name == c.name+suffix {
					n.Files = append(n.Files, absPath(filepath.Join(dir, name)))
				}
			}
		}
		if len(n.Files) == 1 {
			n.Kind = noticeJournalTakenOver
			stamp := restoreFailedKind.infix + c.created.Format(restoreFailedKind.layout)
			for _, link := range loc.Links {
				if info, err := os.Lstat(link + stamp + "-wal"); err == nil && info.Mode().IsRegular() {
					n.Files = append(n.Files, absPath(link+stamp+"-wal"))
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
// database file and the day they are deleted. Only admins may call it: the
// answer names folders on this computer.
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
		log.Printf("kept journals: %v", err)
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to look for kept journal files"})
		return
	}
	writeJSON(w, http.StatusOK, keptJournalsResponse{Notices: notices})
}
