package handlers

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// If the configured path is a symbolic link, everything a restore does happens
// next to the database at its target (dbpkg.Locate). Earlier versions worked
// next to the link, so what they left there is still dealt with, but only next
// to the configured link itself: other links on the way are not the app's. The
// one exception: journals taken over from there expire (RemoveExpiredCopies).

// recoverThroughLink runs moveBack, which moves back what a cut-off restore
// left aside, for the database at the configured path dbPath: at the target if
// it is a link, and for files earlier versions left next to the link. If the
// link cannot be followed, nothing is moved and the error is a dbpkg.ErrLink.
func recoverThroughLink(dbPath string, moveBack func(path string) error) error {
	loc, err := dbpkg.Locate(dbPath)
	if err != nil {
		return err
	}
	if len(loc.Links) == 0 {
		if err := moveBack(loc.Path); err != nil {
			return err
		}
		// An earlier version may have moved the link itself aside. It is back
		// now, and the database is at its target.
		if loc, err = dbpkg.Locate(dbPath); err != nil || len(loc.Links) == 0 {
			return err
		}
	}
	atTarget := moveBack(loc.Path)
	if errors.Is(atTarget, ErrPreviousDatabaseAside) {
		return atTarget
	}
	return errors.Join(atTarget, recoverBesideLinks(loc, moveBack))
}

// recoverBesideLinks deals with a previous database, or its journal, that is
// aside next to a link. If there is no database at the target, it may be the
// only copy, and none may be created: the error is an ErrPreviousDatabaseAside.
// It is not moved back, since the link is in its place.
func recoverBesideLinks(loc dbpkg.Location, moveBack func(path string) error) error {
	for i, link := range loc.Links {
		aside := link + asideSuffix
		if !anyDBFileExists(aside) || dbpkg.SameFile(aside, loc.Path) {
			continue
		}
		there, err := databaseExists(loc.Path)
		if err != nil {
			return fmt.Errorf("%w: look for %s: %w", ErrPreviousDatabaseAside, filepath.Base(loc.Path), unwrapPathError(err))
		}
		if !there {
			return fmt.Errorf("%w: there is no database at the target of the link, but files at %s", ErrPreviousDatabaseAside, filepath.Base(aside))
		}
		if i > 0 {
			continue
		}
		if err := moveBack(link); err != nil {
			return err
		}
	}
	return nil
}

// belongsToTarget reports whether path, a file that looks like a staging file of
// the database at link, is the database at target or named after it, like its
// journal files and copies. A link may lead to a file in its own folder whose name
// looks like a staging file of the database at the link; then those files look
// like one too.
//
// If instead the name of the link begins with that of the target ("club.db.sicher"
// leads to "club.db"), every file named after the link begins so, and path is one
// of the link.
func belongsToTarget(path, link, target string) bool {
	if strings.HasPrefix(filepath.Base(link), filepath.Base(target)) {
		return false
	}
	rest, ok := strings.CutPrefix(filepath.Base(path), filepath.Base(target))
	return ok && (rest == "" || rest[0] == '-' || rest[0] == '.') &&
		dbpkg.SameFile(filepath.Dir(path), filepath.Dir(target))
}

// isDatabaseFile reports whether path is the database that dbPath leads to, or
// one of its journal files. A link may lead to a file whose name looks like a
// copy of the database at the link; it is never cleaned up.
func isDatabaseFile(path, dbPath string) bool {
	for _, suffix := range dbFileSuffixes[1:] {
		if main, ok := strings.CutSuffix(path, suffix); ok {
			path = main
			break
		}
	}
	return dbpkg.SameFile(path, dbPath)
}

// nameExists is like fileExists, but a link that leads nowhere exists too.
func nameExists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
