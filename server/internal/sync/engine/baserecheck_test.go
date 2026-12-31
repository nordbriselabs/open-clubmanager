package engine

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// An app version without the rule for snapshots that lack changes (mayOmit) may
// have rebuilt a scope from one. After the update the device looks at its bases
// once (§8.3, migration 65).

// rebuildFrom rebuilds members.core of n from the snapshot at path as an app
// version without that rule did: its other checks pass.
func (n *node) rebuildFrom(path string) {
	n.t.Helper()
	defer n.eng.withKeys()()
	raw, err := n.tr.Get(ctx, path)
	if err != nil {
		n.t.Fatal(err)
	}
	en, _ := layout.Parse(path)
	chain := n.club.Chain()
	b, issue, err := n.eng.examineSnapshot(ctx, chain, en, raw, snapUse{s0: true})
	if err != nil || issue != snapUnchecked || b.accepted != baseAccepted {
		n.t.Fatalf("issue %d, base %+v, %v", issue, b, err)
	}
	b.path = path
	if err := n.eng.inTx(ctx, func(tx *sql.Tx) error {
		return n.eng.rebuildScopes(ctx, tx, chain[len(chain)-1], []db.Scope{core}, map[db.Scope]*base{core: b})
	}); err != nil {
		n.t.Fatal(err)
	}
}

// reopen opens the database of n again, which runs missing migrations.
func (n *node) reopen() {
	n.t.Helper()
	if err := n.conn.Close(); err != nil {
		n.t.Fatal(err)
	}
	conn, err := db.Open(ctx, dbPath(n.dir))
	if err != nil {
		n.t.Fatal(err)
	}
	n.t.Cleanup(func() { conn.Close() })
	n.conn, n.store = conn, store.New(conn)
	c, err := club.Open(ctx, conn, n.dev, n.tr)
	if err != nil {
		n.t.Fatal(err)
	}
	n.attach(c)
}

// before65 turns the database of n into one from before migration 65.
func (n *node) before65() {
	n.t.Helper()
	n.exec(`ALTER TABLE sync_scopes DROP COLUMN base_due`)
	n.exec(`DELETE FROM goose_db_version WHERE version_id = 65`)
}

// update restarts n with the migration.
func (n *node) update() {
	n.t.Helper()
	n.before65()
	n.reopen()
}

// basesDue returns how many bases of n are due to be checked.
func (n *node) basesDue() int {
	n.t.Helper()
	return n.count(`SELECT COUNT(*) FROM sync_scopes WHERE base_due = 1`)
}

// lacking returns a club in which d, which left the lost branch, and a, which
// never followed it, started from the snapshot at path (omitted) that lacks the
// first member. Nothing else is due, and no sync notices it.
func lacking(t *testing.T) (s *branchClub, path string, members [2]string) {
	t.Helper()
	s, paths, members := omitted(t)
	syncAll(s.a, s.d, s.b)
	for _, n := range []*node{s.a, s.d} {
		n.rebuildFrom(paths[0])
		if rep := n.sync(); len(rep.Rebuilt)+len(rep.Incomplete) != 0 {
			t.Fatalf("%s: rebuilt %v, incomplete %v", n.name, rep.Rebuilt, rep.Incomplete)
		}
		if n.has(members[0]) || !n.has(members[1]) || n.coreBase() != paths[0] {
			t.Fatalf("%s: members %v %v, base %s", n.name, n.has(members[0]), n.has(members[1]), n.coreBase())
		}
	}
	if due, done := s.d.recheck(); due != 0 || done == 0 {
		t.Fatalf("%d versions due, %d done", due, done)
	}
	if due, done := s.a.recheck(); due+done != 0 || s.a.count(`SELECT COUNT(*) FROM sync_acl_branches`) == 0 {
		t.Fatal("a does not know the lost branch, or followed it")
	}
	return s, paths[0], members
}

// The changes the base lacks come back with the first sync after the update,
// once, and an own new change stays.
func TestLackingBaseRebuiltAfterUpdate(t *testing.T) {
	t.Parallel()
	s, path, members := lacking(t)
	for _, n := range []*node{s.a, s.d} {
		own := n.member(20, "Not", "Sent").ID
		n.update()
		rep := n.sync()
		if !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 {
			t.Errorf("%s: rebuilt %v, incomplete %v", n.name, rep.Rebuilt, rep.Incomplete)
		}
		if !n.has(members[0]) || !n.has(members[1]) || !n.has(own) || n.coreBase() == path {
			t.Errorf("%s: members %v %v, own %v, base %s", n.name, n.has(members[0]), n.has(members[1]), n.has(own), n.coreBase())
		}
		if got := n.basesDue(); got != 0 {
			t.Errorf("%s: %d bases still due", n.name, got)
		}
		if rep := n.sync(); len(rep.Rebuilt) != 0 {
			t.Errorf("%s: rebuilt again: %v", n.name, rep.Rebuilt)
		}
	}
	syncAll(s.a, s.d, s.b)
	converged(t, nil, s.a, s.b, s.d)
}

// A change that could not be sent before the rebuild stays in the outbox and in
// the data, and is sent afterwards.
func TestLackingBaseKeepsUnsent(t *testing.T) {
	t.Parallel()
	s, _, members := lacking(t)
	s.d.update()
	own := s.d.member(20, "Not", "Sent").ID
	const outbox = `SELECT COUNT(*) FROM sync_outbox`
	unsent := s.d.count(outbox)
	cp, err := s.d.club.PinnedCheckpoint(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wipe := s.d.eng.withKeys()
	rep := &Report{}
	err = s.d.eng.revalidate(ctx, s.d.club.Chain(), cp, rep)
	wipe()
	if err != nil || !slices.Contains(rep.Rebuilt, core) || !s.d.has(members[0]) {
		t.Fatalf("rebuilt %v, %v", rep.Rebuilt, err)
	}
	if n := s.d.count(outbox); unsent == 0 || n != unsent || !s.d.has(own) {
		t.Errorf("%d changes in the outbox, want %d; own member %v", n, unsent, s.d.has(own))
	}
	syncAll(s.d, s.b)
	if !s.b.has(own) {
		t.Error("the change was not sent")
	}
}

// Without a usable base the scope waits: it is reported, nothing is reset, own
// changes are sent, and the check goes on after a restart.
func TestLackingBaseNoOther(t *testing.T) {
	t.Parallel()
	s, path, members := lacking(t)
	putBack := s.remove(s.a.snapshotsBy(core, s.a.dev.ID)[0])
	for _, n := range []*node{s.a, s.d} {
		n.update()
		own := n.member(20, "Own", "Change").ID
		for range 2 {
			rep := n.sync()
			if !slices.Contains(rep.Incomplete, core) || len(rep.Rebuilt) != 0 {
				t.Fatalf("%s: incomplete %v, rebuilt %v", n.name, rep.Incomplete, rep.Rebuilt)
			}
			if stored, err := PendingRebuildScopes(ctx, n.conn); err != nil || !slices.Contains(stored, core) {
				t.Errorf("%s: pending %v, %v", n.name, stored, err)
			}
			if !n.has(members[1]) || !n.has(own) || n.coreBase() != path || n.basesDue() == 0 {
				t.Fatalf("%s: member %v, own %v, base %s, %d due", n.name, n.has(members[1]), n.has(own), n.coreBase(), n.basesDue())
			}
			n.reopen()
		}
		s.b.sync()
		if !s.b.has(own) {
			t.Errorf("%s: the own change was not sent", n.name)
		}
	}
	putBack()
	syncAll(s.a, s.d, s.b)
	for _, n := range []*node{s.a, s.d} {
		if !n.has(members[0]) || n.basesDue() != 0 || len(n.pending()) != 0 {
			t.Errorf("%s: member %v, %d due, pending %+v", n.name, n.has(members[0]), n.basesDue(), n.pending())
		}
	}
	converged(t, nil, s.a, s.b, s.d)
}

// What the device proved or wrote itself under the old rule does not vouch for a
// base that is due: neither for itself nor for another snapshot with the same gap.
func TestLackingBaseVouchedByItself(t *testing.T) {
	t.Parallel()
	for _, accepted := range []string{baseProven, baseOwn} {
		t.Run(accepted, func(t *testing.T) {
			s, path, members := lacking(t)
			putBack := s.remove(s.a.snapshotsBy(core, s.a.dev.ID)[0])
			s.d.exec(`UPDATE sync_scopes SET accepted = ?, assumed = '{}' WHERE scope = ?`, accepted, core)
			if accepted == baseOwn { // d wrote both snapshots
				for _, p := range s.d.snapshotsBy(core, s.d.dev.ID) {
					raw, err := s.mem.Get(ctx, p)
					if err != nil {
						t.Fatal(err)
					}
					s.d.exec(`INSERT INTO sync_own_snapshots (path, scope, hash, assumed) VALUES (?, ?, ?, '{}')`, p, core, wire.Hash(raw))
				}
			}
			s.d.update()
			if rep := s.d.sync(); !slices.Contains(rep.Incomplete, core) || len(rep.Rebuilt) != 0 || s.d.coreBase() != path {
				t.Fatalf("incomplete %v, rebuilt %v, base %s", rep.Incomplete, rep.Rebuilt, s.d.coreBase())
			}
			putBack()
			if s.d.sync(); !s.d.has(members[0]) || s.d.basesDue() != 0 {
				t.Errorf("member %v, %d due", s.d.has(members[0]), s.d.basesDue())
			}
			if n := s.d.count(`SELECT COUNT(*) FROM sync_own_snapshots WHERE scope = ?`, core); n != 0 {
				t.Errorf("%d snapshots of the old state still vouched for", n)
			}
		})
	}
}

// A check that is interrupted, before a rebuild or where none is needed, is
// repeated after the restart.
func TestBaseCheckInterrupted(t *testing.T) {
	t.Parallel()
	s, _, members := lacking(t)
	for _, tc := range []struct {
		n       *node
		trigger string
	}{
		{s.a, `CREATE TRIGGER aborted BEFORE INSERT ON sync_scopes BEGIN SELECT RAISE(ABORT, 'aborted'); END`},
		{s.b, `CREATE TRIGGER aborted BEFORE UPDATE OF base_due ON sync_scopes BEGIN SELECT RAISE(ABORT, 'aborted'); END`},
	} {
		n := tc.n
		n.update()
		due := n.basesDue()
		own := n.member(20, "Own", "Change").ID
		n.exec(tc.trigger)
		n.refresh()
		if _, err := n.eng.Sync(ctx); err == nil {
			t.Fatalf("%s: no error", n.name)
		}
		if got := n.basesDue(); due == 0 || got != due {
			t.Errorf("%s: %d bases due, want %d", n.name, got, due)
		}
		if !n.has(members[1]) || !n.has(own) {
			t.Errorf("%s: something was lost", n.name)
		}
		n.exec(`DROP TRIGGER aborted`)
		n.reopen()
		n.sync()
		if n.basesDue() != 0 || !n.has(members[0]) || !n.has(own) || len(n.pending()) != 0 {
			t.Errorf("%s: %d due, member %v, own %v, pending %+v", n.name, n.basesDue(), n.has(members[0]), n.has(own), n.pending())
		}
	}
}

// A base that lacks nothing stays, also if its author lost the right to write
// it since.
func TestBaseCheckKeepsGoodBase(t *testing.T) {
	t.Parallel()
	s, _ := promoted(t)
	syncAll(s.a, s.d, s.b)
	// From after the fork, so that it has to be looked at.
	s.a.member(9, "After", "Fork")
	syncAll(s.a, s.d, s.b)
	base := (&voidClub{t: t, mem: s.mem}).ownSnapshot(s.a)
	raw, err := s.mem.Get(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	s.d.exec(`UPDATE sync_scopes SET snapshot = ?, hash = ?, accepted = 'accepted', assumed = NULL WHERE scope = ?`, base, wire.Hash(raw), core)
	if _, err := s.b.club.Revoke(ctx, s.a.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	syncAll(s.b, s.d)
	s.d.update()
	if got := s.d.issueOf(base); got != snapInvalid || s.d.basesDue() == 0 {
		t.Fatalf("issue %d, %d bases due", got, s.d.basesDue())
	}
	if rep := s.d.sync(); len(rep.Rebuilt)+len(rep.Incomplete) != 0 {
		t.Errorf("rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
	}
	if s.d.basesDue() != 0 || s.d.coreBase() != base {
		t.Errorf("%d due, base %s", s.d.basesDue(), s.d.coreBase())
	}
}

// While the file of the base is missing it cannot be checked: the scope waits,
// and goes on without a rebuild when the file is back.
func TestBaseCheckFileMissing(t *testing.T) {
	t.Parallel()
	s, _ := promoted(t)
	syncAll(s.a, s.b, s.d)
	s.a.update()
	putBack := s.remove(s.a.coreBase())
	if rep := s.a.sync(); !slices.Contains(rep.Incomplete, core) || len(rep.Rebuilt) != 0 {
		t.Fatalf("incomplete %v, rebuilt %v", rep.Incomplete, rep.Rebuilt)
	}
	putBack()
	if rep := s.a.sync(); len(rep.Rebuilt)+len(rep.Incomplete) != 0 {
		t.Errorf("rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
	}
	if s.a.basesDue() != 0 || len(s.a.pending()) != 0 {
		t.Errorf("%d due, pending %+v", s.a.basesDue(), s.a.pending())
	}
}

// Without a known lost branch nothing is due, whatever is missing in the folder.
func TestBaseCheckNoLostBranch(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, "board")
	s.a.update()
	if got := s.a.basesDue(); got != 0 {
		t.Errorf("%d bases due", got)
	}
	s.remove(s.a.coreBase())
	if rep := s.a.sync(); len(rep.Rebuilt)+len(rep.Incomplete) != 0 {
		t.Errorf("rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
	}
}

// The check after a branch was left covers the bases.
func TestBranchCheckCoversBases(t *testing.T) {
	t.Parallel()
	s, bad := promoted(t)
	s.d.refresh()
	s.d.update()
	if s.d.basesDue() == 0 {
		t.Fatal("nothing is due")
	}
	s.d.sync()
	s.d.wantSettled()
	if s.d.basesDue() != 0 || s.d.has(bad) {
		t.Errorf("%d bases due, c's member %v", s.d.basesDue(), s.d.has(bad))
	}
}

// A backup from before the update is checked when it is restored later.
func TestBaseCheckAfterRestore(t *testing.T) {
	t.Parallel()
	s, _, members := lacking(t)
	s.a.before65()
	backup := filepath.Join(t.TempDir(), "backup.db")
	s.a.exec(`VACUUM INTO ?`, backup)
	s.a.reopen()
	s.a.sync()
	if reason := s.a.restoreBackup(backup); reason != "" {
		t.Fatal(reason)
	}
	if s.a.has(members[0]) || s.a.basesDue() == 0 {
		t.Fatalf("member %v, %d bases due", s.a.has(members[0]), s.a.basesDue())
	}
	s.a.sync()
	if !s.a.has(members[0]) || s.a.basesDue() != 0 {
		t.Errorf("member %v, %d bases due", s.a.has(members[0]), s.a.basesDue())
	}
}
