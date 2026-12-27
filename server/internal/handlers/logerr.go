package handlers

import (
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/logsafe"
)

// LogErr returns the text of err for the log, with files named without their
// directory: the directory of a database usually holds the name of the user
// (logsafe.Err). dbPaths are the paths of the databases err can be about, as
// configured or cleaned. Files next to them are covered, and those next to the
// file a link among them leads to.
//
// The error itself keeps its paths for the answer to the UI, where the user
// needs them to find the files.
func LogErr(err error, dbPaths ...string) string {
	var known []string
	for _, p := range dbPaths {
		if p == "" {
			continue
		}
		cleaned := dbpkg.CleanPath(p)
		known = append(known, p, cleaned)
		if loc, locErr := dbpkg.Locate(cleaned); locErr == nil {
			known = append(known, loc.Path)
			known = append(known, loc.Links...)
		}
	}
	return logsafe.Err(err, known...)
}
