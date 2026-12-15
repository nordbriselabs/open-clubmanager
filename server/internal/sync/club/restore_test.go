package club

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// backupOf writes a consistent copy of conn, as the backup download does.
func backupOf(t *testing.T, conn *sql.DB) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "backup.db")
	if _, err := conn.Exec(`VACUUM INTO ?`, path); err != nil {
		t.Fatal(err)
	}
	return path
}

// restoreOver opens a copy of the backup at path (migrated, as a restore
// does) and carries the sync state of cur over to it. cur may be nil: no
// previous database could be read.
func restoreOver(t *testing.T, cur *sql.DB, path string) (*sql.DB, string) {
	t.Helper()
	var prev *PreviousSyncState
	if cur != nil {
		var err error
		if prev, err = ReadPreviousSyncState(ctx, cur); err != nil {
			t.Fatal(err)
		}
	}
	copyPath := filepath.Join(t.TempDir(), "restored.db")
	src, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.Exec(`VACUUM INTO ?`, copyPath); err != nil {
		t.Fatal(err)
	}
	src.Close()
	conn, err := db.Open(ctx, copyPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	reason, err := CarryOverSyncState(ctx, conn, prev)
	if err != nil {
		t.Fatal(err)
	}
	return conn, reason
}

func setOwnStream(t *testing.T, conn *sql.DB, device string, s db.Scope, seq int, hash string) {
	t.Helper()
	if _, err := conn.Exec(
		`INSERT INTO sync_streams (device_id, scope, seq, hash) VALUES (?, ?, ?, ?)
		 ON CONFLICT (device_id, scope) DO UPDATE SET seq = excluded.seq, hash = excluded.hash`,
		device, s, seq, hash); err != nil {
		t.Fatal(err)
	}
}

func queryString(t *testing.T, conn *sql.DB, query string, args ...any) string {
	t.Helper()
	var s sql.NullString
	if err := conn.QueryRow(query, args...).Scan(&s); err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	return s.String
}

func queryInt(t *testing.T, conn *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func clockOf(t *testing.T, conn *sql.DB) hlc.Timestamp {
	t.Helper()
	ts, err := hlc.Parse(queryString(t, conn, `SELECT hlc FROM sync_device WHERE id = 1`))
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

func TestRestoreOfOlderBackupKeepsHighWaterMarks(t *testing.T) {
	tr := transport.NewMemory()
	a := newNode(t, "a", tr)
	a.create("TSV")
	withdrawn, err := a.club.CreateInvite(ctx, acl.RoleCoach, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	used, err := a.club.CreateInvite(ctx, acl.RoleTreasurer, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	setOwnStream(t, a.conn, a.dev.ID, db.ScopeMembersCore, 2, "sha256:two")
	backup := backupOf(t, a.conn)
	keysBefore := len(a.cachedScopes())

	// After the backup: the invite is used, another one withdrawn, a device
	// joins and is revoked again (ACL v3, new key epochs), and this device
	// writes more segments, the last one not yet uploaded.
	m := newNode(t, "m", tr)
	m.join(used.Code)
	if _, err := a.club.Approve(ctx, m.dev.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.club.WithdrawInvite(ctx, wire.EncodeB64(withdrawn.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.club.Revoke(ctx, m.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	a.refresh()
	setOwnStream(t, a.conn, a.dev.ID, db.ScopeMembersCore, 5, "sha256:five")
	if _, err := a.conn.Exec(`INSERT INTO sync_uploads (path, data) VALUES ('streams/x/5.seg', x'05')`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.club.tick(ctx); err != nil {
		t.Fatal(err)
	}
	head := a.club.Head()
	if head.ACL.Version != 3 || len(a.cachedScopes()) <= keysBefore {
		t.Fatalf("setup: ACL v%d, keys %v", head.ACL.Version, a.cachedScopes())
	}

	restored, reason := restoreOver(t, a.conn, backup)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}

	// ACL: the high-water mark and the chain are those of the replaced
	// database, and the restored club refreshes without a rollback error.
	if v := queryInt(t, restored, `SELECT acl_version FROM sync_club`); v != 3 {
		t.Errorf("acl_version %d, want 3", v)
	}
	if h := queryString(t, restored, `SELECT acl_hash FROM sync_club`); h != head.Hash() {
		t.Errorf("acl_hash %s, want %s", h, head.Hash())
	}
	c, err := Open(ctx, restored, a.dev, tr)
	if err != nil {
		t.Fatal(err)
	}
	if c.SyncBlocked() != "" || c.Head().Sum != head.Sum {
		t.Fatalf("restored club: blocked %q, head v%d", c.SyncBlocked(), c.Head().ACL.Version)
	}
	if _, err := c.Refresh(ctx); err != nil {
		t.Fatalf("refresh of the restored club: %v", err)
	}

	// Own stream: next seq stays 6, and the written segment is still uploaded.
	if seq := queryInt(t, restored, `SELECT seq FROM sync_streams WHERE device_id = ? AND scope = ?`, a.dev.ID, db.ScopeMembersCore); seq != 5 {
		t.Errorf("own seq %d, want 5", seq)
	}
	if n := queryInt(t, restored, `SELECT COUNT(*) FROM sync_uploads WHERE path = 'streams/x/5.seg'`); n != 1 {
		t.Error("pending upload of seq 5 lost")
	}

	// Invites: used stays used, withdrawn does not come back.
	if queryString(t, restored, `SELECT used_at FROM sync_invites WHERE invite_id = ?`, wire.EncodeB64(used.ID)) == "" {
		t.Error("used invite is open again")
	}
	if n := queryInt(t, restored, `SELECT COUNT(*) FROM sync_invites WHERE invite_id = ?`, wire.EncodeB64(withdrawn.ID)); n != 0 {
		t.Error("withdrawn invite is back")
	}

	// Keys of the new epochs are kept.
	n := &node{t: t, conn: restored}
	if got, want := n.cachedScopes(), a.cachedScopes(); len(got) != len(want) {
		t.Errorf("keys %v, want %v", got, want)
	}

	// Clock never falls behind.
	if clockOf(t, restored).Compare(clockOf(t, a.conn)) < 0 {
		t.Error("HLC fell back")
	}
}

func TestRestoreOfBackupWithoutClubRemembersMarks(t *testing.T) {
	tr := transport.NewMemory()
	a := newNode(t, "a", tr)
	local := backupOf(t, a.conn)
	a.create("TSV")
	setOwnStream(t, a.conn, a.dev.ID, db.ScopeFinance, 4, "sha256:four")
	clubBackup := backupOf(t, a.conn)
	a.club.CreateInvite(ctx, acl.RoleCoach, "", 0)
	setOwnStream(t, a.conn, a.dev.ID, db.ScopeFinance, 9, "sha256:nine")

	// A backup from before the club: local mode, nothing to block.
	plain, reason := restoreOver(t, a.conn, local)
	if reason != "" {
		t.Fatalf("restore without club blocked: %s", reason)
	}
	if n := queryInt(t, plain, `SELECT COUNT(*) FROM sync_club`); n != 0 {
		t.Fatal("club appeared in a backup without club")
	}

	// Restoring the older club backup over it is still checked against the
	// marks of the club database the first restore replaced.
	back, reason := restoreOver(t, plain, clubBackup)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if seq := queryInt(t, back, `SELECT seq FROM sync_streams WHERE device_id = ? AND scope = ?`, a.dev.ID, db.ScopeFinance); seq != 9 {
		t.Errorf("own seq %d, want 9", seq)
	}
	if n := queryInt(t, back, `SELECT COUNT(*) FROM sync_invites`); n != 1 {
		t.Errorf("%d invites, want the one created after the backup", n)
	}
	if n := queryInt(t, back, `SELECT COUNT(*) FROM sync_restore_marks`); n != 0 {
		t.Error("remembered marks kept after they were applied")
	}
}

func TestRestoreOfOtherClubBlocksSync(t *testing.T) {
	tr := transport.NewMemory()
	a := newNode(t, "a", tr)
	a.create("TSV")
	setOwnStream(t, a.conn, a.dev.ID, db.ScopeMembersCore, 3, "sha256:three")
	own := backupOf(t, a.conn) // e.g. the pre-restore copy

	other := newNode(t, "o", transport.NewMemory())
	other.create("FC")
	blocked, reason := restoreOver(t, a.conn, backupOf(t, other.conn))
	if reason != BlockOtherClub {
		t.Fatalf("reason %q, want %s", reason, BlockOtherClub)
	}
	reasonDB, err := SyncBlocked(ctx, blocked)
	if err != nil || reasonDB != BlockOtherClub {
		t.Fatalf("stored reason %q, %v", reasonDB, err)
	}

	// Fail closed: no refresh, no admin action, nothing written to the folder.
	c, err := Open(ctx, blocked, other.dev, tr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Refresh(ctx); !errors.Is(err, ErrSyncBlocked) {
		t.Errorf("refresh: %v", err)
	}
	files, _ := tr.List(ctx, "")
	if _, err := c.CreateInvite(ctx, acl.RoleCoach, "", 0); !errors.Is(err, ErrSyncBlocked) {
		t.Errorf("create invite: %v", err)
	}
	if after, _ := tr.List(ctx, ""); len(after) != len(files) {
		t.Error("a blocked club wrote to the storage location")
	}

	// Restoring the own database again is checked against the remembered
	// marks and lifts the block.
	again, reason := restoreOver(t, blocked, own)
	if reason != "" {
		t.Fatalf("restoring the own database again: blocked %s", reason)
	}
	if r, _ := SyncBlocked(ctx, again); r != "" {
		t.Errorf("still blocked: %s", r)
	}
}

func TestRestoreWithoutPreviousStateBlocksSync(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	if _, reason := restoreOver(t, nil, backupOf(t, a.conn)); reason != BlockUnverified {
		t.Errorf("reason %q, want %s", reason, BlockUnverified)
	}
	// A database that was itself blocked has no trusted marks either.
	blocked, _ := restoreOver(t, nil, backupOf(t, a.conn))
	if _, reason := restoreOver(t, blocked, backupOf(t, a.conn)); reason != BlockUnverified {
		t.Errorf("over a blocked database: reason %q, want %s", reason, BlockUnverified)
	}
}

func TestRestoreWithForkedOwnStreamBlocksSync(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	setOwnStream(t, a.conn, a.dev.ID, db.ScopeInventory, 4, "sha256:backup")
	backup := backupOf(t, a.conn)
	setOwnStream(t, a.conn, a.dev.ID, db.ScopeInventory, 4, "sha256:current")
	if _, reason := restoreOver(t, a.conn, backup); reason != BlockStreamMismatch {
		t.Errorf("reason %q, want %s", reason, BlockStreamMismatch)
	}
}

func TestRestoreFromOtherDeviceBlocksSync(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	backup := backupOf(t, a.conn)
	if _, err := a.conn.Exec(`UPDATE sync_device SET device_id = 'someone-else'`); err != nil {
		t.Fatal(err)
	}
	if _, reason := restoreOver(t, a.conn, backup); reason != BlockOtherDevice {
		t.Errorf("reason %q, want %s", reason, BlockOtherDevice)
	}
}

func TestIncompatibleACL(t *testing.T) {
	trusted := &RestoreMarks{ClubID: "c", RootSignPub: "r", DeviceID: "d", ACLVersion: 2, ACLHash: "h2"}
	extends := &RestoreMarks{ClubID: "c", RootSignPub: "r", DeviceID: "d", ACLVersion: 3,
		ACL: []markACL{{Version: 1, Hash: "h1"}, {Version: 2, Hash: "h2"}, {Version: 3, Hash: "h3"}}}
	if r := incompatible(trusted, extends); r != "" {
		t.Errorf("newer chain extending the trusted one: %s", r)
	}
	forked := &RestoreMarks{ClubID: "c", RootSignPub: "r", DeviceID: "d", ACLVersion: 3,
		ACL: []markACL{{Version: 1, Hash: "h1"}, {Version: 2, Hash: "x2"}, {Version: 3, Hash: "x3"}}}
	if r := incompatible(trusted, forked); r != BlockACLMismatch {
		t.Errorf("newer chain on another branch: %q", r)
	}
	otherRoot := &RestoreMarks{ClubID: "c", RootSignPub: "other", DeviceID: "d"}
	if r := incompatible(trusted, otherRoot); r != BlockOtherClub {
		t.Errorf("other root key: %q", r)
	}
}

func TestCarryOverFailureChangesNothing(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	prev, err := ReadPreviousSyncState(ctx, a.conn)
	if err != nil {
		t.Fatal(err)
	}
	restored, _ := restoreOver(t, nil, backupOf(t, a.conn))
	before := queryString(t, restored, `SELECT group_concat(version || hash) FROM sync_acl`)
	clock := queryString(t, restored, `SELECT hlc FROM sync_device`)

	// A duplicate trusted ACL row fails after the chain was deleted and the
	// clock raised: the transaction must leave everything as it was.
	prev.HLC = hlc.Timestamp{MS: 1 << 46}.String()
	prev.Trusted.ACL = append(prev.Trusted.ACL, prev.Trusted.ACL[0])
	if _, err := CarryOverSyncState(ctx, restored, prev); err == nil {
		t.Fatal("carry-over of a broken ACL row succeeded")
	}
	if got := queryString(t, restored, `SELECT group_concat(version || hash) FROM sync_acl`); got != before {
		t.Errorf("ACL chain changed: %s", got)
	}
	if got := queryString(t, restored, `SELECT hlc FROM sync_device`); got != clock {
		t.Errorf("clock changed: %s", got)
	}
	if r, _ := SyncBlocked(ctx, restored); r != BlockUnverified {
		t.Errorf("block reason changed: %q", r)
	}

	// Remembered marks that cannot be read make the restore fail instead of
	// being ignored.
	if _, err := restored.Exec(`INSERT INTO sync_restore_marks (id, marks) VALUES (1, 'not json')`); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPreviousSyncState(ctx, restored); err == nil {
		t.Error("unreadable remembered marks were ignored")
	}
}
