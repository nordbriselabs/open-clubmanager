package club

import (
	"bytes"
	"errors"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// These tests cover who gets the key of a lost branch once the chosen one
// skips its epoch (§9, ADR 0009, section 5).

// emptyEpoch2 deletes the key files of epoch 2 of every scope, but not those
// for the recipients in keep.
func (s *forkSetup) emptyEpoch2(keep ...string) {
	s.t.Helper()
	for _, sc := range db.Scopes {
		for p := range s.snapshotOf(layout.KeysDir + string(sc) + "/2/") {
			if e, ok := layout.Parse(p); ok && slices.Contains(keep, e.Recipient) {
				continue
			}
			if err := s.mem.Delete(ctx, p); err != nil {
				s.t.Fatal(err)
			}
		}
	}
}

// a revokes the admin c in a version that loses. Others may have written with
// its new keys, so neither c nor a device admitted later gets them when the
// chosen branch skips their epoch. The others get them again.
func TestLostKeyOnlyForReadersOfTheLostBranch(t *testing.T) {
	for _, tc := range []struct {
		name    string
		crashed bool // a crashed after publishing, and no file of the epoch is left
		deleted bool // only the file for root is left
		forged  bool // c signed a version with the same key checks that keeps it
	}{
		{name: "files still there"},
		{name: "files gone", deleted: true},
		{name: "files gone after a crash", crashed: true},
		{name: "c signs itself back", deleted: true, forged: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newForkSetup(t)
			d := s.joins(s.a, "d")
			for _, n := range []*node{s.a, s.b, s.c} {
				n.refresh()
			}
			base := s.a.club.Head()
			if tc.crashed {
				s.a.club.tr = &crashAfterACL{Transport: s.mem}
			}
			if _, err := s.a.club.Revoke(ctx, s.c.dev.ID, nil); errors.Is(err, errCrash) != tc.crashed || err != nil && !tc.crashed {
				t.Fatalf("setup: %v", err)
			}
			y := s.signed(s.c, base, 7, nil)
			s.publish(y)
			s.a.reopen()
			s.a.refresh()
			tips := s.a.club.Fork().Tips
			x := tips[slices.IndexFunc(tips, func(tip *acl.Tip) bool { return tip.Author == s.a.dev.ID })].Version
			if tc.forged {
				s.publish(s.signed(s.c, base, 8, startsEpoch2(db.Scopes, func(sc db.Scope) string { return x.KeyChecks[sc][1] })))
				s.a.refresh()
			}
			s.a.recover(s.kit, y.Hash())
			if tc.crashed {
				s.emptyEpoch2()
			} else if tc.deleted {
				s.emptyEpoch2(layout.RootRecipient)
			}

			if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil, AcceptUnknown(db.Scopes...)); err != nil {
				t.Fatal(err)
			}
			head := s.a.club.Head()
			if head.Epochs[core] != 3 || head.KeyChecks[core][1] != x.KeyChecks[core][1] {
				t.Fatalf("setup: epoch %d, or the lost key is not named", head.Epochs[core])
			}
			s.noKeyFor(s.c, x, db.Scopes...)
			for _, id := range []string{s.a.dev.ID, d.dev.ID, layout.RootRecipient} {
				if _, err := s.mem.Get(ctx, layout.KeyPath(core, 2, id)); err != nil {
					t.Errorf("no file of the lost key for %s: %v", id, err)
				}
			}

			// c does without the key, also as an admin, and so does whoever is
			// admitted later, by either admin or with the kit.
			s.currentKey([]*node{s.a, s.c, d}, s.b)
			e, f := s.joins(s.a, "e"), s.joins(s.c, "f")
			g := newNode(t, "g", s.mem)
			var err error
			if g.club, _, err = RecoverNew(ctx, g.conn, g.dev, s.mem, s.kit, "G", "PC", ""); err != nil {
				t.Fatal(err)
			}
			for _, n := range []*node{s.c, e, f, g} {
				s.noKeyFor(n, x, db.Scopes...)
				if r := n.refresh(); len(r.MissingKeys)+len(r.BadKeys) != 0 {
					t.Errorf("%s: missing %v, bad %v", n.name, r.MissingKeys, r.BadKeys)
				}
				if _, err := n.club.ScopeKey(ctx, core, 2); !errors.Is(err, ErrMissingKey) {
					t.Errorf("%s has the lost key: %v", n.name, err)
				}
			}
			s.currentKey([]*node{s.a, s.c, d, e, f, g}, s.b)
		})
	}
}

// c could read finance on the branch that lost, not on the chosen one. The key
// it drafted there stays also when the chosen branch skips the epoch and names
// that key: c's own changes may need it, and no file in the folder has it for
// c. The key of an epoch in use is not kept.
func TestDraftReadableOnLostBranchStaysWhenSkipped(t *testing.T) {
	const fin = db.ScopeFinance
	s := newForkSetup(t)
	d := s.joins(s.a, "d")
	s.c.refresh()
	base := s.a.club.Head()
	s.c.club.tr = &crashAfterACL{Transport: s.mem}
	if _, err := s.c.club.Revoke(ctx, d.dev.ID, nil); !errors.Is(err, errCrash) {
		t.Fatalf("setup: %v", err)
	}
	s.c.club.tr = s.mem
	s.a.refresh() // a follows c's version and gets its keys
	lost := s.a.club.Head()
	key := s.a.key(fin, 2)
	rival := s.signed(s.a, base, 1<<41+1, func(a *acl.ACL) { a.Device(s.c.dev.ID).Role = acl.RoleCoach })
	s.publish(rival)
	s.a.refresh()
	// c has the current key of finance and may not read it any more, so this
	// starts a new epoch (ADR 0012) and skips the lost one.
	s.a.recover(s.kit, rival.Hash())
	s.emptyEpoch2()
	head := s.a.club.Head()
	check := lost.KeyChecks[fin][1]
	if !SkippedEpoch(s.a.club.Chain(), fin, 2) || head.KeyChecks[fin][1] != check || head.Perm(s.c.dev.ID, fin).CanRead() {
		t.Fatal("setup: the chosen branch does not skip the epoch with the lost key")
	}

	// Finance 1 was in use on both branches.
	w, err := keys.Wrap(s.a.key(fin, 1), s.c.dev.AgeRecipient())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.c.conn.Exec(`DELETE FROM sync_keys WHERE scope = ?`, fin); err != nil {
		t.Fatal(err)
	}
	if _, err := s.c.conn.Exec(`INSERT INTO sync_key_drafts (scope, epoch, wrapped) VALUES (?, 1, ?)`, fin, w); err != nil {
		t.Fatal(err)
	}

	s.c.reopen()
	for range 2 {
		s.c.refresh()
		if s.c.club.Head().Sum != head.Sum {
			t.Fatal("setup: c does not follow the chosen branch")
		}
		if k, err := s.c.club.LostKey(ctx, fin, 2, check); err != nil || !bytes.Equal(k, key) {
			t.Errorf("the key of the lost branch is gone: %v", err)
		}
		if n := queryInt(t, s.c.conn, `SELECT COUNT(*) FROM sync_key_drafts WHERE scope = 'finance' AND epoch = 1`); n != 0 {
			t.Error("the drafted key of an epoch in use is kept")
		}
	}
}
