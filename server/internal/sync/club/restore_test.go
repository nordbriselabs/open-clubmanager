package club

import (
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// insertOwnMarks stores the current marks of conn in its sync_restore_marks,
// as a database would that remembered them itself.
func insertOwnMarks(t *testing.T, conn *sql.DB, from *sql.DB) {
	t.Helper()
	m, _, err := readMarks(ctx, from)
	if err != nil || m == nil {
		t.Fatalf("marks: %v, %v", m, err)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_restore_marks (id, marks) VALUES (1, ?)`, string(raw)); err != nil {
		t.Fatal(err)
	}
}

// sealedSegment returns a segment file of deviceID with seq and prev.
func sealedSegment(t *testing.T, clubID, deviceID string, s db.Scope, seq uint64, prev *string) []byte {
	t.Helper()
	nonce, err := segment.NewNonce()
	if err != nil {
		t.Fatal(err)
	}
	ts := hlc.Timestamp{MS: 1}.String()
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	hdr := segment.Header{ClubID: clubID, DeviceID: deviceID, Scope: s, Seq: seq, Prev: prev, Epoch: 1, ACLVersion: 1,
		Schema: segment.SchemaVersion, Nonce: nonce, HLCMin: ts, HLCMax: ts}
	data, err := segment.Seal(hdr, nonce, []byte("[]"), make([]byte, 32), priv)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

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
	used, err := a.club.CreateInvite(ctx, acl.RoleCoach, "Gast Eins", 0)
	if err != nil {
		t.Fatal(err)
	}
	clubBackup := backupOf(t, a.conn)
	if _, err := a.club.CreateInvite(ctx, acl.RoleCoach, "Gast Zwei", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := a.conn.Exec(`UPDATE sync_invites SET used_at = '2026-12-01T00:00:00Z', used_by = 'dev-x' WHERE invite_id = ?`,
		wire.EncodeB64(used.ID)); err != nil {
		t.Fatal(err)
	}
	setOwnStream(t, a.conn, a.dev.ID, db.ScopeFinance, 9, "sha256:nine")

	// A backup from before the club: local mode, nothing to block.
	plain, reason := restoreOver(t, a.conn, local)
	if reason != "" {
		t.Fatalf("restore without club blocked: %s", reason)
	}
	if n := queryInt(t, plain, `SELECT COUNT(*) FROM sync_club`); n != 0 {
		t.Fatal("club appeared in a backup without club")
	}
	// The remembered marks keep the invites only with id and used state:
	// no invite secret or name stays in sync_restore_marks.
	marks := queryString(t, plain, `SELECT marks FROM sync_restore_marks`)
	if !strings.Contains(marks, wire.EncodeB64(used.ID)) {
		t.Fatalf("used invite not remembered: %s", marks)
	}
	for _, leak := range []string{`"secret"`, "Gast Eins", "Gast Zwei"} {
		if strings.Contains(marks, leak) {
			t.Errorf("remembered marks contain %s", leak)
		}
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
	// The invite used after the backup stays used. The open invite created
	// after the backup cannot be brought back without its secret.
	if queryString(t, back, `SELECT used_at FROM sync_invites WHERE invite_id = ?`, wire.EncodeB64(used.ID)) == "" {
		t.Error("used invite is open again")
	}
	if n := queryInt(t, back, `SELECT COUNT(*) FROM sync_invites`); n != 1 {
		t.Errorf("%d invites, want only the one from the backup", n)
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

// Marks a backup brings along are never trusted: otherwise a backup could
// lift its own block.
func TestMarksInClubBackupAreNotTrusted(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	setOwnStream(t, a.conn, a.dev.ID, db.ScopeFinance, 2, "sha256:two")
	insertOwnMarks(t, a.conn, a.conn)
	backup := backupOf(t, a.conn)

	first, reason := restoreOver(t, nil, backup)
	if reason != BlockUnverified {
		t.Fatalf("first restore: reason %q, want %s", reason, BlockUnverified)
	}
	if n := queryInt(t, first, `SELECT COUNT(*) FROM sync_restore_marks`); n != 0 {
		t.Error("marks that came with the backup were kept")
	}
	if _, reason := restoreOver(t, first, backup); reason != BlockUnverified {
		t.Errorf("second restore: reason %q, want %s", reason, BlockUnverified)
	}
}

func TestMarksInBackupWithoutClubAreNotTrusted(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	clubBackup := backupOf(t, a.conn)

	plainNode := newNode(t, "p", transport.NewMemory())
	insertOwnMarks(t, plainNode.conn, a.conn)
	plainBackup := backupOf(t, plainNode.conn)

	fresh := newNode(t, "f", transport.NewMemory())
	plain, reason := restoreOver(t, fresh.conn, plainBackup)
	if reason != "" {
		t.Fatalf("restore without club: %s", reason)
	}
	if n := queryInt(t, plain, `SELECT COUNT(*) FROM sync_restore_marks`); n != 0 {
		t.Error("marks that came with the backup were kept")
	}
	if _, reason := restoreOver(t, plain, clubBackup); reason != BlockUnverified {
		t.Errorf("club backup after it: reason %q, want %s", reason, BlockUnverified)
	}
}

// A backup further along than the replaced database must continue its own
// stream exactly where the replaced database stands.
func TestIncompatibleNewerOwnStream(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	dev, scope := a.dev.ID, db.ScopeMembersCore
	h3 := wire.Hash([]byte("segment 3"))
	other := wire.Hash([]byte("another segment 3"))
	trusted := &RestoreMarks{ClubID: "c", RootSignPub: "r", DeviceID: dev,
		Streams: []markStream{{Scope: string(scope), Seq: 3, Hash: &h3}}}
	newer := func(uploads ...markUpload) *RestoreMarks {
		h5 := wire.Hash([]byte("segment 5"))
		return &RestoreMarks{ClubID: "c", RootSignPub: "r", DeviceID: dev,
			Streams: []markStream{{Scope: string(scope), Seq: 5, Hash: &h5}}, Uploads: uploads}
	}
	seg4 := func(clubID string, prev *string) markUpload {
		return markUpload{Path: layout.SegmentPath(dev, scope, 4), Data: sealedSegment(t, clubID, dev, scope, 4, prev)}
	}

	if r := incompatible(trusted, newer(seg4("c", &h3))); r != "" {
		t.Errorf("pending segment 4 chaining to the trusted hash: %q", r)
	}
	for name, res := range map[string]*RestoreMarks{
		"segment 4 chains to another hash":  newer(seg4("c", &other)),
		"segment 4 of another club":         newer(seg4("x", &h3)),
		"segment 4 already uploaded":        newer(),
		"segment 4 unreadable":              newer(markUpload{Path: layout.SegmentPath(dev, scope, 4), Data: []byte("junk")}),
		"only a later segment still exists": newer(markUpload{Path: layout.SegmentPath(dev, scope, 5), Data: sealedSegment(t, "c", dev, scope, 5, &h3)}),
	} {
		if r := incompatible(trusted, res); r != BlockStreamMismatch {
			t.Errorf("%s: %q, want %s", name, r, BlockStreamMismatch)
		}
	}
	// Nothing written yet in the trusted database: any own stream continues it.
	empty := &RestoreMarks{ClubID: "c", RootSignPub: "r", DeviceID: dev, Streams: []markStream{{Scope: string(scope)}}}
	if r := incompatible(empty, newer()); r != "" {
		t.Errorf("trusted stream without segments: %q", r)
	}
}

// Own segments an older backup still wanted to upload at a seq the replaced
// database already used are dropped; the replaced database's pending uploads
// are kept.
func TestRestoreDropsOutdatedOwnUploads(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	scope := db.ScopeMembersCore
	old := layout.SegmentPath(a.dev.ID, scope, 2)
	setOwnStream(t, a.conn, a.dev.ID, scope, 2, "sha256:two")
	if _, err := a.conn.Exec(`DELETE FROM sync_uploads`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.conn.Exec(`INSERT INTO sync_uploads (path, data) VALUES (?, x'02')`, old); err != nil {
		t.Fatal(err)
	}
	backup := backupOf(t, a.conn)

	pending := layout.SegmentPath(a.dev.ID, scope, 4)
	setOwnStream(t, a.conn, a.dev.ID, scope, 4, "sha256:four")
	if _, err := a.conn.Exec(`DELETE FROM sync_uploads`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.conn.Exec(`INSERT INTO sync_uploads (path, data) VALUES (?, x'04')`, pending); err != nil {
		t.Fatal(err)
	}

	restored, reason := restoreOver(t, a.conn, backup)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if n := queryInt(t, restored, `SELECT COUNT(*) FROM sync_uploads WHERE path = ?`, old); n != 0 {
		t.Error("the backup's segment 2 would be uploaded again")
	}
	if n := queryInt(t, restored, `SELECT COUNT(*) FROM sync_uploads WHERE path = ?`, pending); n != 1 {
		t.Error("the pending segment 4 of the replaced database is lost")
	}
}

// Leaving a club or starting another one forgets remembered marks.
func TestClubChangesForgetRestoreMarks(t *testing.T) {
	tr := transport.NewMemory()
	a := newNode(t, "a", tr)
	a.create("TSV")
	marks := func(n *node) int {
		return queryInt(t, n.conn, `SELECT COUNT(*) FROM sync_restore_marks`)
	}

	m := newNode(t, "m", tr)
	insertOwnMarks(t, m.conn, a.conn)
	m.join(a.invite(acl.RoleCoach))
	if marks(m) != 0 {
		t.Error("join kept the marks of the earlier club")
	}
	insertOwnMarks(t, m.conn, a.conn)
	if err := m.club.CancelJoin(ctx); err != nil {
		t.Fatal(err)
	}
	if marks(m) != 0 {
		t.Error("cancelling the join kept the marks")
	}

	c := newNode(t, "c", transport.NewMemory())
	insertOwnMarks(t, c.conn, a.conn)
	c.create("FC")
	if marks(c) != 0 {
		t.Error("creating a club kept the marks of the earlier one")
	}
}

// A joining device whose sync is blocked can still cancel its join.
func TestBlockedJoiningDeviceCanCancel(t *testing.T) {
	tr := transport.NewMemory()
	a := newNode(t, "a", tr)
	a.create("TSV")
	m := newNode(t, "m", tr)
	m.join(a.invite(acl.RoleCoach))
	blocked, reason := restoreOver(t, nil, backupOf(t, m.conn))
	if reason != BlockUnverified {
		t.Fatalf("reason %q", reason)
	}
	c, err := Open(ctx, blocked, m.dev, tr)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.CancelJoin(ctx); err != nil {
		t.Fatalf("cancel join of a blocked device: %v", err)
	}
	if n := queryInt(t, blocked, `SELECT COUNT(*) FROM sync_club`); n != 0 {
		t.Error("club state kept after cancelling")
	}
}

// Admin actions of a blocked club fail before anything is written locally.
func TestBlockedClubAdminActionsWriteNothing(t *testing.T) {
	tr := transport.NewMemory()
	o := newNode(t, "o", tr)
	o.create("FC")
	inv, err := o.club.CreateInvite(ctx, acl.RoleCoach, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	m := newNode(t, "m", tr)
	m.join(inv.Code)

	a := newNode(t, "a", transport.NewMemory())
	a.create("TSV")
	blocked, reason := restoreOver(t, a.conn, backupOf(t, o.conn))
	if reason != BlockOtherClub {
		t.Fatalf("reason %q", reason)
	}
	c, err := Open(ctx, blocked, o.dev, tr)
	if err != nil {
		t.Fatal(err)
	}
	before := queryString(t, blocked, `SELECT group_concat(invite_id || coalesce(used_at, '')) FROM sync_invites`)

	if _, err := c.CreateInvite(ctx, acl.RoleCoach, "", 0); !errors.Is(err, ErrSyncBlocked) {
		t.Errorf("create invite: %v", err)
	}
	if err := c.WithdrawInvite(ctx, wire.EncodeB64(inv.ID)); !errors.Is(err, ErrSyncBlocked) {
		t.Errorf("withdraw invite: %v", err)
	}
	if _, err := c.Approve(ctx, m.dev.ID); !errors.Is(err, ErrSyncBlocked) {
		t.Errorf("approve: %v", err)
	}
	if err := c.RejectRequest(ctx, m.dev.ID); !errors.Is(err, ErrSyncBlocked) {
		t.Errorf("reject: %v", err)
	}
	if _, err := c.ChangeRole(ctx, m.dev.ID, acl.RoleBoard); !errors.Is(err, ErrSyncBlocked) {
		t.Errorf("change role: %v", err)
	}
	if _, err := c.ReceiveCheckpoint(ctx); !errors.Is(err, ErrSyncBlocked) {
		t.Errorf("receive checkpoint: %v", err)
	}
	if after := queryString(t, blocked, `SELECT group_concat(invite_id || coalesce(used_at, '')) FROM sync_invites`); after != before {
		t.Errorf("invites changed: %q -> %q", before, after)
	}
	if !exists(t, tr, layout.RequestPath(m.dev.ID)) {
		t.Error("the join request was touched")
	}
}
