package club

import (
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// These tests cover which device counts as the one that kept the key of a
// skipped epoch back from readers it admits later (§9, ADR 0009, section 5).

// occupyEpoch2 puts a file of nobody the club knows under epoch 2 of the scopes:
// the next rotation skips that epoch with a new key, which all readers may have.
func (s *forkSetup) occupyEpoch2(scopes ...db.Scope) {
	for _, sc := range scopes {
		s.mem.Put(layout.KeyPath(sc, 2, "0197f000-0000-7000-8000-000000000001"), []byte("foreign"))
	}
}

// wantSkippedKey checks that each of nodes has a file with the key that n's
// accepted version names for the skipped epoch 2 of sc.
func (s *forkSetup) wantSkippedKey(n *node, sc db.Scope, nodes ...*node) {
	s.t.Helper()
	if !SkippedEpoch(n.club.Chain(), sc, 2) {
		s.t.Fatalf("setup: epoch 2 of %s is not skipped", sc)
	}
	for _, r := range nodes {
		raw, err := s.mem.Get(ctx, layout.KeyPath(sc, 2, r.dev.ID))
		if err != nil {
			s.t.Errorf("no file of the skipped key for %s: %v", r.name, err)
			continue
		}
		if k, err := keys.Unwrap(raw, r.dev.Age); err != nil || keys.Verify(sc, 2, k, n.club.Head().KeyChecks[sc][1]) != nil {
			s.t.Errorf("the file for %s holds another key: %v", r.name, err)
		}
	}
}

// A device that got the key of a skipped epoch with the recovery kit did not
// keep it from anybody, so it gives it to the readers it admits. Without it they
// would lack nothing that counts, but old app versions need it.
func TestKitDeviceGivesSkippedKeyToLaterReader(t *testing.T) {
	t.Run("new device", func(t *testing.T) {
		s := newForkSetup(t)
		s.occupyEpoch2(db.Scopes...)
		if err := s.revoked(s.a, s.b)(); err != nil {
			t.Fatal(err)
		}
		k := newNode(t, "k", s.mem)
		c, _, err := RecoverNew(ctx, k.conn, k.dev, s.mem, s.kit, "K", "PC", "")
		if err != nil {
			t.Fatal(err)
		}
		k.club = c
		k.readAll()
		e := s.joins(k, "e")
		s.currentKey([]*node{s.a, s.c, k, e}, s.b)
		s.wantSkippedKey(k, core, k, e)
	})
	t.Run("device that could not read the scope", func(t *testing.T) {
		const finance = db.ScopeFinance
		s := newForkSetup(t)
		d := s.joins(s.a, "d")
		s.withoutFinance(s.c)
		s.occupyEpoch2(finance)
		if err := s.revoked(s.a, d)(); err != nil {
			t.Fatal(err)
		}
		s.c.refresh()
		s.c.recover(s.kit, "")
		e := s.joins(s.c, "e")
		s.currentKey([]*node{s.a, s.c, e}, d)
		s.wantSkippedKey(s.c, finance, s.c, e)
	})
}

// The device that drafted the key of an unknown version and kept it back goes on
// doing so when the kit lets it read the scope: also if it only stored for whom
// it wrote the key, as it does if another device skipped the epoch.
func TestKitOnAuthorKeepsKeyBack(t *testing.T) {
	const finance = db.ScopeFinance
	for name, others := range map[string]bool{"stored itself": false, "only the recipients stored": true} {
		t.Run(name, func(t *testing.T) {
			s, _, x := vanishedRevocation(t)
			s.withoutFinance(s.a)
			if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil, AcceptUnknown(db.Scopes...)); err != nil {
				t.Fatal(err)
			}
			if head := s.a.club.Head(); head.Epochs[finance] != 3 || head.KeyChecks[finance][1] != x.KeyChecks[finance][1] {
				t.Fatalf("setup: epoch %d, or the drafted key is not named", head.Epochs[finance])
			}
			if others {
				if _, err := s.a.conn.Exec(`DELETE FROM sync_key_recipients WHERE recipient = ?`, s.a.dev.ID); err != nil {
					t.Fatal(err)
				}
			}
			s.a.recover(s.kit, "")
			if !s.a.club.Head().Perm(s.a.dev.ID, finance).CanRead() {
				t.Fatal("setup: a may not read finance")
			}
			e := s.joins(s.a, "e")
			s.noKeyFor(e, x, finance)
			s.currentKey([]*node{s.a, s.c, e}, s.b)
		})
	}
}

// a got the key of epoch 2 with x, a version of c that lost. While a knows x,
// that version decides, and a reader admitted later was none there. If a does
// not know x any more, e.g. because it left x before the app stored such
// versions, nothing tells who drafted the key: a keeps it back as well. The
// reader lacks nothing: it does not wait and has every key that counts.
func TestReceivedKeyOfLostVersion(t *testing.T) {
	for name, known := range map[string]bool{"version known": true, "version unknown": false} {
		t.Run(name, func(t *testing.T) {
			s := newForkSetup(t)
			d := s.joins(s.a, "d")
			for _, n := range []*node{s.a, s.b, s.c} {
				n.refresh()
			}
			base := s.a.club.Head()
			x, err := s.c.club.Revoke(ctx, s.b.dev.ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			s.a.refresh()
			key := s.a.key(core, 2)
			rival := s.signed(d, base, 1<<41, nil)
			s.publish(rival)
			s.a.refresh()
			s.a.recover(s.kit, rival.Hash())
			s.remove(x)
			if !known {
				if _, err := s.a.conn.Exec(`DELETE FROM sync_acl_branches`); err != nil {
					t.Fatal(err)
				}
			}
			s.a.reopen()
			s.a.refresh()
			if slices.ContainsFunc(s.a.club.beside, func(v *acl.Version) bool { return v.Sum == x.Sum }) != known {
				t.Fatalf("setup: x known: %v", !known)
			}
			if n := queryInt(t, s.a.conn, `SELECT COUNT(*) FROM sync_key_recipients WHERE key_check = ?`, x.KeyChecks[core][1]); n != 0 {
				t.Fatal("setup: a wrote files of the key")
			}
			if err := s.revoked(s.a, s.b)(); err != nil {
				t.Fatal(err)
			}
			s.wantEpoch(s.a.club.Head(), core, 3, key, false)
			if s.a.club.Head().KeyChecks[core][1] != x.KeyChecks[core][1] {
				t.Fatal("setup: the skipped epoch names another key")
			}
			e := s.joins(s.a, "e")
			s.noKeyFor(e, x, db.Scopes...)
			s.currentKey([]*node{s.a, d, e}, s.b)
			if r := e.refresh(); len(r.MissingKeys)+len(r.BadKeys) != 0 {
				t.Errorf("e waits: missing %v, bad %v", r.MissingKeys, r.BadKeys)
			}
			// Nor does it need the key to admit readers itself.
			s.currentKey([]*node{s.a, d, e, s.joins(e, "f")}, s.b)
		})
	}
}
