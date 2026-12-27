package club

import (
	"bytes"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
)

// These tests cover a restore where the replaced database and the backup hold
// different keys of the same epoch (§8.4, ADR 0009, section 5).

// twoKeys is a device d with a backup from branch y, while its database is on
// branch x. Both branches started epoch 2 with different keys, and the folder
// holds no file for d with the one of y.
type twoKeys struct {
	*forkSetup
	d      *node
	x, y   *acl.Version
	backup string
	kx, ky []byte // K(members.core, 2) of the two branches
}

// newTwoKeys lets d follow y and make a backup. Then its database file is
// replaced by an older copy from outside the app, which follows x. The fork is
// still open.
func newTwoKeys(t *testing.T) *twoKeys {
	t.Helper()
	older := ""
	s, d, _, x, y := sameEpoch(t, func(string) bool { return false }, func(d *node) { older = backupOf(t, d.conn) })
	k := &twoKeys{forkSetup: s, d: d, x: x, y: y, ky: d.key(core, 2), backup: backupOf(t, d.conn)}
	conn, err := db.Open(ctx, older)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	d.conn = conn
	d.reopen()
	s.remove(y)
	d.refresh()
	d.mustFollow(x)
	s.publish(y)
	k.kx = d.key(core, 2)
	if bytes.Equal(k.kx, k.ky) {
		t.Fatal("setup: the branches have the same key")
	}
	if _, err := d.club.LostKey(ctx, core, 2, y.KeyChecks[core][1]); !errors.Is(err, ErrMissingKey) {
		t.Fatalf("setup: the key is not only in the backup: %v", err)
	}
	return k
}

// restore restores the backup over d's database.
func (k *twoKeys) restore() {
	k.t.Helper()
	conn, reason := restoreOver(k.t, k.d.conn, k.backup)
	if reason != "" {
		k.t.Fatalf("blocked: %s", reason)
	}
	k.d.conn = conn
	k.d.reopen()
}

// wantBoth checks that d uses the key of chosen and still has the one of lost.
func (k *twoKeys) wantBoth(when string, chosen, lost *acl.Version) {
	k.t.Helper()
	key := map[*acl.Version][]byte{k.x: k.kx, k.y: k.ky}
	if got, err := k.d.club.ScopeKey(ctx, core, 2); err != nil || !bytes.Equal(got, key[chosen]) {
		k.t.Errorf("%s: the key of the chosen branch is not in use: %v", when, err)
	}
	if got, err := k.d.club.LostKey(ctx, core, 2, lost.KeyChecks[core][1]); err != nil || !bytes.Equal(got, key[lost]) {
		k.t.Errorf("%s: the key of the other branch is lost: %v", when, err)
	}
}

// The key only the backup has is kept beside the one of the replaced database,
// also after more syncs, a restart and another restore.
func TestRestoreKeepsBothKeysOfAnEpoch(t *testing.T) {
	k := newTwoKeys(t)
	k.a.refresh()
	k.a.recover(k.kit, k.x.Hash())
	k.d.refresh()
	k.restore()
	k.wantBoth("before the first sync", k.x, k.y)
	for range 2 {
		if r := k.d.refresh(); len(r.BadKeys)+len(r.MissingKeys) != 0 {
			t.Errorf("bad keys %v, missing %v", r.BadKeys, r.MissingKeys)
		}
	}
	k.d.reopen()
	k.wantBoth("after syncs", k.x, k.y)

	// Now the replaced database is the one that has both.
	k.restore()
	k.d.refresh()
	k.wantBoth("after another restore", k.x, k.y)
}

// keyRows returns every scope key conn holds, with the table.
func keyRows(t *testing.T, conn *sql.DB) string {
	t.Helper()
	return queryString(t, conn, `SELECT group_concat(row, ' ') FROM (
		SELECT 'key ' || scope || epoch || hex(wrapped) AS row FROM sync_keys
		UNION ALL SELECT 'draft ' || scope || epoch || hex(wrapped) FROM sync_key_drafts
		UNION ALL SELECT 'spare ' || scope || epoch || draft || hex(wrapped) FROM sync_spare_keys ORDER BY row)`)
}

// If the keys cannot be written, the restore fails as a whole: the replaced
// database, which stays in use, and the restored one are as before.
func TestRestoreKeysFailureChangesNothing(t *testing.T) {
	for name, trigger := range map[string]string{
		"spare key": `CREATE TRIGGER broken BEFORE INSERT ON sync_spare_keys BEGIN SELECT RAISE(ABORT, 'keys broken'); END`,
		"key":       `CREATE TRIGGER broken BEFORE UPDATE ON sync_keys BEGIN SELECT RAISE(ABORT, 'keys broken'); END`,
	} {
		t.Run(name, func(t *testing.T) {
			k := newTwoKeys(t)
			restored, err := db.Open(ctx, k.backup)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { restored.Close() })
			if _, err := restored.Exec(trigger); err != nil {
				t.Fatal(err)
			}
			prev, err := ReadPreviousSyncState(ctx, k.d.conn)
			if err != nil {
				t.Fatal(err)
			}
			replaced, backup := keyRows(t, k.d.conn), keyRows(t, restored)
			if _, err := CarryOverSyncState(ctx, restored, prev); err == nil || !strings.Contains(err.Error(), "keys broken") {
				t.Fatalf("carry-over: %v", err)
			}
			if keyRows(t, k.d.conn) != replaced || keyRows(t, restored) != backup {
				t.Error("the keys changed")
			}
			if head := queryString(t, restored, `SELECT acl_hash FROM sync_club`); head != k.y.Hash() {
				t.Errorf("the restored database is at %s", head)
			}
			k.d.reopen()
			k.d.refresh()
			if !bytes.Equal(k.d.key(core, 2), k.kx) {
				t.Error("the replaced database cannot be used any more")
			}
		})
	}
}

// If the two keys cannot change places, none is lost, and the next refresh does
// it.
func TestSpareKeySwapFails(t *testing.T) {
	k := newTwoKeys(t)
	k.restore()
	k.a.refresh()
	k.a.recover(k.kit, k.y.Hash())
	before := keyRows(t, k.d.conn)
	if _, err := k.d.conn.Exec(`CREATE TRIGGER broken BEFORE DELETE ON sync_spare_keys BEGIN SELECT RAISE(ABORT, 'keys broken'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := k.d.club.Refresh(ctx); err == nil || !strings.Contains(err.Error(), "keys broken") {
		t.Fatalf("refresh: %v", err)
	}
	if keyRows(t, k.d.conn) != before {
		t.Error("the keys changed")
	}
	if _, err := k.d.conn.Exec(`DROP TRIGGER broken`); err != nil {
		t.Fatal(err)
	}
	k.d.refresh()
	k.wantBoth("after the repeated refresh", k.y, k.x)
}

// The backup holds a drafted key of a scope the device may not read, and the
// replaced database another draft of that epoch. The first one is not kept as a
// spare key either (see TestRestoreLeavesNoKeyWithoutReadRight).
func TestRestoreKeepsNoSpareKeyWithoutReadRight(t *testing.T) {
	const drafts = `SELECT COUNT(*) FROM sync_key_drafts WHERE scope = 'finance'`
	const spares = `SELECT COUNT(*) FROM sync_spare_keys WHERE scope = 'finance'`
	s := lostAfterCrash(t)
	backup := backupOf(t, s.c.conn)
	epoch := queryInt(t, s.c.conn, `SELECT epoch FROM sync_key_drafts WHERE scope = 'finance'`)
	s.c.reopen()
	s.c.refresh()
	other, err := keys.New()
	if err != nil {
		t.Fatal(err)
	}
	w, err := keys.Wrap(other, s.c.dev.AgeRecipient())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.c.conn.Exec(`INSERT INTO sync_key_drafts (scope, epoch, wrapped) VALUES ('finance', ?, ?)`, epoch, w); err != nil {
		t.Fatal(err)
	}
	conn, reason := restoreOver(t, s.c.conn, backup)
	if reason != "" {
		t.Fatal(reason)
	}
	s.c.conn = conn
	s.c.reopen()
	if queryInt(t, conn, drafts) != 1 || queryInt(t, conn, spares) != 1 {
		t.Fatal("setup: the restored database does not hold both drafts")
	}
	s.c.refresh()
	if n := queryInt(t, conn, spares); n != 0 {
		t.Error("the key without a read right is kept")
	}
	if n := queryInt(t, conn, drafts); n != 1 {
		t.Error("the draft of an unknown version is gone")
	}
}

// A new epoch neither reuses the number of a spare key of a lost branch nor
// loses that key, also if the folder has no file of the epoch any more.
func TestSpareKeySurvivesRotation(t *testing.T) {
	s := newForkSetup(t)
	rival := s.signed(s.c, s.a.club.Head(), 1<<41+1, nil)
	s.a.club.tr = &crashAfterACL{Transport: s.mem}
	if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); !errors.Is(err, errCrash) {
		t.Fatalf("setup: %v", err)
	}
	s.a.club.tr = s.mem
	s.publish(rival)
	s.c.refresh()
	s.c.recover(s.kit, rival.Hash())
	s.a.reopen()
	s.a.refresh()
	for _, q := range []string{
		`INSERT INTO sync_spare_keys (scope, epoch, wrapped, draft) SELECT scope, epoch, wrapped, 1 FROM sync_key_drafts`,
		`DELETE FROM sync_key_drafts`,
		`DELETE FROM sync_key_files`,
	} {
		if _, err := s.a.conn.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s.emptyEpoch2()
	var w []byte
	if err := s.a.conn.QueryRow(`SELECT wrapped FROM sync_spare_keys WHERE scope = ? AND epoch = 2`, core).Scan(&w); err != nil {
		t.Fatal(err)
	}
	spare, err := keys.Unwrap(w, s.a.dev.Age)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.a.refresh()
	check := keys.Check(core, 2, spare)
	if head := s.a.club.Head(); head.Epochs[core] != 3 || head.KeyChecks[core][1] != check {
		t.Errorf("epoch %d, or the skipped one names another key", head.Epochs[core])
	}
	if k, err := s.a.club.LostKey(ctx, core, 2, check); err != nil || !bytes.Equal(k, spare) {
		t.Errorf("the spare key is lost: %v", err)
	}
	s.currentKey([]*node{s.a, s.c}, s.b)
}

// If the root key chooses the branch of the backup, its key is used, although
// the folder has no file with it for this device.
func TestRestoredKeyIsUsedOnItsBranch(t *testing.T) {
	k := newTwoKeys(t)
	k.d.refresh()
	k.restore()
	k.a.refresh()
	k.a.recover(k.kit, k.y.Hash())
	for range 2 {
		if r := k.d.refresh(); len(r.BadKeys)+len(r.MissingKeys) != 0 {
			t.Errorf("bad keys %v, missing %v", r.BadKeys, r.MissingKeys)
		}
	}
	k.wantBoth("after the decision", k.y, k.x)
	if check := keys.Check(core, 2, k.ky); k.d.club.Head().KeyChecks[core][1] != check {
		t.Fatal("setup: d is not on the branch of the backup")
	}
}
