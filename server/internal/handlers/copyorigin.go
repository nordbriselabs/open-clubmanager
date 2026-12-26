package handlers

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// A copy without a deadline (undatedKinds) always ends in ".db", whatever the
// ending of its database. So the copies of "club.db" and "club.sqlite" have the
// same names, and only the other files in the folder tell whether there can be a
// second database they are from.

// otherDatabase returns the name of a file next to dbPath that shows that there
// is, or was, another database whose copies without a deadline have the same names
// as those of the one at dbPath. It returns "" if there is none. In doubt, a file
// counts: a copy that wrongly stays does less harm than one wrongly deleted.
func otherDatabase(dbPath string) (string, error) {
	dir := filepath.Dir(dbPath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	own := filepath.Base(dbPath)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		base := databaseNameOf(e.Name())
		// Not case-sensitive, as the file system may not be either.
		if base == own || !strings.EqualFold(stem(base), stem(own)) {
			continue
		}
		// The same database under another name, for example through a link.
		if dbpkg.SameFile(filepath.Join(dir, base), dbPath) {
			continue
		}
		if base == e.Name() && isOtherContent(dir, e) {
			continue
		}
		return e.Name(), nil
	}
	return "", nil
}

// stem returns the name of a file without its extension.
func stem(name string) string { return strings.TrimSuffix(name, filepath.Ext(name)) }

// databaseNameOf returns the name of the database that the file name belongs to: a
// journal file, the files a restore moved aside, or a copy whose name tells it.
// It returns any other name as it is.
func databaseNameOf(name string) string {
	for _, suffix := range dbFileSuffixes[1:] {
		if main, ok := strings.CutSuffix(name, suffix); ok {
			name = main
			break
		}
	}
	if main, ok := strings.CutSuffix(name, asideSuffix); ok {
		return main
	}
	// A copy that was not finished when the app stopped.
	backup := strings.TrimSuffix(name, dbpkg.TempBackupSuffix)
	if head, _, ok := strings.Cut(backup, dbpkg.PreMigrationInfix); ok {
		// Without an ending, the milliseconds in the name look like one.
		if dbpkg.IsPreMigrationBackup(head, backup) {
			return head
		}
		return head + filepath.Ext(backup)
	}
	for _, kind := range expiringKinds {
		name := name
		// Only these are written under a temporary name (db.writeBackup). For the
		// others, ".tmp" can only be the ending of their database.
		if kind == &preUUIDKind || kind == &restoreDiscardedKind {
			name = backup
		}
		i := strings.LastIndex(name, kind.infix)
		if i < 0 {
			continue
		}
		bases := []string{name[:i]}
		if !kind.fullName {
			bases = append(bases, name[:i]+filepath.Ext(name))
		}
		for _, base := range bases {
			if _, ok := kind.created(base, name); ok {
				return base
			}
		}
	}
	return name
}

// databaseEndings are the endings of files that count as a database whatever they
// hold: if one is damaged, the copies can be all that is left of its data.
var databaseEndings = []string{"", ".db", ".db3", ".sqlite", ".sqlite3"}

// isOtherContent reports whether the file is certainly no database, for example a
// table exported as "club.xlsx". An empty one can be a database that was cut off.
func isOtherContent(dir string, e os.DirEntry) bool {
	if slices.Contains(databaseEndings, strings.ToLower(filepath.Ext(e.Name()))) {
		return false
	}
	info, err := e.Info()
	return err == nil && info.Mode().IsRegular() && info.Size() > 0 && dbpkg.IsOtherContent(filepath.Join(dir, e.Name()))
}
