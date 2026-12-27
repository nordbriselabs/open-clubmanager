package handlers

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

// Tests of what a database switch does to the sync state (#582), on databases
// whose state is written directly.

const (
	unreadScopes = `SELECT COUNT(*) FROM sync_scopes WHERE unread = 1`
	readScopes   = `SELECT COUNT(*) FROM sync_scopes WHERE unread = 0`
	financeSeq   = `SELECT COALESCE(MAX(seq), 0) FROM sync_streams WHERE scope = 'finance'`
	keptMarks    = `SELECT COUNT(*) FROM sync_restore_marks`
	lateClock    = "ffff00000000-0000"
)

// changeDB lets change write to the database file at path, which is not in use.
func changeDB(t *testing.T, path string, change func(*sql.DB)) {
	t.Helper()
	conn, err := dbpkg.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	change(conn)
}

func (e *restoreEnv) switchTo(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	e.api.switchDatabase(rec, httptest.NewRequest(http.MethodPost, "/api/v2/settings/set-db-path", nil), path, false)
	return rec
}

func (e *restoreEnv) mustSwitch(t *testing.T, path string) *sql.DB {
	t.Helper()
	if rec := e.switchTo(t, path); rec.Code != http.StatusOK {
		t.Fatalf("switch to %s: %d %s", filepath.Base(path), rec.Code, rec.Body)
	}
	if got := savedConfig(t, e.api.cfgFilePath).DatabasePath; got != path || e.api.databasePath() != path {
		t.Fatalf("path %q, saved %q, want %q", e.api.databasePath(), got, path)
	}
	return e.active(t)
}

// place writes data as a database file next to the current one.
func (e *restoreEnv) place(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(filepath.Dir(e.dbPath), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func assertState(t *testing.T, conn *sql.DB, blocked string, seq int, unread bool) {
	t.Helper()
	got, err := club.SyncBlocked(context.Background(), conn)
	if err != nil {
		t.Fatal(err)
	}
	if got != blocked {
		t.Errorf("sync blocked %q, want %q", got, blocked)
	}
	if n := countIn(t, conn, financeSeq); n != seq {
		t.Errorf("own seq %d, want %d", n, seq)
	}
	want := 0
	if unread {
		want = len(dbpkg.Scopes)
	}
	if n := countIn(t, conn, unreadScopes); n != want {
		t.Errorf("%d scopes unread, want %d", n, want)
	}
}

// switchEnv is an app whose current database holds a club that went on after
// the copy at older was made: it wrote its fourth segment, which waits for
// upload, took over the second ACL version, got a key, had its first invite
// used, and its clock is ahead. Its second invite is still open.
type switchEnv struct {
	*restoreEnv
	older string
	id    string // of the device
}

func newSwitchEnv(t *testing.T) *switchEnv {
	t.Helper()
	e := &switchEnv{restoreEnv: newRestoreEnv(t)}
	conn := e.api.conn
	c := createClub(t, conn, "TSV")
	e.id = c.Device().ID
	setOwnSeq(t, conn, e.id, 3)
	if _, err := c.CreateInvite(context.Background(), acl.RoleCoach, "", 0); err != nil {
		t.Fatal(err)
	}
	execAll(t, conn, `UPDATE sync_scopes SET unread = 0`)
	e.older = e.place(t, "older.db", snapshotOf(t, conn))

	setOwnSeq(t, conn, e.id, 4)
	execAll(t, conn,
		`INSERT INTO sync_uploads (path, data) VALUES ('waiting', x'04')`,
		`INSERT INTO sync_acl (version, hash, body, sig) VALUES (2, 'sha256:acl2', x'00', x'00')`,
		`UPDATE sync_club SET acl_version = 2, acl_hash = 'sha256:acl2'`,
		`INSERT INTO sync_keys (scope, epoch, wrapped) VALUES ('finance', 7, x'07')`,
		`UPDATE sync_invites SET used_at = '2026-12-01T00:00:00Z', used_by = 'x'`,
		`UPDATE sync_device SET hlc = '`+lateClock+`'`)
	if _, err := c.CreateInvite(context.Background(), acl.RoleCoach, "", 0); err != nil {
		t.Fatal(err)
	}
	return e
}

// assertCarried checks that conn has every mark of the current database of a
// new switchEnv.
func assertCarried(t *testing.T, conn *sql.DB) {
	t.Helper()
	assertState(t, conn, "", 4, true)
	for _, c := range []struct{ what, query string }{
		{"waiting upload", `SELECT COUNT(*) FROM sync_uploads WHERE path = 'waiting' AND data = x'04'`},
		{"ACL version 2", `SELECT COUNT(*) FROM sync_club c JOIN sync_acl a ON a.version = c.acl_version WHERE c.acl_version = 2 AND c.acl_hash = a.hash`},
		{"key", `SELECT COUNT(*) FROM sync_keys WHERE scope = 'finance' AND epoch = 7`},
		{"used invite", `SELECT COUNT(*) FROM sync_invites WHERE used_at IS NOT NULL`},
		{"clock", `SELECT COUNT(*) FROM sync_device WHERE hlc >= '` + lateClock + `'`},
	} {
		if n := countIn(t, conn, c.query); n != 1 {
			t.Errorf("%s: %d, want 1", c.what, n)
		}
	}
	if n := countIn(t, conn, `SELECT COUNT(*) FROM sync_invites WHERE used_at IS NULL AND withdrawn = 0`); n != 0 {
		t.Errorf("%d invites still open", n)
	}
}

// syncTables returns the content of every sync table of the database.
func syncTables(t *testing.T, conn *sql.DB) map[string][]string {
	t.Helper()
	query := func(q string) []string {
		rows, err := conn.Query(q)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	all := map[string][]string{}
	for _, table := range query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name LIKE 'sync%'`) {
		columns := query(`SELECT 'quote("' || name || '")' FROM pragma_table_info('` + table + `')`)
		all[table] = query(`SELECT ` + strings.Join(columns, ` || ',' || `) + ` FROM "` + table + `" ORDER BY 1`)
	}
	if len(all) < 10 {
		t.Fatalf("only %d sync tables found", len(all))
	}
	return all
}

func syncTablesOf(t *testing.T, path string) (all map[string][]string) {
	t.Helper()
	changeDB(t, path, func(conn *sql.DB) { all = syncTables(t, conn) })
	return all
}

// A copy of the same club gets every mark of the current database, which stays
// as it is. The same holds when switching back, and the higher value wins.
func TestSwitchCarriesSyncStateOver(t *testing.T) {
	e := newSwitchEnv(t)
	before := syncTables(t, e.api.conn)

	conn := e.mustSwitch(t, e.older)
	assertCarried(t, conn)
	if after := syncTablesOf(t, e.dbPath); !reflect.DeepEqual(after, before) {
		t.Error("the sync state of the database left behind changed")
	}

	setOwnSeq(t, conn, e.id, 9)
	execAll(t, conn, `UPDATE sync_scopes SET unread = 0`)
	assertState(t, e.mustSwitch(t, e.dbPath), "", 9, true)
}

// If a step fails, the current database stays in use over the same connection,
// its path stays saved, and the sync state of the chosen one is as before.
func TestSwitchFailureChangesNothing(t *testing.T) {
	broken := errors.New("broken")
	noUnread := `CREATE TRIGGER unread_fails BEFORE UPDATE OF unread ON sync_scopes BEGIN SELECT RAISE(ABORT, 'broken'); END`
	for _, tt := range []struct {
		name    string
		prepare func(t *testing.T, e *switchEnv)
	}{
		{"read the current sync state", func(t *testing.T, _ *switchEnv) {
			old := readSwitchedSyncState
			readSwitchedSyncState = func(context.Context, club.TxBeginner) (*club.PreviousSyncState, error) { return nil, broken }
			t.Cleanup(func() { readSwitchedSyncState = old })
		}},
		{"carry over", func(t *testing.T, _ *switchEnv) {
			old := carryOverSwitched
			carryOverSwitched = func(context.Context, *sql.DB, *club.PreviousSyncState) (string, error) { return "", broken }
			t.Cleanup(func() { carryOverSwitched = old })
		}},
		{"mark as unread", func(t *testing.T, e *switchEnv) {
			changeDB(t, e.older, func(conn *sql.DB) { execAll(t, conn, noUnread) })
		}},
		{"mark another club as unread", func(t *testing.T, e *switchEnv) {
			changeDB(t, e.older, func(conn *sql.DB) { execAll(t, conn, `UPDATE sync_club SET club_id = 'other'`, noUnread) })
		}},
		{"carry over at its last step", func(t *testing.T, e *switchEnv) {
			changeDB(t, e.older, func(conn *sql.DB) {
				execAll(t, conn, `CREATE TRIGGER block_fails BEFORE UPDATE OF restore_blocked ON sync_club BEGIN SELECT RAISE(ABORT, 'broken'); END`)
			})
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newSwitchEnv(t)
			tt.prepare(t, e)
			chosen, current, conn := syncTablesOf(t, e.older), syncTables(t, e.api.conn), e.api.conn
			rec := e.switchTo(t, e.older)
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("switch: %d %s, want 500", rec.Code, rec.Body)
			}
			e.assertStayed(t, conn)
			if !reflect.DeepEqual(syncTables(t, conn), current) {
				t.Error("the sync state of the current database changed")
			}
			if !reflect.DeepEqual(syncTablesOf(t, e.older), chosen) {
				t.Error("the sync state of the chosen database changed")
			}
		})
	}

	// A path that cannot be opened, and one that cannot be saved. The copy is
	// complete then, so it could even be used.
	t.Run("open", func(t *testing.T) {
		e := newSwitchEnv(t)
		conn := e.api.conn
		if rec := e.switchTo(t, e.place(t, "notes.db", []byte(strings.Repeat("no database ", 100)))); rec.Code != http.StatusInternalServerError {
			t.Fatalf("switch: %d %s, want 500", rec.Code, rec.Body)
		}
		e.assertStayed(t, conn)
	})
	t.Run("save the path", func(t *testing.T) {
		e := newSwitchEnv(t)
		conn, cfg := e.api.conn, e.api.cfgFilePath
		blocker := e.place(t, "file", nil)
		e.api.cfgFilePath = filepath.Join(blocker, "config.json")
		if rec := e.switchTo(t, e.older); rec.Code != http.StatusInternalServerError {
			t.Fatalf("switch: %d %s, want 500", rec.Code, rec.Body)
		}
		e.api.cfgFilePath = cfg
		e.assertStayed(t, conn)
		assertCarried(t, e.mustSwitch(t, e.older))
	})
}

// assertStayed checks that a failed switch left conn in use, writable, and the
// configured path as it was.
func (e *switchEnv) assertStayed(t *testing.T, conn *sql.DB) {
	t.Helper()
	if e.active(t) != conn {
		t.Error("another connection is in use")
	}
	insertMarker(t, conn, "after@example.org")
	if got := e.api.databasePath(); got != e.dbPath {
		t.Errorf("path %q, want %q", got, e.dbPath)
	}
	if _, err := os.Stat(e.api.cfgFilePath); !os.IsNotExist(err) {
		t.Errorf("config.json was written: %v", err)
	}
	assertCollabFree(t, e.api)
}

// Wherever the app crashes during a switch, the next start uses the previous
// database, or the chosen one with everything carried over.
func TestCrashDuringSwitch(t *testing.T) {
	e := newSwitchEnv(t)
	type image struct{ step, chosen, previous, configured string }
	var images []image
	copyFiles := func(path string) string {
		dir := t.TempDir()
		for _, suffix := range []string{"", "-wal"} {
			data, err := os.ReadFile(path + suffix)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "club.db"+suffix), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return filepath.Join(dir, "club.db")
	}
	old := switchStep
	switchStep = func(step string) {
		configured := e.dbPath
		if _, err := os.Stat(e.api.cfgFilePath); err == nil {
			configured = savedConfig(t, e.api.cfgFilePath).DatabasePath
		}
		images = append(images, image{step, copyFiles(e.older), copyFiles(e.dbPath), configured})
	}
	t.Cleanup(func() { switchStep = old })
	e.mustSwitch(t, e.older)

	var steps []string
	for _, img := range images {
		steps = append(steps, img.step)
		t.Run(img.step, func(t *testing.T) {
			changeDB(t, img.previous, func(conn *sql.DB) { assertState(t, conn, "", 4, false) })
			if saved := img.configured == e.older; saved != (img.step == "path saved") {
				t.Fatalf("saved path %q", img.configured)
			} else if saved {
				changeDB(t, img.chosen, func(conn *sql.DB) { assertCarried(t, conn) })
			}
		})
	}
	if got := strings.Join(steps, ","); got != "previous read,opened,carried over,path saved" {
		t.Errorf("steps %s", got)
	}
}

// What a running request still writes counts, and nothing is written to the
// database left behind afterwards.
func TestSwitchWaitsForRunningRequests(t *testing.T) {
	e := newSwitchEnv(t)
	previous := e.api.conn
	tx, err := previous.Begin()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		rec := httptest.NewRecorder()
		e.api.switchDatabase(rec, httptest.NewRequest(http.MethodPost, "/", nil), e.older, false)
		done <- rec.Code
	}()
	select {
	case code := <-done:
		t.Fatalf("switch finished (%d) while a request used the database", code)
	case <-time.After(200 * time.Millisecond):
	}
	// The request can still get at the API while the switch waits for it.
	if e.api.store() == nil {
		t.Error("no store while the switch waits")
	}
	if _, err := tx.Exec(`UPDATE sync_streams SET seq = 5, hash = 'sha256:seg5' WHERE scope = 'finance'`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if code := <-done; code != http.StatusOK {
		t.Fatalf("switch: %d", code)
	}
	assertState(t, e.active(t), "", 5, true)
	if _, err := previous.Exec(`UPDATE sync_streams SET seq = 6`); err == nil {
		t.Error("the database left behind can still be written")
	}
}

func TestSwitchGivesUpWhileDatabaseIsInUse(t *testing.T) {
	e := newSwitchEnv(t)
	old := switchPauseTimeout
	switchPauseTimeout = 100 * time.Millisecond
	t.Cleanup(func() { switchPauseTimeout = old })
	conn := e.api.conn
	tx, err := conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	rec := e.switchTo(t, e.older)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), codeDatabaseSwitchSyncBusy) {
		t.Errorf("switch: %d %s", rec.Code, rec.Body)
	}
	e.assertStayed(t, conn)
}

// Another club, another device of the same club or no club: the switch goes
// ahead without a block, and nothing gets from one database into the other.
func TestSwitchToUnrelatedDatabase(t *testing.T) {
	t.Run("another club", func(t *testing.T) {
		e := newSwitchEnv(t)
		other := e.place(t, "other.db", nil)
		var id string
		changeDB(t, other, func(conn *sql.DB) {
			c := createClub(t, conn, "FC")
			id = c.Device().ID
			setOwnSeq(t, conn, id, 2)
			if _, err := c.CreateInvite(context.Background(), acl.RoleCoach, "", 0); err != nil {
				t.Fatal(err)
			}
			execAll(t, conn, `UPDATE sync_scopes SET unread = 0`)
		})
		want := syncTablesOf(t, other)
		conn := e.mustSwitch(t, other)
		assertState(t, conn, "", 2, true)
		execAll(t, conn, `UPDATE sync_scopes SET unread = 0`)
		if !reflect.DeepEqual(syncTables(t, conn), want) {
			t.Error("more than unread changed in the other club")
		}
		assertState(t, e.mustSwitch(t, e.dbPath), "", 4, true)
	})
	t.Run("another device", func(t *testing.T) {
		e := newSwitchEnv(t)
		changeDB(t, e.older, func(conn *sql.DB) {
			execAll(t, conn, `UPDATE sync_device SET device_id = 'other'`, `UPDATE sync_streams SET device_id = 'other'`)
		})
		conn := e.mustSwitch(t, e.older)
		assertState(t, conn, "", 3, true)
		if n := countIn(t, conn, keptMarks); n != 0 {
			t.Error("marks of the other device kept")
		}
	})
	t.Run("new file, then an older copy", func(t *testing.T) {
		e := newSwitchEnv(t)
		conn := e.mustSwitch(t, filepath.Join(filepath.Dir(e.dbPath), "new.db"))
		if n := countIn(t, conn, `SELECT (SELECT COUNT(*) FROM sync_club) + (`+keptMarks+`) + (`+unreadScopes+`)`); n != 0 {
			t.Error("the new database holds something of the club")
		}
		// The positions are lost on this way, but the warning is there.
		assertState(t, e.mustSwitch(t, e.older), "", 3, true)
	})
}

// Without an open database, as in the setup on a new computer, the club of the
// chosen file works on, but asks before it removes a device.
func TestSwitchWithoutPreviousDatabase(t *testing.T) {
	e := newSwitchEnv(t)
	if err := e.api.conn.Close(); err != nil {
		t.Fatal(err)
	}
	e.api.conn, e.api.st = nil, nil
	conn := e.mustSwitch(t, e.dbPath)
	assertState(t, conn, "", 4, true)
	if n := countIn(t, conn, `SELECT COUNT(*) FROM sync_invites WHERE used_at IS NULL AND withdrawn = 0`); n != 1 {
		t.Errorf("%d invites open, want 1", n)
	}
}

// The file in use under any name is the same database: nothing changes in its
// sync state, and changes still in the journal are not lost. On Windows,
// symbolic links need the developer mode; without it the test fails.
func TestSwitchToSameFile(t *testing.T) {
	for _, tt := range []struct {
		name string
		path func(t *testing.T, e *switchEnv) string
	}{
		{"same path", func(_ *testing.T, e *switchEnv) string { return e.dbPath }},
		{"file prefix", func(_ *testing.T, e *switchEnv) string { return "file:" + e.dbPath }},
		{"symbolic link", func(t *testing.T, e *switchEnv) string {
			link := filepath.Join(filepath.Dir(e.dbPath), "link.db")
			if err := os.Symlink(e.dbPath, link); err != nil {
				t.Fatal(err)
			}
			return link
		}},
		{"hard link", func(t *testing.T, e *switchEnv) string {
			link := filepath.Join(filepath.Dir(e.dbPath), "hard.db")
			if err := os.Link(e.dbPath, link); err != nil {
				t.Fatal(err)
			}
			return link
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newSwitchEnv(t)
			execAll(t, e.api.conn, `UPDATE sync_club SET join_nonce = x'01'`)
			want := syncTables(t, e.api.conn)
			path := tt.path(t, e)
			conn := e.mustSwitch(t, path)
			if !reflect.DeepEqual(syncTables(t, conn), want) {
				t.Error("the sync state changed")
			}
			insertMarker(t, conn, "later@example.org")
			if err := conn.Close(); err != nil {
				t.Fatal(err)
			}
			changeDB(t, path, func(conn *sql.DB) {
				if got := markersIn(t, conn); len(got) != 2 {
					t.Errorf("users on the next start: %v", got)
				}
			})
		})
	}

	// The link at the configured path leads to another file by now.
	t.Run("link moved on", func(t *testing.T) {
		e := newSwitchEnv(t)
		link := filepath.Join(filepath.Dir(e.dbPath), "link.db")
		if err := os.Symlink(e.dbPath, link); err != nil {
			t.Fatal(err)
		}
		e.mustSwitch(t, link)
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(e.older, link); err != nil {
			t.Fatal(err)
		}
		assertCarried(t, e.mustSwitch(t, link))
	})
}

// While the current database is blocked, a switch lifts the block for a copy
// exactly when restoring that copy would.
func TestSwitchFromBlockedDatabase(t *testing.T) {
	restoreOther := func(t *testing.T, e *switchEnv) (other string) {
		t.Helper()
		other = e.place(t, "other.db", nil)
		changeDB(t, other, func(conn *sql.DB) { createClub(t, conn, "FC") })
		if status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, readFile(t, other)})); status != http.StatusOK {
			t.Fatalf("restore: %d %s", status, resp.Error)
		}
		assertState(t, e.active(t), club.BlockOtherClub, 0, true)
		return other
	}
	t.Run("copy the remembered marks belong to", func(t *testing.T) {
		e := newSwitchEnv(t)
		restoreOther(t, e)
		assertState(t, e.mustSwitch(t, e.older), "", 4, true)
	})
	// The healthy file is neither used nor blocked. The way out is a copy the
	// marks belong to; after that the file can be chosen.
	for _, wayOut := range []string{"choose", "restore"} {
		t.Run("copy of the blocked club, then "+wayOut+" the first one", func(t *testing.T) {
			e := newSwitchEnv(t)
			other := restoreOther(t, e)
			e.assertRefused(t, other)
			if wayOut == "choose" {
				assertState(t, e.mustSwitch(t, e.older), "", 4, true)
			} else {
				if status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, readFile(t, e.older)})); status != http.StatusOK {
					t.Fatalf("restore: %d %s", status, resp.Error)
				}
				assertState(t, e.active(t), "", 4, true)
			}
			assertState(t, e.mustSwitch(t, other), "", 0, true)
		})
	}
	t.Run("nothing to check against", func(t *testing.T) {
		e := newSwitchEnv(t)
		execAll(t, e.api.conn, `UPDATE sync_club SET restore_blocked = 'unverified'`)
		e.assertRefused(t, e.older)
	})
	t.Run("copy with marks of its own", func(t *testing.T) {
		e := newSwitchEnv(t)
		blocked := e.blockedCopy(t)
		execAll(t, e.api.conn, `UPDATE sync_club SET restore_blocked = 'unverified'`)
		e.assertRefused(t, blocked)
	})
	t.Run("another device in the marks", func(t *testing.T) {
		e := newSwitchEnv(t)
		changeDB(t, e.older, func(conn *sql.DB) {
			execAll(t, conn, `UPDATE sync_device SET device_id = 'other'`, `UPDATE sync_streams SET device_id = 'other'`)
		})
		if status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, readFile(t, e.older)})); status != http.StatusOK {
			t.Fatalf("restore: %d %s", status, resp.Error)
		}
		assertState(t, e.active(t), club.BlockOtherDevice, 3, true)
		e.assertRefused(t, e.older)
		tables := syncTablesOf(t, e.older)
		if n := len(tables["sync_restore_marks"]); n != 0 {
			t.Error("marks of the other device in the chosen file")
		}
		if keys := strings.Join(tables["sync_keys"], " "); strings.Contains(keys, "'finance',7,") {
			t.Error("a key of the other device in the chosen file")
		}
	})
	for _, c := range []struct{ name, change string }{
		{"access list that does not fit", `INSERT INTO sync_acl (version, hash, body, sig) VALUES (2, 'sha256:fork2', x'00', x'00'), (3, 'sha256:fork3', x'00', x'00');
			UPDATE sync_club SET acl_version = 3, acl_hash = 'sha256:fork3'`},
		{"position that does not fit", `UPDATE sync_streams SET seq = 8, hash = 'sha256:seg8' WHERE scope = 'finance'`},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newSwitchEnv(t)
			restoreOther(t, e)
			changeDB(t, e.older, func(conn *sql.DB) { execAll(t, conn, c.change) })
			e.assertRefused(t, e.older)
		})
	}
	t.Run("unrelated files", func(t *testing.T) {
		e := newSwitchEnv(t)
		restoreOther(t, e)
		third := e.place(t, "third.db", nil)
		changeDB(t, third, func(conn *sql.DB) { createClub(t, conn, "SV") })
		e.mustSwitch(t, third)
		assertState(t, e.mustSwitch(t, e.dbPath), club.BlockOtherClub, 0, true)
		e.mustSwitch(t, e.place(t, "plain.db", backupDB(t, "local@example.org")))
		e.mustSwitch(t, e.dbPath)
		e.mustSwitch(t, filepath.Join(filepath.Dir(e.dbPath), "new.db"))
	})
	t.Run("backup without a club restored before", func(t *testing.T) {
		e := newSwitchEnv(t)
		if status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, backupDB(t, "local@example.org")})); status != http.StatusOK {
			t.Fatalf("restore: %d %s", status, resp.Error)
		}
		assertState(t, e.mustSwitch(t, e.older), "", 4, true)
	})
}

// assertRefused checks that switching to path is refused, which changes neither
// the sync state of the two databases nor which one is used and saved.
func (e *switchEnv) assertRefused(t *testing.T, path string) {
	t.Helper()
	savedPath := func() string {
		if _, err := os.Stat(e.api.cfgFilePath); err != nil {
			return ""
		}
		return savedConfig(t, e.api.cfgFilePath).DatabasePath
	}
	conn, configured, saved := e.active(t), e.api.databasePath(), savedPath()
	current, chosen := syncTables(t, conn), syncTablesOf(t, path)
	rec := e.switchTo(t, path)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"`+codeDatabaseSwitchSyncUnsafe+`"`) {
		t.Fatalf("switch to %s: %d %s, want 409 %s", filepath.Base(path), rec.Code, rec.Body, codeDatabaseSwitchSyncUnsafe)
	}
	if e.active(t) != conn || e.api.databasePath() != configured || savedPath() != saved {
		t.Error("another database is in use or saved")
	}
	if !reflect.DeepEqual(syncTables(t, conn), current) {
		t.Error("the sync state of the current database changed")
	}
	if !reflect.DeepEqual(syncTablesOf(t, path), chosen) {
		t.Error("the sync state of the chosen database changed")
	}
	assertCollabFree(t, e.api)
}

// blockedCopy returns a blocked copy of the current database, which goes on
// being used. The copy remembers its marks at seq 4 and fits every position
// from 3 on: its own seq is written back to 3.
func (e *switchEnv) blockedCopy(t *testing.T) string {
	t.Helper()
	execAll(t, e.api.conn, `INSERT INTO sync_clock_epochs (scope, clock_epoch) VALUES ('finance', 2)`)
	path := e.place(t, "blocked.db", snapshotOf(t, e.api.conn))
	changeDB(t, path, func(conn *sql.DB) { execAll(t, conn, `UPDATE sync_streams SET hash = 'sha256:fork'`) })
	assertState(t, e.mustSwitch(t, path), club.BlockStreamMismatch, 4, true)
	assertState(t, e.mustSwitch(t, e.dbPath), "", 4, true)
	changeDB(t, path, func(conn *sql.DB) {
		setOwnSeq(t, conn, e.id, 3)
		execAll(t, conn, `UPDATE sync_scopes SET unread = 0`)
	})
	return path
}

// By way of a third file, an older database gets to a blocked one that fits it
// but remembers newer marks. The block and the marks stay, so the way back
// raises the older database, and only newer marks lift the block.
func TestSwitchToBlockedDatabaseByWayOfThird(t *testing.T) {
	e := newSwitchEnv(t)
	blocked := e.place(t, "blocked.db", readFile(t, e.older))
	changeDB(t, blocked, func(conn *sql.DB) {
		execAll(t, conn,
			`INSERT INTO sync_acl (version, hash, body, sig) VALUES (2, 'sha256:fork2', x'00', x'00'), (3, 'sha256:fork3', x'00', x'00')`,
			`UPDATE sync_club SET acl_version = 3, acl_hash = 'sha256:fork3'`)
	})
	assertState(t, e.mustSwitch(t, blocked), club.BlockACLMismatch, 3, true)
	marks := syncTables(t, e.api.conn)["sync_restore_marks"]

	e.mustSwitch(t, filepath.Join(filepath.Dir(e.dbPath), "new.db"))
	assertState(t, e.mustSwitch(t, e.older), "", 3, true)
	conn := e.mustSwitch(t, blocked)
	assertState(t, conn, club.BlockACLMismatch, 3, true)
	if got := syncTables(t, conn)["sync_restore_marks"]; !reflect.DeepEqual(got, marks) {
		t.Error("the remembered marks changed")
	}
	assertCarried(t, e.mustSwitch(t, e.older))

	// The recovery kit selected the branch of the blocked database since.
	execAll(t, e.api.conn,
		`INSERT INTO sync_acl_branches (hash, version, body, sig, seen_at, left_at)
		 VALUES ('sha256:acl2', 2, x'00', x'00', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`,
		`UPDATE sync_acl SET hash = 'sha256:fork2' WHERE version = 2`,
		`UPDATE sync_club SET acl_hash = 'sha256:fork2'`)
	conn = e.mustSwitch(t, blocked)
	assertState(t, conn, "", 4, true)
	if n := countIn(t, conn, keptMarks); n != 0 {
		t.Error("marks kept without a block")
	}
}

// The marks a blocked database remembers sink in no point, and neither does the
// state of the current one.
func TestSwitchToBlockedDatabase(t *testing.T) {
	const (
		lift = iota
		keep
		refuse
	)
	for _, tt := range []struct {
		name, change string
		want         int
	}{
		{"same marks", `UPDATE sync_scopes SET unread = 0`, lift},
		{"newer position", `UPDATE sync_streams SET seq = 9, hash = 'sha256:seg9' WHERE scope = 'finance'`, lift},
		{"older position", `UPDATE sync_streams SET seq = 3, hash = 'sha256:seg3' WHERE scope = 'finance'`, keep},
		{"older access list", `DELETE FROM sync_acl WHERE version = 2; UPDATE sync_club SET acl_version = 1, acl_hash = (SELECT hash FROM sync_acl)`, keep},
		{"key missing", `DELETE FROM sync_keys WHERE scope = 'finance' AND epoch = 7`, keep},
		{"older clock epoch", `UPDATE sync_clock_epochs SET clock_epoch = 1`, keep},
		{"used invite open", `UPDATE sync_invites SET used_at = NULL, used_by = NULL`, keep},
		{"older clock", `UPDATE sync_device SET hlc = '000000000001-0000'`, lift},
		{"newer position, key missing", `UPDATE sync_streams SET seq = 9, hash = 'sha256:seg9' WHERE scope = 'finance';
			DELETE FROM sync_keys WHERE scope = 'finance' AND epoch = 7`, refuse},
		{"older position, newer key", `UPDATE sync_streams SET seq = 3, hash = 'sha256:seg3' WHERE scope = 'finance';
			INSERT INTO sync_keys (scope, epoch, wrapped) VALUES ('finance', 8, x'08')`, refuse},
		{"other segment", `UPDATE sync_streams SET hash = 'sha256:other' WHERE scope = 'finance'`, refuse},
		{"does not fit, older position", `UPDATE sync_streams SET seq = 2, hash = 'sha256:seg2' WHERE scope = 'finance'`, keep},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newSwitchEnv(t)
			blocked := e.blockedCopy(t)
			marks := syncTablesOf(t, blocked)["sync_restore_marks"]
			execAll(t, e.api.conn, tt.change)
			seq := countIn(t, e.api.conn, financeSeq)
			if tt.want == refuse {
				e.assertRefused(t, blocked)
				return
			}
			conn := e.mustSwitch(t, blocked)
			if n := countIn(t, conn, `SELECT COUNT(*) FROM sync_device WHERE hlc >= '`+lateClock+`'`); n != 1 {
				t.Error("the clock went back")
			}
			if tt.want == lift {
				assertState(t, conn, "", seq, true)
				if n := countIn(t, conn, keptMarks); n != 0 {
					t.Error("marks kept without a block")
				}
				return
			}
			assertState(t, conn, club.BlockStreamMismatch, 3, true)
			if got := syncTables(t, conn)["sync_restore_marks"]; !reflect.DeepEqual(got, marks) {
				t.Error("the remembered marks changed")
			}
			// They raise the database left behind, which then lifts the block.
			assertCarried(t, e.mustSwitch(t, e.dbPath))
			assertState(t, e.mustSwitch(t, blocked), "", 4, true)
		})
	}

	t.Run("newer clock", func(t *testing.T) {
		e := newSwitchEnv(t)
		blocked := e.blockedCopy(t)
		execAll(t, e.api.conn, `UPDATE sync_streams SET seq = 3, hash = 'sha256:seg3' WHERE scope = 'finance'`,
			`UPDATE sync_device SET hlc = 'ffff00000001-0000'`)
		if n := countIn(t, e.mustSwitch(t, blocked), `SELECT COUNT(*) FROM sync_device WHERE hlc >= 'ffff00000001-0000'`); n != 1 {
			t.Error("the clock of the current database is lost")
		}
	})
	// The current database is not blocked but does not fit, and its marks are
	// newer: the chosen one stays blocked with them.
	t.Run("does not fit, newer marks", func(t *testing.T) {
		e := newSwitchEnv(t)
		blocked := e.blockedCopy(t)
		changeDB(t, blocked, func(conn *sql.DB) { setOwnSeq(t, conn, e.id, 20) })
		setOwnSeq(t, e.api.conn, e.id, 9)
		conn := e.mustSwitch(t, blocked)
		assertState(t, conn, club.BlockStreamMismatch, 20, true)
		if n := countIn(t, conn, `SELECT COUNT(*) FROM sync_restore_marks WHERE marks LIKE '%sha256:seg9%'`); n != 1 {
			t.Error("the newer marks are not remembered")
		}
	})
	t.Run("unreadable marks", func(t *testing.T) {
		e := newSwitchEnv(t)
		blocked := e.blockedCopy(t)
		changeDB(t, blocked, func(conn *sql.DB) { execAll(t, conn, `UPDATE sync_restore_marks SET marks = 'not json'`) })
		e.assertRefused(t, blocked)
	})
	t.Run("no marks", func(t *testing.T) {
		e := newSwitchEnv(t)
		blocked := e.blockedCopy(t)
		changeDB(t, blocked, func(conn *sql.DB) { execAll(t, conn, `DELETE FROM sync_restore_marks`) })
		assertState(t, e.mustSwitch(t, blocked), "", 4, true)
	})
	// The club of the blocked file goes on elsewhere, but the file is the only
	// one that knows the newest marks of the first club.
	t.Run("marks of another club", func(t *testing.T) {
		e := newSwitchEnv(t)
		other := e.place(t, "other.db", nil)
		changeDB(t, other, func(conn *sql.DB) { createClub(t, conn, "FC") })
		if status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, readFile(t, other)})); status != http.StatusOK {
			t.Fatalf("restore: %d %s", status, resp.Error)
		}
		plain := filepath.Join(filepath.Dir(e.dbPath), "new.db")
		e.mustSwitch(t, plain)
		assertState(t, e.mustSwitch(t, other), "", 0, true)
		e.assertRefused(t, e.dbPath)
		// Its data stays within reach, and so do the marks.
		e.mustSwitch(t, plain)
		assertState(t, e.mustSwitch(t, e.dbPath), club.BlockOtherClub, 0, true)
		assertState(t, e.mustSwitch(t, e.older), "", 4, true)
	})
}

// A file that remembers marks of the club stays around while the club goes on in
// another one. Leaving that one raises the marks, so they neither block the
// current database later nor let an old copy use a seq again.
func TestSwitchRaisesRememberedMarks(t *testing.T) {
	// start restores backup over the current database, which then remembers its
	// marks at seq 4, and lets the club go on to seq 9 in the older copy.
	start := func(t *testing.T, backup func(t *testing.T, e *switchEnv) []byte) (*switchEnv, string) {
		t.Helper()
		e := newSwitchEnv(t)
		execAll(t, e.api.conn, `INSERT INTO sync_clock_epochs (scope, clock_epoch) VALUES ('finance', 2)`,
			`INSERT INTO sync_acl_branches (hash, version, body, sig, seen_at) VALUES ('sha256:rival', 2, x'01', x'01', '2026-12-01T00:00:00Z')`,
			`INSERT INTO sync_issued_checkpoints (device_id, checkpoint_id, invite_id, request_hash, receipt_mismatches) VALUES ('new', 'c1', 'i1', x'01', 1)`,
			`UPDATE sync_club SET checkpoint_code_attempts = 1`)
		oldest := e.place(t, "oldest.db", readFile(t, e.older))
		if status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, backup(t, e)})); status != http.StatusOK {
			t.Fatalf("restore: %d %s", status, resp.Error)
		}
		conn := e.mustSwitch(t, e.older)
		assertState(t, conn, "", 4, true)
		// Everything up to 9 is uploaded.
		setOwnSeq(t, conn, e.id, 9)
		execAll(t, conn, `DELETE FROM sync_uploads`, `UPDATE sync_device SET hlc = 'ffff00000001-0000'`)
		return e, oldest
	}
	backups := []struct {
		name, blocked string
		data          func(t *testing.T, e *switchEnv) []byte
	}{
		{"another club", club.BlockOtherClub, func(t *testing.T, e *switchEnv) []byte {
			other := e.place(t, "other.db", nil)
			changeDB(t, other, func(conn *sql.DB) { createClub(t, conn, "FC") })
			return readFile(t, other)
		}},
		{"no club", "", func(t *testing.T, _ *switchEnv) []byte { return backupDB(t, "local@example.org") }},
	}
	for _, b := range backups {
		t.Run(b.name, func(t *testing.T) {
			e, oldest := start(t, b.data)
			for range 2 {
				conn := e.mustSwitch(t, e.dbPath)
				if got, err := club.SyncBlocked(context.Background(), conn); err != nil || got != b.blocked {
					t.Errorf("file with the marks: blocked %q, %v, want %q", got, err, b.blocked)
				}
				if n := countIn(t, conn, `SELECT COUNT(*) FROM sync_uploads WHERE path = 'waiting'`); n != 0 {
					t.Error("an upload of the club got into the file with the marks")
				}
				assertState(t, e.mustSwitch(t, e.older), "", 9, true)
			}
			// Any older copy is raised to the newest position and clock too.
			e.mustSwitch(t, e.dbPath)
			conn := e.mustSwitch(t, oldest)
			assertState(t, conn, "", 9, true)
			if n := countIn(t, conn, `SELECT COUNT(*) FROM sync_device WHERE hlc >= 'ffff00000001-0000'`); n != 1 {
				t.Error("the clock of the older copy is behind")
			}
		})
		t.Run(b.name+", restore instead", func(t *testing.T) {
			e, oldest := start(t, b.data)
			e.mustSwitch(t, e.dbPath)
			if status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, readFile(t, oldest)})); status != http.StatusOK {
				t.Fatalf("restore: %d %s", status, resp.Error)
			}
			assertState(t, e.active(t), "", 9, true)
		})
		// By way of a second file with old marks of the same club.
		t.Run(b.name+", two files with marks", func(t *testing.T) {
			e, _ := start(t, b.data)
			second := e.place(t, "second.db", readFile(t, e.dbPath))
			changeDB(t, second, func(conn *sql.DB) {
				execAll(t, conn, `UPDATE sync_club SET club_id = 'third'`)
			})
			e.mustSwitch(t, e.dbPath)
			e.mustSwitch(t, second)
			assertState(t, e.mustSwitch(t, e.older), "", 9, true)
		})
		// By way of a file that knows nothing of the club, the marks stay old.
		// They do not block the current database on the way back.
		t.Run(b.name+", file without marks between", func(t *testing.T) {
			e, _ := start(t, b.data)
			plain := filepath.Join(filepath.Dir(e.dbPath), "new.db")
			e.mustSwitch(t, plain)
			e.mustSwitch(t, e.dbPath)
			e.assertRefused(t, e.older)
			e.mustSwitch(t, plain)
			assertState(t, e.mustSwitch(t, e.older), "", 9, true)
		})
		// The recovery kit selected another branch of the access list since.
		t.Run(b.name+", branch left", func(t *testing.T) {
			e, _ := start(t, b.data)
			execAll(t, e.api.conn,
				`INSERT INTO sync_acl_branches (hash, version, body, sig, seen_at, left_at)
				 VALUES ('sha256:acl2', 2, x'00', x'00', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`,
				`UPDATE sync_acl SET hash = 'sha256:root2' WHERE version = 2`,
				`UPDATE sync_club SET acl_hash = 'sha256:root2'`,
				`UPDATE sync_clock_epochs SET clock_epoch = 1`)
			e.mustSwitch(t, e.dbPath)
			assertState(t, e.mustSwitch(t, e.older), "", 9, true)
		})
		// Marks the current database does not go on from are never lowered.
		for _, c := range []struct{ name, change string }{
			{"lower seq", `UPDATE sync_streams SET seq = 3, hash = 'sha256:seg3' WHERE scope = 'finance'`},
			{"other segment", `UPDATE sync_streams SET seq = 4, hash = 'sha256:fork' WHERE scope = 'finance'`},
			{"no stream", `DELETE FROM sync_streams WHERE scope = 'finance'`},
			{"other access list", `UPDATE sync_acl SET hash = 'sha256:fork' WHERE version = 2`},
			{"used invite open", `UPDATE sync_invites SET used_at = NULL`},
			{"lower clock epoch", `UPDATE sync_clock_epochs SET clock_epoch = 1`},
			{"other device", `UPDATE sync_device SET device_id = 'other'`},
			{"key missing", `DELETE FROM sync_keys WHERE scope = 'finance' AND epoch = 7`},
			{"fork forgotten", `DELETE FROM sync_acl_branches`},
			{"fewer receipt mismatches", `UPDATE sync_issued_checkpoints SET receipt_mismatches = 0`},
			{"fewer code attempts", `UPDATE sync_club SET checkpoint_code_attempts = 0`},
			{"unreadable marks", ``},
		} {
			t.Run(b.name+", "+c.name, func(t *testing.T) {
				e, _ := start(t, b.data)
				if c.change == "" {
					changeDB(t, e.dbPath, func(conn *sql.DB) { execAll(t, conn, `UPDATE sync_restore_marks SET marks = 'not json'`) })
				} else {
					execAll(t, e.api.conn, c.change)
				}
				want := syncTablesOf(t, e.dbPath)["sync_restore_marks"]
				got := syncTables(t, e.mustSwitch(t, e.dbPath))["sync_restore_marks"]
				if len(want) != 1 || !reflect.DeepEqual(got, want) {
					t.Error("the remembered marks changed")
				}
			})
		}
	}
}

// A copy that was further along than the current database allows no safe
// carry-over: it is blocked, and the marks are kept for a later restore or
// switch.
func TestSwitchToMismatchedCopyBlocks(t *testing.T) {
	e := newSwitchEnv(t)
	changeDB(t, e.older, func(conn *sql.DB) { setOwnSeq(t, conn, e.id, 8) })
	conn := e.mustSwitch(t, e.older)
	assertState(t, conn, club.BlockStreamMismatch, 8, true)
	if n := countIn(t, conn, keptMarks); n != 1 {
		t.Error("the marks of the previous database are not kept")
	}
	// The previous database is not blocked when it is chosen again.
	assertState(t, e.mustSwitch(t, e.dbPath), "", 4, true)
}
