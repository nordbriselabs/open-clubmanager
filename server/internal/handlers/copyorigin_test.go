package handlers

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Copies without a deadline always end in ".db", so next to a second database
// "club.<other ending>" their name does not tell whose they are (issue #603).

const sqliteHead = "SQLite format 3\x00 and more"

func openAt(t *testing.T, path string) *sql.DB {
	t.Helper()
	conn, err := dbpkg.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// mustHold checks that these files are there, unchanged. Others may be too.
func mustHold(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	for name, content := range want {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != content {
			t.Errorf("%s holds %q (%v), want %q", name, got, err, content)
		}
	}
}

// Whichever of two databases starts, however often and late: a copy that can be
// one of the other stays as it is.
func TestCopiesOfTwoDatabasesStay(t *testing.T) {
	ctx := context.Background()
	for _, bases := range [][2]string{{"club.db", "club.sqlite"}, {"club.db", "club"}, {"club.sqlite", "club.sqlite3"}} {
		t.Run(bases[0]+" and "+bases[1], func(t *testing.T) {
			dir := t.TempDir()
			copies := map[string]string{}
			for _, label := range clubCopyLabels {
				copies[oldClubCopyName(label, daysAgo(400))] = label
				copies[oldClubCopyName(label, daysAgo(400))+"-wal"] = label + "-wal"
			}
			writeCopies(t, dir, copies)
			conns := map[string]*sql.DB{}
			for _, base := range bases {
				conns[base] = openAt(t, filepath.Join(dir, base))
			}
			for i := range 3 {
				for _, base := range bases {
					RemoveExpiredCopies(ctx, conns[base], filepath.Join(dir, base), expiryNow.Add(time.Duration(i)*2*preRestoreRetention))
				}
			}
			mustHold(t, dir, copies)
		})
	}
}

// The name of a copy with a deadline tells whose it is.
func TestCopiesWithDeadlineExpireNextToAnotherDatabase(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	openAt(t, filepath.Join(dir, "club.sqlite"))
	mine := []string{clubCopyName("vor-beitritt", daysAgo(31)), clubCopyName("vor-neuanlegen", daysAgo(31))}
	other := "club-vor-beitritt-" + daysAgo(31).Format(copyStampLayout) + ".sqlite"
	createFiles(t, dir, append(mine, other)...)

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	assertGone(t, dir, mine...)
	assertExist(t, dir, other)
}

// What tells that there is, or was, another database whose copies have the same
// name, and what does not.
func TestTracesOfAnotherDatabase(t *testing.T) {
	stamp := daysAgo(3).Format(copyStampLayout)
	legacyStamp := daysAgo(3).Format(dbpkg.LegacyBackupStampLayout)
	for name, c := range map[string]struct {
		content string
		stays   bool
	}{
		"club.sqlite":                      {sqliteHead, true},
		"club":                             {sqliteHead, true},
		"club.empty":                       {"", true},
		"club.sqlite-wal":                  {"x", true},
		"club.sqlite.restore-old":          {sqliteHead, true},
		"club.sqlite.restore-old-wal":      {"x", true},
		"club.sqlite.restore-old-" + stamp: {"x", true},
		"club.sqlite.restore-failed-" + stamp + "-wal":               {"x", true},
		"club.pre-restore-" + stamp + ".sqlite":                      {"x", true},
		"club-vor-beitritt-" + stamp + ".sqlite":                     {"x", true},
		"club.pre-migration-v00017-" + stamp + ".sqlite":             {"x", true},
		"club.pre-migration-v00017-" + stamp + ".sqlite.tmp-journal": {"x", true},
		"club.pre-migration-v00017-" + stamp + "-2":                  {"x", true},
		"club.pre-migration-v00017-" + stamp + ".db.tmp":             {"x", false},
		"club.pre-migration-v00017-" + stamp + "-2.db.tmp-wal":       {"x", false},
		"club.pre-uuid-" + legacyStamp + ".sqlite.tmp":               {"x", true},
		"club.pre-uuid-" + legacyStamp + ".sqlite.tmp-journal":       {"x", true},
		"club.pre-uuid-" + legacyStamp + ".tmp":                      {"x", true},
		"club.pre-uuid-" + legacyStamp + ".db.tmp":                   {"x", false},
		"club.sqlite.discarded-restore-" + stamp + ".tmp":            {"x", true},
		"club.sqlite.discarded-restore-" + stamp + ".tmp-wal":        {"x", true},
		"club.db.discarded-restore-" + stamp + ".tmp":                {"x", false},
		// Copies of these kinds are never written under a temporary name, so the
		// ending is that of their database.
		"club.pre-restore-" + stamp + ".tmp":         {"x", true},
		"club-vor-beitritt-" + stamp + ".tmp":        {"x", true},
		"club.db3":                                   {"damaged database", true},
		"club.SQLITE3":                               {"damaged database", true},
		"club.csv":                                   {"no database", false},
		"club.xlsx":                                  {"no database", false},
		"other.sqlite":                               {sqliteHead, false},
		"clubs.sqlite":                               {sqliteHead, false},
		"club.db.bak":                                {sqliteHead, false},
		"club.db.restore-old-" + stamp:               {"x", false},
		"club.db.discarded-restore-" + stamp:         {"x", false},
		"club.pre-restore-" + stamp + ".db":          {"x", false},
		"club.pre-migration-v00017-" + stamp + ".db": {"x", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir, dbPath, conn := expiryEnv(t)
			old := oldClubCopyName("vor-beitritt", daysAgo(400))
			writeCopies(t, dir, map[string]string{name: c.content, old: "data"})

			RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

			want := clubCopyName("vor-beitritt", expiryNow)
			if c.stays {
				want = old
			}
			mustHold(t, dir, map[string]string{want: "data", name: c.content})
		})
	}
}

// A second database whose file is damaged is still one: the copies can be the only
// readable version of its data, so no start may delete them.
func TestCopiesStayNextToDamagedDatabase(t *testing.T) {
	for _, name := range []string{"club.sqlite", "club.sqlite3", "club"} {
		t.Run(name, func(t *testing.T) {
			dir, dbPath, conn := expiryEnv(t)
			files := map[string]string{name: "\x00\x00 damaged database"}
			for _, label := range clubCopyLabels {
				files[oldClubCopyName(label, daysAgo(400))] = label
			}
			writeCopies(t, dir, files)

			for i := range 3 {
				RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow.Add(time.Duration(i)*2*preRestoreRetention))
			}

			mustHold(t, dir, files)
		})
	}
}

// The backups of a database without an ending are its own, not those of one named
// after their milliseconds: its copies get their deadline next to them.
func TestOwnBackupsOfDatabaseWithoutEnding(t *testing.T) {
	stamp := daysAgo(3).Format(copyStampLayout)
	legacyStamp := daysAgo(3).Format(dbpkg.LegacyBackupStampLayout)
	for _, backup := range []string{
		"club.pre-migration-v00017-" + stamp,
		"club.pre-migration-v00017-" + stamp + "-2",
		"club.pre-migration-v00017-" + stamp + ".tmp",
		"club.pre-migration-v00017-" + stamp + ".tmp-journal",
		"club.pre-migration-v00017-" + daysAgo(3).Format(dbpkg.UndatedCopyStampLayout),
		"club.pre-restore-" + stamp,
		"club.pre-uuid-" + legacyStamp,
		"club.pre-uuid-" + legacyStamp + ".tmp",
		"club.pre-uuid-" + legacyStamp + ".tmp-journal",
		"club.discarded-restore-" + stamp + ".tmp",
	} {
		t.Run(backup, func(t *testing.T) {
			dir := t.TempDir()
			dbPath := filepath.Join(dir, "club")
			conn := openAt(t, dbPath)
			writeCopies(t, dir, map[string]string{backup: "x", oldClubCopyName("vor-beitritt", daysAgo(400)): "data"})

			RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

			mustHold(t, dir, map[string]string{backup: "x", "club-vor-beitritt-" + expiryNow.Format(copyStampLayout): "data"})
			assertGone(t, dir, oldClubCopyName("vor-beitritt", daysAgo(400)))
		})
	}
}

// Once the other database is gone, the 30 days begin, and not before.
func TestCopyGetsDeadlineOnceItsOriginIsClear(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	old := oldClubCopyName("vor-beitritt", daysAgo(400))
	writeCopies(t, dir, map[string]string{old: "data", "club.sqlite": sqliteHead})
	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
	mustHold(t, dir, map[string]string{old: "data"})

	if err := os.Remove(filepath.Join(dir, "club.sqlite")); err != nil {
		t.Fatal(err)
	}
	later := expiryNow.Add(3 * preRestoreRetention)
	RemoveExpiredCopies(context.Background(), conn, dbPath, later)
	assertCopies(t, dir, map[string]string{clubCopyName("vor-beitritt", later): "data"})
}

// A renaming that was cut off, by whichever database, is left alone, with its
// note: without it, the other database would not find the files that belong
// together.
func TestCopyOfUncertainOriginRenamedHalfwayStays(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	old := oldClubCopyName("vor-beitritt", daysAgo(400))
	begun := daysAgo(40).Format(copyStampLayout)
	files := map[string]string{"club.sqlite": sqliteHead, old: "data", old + ".restamp-" + begun: ""}
	for _, ext := range []string{".db", ".sqlite"} {
		files["club-vor-beitritt-"+begun+ext+"-wal"] = "wal" + ext
	}
	writeCopies(t, dir, files)

	for range 2 {
		RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
		mustHold(t, dir, files)
	}
}

// A link next to the database leads to the same one, not to another.
func TestLinkIsNoOtherDatabase(t *testing.T) {
	dir := t.TempDir()
	target, link := filepath.Join(dir, "club.sqlite"), filepath.Join(dir, "club.db")
	conn := openAt(t, target)
	symlink(t, "club.sqlite", link)
	old := oldClubCopyName("vor-beitritt", daysAgo(400))
	writeCopies(t, dir, map[string]string{old: "data"})

	RemoveExpiredCopies(context.Background(), conn, link, expiryNow)

	mustHold(t, dir, map[string]string{"club-vor-beitritt-" + expiryNow.Format(copyStampLayout) + ".sqlite": "data"})
	assertGone(t, dir, old)
}

// A link that does lead to another one counts, also if that is out of reach.
func TestLinkToAnotherDatabaseKeepsCopies(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	symlink(t, filepath.Join("missing", "x.db"), filepath.Join(dir, "club.sqlite"))
	old := map[string]string{oldClubCopyName("vor-beitritt", daysAgo(400)): "data"}
	writeCopies(t, dir, old)

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	mustHold(t, dir, old)
}
