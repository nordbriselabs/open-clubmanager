package club

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// These tests cover who gets a key this device drafted for a version it does
// not know any more, and copies for an admin that was removed on another branch
// (§9, ADR 0009, section 5).

// vanishedRevocation lets a crash right after it published the revocation of c.
// b follows that version, x, and may write with its keys. Then x vanishes from
// the folder before a sees it: a takes it for an aborted attempt.
func vanishedRevocation(t *testing.T) (s *forkSetup, d *node, x *acl.Version) {
	t.Helper()
	s = newForkSetup(t)
	d = s.joins(s.a, "d")
	for _, n := range []*node{s.a, s.b, s.c} {
		n.refresh()
	}
	base := s.a.club.Head()
	s.a.club.tr = &crashAfterACL{Transport: s.mem}
	if _, err := s.a.club.Revoke(ctx, s.c.dev.ID, nil); !errors.Is(err, errCrash) {
		t.Fatalf("setup: %v", err)
	}
	s.b.refresh()
	x = s.b.club.Head()
	s.remove(x)
	s.a.reopen()
	s.a.refresh()
	if s.a.club.Fork() != nil || s.a.club.Head().Sum != base.Sum || x.Epochs[core] != 2 {
		t.Fatal("setup: a knows its version")
	}
	return s, d, x
}

// The key of the vanished version is named for the skipped epoch, but only the
// devices it was written for before get it, neither c nor one admitted later.
func TestDraftOfUnknownVersionOnlyForItsRecipients(t *testing.T) {
	for name, deleted := range map[string]bool{"files still there": false, "only the file for root left": true} {
		t.Run(name, func(t *testing.T) {
			s, d, x := vanishedRevocation(t)
			if deleted {
				s.emptyEpoch2(layout.RootRecipient)
			}
			if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil, AcceptUnknown(db.Scopes...)); err != nil {
				t.Fatal(err)
			}
			head := s.a.club.Head()
			if head.Epochs[core] != 3 || head.KeyChecks[core][1] != x.KeyChecks[core][1] {
				t.Fatalf("setup: epoch %d, or the drafted key is not named", head.Epochs[core])
			}
			s.noKeyFor(s.c, x, db.Scopes...)
			for _, id := range []string{s.a.dev.ID, d.dev.ID, layout.RootRecipient} {
				if _, err := s.mem.Get(ctx, layout.KeyPath(core, 2, id)); err != nil {
					t.Errorf("no file of the drafted key for %s: %v", id, err)
				}
			}
			e := s.joins(s.a, "e")
			s.noKeyFor(e, x, db.Scopes...)
			for _, n := range []*node{s.c, e} {
				if r := n.refresh(); len(r.MissingKeys)+len(r.BadKeys) != 0 {
					t.Errorf("%s: missing %v, bad %v", n.name, r.MissingKeys, r.BadKeys)
				}
			}
			// c can still admit readers.
			s.currentKey([]*node{s.a, s.c, d, e, s.joins(s.c, "f")}, s.b)
		})
	}
}

// The device has no record of whom it wrote the key of the vanished version
// for, e.g. because an app version from before sync_key_recipients made the
// attempt. Then only root and the device itself get the key when the epoch is
// skipped, and no reader admitted later does either.
func TestDraftOfUnknownVersionWithoutRecord(t *testing.T) {
	s, d, x := vanishedRevocation(t)
	if _, err := s.a.conn.Exec(`DELETE FROM sync_key_recipients`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil, AcceptUnknown(db.Scopes...)); err != nil {
		t.Fatal(err)
	}
	head := s.a.club.Head()
	if head.Epochs[core] != 3 || head.KeyChecks[core][1] != x.KeyChecks[core][1] {
		t.Fatalf("setup: epoch %d, or the drafted key is not named", head.Epochs[core])
	}
	if _, err := s.mem.Get(ctx, layout.KeyPath(core, 2, layout.RootRecipient)); err != nil {
		t.Errorf("no file of the drafted key for root: %v", err)
	}
	// d has its file of the attempt; nobody else got one.
	e := s.joins(s.a, "e")
	for _, n := range []*node{s.c, e} {
		s.noKeyFor(n, x, db.Scopes...)
	}
	if r := e.refresh(); len(r.MissingKeys)+len(r.BadKeys) != 0 {
		t.Errorf("e: missing %v, bad %v", r.MissingKeys, r.BadKeys)
	}
	s.currentKey([]*node{s.a, s.c, d, e}, s.b)
}

// The same for a scope the author may no longer read: it gets no new file of
// the key, so it stores that it has the key. If that fails, no version is
// published.
func TestDraftOfUnknownVersionWithoutReadRight(t *testing.T) {
	s, _, x := vanishedRevocation(t)
	if _, err := s.a.conn.Exec(`DELETE FROM sync_key_recipients`); err != nil {
		t.Fatal(err)
	}
	s.withoutFinance(s.a)
	const finance = db.ScopeFinance
	if s.a.club.Head().Perm(s.a.dev.ID, finance).CanRead() || x.Epochs[finance] != 2 {
		t.Fatal("setup: a may read finance, or the vanished version started no epoch there")
	}
	before := s.a.club.Head()
	if _, err := s.a.conn.Exec(`CREATE TRIGGER no_record BEFORE INSERT ON sync_key_recipients BEGIN SELECT RAISE(ABORT, 'no record'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil, AcceptUnknown(db.Scopes...)); err == nil || !strings.Contains(err.Error(), "no record") {
		t.Fatalf("revocation without a record: %v", err)
	}
	if s.a.refresh(); s.a.club.Head().Sum != before.Sum {
		t.Fatal("a version was published without the record")
	}
	if _, err := s.a.conn.Exec(`DROP TRIGGER no_record`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil, AcceptUnknown(db.Scopes...)); err != nil {
		t.Fatal(err)
	}
	head := s.a.club.Head()
	if head.Epochs[finance] != 3 || head.KeyChecks[finance][1] != x.KeyChecks[finance][1] {
		t.Fatalf("setup: epoch %d, or the drafted key is not named", head.Epochs[finance])
	}
	if n := queryInt(t, s.a.conn, `SELECT COUNT(*) FROM sync_key_recipients WHERE scope = 'finance' AND key_check = ? AND recipient = ? AND found = 0`,
		x.KeyChecks[finance][1], s.a.dev.ID); n != 1 {
		t.Errorf("%d records that a has the key", n)
	}
	s.noKeyFor(s.c, x, finance)
}

// All recipients of the vanished version remain and its files are still there,
// but c, which it removed, reads too. c could read in the version the attempt
// was made on and got no file, so the key does not become a current one: the
// epoch is skipped, and only the recipients of the attempt keep its key.
func TestDraftOfUnknownVersionUsedAgain(t *testing.T) {
	s, d, x := vanishedRevocation(t)
	g := s.joins(s.a, "g")
	if err := s.revoked(s.a, g)(); err != nil {
		t.Fatal(err)
	}
	head := s.a.club.Head()
	if head.Epochs[core] != 3 || head.KeyChecks[core][1] != x.KeyChecks[core][1] {
		t.Errorf("epoch %d, or the drafted key is not named", head.Epochs[core])
	}
	e := s.joins(s.a, "e")
	for _, n := range []*node{s.c, g, e} {
		s.noKeyFor(n, x, db.Scopes...)
	}
	for _, id := range []string{s.a.dev.ID, s.b.dev.ID, d.dev.ID, layout.RootRecipient} {
		if _, err := s.mem.Get(ctx, layout.KeyPath(core, 2, id)); err != nil {
			t.Errorf("no file of the drafted key for %s: %v", id, err)
		}
	}
	s.currentKey([]*node{s.a, s.c, d, e}, g) // b follows x
}

// Repeating the vanished revocation uses its key again, also for a device
// admitted since, which could not read when the attempt was made (ADR 0011).
func TestDraftOfUnknownVersionForLaterReader(t *testing.T) {
	s, d, x := vanishedRevocation(t)
	e := s.joins(s.a, "e")
	if err := s.revoked(s.a, s.c)(); err != nil {
		t.Fatal(err)
	}
	head := s.a.club.Head()
	if head.Epochs[core] != 2 || head.KeyChecks[core][1] != x.KeyChecks[core][1] {
		t.Fatalf("epoch %d, or not the key of the attempt", head.Epochs[core])
	}
	s.noKeyFor(s.c, x, db.Scopes...)
	s.currentKey([]*node{s.a, d, e}, s.c)
}

// withoutRole returns the change that takes every right from the devices.
func (s *forkSetup) withoutRole(n *node, from ...*node) func() error {
	return func() error {
		n.club.mu.Lock()
		defer n.club.mu.Unlock()
		_, err := n.club.mutate(ctx, nil, "", nil, func(next *acl.ACL) error {
			next.Roles["none"] = acl.Role{}
			for _, d := range from {
				next.Device(d.dev.ID).Role = "none"
			}
			return nil
		})
		return err
	}
}

// An attempt that is used again is an attempt of the version it follows then:
// a device admitted between the two that the second one left out gets no key,
// though the second one wrote no new file.
func TestAttemptUsedAgainFollowsLaterVersion(t *testing.T) {
	s := newForkSetup(t)
	key := s.aborted(s.a, core, 2, s.revoked(s.a, s.c))
	e := s.joins(s.a, "e")
	if again := s.aborted(s.a, core, 2, s.withoutRole(s.a, s.c, e)); !bytes.Equal(key, again) {
		t.Fatal("setup: the attempt was not used again")
	}
	if err := s.revoked(s.a, s.c)(); err != nil {
		t.Fatal(err)
	}
	s.wantEpoch(s.a.club.Head(), core, 3, key, false)
	s.currentKey([]*node{s.a, s.b, e}, s.c)
	if s.a.club.Head().KeyChecks[core][1] != keys.Check(core, 2, key) {
		t.Fatal("setup: the skipped epoch names another key")
	}
	if _, err := s.mem.Get(ctx, layout.KeyPath(core, 2, e.dev.ID)); !errors.Is(err, transport.ErrNotExist) {
		t.Errorf("e got a file of the skipped key: %v", err)
	}
}

// The attempt left out e, which only the losing branch admitted. The chosen
// branch needs a new epoch because e may have the current key (ADR 0012). It
// does not list e, so with the files used again nothing would tell any more
// that the key was kept from e: they are not.
func TestAttemptLeftOutReaderOfLosingBranch(t *testing.T) {
	s := newForkSetup(t)
	e := s.joins(s.a, "e")
	key := s.aborted(s.a, core, 2, s.revoked(s.a, e))
	rival := s.signed(s.c, s.base, 7, nil)
	s.publish(rival)
	s.a.refresh()
	v := s.a.recover(s.kit, rival.Hash())
	if v.Device(e.dev.ID) != nil {
		t.Fatal("setup: e is on the chosen branch")
	}
	s.wantEpoch(v, core, 3, key, false)
	s.currentKey([]*node{s.a, s.b, s.c})
}

// If the version an attempt is made on cannot be stored, no version is
// published, neither by the first attempt nor when its files are used again.
func TestAttemptVersionNotStored(t *testing.T) {
	for name, tc := range map[string]struct {
		trigger string
		again   bool
	}{
		"first attempt": {trigger: `BEFORE INSERT ON sync_key_files WHEN NEW.base_acl_hash IS NOT NULL`},
		"used again":    {trigger: `BEFORE UPDATE OF base_acl_hash ON sync_key_files`, again: true},
	} {
		t.Run(name, func(t *testing.T) {
			s := newForkSetup(t)
			if tc.again {
				s.aborted(s.a, core, 2, s.revoked(s.a, s.c))
			}
			if _, err := s.a.conn.Exec(`CREATE TRIGGER no_version ` + tc.trigger + ` BEGIN SELECT RAISE(ABORT, 'no version'); END`); err != nil {
				t.Fatal(err)
			}
			files := s.snapshotOf("")
			if err := s.revoked(s.a, s.c)(); err == nil || !strings.Contains(err.Error(), "no version") {
				t.Fatalf("revocation: %v", err)
			}
			s.unchanged(files)
			if s.a.refresh(); s.a.club.Head().Sum != s.base.Sum {
				t.Fatal("a version was published")
			}
			if _, err := s.a.conn.Exec(`DROP TRIGGER no_version`); err != nil {
				t.Fatal(err)
			}
			if err := s.revoked(s.a, s.c)(); err != nil {
				t.Fatal(err)
			}
			s.currentKey([]*node{s.a, s.b}, s.c)
		})
	}
}

// A key that is new when its epoch is skipped goes to every reader, also when
// the change is repeated after its files were written, and to later ones: old
// app versions need it.
func TestNewKeyOfSkippedEpochGoesToAllReaders(t *testing.T) {
	const foreign = "0197f000-0000-7000-8000-000000000001"
	s := newForkSetup(t)
	for _, sc := range db.Scopes {
		s.mem.Put(layout.KeyPath(sc, 2, foreign), []byte("foreign"))
	}
	abort := errors.New("aborted")
	s.a.club.tr = &failBefore{Transport: s.mem, part: layout.ACLDir, fn: func(string) error { return abort }}
	if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); !errors.Is(err, abort) {
		t.Fatalf("setup: %v", err)
	}
	s.a.club.tr = s.mem
	s.emptyEpoch2(foreign)
	if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	if !SkippedEpoch(s.a.club.Chain(), core, 2) {
		t.Fatal("setup: epoch 2 is not skipped")
	}
	e, f := s.joins(s.a, "e"), s.joins(s.a, "f")
	for _, n := range []*node{s.a, s.c, e, f} {
		if _, err := s.mem.Get(ctx, layout.KeyPath(core, 2, n.dev.ID)); err != nil {
			t.Errorf("no file for %s: %v", n.name, err)
		}
	}
}

// The kit chooses the version of the removed admin c on the device that removed
// it. That version names the same new keys as the removal. If a third version
// names others, c gets a copy of the key of the epoch its removal started, a
// known limit (ADR 0009, section 5). Without one nobody writes copies, and on
// the branch with the removal c gets none.
func TestKitChoosesVersionOfRemovedAdmin(t *testing.T) {
	for _, tc := range []struct {
		name                string
		third, removal, get bool
	}{
		{name: "third version", third: true, get: true},
		{name: "same key on both branches"},
		{name: "branch with the removal", third: true, removal: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newForkSetup(t)
			x, err := s.a.club.Revoke(ctx, s.c.dev.ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			other := func(sc db.Scope) string { return keys.Check(sc, 2, bytes.Repeat([]byte{1}, keys.Size)) }
			branch := s.signed(s.c, s.base, 7, startsEpoch2(db.Scopes, func(sc db.Scope) string {
				if x.Epochs[sc] < 2 {
					return other(sc)
				}
				return x.KeyChecks[sc][1]
			}))
			s.publish(branch)
			if tc.third {
				s.publish(s.signed(s.c, s.base, 8, startsEpoch2(db.Scopes, other)))
			}
			if s.a.refresh(); s.a.club.Fork() == nil || s.a.club.Head().Sum != x.Sum {
				t.Fatal("setup: a does not know the removal, or sees no fork")
			}
			if tc.removal {
				branch = x
			}
			s.a.recover(s.kit, branch.Hash())
			for range 2 {
				s.a.refresh()
			}
			if !tc.get {
				s.noKeyFor(s.c, x, db.Scopes...)
				return
			}
			p, err := copyPath(core, 2, s.c.dev.ID, x.KeyChecks[core][1])
			if err != nil {
				t.Fatal(err)
			}
			raw, err := s.mem.Get(ctx, p)
			if err != nil {
				t.Fatalf("the documented limit no longer holds, adapt ADR 0009, section 5: %v", err)
			}
			if k, err := keys.Unwrap(raw, s.c.dev.Age); err != nil || !bytes.Equal(k, s.a.key(core, 2)) {
				t.Errorf("the copy holds another key: %v", err)
			}
		})
	}
}

// A lost version that names the key in use and removes d is no reason to keep
// a copy from d: the branch may have parted after d rightfully got the key. So
// shareKeys must not apply the rule for skipped epochs (mayHaveSkipped).
func TestKeyCopyForReaderRemovedOnLostBranch(t *testing.T) {
	s, d, _, x, _ := sameEpoch(t, func(string) bool { return true })
	s.a.refresh()
	without := s.signed(s.a, x, 1<<41+1, func(a *acl.ACL) {
		dev := a.Device(d.dev.ID)
		dev.Status, dev.RevokedIn, dev.Cutoff = acl.StatusRevoked, a.Version, map[db.Scope]acl.Cutoff{}
		for _, sc := range db.Scopes {
			if x.Perm(d.dev.ID, sc).CanWrite() {
				dev.Cutoff[sc] = acl.Cutoff{}
			}
		}
	})
	with := s.signed(s.a, x, 1<<41+2, nil)
	s.publish(without, with)
	s.a.refresh()
	s.a.recover(s.kit, with.Hash())
	for range 2 {
		s.a.refresh()
		d.refresh()
	}
	if r := d.refresh(); len(r.BadKeys)+len(r.MissingKeys) != 0 {
		t.Errorf("d: bad keys %v, missing %v", r.BadKeys, r.MissingKeys)
	}
	s.currentKey([]*node{s.a, s.c, d}, s.b)
}
