package handlers

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Copies made before a join, a recovery or undoing a half-created club
// (issue #603). Earlier versions named them with seconds in local time, always
// with the extension .db, and told nobody of a deadline.

func clubCopyName(label string, created time.Time) string {
	return "club-" + label + "-" + created.UTC().Format("20060102-150405.000") + ".db"
}

func oldClubCopyName(label string, created time.Time) string {
	return "club-" + label + "-" + created.Format("20060102-150405") + ".db"
}

var clubCopyLabels = []string{"vor-beitritt", "vor-neuanlegen"}

// setRecoveryPending makes the database look like one whose recovery with the
// recovery kit was interrupted (club.RecoveryPending), or ends that.
func setRecoveryPending(t *testing.T, conn *sql.DB, pending bool) {
	t.Helper()
	stmt := `DELETE FROM sync_club`
	if pending {
		stmt = `INSERT INTO sync_club (id, club_id, name, root_sign_pub, root_age_recipient, genesis, genesis_sig, status)
			VALUES (1, 'c', 'TSV', '', '', x'', x'', 'member')`
	}
	if _, err := conn.Exec(stmt); err != nil {
		t.Fatal(err)
	}
}

func blockSyncState(t *testing.T) {
	t.Helper()
	syncBlocked = func(context.Context, *sql.DB) (string, error) { return "blocked", nil }
	t.Cleanup(func() { syncBlocked = defaultSyncBlocked })
}

var defaultSyncBlocked = syncBlocked

// The first start with this version deletes nothing, however old a copy is: it
// gets a new name, and its 30 days run from then on.
func TestOldClubCopiesGetTheirDeadlineFirst(t *testing.T) {
	for _, base := range []string{"club.db", "club.sqlite", "club"} {
		t.Run(base, func(t *testing.T) {
			dir := t.TempDir()
			dbPath := filepath.Join(dir, base)
			conn, err := dbpkg.Open(context.Background(), dbPath)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			ext := filepath.Ext(base)
			renamed := func(label string, i int) string {
				return "club-" + label + "-" + expiryNow.Add(time.Duration(i)*time.Millisecond).Format("20060102-150405.000") + ext
			}
			files, want := map[string]string{}, map[string]string{}
			for _, label := range clubCopyLabels {
				// Local time may be ahead of UTC.
				for i, created := range []time.Time{daysAgo(400), daysAgo(1), expiryNow.Add(14 * time.Hour)} {
					content := label + created.String()
					files[oldClubCopyName(label, created)] = content
					want[renamed(label, i)] = content
				}
			}
			files[oldClubCopyName("vor-beitritt", daysAgo(400))+"-wal"] = "wal"
			want[renamed("vor-beitritt", 0)+"-wal"] = "wal"
			writeCopies(t, dir, files)
			check := func(want map[string]string) {
				t.Helper()
				entries, err := os.ReadDir(dir)
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range entries {
					if _, ok := want[e.Name()]; !ok && !slices.Contains([]string{base, base + "-wal", base + "-shm"}, e.Name()) {
						t.Errorf("unexpected file %s", e.Name())
					}
				}
				for name, content := range want {
					if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != content {
						t.Errorf("%s holds %q (%v), want %q", name, got, err, content)
					}
				}
			}

			RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
			check(want)
			RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow.Add(preRestoreRetention-time.Second))
			check(want)
			RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow.Add(preRestoreRetention+time.Second))
			check(nil)
		})
	}
}

// A copy that cannot be renamed stays, also much later.
func TestOldClubCopyThatCannotBeRenamedStays(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	old := oldClubCopyName("vor-beitritt", daysAgo(400))
	writeCopies(t, dir, map[string]string{old: "data", old + "-wal": "wal"})
	renameFile = func(from, to string) error { return os.ErrPermission }
	defer func() { renameFile = os.Rename }()

	for _, now := range []time.Time{expiryNow, expiryNow.Add(3 * preRestoreRetention)} {
		RemoveExpiredCopies(context.Background(), conn, dbPath, now)
		assertCopies(t, dir, map[string]string{old: "data", old + "-wal": "wal"})
	}

	renameFile = os.Rename
	renamed := clubCopyName("vor-beitritt", expiryNow)
	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
	assertCopies(t, dir, map[string]string{renamed: "data", renamed + "-wal": "wal"})
}

// A start was cut off while it gave an old copy its deadline. However long ago
// that was, the 30 days run from the start that finishes it.
func TestOldClubCopyRenamedHalfway(t *testing.T) {
	for _, label := range clubCopyLabels {
		old, begun := oldClubCopyName(label, daysAgo(400)), clubCopyName(label, daysAgo(40))
		note := old + ".restamp-" + daysAgo(40).Format("20060102-150405.000")
		for state, files := range map[string]map[string]string{
			"nothing renamed": {old: "data", old + "-wal": "wal", note: ""},
			"journal renamed": {old: "data", begun + "-wal": "wal", note: ""},
			"all renamed":     {begun: "data", begun + "-wal": "wal", note: ""},
		} {
			t.Run(label+" "+state, func(t *testing.T) {
				dir, dbPath, conn := expiryEnv(t)
				writeCopies(t, dir, files)
				renamed := clubCopyName(label, expiryNow)
				want := map[string]string{renamed: "data", renamed + "-wal": "wal"}

				RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
				assertCopies(t, dir, want)
				RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow.Add(preRestoreRetention-time.Second))
				assertCopies(t, dir, want)
				RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow.Add(preRestoreRetention))
				assertCopies(t, dir, nil)
			})
		}
	}
}

// If such a copy cannot be renamed, its note stays. Without it, the copy would be
// one that is long due.
func TestOldClubCopyRenamedHalfwayStaysIfRenamingFails(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	old, begun := oldClubCopyName("vor-beitritt", daysAgo(400)), clubCopyName("vor-beitritt", daysAgo(40))
	files := map[string]string{
		begun: "data", begun + "-wal": "wal",
		old + ".restamp-" + daysAgo(40).Format("20060102-150405.000"): "",
	}
	writeCopies(t, dir, files)
	defer func() { renameFile = os.Rename }()
	for _, stuck := range []string{begun, begun + "-wal"} {
		renameFile = func(from, to string) error {
			if filepath.Base(from) == stuck {
				return os.ErrPermission
			}
			return os.Rename(from, to)
		}
		for range 2 {
			RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
			assertCopies(t, dir, files)
		}
	}
}

// While a recovery is open, such a copy gets no deadline at all.
func TestOldClubCopyRenamedHalfwayWhileRecoveryIsOpen(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	setRecoveryPending(t, conn, true)
	old, begun := oldClubCopyName("vor-beitritt", daysAgo(400)), clubCopyName("vor-beitritt", daysAgo(40))
	writeCopies(t, dir, map[string]string{
		old: "data", begun + "-wal": "wal",
		old + ".restamp-" + daysAgo(40).Format("20060102-150405.000"): "",
	})

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	assertCopies(t, dir, map[string]string{old: "data", old + "-wal": "wal"})
}

// If the clock was far behind when the copy was made, no time stamp tells its age.
// The first start with a right clock must not delete it.
func TestClubCopyMadeWithSlowClock(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []dbpkg.ClubCopyKind{dbpkg.JoinCopy, dbpkg.CreateCopy} {
		for _, slow := range []time.Time{time.Unix(0, 0), time.Date(2020, 1, 1, 12, 0, 0, 0, time.UTC), dbpkg.EarliestRightClock.Add(-time.Millisecond)} {
			t.Run(string(kind)+slow.UTC().Format(time.DateOnly), func(t *testing.T) {
				dir, dbPath, conn := expiryEnv(t)
				if _, err := dbpkg.NewClubCopy(ctx, conn, kind, true, slow); err != nil {
					t.Fatal(err)
				}
				copies := func() int {
					t.Helper()
					names, err := filepath.Glob(filepath.Join(dir, "club"+string(kind)+"*"))
					if err != nil {
						t.Fatal(err)
					}
					return len(names)
				}
				right := dbpkg.EarliestRightClock.Add(100 * 24 * time.Hour)
				for _, now := range []time.Time{slow, right, right.Add(preRestoreRetention - time.Second)} {
					RemoveExpiredCopies(ctx, conn, dbPath, now)
					if got := copies(); got != 1 {
						t.Fatalf("%d copies left on %s", got, now)
					}
				}
				RemoveExpiredCopies(ctx, conn, dbPath, right.Add(preRestoreRetention))
				if got := copies(); got != 0 {
					t.Errorf("%d copies left for good", got)
				}
			})
		}
	}
}

// With a blocked sync, no open database or a slow clock nothing gets a name with
// a deadline, and nothing is deleted.
func TestOldClubCopiesWait(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	files := map[string]string{}
	for _, label := range clubCopyLabels {
		files[oldClubCopyName(label, daysAgo(400))] = "old"
		files[clubCopyName(label, daysAgo(31))] = "due"
	}
	writeCopies(t, dir, files)

	RemoveExpiredCopies(context.Background(), nil, dbPath, expiryNow)
	assertCopies(t, dir, files)

	RemoveExpiredCopies(context.Background(), conn, dbPath, dbpkg.EarliestRightClock.Add(-time.Second))
	assertCopies(t, dir, files)

	blockSyncState(t)
	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
	assertCopies(t, dir, files)
}

// While a recovery is open, its copy may be all there is of the former data: no
// copy expires, and once the recovery ended all of them stay 30 more days.
func TestClubCopiesStayWhileRecoveryIsOpen(t *testing.T) {
	ctx := context.Background()
	dir, dbPath, conn := expiryEnv(t)
	setRecoveryPending(t, conn, true)
	writeCopies(t, dir, map[string]string{
		clubCopyName("vor-beitritt", daysAgo(31)):     "due",
		clubCopyName("vor-beitritt", daysAgo(1)):      "fresh",
		oldClubCopyName("vor-beitritt", daysAgo(400)): "waiting",
	})
	contents := func() int {
		t.Helper()
		names, err := filepath.Glob(filepath.Join(dir, "club-vor-beitritt-*"))
		if err != nil {
			t.Fatal(err)
		}
		return len(names)
	}

	now := expiryNow
	for range 4 {
		RemoveExpiredCopies(ctx, conn, dbPath, now)
		if got := contents(); got != 3 {
			t.Fatalf("%d copies left on %s", got, now)
		}
		now = now.Add(20 * 24 * time.Hour)
	}

	setRecoveryPending(t, conn, false)
	RemoveExpiredCopies(ctx, conn, dbPath, now)
	RemoveExpiredCopies(ctx, conn, dbPath, now.Add(preRestoreRetention-time.Second))
	if got := contents(); got != 3 {
		t.Fatalf("%d copies left after the recovery", got)
	}
	RemoveExpiredCopies(ctx, conn, dbPath, now.Add(preRestoreRetention+time.Second))
	if got := contents(); got != 0 {
		t.Errorf("%d copies left for good", got)
	}
}

// If it cannot be read whether a recovery is open, these copies stay as they
// are; other ones expire.
func TestClubCopiesStayIfRecoveryIsUnknown(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	files := map[string]string{clubCopyName("vor-beitritt", daysAgo(31)): "due", oldClubCopyName("vor-beitritt", daysAgo(31)): "old"}
	writeCopies(t, dir, files)
	createFiles(t, dir, copyName(dbPath, daysAgo(31)))
	if _, err := conn.Exec(`ALTER TABLE sync_streams RENAME TO gone`); err != nil {
		t.Fatal(err)
	}

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	assertCopies(t, dir, files)
}

// Copies of earlier versions could be read by everybody on the computer. This
// ends also while they wait. Windows has no such file modes.
func TestOldClubCopiesBecomePrivate(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	blockSyncState(t)
	old, due := oldClubCopyName("vor-beitritt", daysAgo(3)), clubCopyName("vor-neuanlegen", daysAgo(3))
	want := map[string]os.FileMode{old: 0o600, old + "-wal": 0o600, due: 0o600, "club.db.bak": 0o644}
	for name := range want {
		createFiles(t, dir, name)
		if err := os.Chmod(filepath.Join(dir, name), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	for name, mode := range want {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != mode) {
			t.Errorf("%s: %v, %v", name, info, err)
		}
	}
}

// Someone may work with such a copy as the database. Then it is none.
func TestOpenedClubCopyIsNoCopy(t *testing.T) {
	dir := t.TempDir()
	name := oldClubCopyName("vor-beitritt", daysAgo(400))
	conn, err := dbpkg.Open(context.Background(), filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	RemoveExpiredCopies(context.Background(), conn, filepath.Join(dir, name), expiryNow)
	assertExist(t, dir, name)

	link := filepath.Join(dir, "club.db")
	if err := os.Symlink(filepath.Join(dir, name), link); err != nil {
		t.Logf("no symbolic links here: %v", err)
		return
	}
	RemoveExpiredCopies(context.Background(), conn, link, expiryNow)
	assertExist(t, dir, name)
}
