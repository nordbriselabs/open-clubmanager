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
)

// These tests cover the new epoch that starts when a device gains write rights
// (§9, ADR 0011): its key is always new, and no attempt from before it is used
// after it.

var errAborted = errors.New("aborted")

// aborted runs change on n so that it fails between the key files and the ACL
// version, and returns the key of n's attempt for epoch e of scope sc.
func (s *forkSetup) aborted(n *node, sc db.Scope, e uint64, change func() error) []byte {
	s.t.Helper()
	n.club.tr = &failBefore{Transport: s.mem, part: "acl/", fn: func(string) error { return errAborted }}
	err := change()
	n.club.tr = s.mem
	if !errors.Is(err, errAborted) {
		s.t.Fatalf("aborted change: %v", err)
	}
	return s.attemptKey(n, sc, e)
}

// attemptKey returns the drafted key of epoch e whose files n stored.
func (s *forkSetup) attemptKey(n *node, sc db.Scope, e uint64) []byte {
	s.t.Helper()
	var w []byte
	if err := n.conn.QueryRow(`SELECT wrapped FROM sync_key_drafts WHERE scope = ? AND epoch = ?
		AND EXISTS (SELECT 1 FROM sync_key_files f WHERE f.scope = sync_key_drafts.scope AND f.epoch = sync_key_drafts.epoch)`, sc, e).Scan(&w); err != nil {
		s.t.Fatalf("%s has no attempt for %s/%d: %v", n.name, sc, e, err)
	}
	k, err := keys.Unwrap(w, n.dev.Age)
	if err != nil {
		s.t.Fatal(err)
	}
	return k
}

// revoked returns the change that revokes target on n.
func (s *forkSetup) revoked(n, target *node) func() error {
	return func() error {
		_, err := n.club.Revoke(ctx, target.dev.ID, nil, AcceptUnknown(db.Scopes...))
		return err
	}
}

// deleteEpoch removes every file of epoch e of sc from the folder.
func (s *forkSetup) deleteEpoch(sc db.Scope, e string) {
	s.t.Helper()
	for p := range s.snapshotOf("keys/" + string(sc) + "/" + e + "/") {
		if err := s.mem.Delete(ctx, p); err != nil {
			s.t.Fatal(err)
		}
	}
}

// wantEpoch checks that head's current epoch of sc is e, and whether its key
// is the one of an attempt.
func (s *forkSetup) wantEpoch(head *acl.Version, sc db.Scope, e uint64, attempt []byte, same bool) {
	s.t.Helper()
	if head.Epochs[sc] != e {
		s.t.Fatalf("%s at epoch %d, want %d", sc, head.Epochs[sc], e)
	}
	if got := keys.Verify(sc, e, attempt, head.KeyChecks[sc][e-1]) == nil; got != same {
		s.t.Errorf("%s/%d has the key of the attempt: %v, want %v", sc, e, got, same)
	}
}

func (n *node) raise(target *node, role string) *acl.Version {
	n.t.Helper()
	v, err := n.club.ChangeRole(ctx, target.dev.ID, role)
	if err != nil {
		n.t.Fatalf("%s: role %s for %s: %v", n.name, role, target.name, err)
	}
	return v
}

// The rule compares rights: it also holds when a role gets more of them and
// when a device raises itself with the recovery kit, and several reasons start
// one epoch. A new device starts none.
func TestEpochWhenRightsAreGained(t *testing.T) {
	epochs := func(t *testing.T, before, after *acl.Version, want ...db.Scope) {
		t.Helper()
		for _, sc := range db.Scopes {
			e := before.Epochs[sc]
			for _, w := range want {
				if w == sc {
					e++
				}
			}
			if after.Epochs[sc] != e {
				t.Errorf("%s at epoch %d, want %d", sc, after.Epochs[sc], e)
			}
		}
	}
	t.Run("role with more rights", func(t *testing.T) {
		s := newForkSetup(t)
		s.a.admit(newNode(t, "d", s.mem), acl.RoleCoach) // a second coach
		before := s.a.club.Head()
		s.a.club.mu.Lock()
		v, err := s.a.club.mutate(ctx, nil, "", nil, func(next *acl.ACL) error {
			next.Roles[acl.RoleCoach][db.ScopeMembersCore] = acl.ReadWrite
			return nil
		})
		s.a.club.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		epochs(t, before, v, core)
		s.currentKey([]*node{s.a, s.b, s.c})
	})
	t.Run("recovery kit", func(t *testing.T) {
		s := newForkSetup(t)
		v := s.b.recover(s.kit, "")
		epochs(t, s.base, v, db.Scopes...)
		s.currentKey([]*node{s.b, s.a, s.c})
		// Once more changes no rights.
		epochs(t, v, s.b.recover(s.kit, ""))
	})
	t.Run("new device", func(t *testing.T) {
		s := newForkSetup(t)
		s.joins(s.a, "d")
		epochs(t, s.base, s.a.club.Head())
		fresh := newNode(t, "e", s.mem)
		_, v, err := RecoverNew(ctx, fresh.conn, fresh.dev, s.mem, s.kit, "E", "PC", "")
		if err != nil {
			t.Fatal(err)
		}
		epochs(t, s.base, v)
	})
}

// A raise that fails at a key file or before the ACL version publishes
// nothing, and the next try succeeds with a new key.
func TestRaiseAborted(t *testing.T) {
	for _, part := range []string{"keys/" + string(core) + "/2/" + layout.RootRecipient, "keys/" + string(db.ScopeMembersContact) + "/2/", "acl/"} {
		t.Run(part, func(t *testing.T) {
			s := newForkSetup(t)
			s.a.club.tr = &failBefore{Transport: s.mem, part: part, fn: func(string) error { return errAborted }}
			if _, err := s.a.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleSecretary); !errors.Is(err, errAborted) {
				t.Fatalf("got %v", err)
			}
			s.a.club.tr = s.mem
			first := s.attemptKey(s.a, core, 2)
			for _, n := range []*node{s.a, s.c} {
				if n.refresh(); n.club.Head().Sum != s.base.Sum {
					t.Fatalf("%s follows an aborted change", n.name)
				}
			}
			s.a.reopen()
			s.wantEpoch(s.a.raise(s.b, acl.RoleSecretary), core, 3, first, false)
			s.currentKey([]*node{s.a, s.b, s.c})
			s.currentKey([]*node{s.joins(s.c, "e")})
		})
	}
}

// A raise never uses the key of an aborted attempt, also if the same version
// takes read access from another device, whose revocation the attempt was. If
// the files of the attempt are gone, its epoch is used, with a new key.
func TestRaiseTakesNoAttempt(t *testing.T) {
	for _, tc := range []struct {
		name            string
		both, filesGone bool
		epoch           uint64
	}{
		{name: "after a revocation", epoch: 3},
		{name: "together with the revocation", both: true, epoch: 3},
		{name: "files gone", filesGone: true, epoch: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newForkSetup(t)
			key := s.aborted(s.a, core, 2, s.revoked(s.a, s.c))
			if tc.filesGone {
				s.deleteEpoch(core, "2")
			}
			with := []*node{s.a, s.b}
			var v *acl.Version
			if tc.both {
				s.a.club.mu.Lock()
				var err error
				v, err = s.a.club.mutate(ctx, nil, "", nil, func(next *acl.ACL) error {
					next.Device(s.b.dev.ID).Role = acl.RoleSecretary
					next.Device(s.c.dev.ID).Role = "none"
					next.Roles["none"] = acl.Role{}
					return nil
				})
				s.a.club.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
			} else {
				v = s.a.raise(s.b, acl.RoleSecretary)
				with = append(with, s.c)
			}
			s.wantEpoch(v, core, tc.epoch, key, false)
			s.currentKey(with)
		})
	}
}

// An admin device that may not read finance makes the attempt, so it knows a
// key it has no file for, and then raises itself with the kit.
func TestKitRaiseTakesNoOwnAttempt(t *testing.T) {
	s := newForkSetup(t)
	d := s.joins(s.a, "d")
	s.withoutFinance(s.c)
	key := s.aborted(s.c, db.ScopeFinance, 2, s.revoked(s.c, d))
	v := s.c.recover(s.kit, "")
	if !v.Perm(s.c.dev.ID, db.ScopeFinance).CanWrite() {
		t.Fatal("setup: c gained nothing")
	}
	s.wantEpoch(v, db.ScopeFinance, 3, key, false)
	s.currentKey([]*node{s.c, s.a, d})
}

// Without a raise the repeated revocation uses its own files again, also if a
// device was admitted in between. An attempt whose texts do not all have the
// base it needs is not used, though its files are all there.
func TestRepeatedRevocationAndBase(t *testing.T) {
	for _, tc := range []struct {
		name  string
		admit bool
		sql   string
		same  bool
	}{
		{name: "repeated", same: true},
		{name: "a device admitted in between", admit: true, same: true},
		{name: "no base", sql: `UPDATE sync_key_files SET base = NULL`},
		{name: "one text without a base", sql: `UPDATE sync_key_files SET base = NULL WHERE recipient = 'root'`},
		{name: "one text with another base", sql: `UPDATE sync_key_files SET base = 'sha256:other' WHERE recipient = 'root'`},
		{name: "another base", sql: `UPDATE sync_key_files SET base = 'sha256:other'`},
		{name: "no version, from before migration 59", sql: `UPDATE sync_key_files SET base_acl_version = NULL, base_acl_hash = NULL`},
		{name: "one text without a version", sql: `UPDATE sync_key_files SET base_acl_version = NULL, base_acl_hash = NULL WHERE recipient = 'root'`},
		{name: "a version nobody knows", sql: `UPDATE sync_key_files SET base_acl_hash = 'sha256:other'`},
		{name: "another version number", sql: `UPDATE sync_key_files SET base_acl_version = base_acl_version + 1`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newForkSetup(t)
			key := s.aborted(s.a, core, 2, s.revoked(s.a, s.b))
			files := s.snapshotOf("keys/" + string(core) + "/2/")
			with := []*node{s.a, s.c}
			if tc.admit {
				with = append(with, s.joins(s.a, "d"))
			}
			if tc.sql != "" {
				if _, err := s.a.conn.Exec(tc.sql); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.revoked(s.a, s.b)(); err != nil {
				t.Fatal(err)
			}
			epoch := uint64(3)
			if tc.same {
				epoch = 2
			}
			s.wantEpoch(s.a.club.Head(), core, epoch, key, tc.same)
			for p, raw := range files {
				if got, _ := s.mem.Get(ctx, p); string(got) != raw {
					t.Errorf("%s was changed", p)
				}
			}
			s.currentKey(with, s.b)
		})
	}
}

// An attempt from before a raise lies in a higher epoch than the raise got,
// since the files of a skipped epoch are gone, and its own files are still in
// the folder. A later revocation of the same device does not use its key.
func TestAttemptAboveRaiseNotUsed(t *testing.T) {
	// above returns a club in which by holds an attempt to revoke d in epoch 3
	// of members.core, while a raised b in epoch 2.
	above := func(t *testing.T, byAuthor bool) (s *forkSetup, by, d *node, key []byte, raised *acl.Version) {
		s = newForkSetup(t)
		d = s.joins(s.a, "d")
		s.c.refresh()
		by = s.c
		if byAuthor {
			// Its first attempt was for other readers.
			by = s.a
			s.aborted(s.a, core, 2, s.revoked(s.a, s.b))
		} else {
			s.mem.Put(layout.KeyPath(core, 2, "x"), []byte("x"))
		}
		key = s.aborted(by, core, 3, s.revoked(by, d))
		s.deleteEpoch(core, "2")
		raised = s.a.raise(s.b, acl.RoleSecretary)
		s.wantEpoch(raised, core, 2, key, false)
		if len(s.snapshotOf("keys/"+string(core)+"/3/")) == 0 {
			t.Fatal("setup: no files of the attempt")
		}
		by.refresh()
		if got := s.attemptKey(by, core, 3); !bytes.Equal(got, key) {
			t.Fatal("setup: the attempt is gone")
		}
		return s, by, d, key, raised
	}
	t.Run("same admin device", func(t *testing.T) {
		s, by, d, key, _ := above(t, true)
		if err := s.revoked(by, d)(); err != nil {
			t.Fatal(err)
		}
		s.wantEpoch(by.club.Head(), core, 4, key, false)
		s.currentKey([]*node{s.a, s.b, s.c}, d)
	})
	t.Run("another admin device", func(t *testing.T) {
		s, by, d, key, _ := above(t, false)
		if err := s.revoked(by, d)(); err != nil {
			t.Fatal(err)
		}
		s.wantEpoch(by.club.Head(), core, 4, key, false)
		s.currentKey([]*node{s.a, s.b, s.c}, d)
	})
	// The app stored the attempt and accepted the raise before its update.
	t.Run("texts from before the update", func(t *testing.T) {
		s, by, d, key, _ := above(t, false)
		if _, err := by.conn.Exec(`UPDATE sync_key_files SET base = NULL`); err != nil {
			t.Fatal(err)
		}
		by.reopen()
		if err := s.revoked(by, d)(); err != nil {
			t.Fatal(err)
		}
		s.wantEpoch(by.club.Head(), core, 4, key, false)
		s.currentKey([]*node{s.a, s.b, s.c}, d)
	})
	t.Run("open fork", func(t *testing.T) {
		s, by, d, key, raised := above(t, true)
		before := s.a.club.Chain()[raised.ACL.Version-2]
		s.publish(s.signed(s.c, before, 7, nil))
		by.refresh()
		by.mustFork(raised)
		if _, err := by.club.RevokeWithRoot(ctx, s.kit, d.dev.ID, nil, AcceptUnknown(db.Scopes...)); err != nil {
			t.Fatal(err)
		}
		s.wantEpoch(by.club.Head(), core, 4, key, false)
		s.currentKey([]*node{s.a, s.b, s.c}, d)
	})
}

// Both branches of a fork have epoch 2, each from its own raise. The attempt
// in epoch 3 was made on the losing one: its base has the same number, but is
// another key.
func TestAttemptOfLosingBranchWithSameEpoch(t *testing.T) {
	s := newForkSetup(t)
	d := s.joins(s.a, "d")
	s.c.refresh()
	losing := s.a.raise(s.b, acl.RoleSecretary)
	key := s.aborted(s.a, core, 3, s.revoked(s.a, d))

	// c does not see a's files yet, and one of two files with a name stays.
	hidden := s.snapshotOf("keys/")
	for p := range hidden {
		if strings.Contains(p, "/2/") || strings.Contains(p, "/3/") {
			if err := s.mem.Delete(ctx, p); err != nil {
				t.Fatal(err)
			}
		}
	}
	s.remove(losing)
	chosen := s.c.raise(s.b, acl.RoleSecretary)
	for p, raw := range hidden {
		if strings.Contains(p, "/3/") {
			s.mem.Put(p, []byte(raw))
		}
	}
	s.publish(losing)
	if losing.Epochs[core] != 2 || chosen.Epochs[core] != 2 || losing.KeyChecks[core][1] == chosen.KeyChecks[core][1] {
		t.Fatal("setup: not two keys of the same epoch")
	}
	s.a.refresh()
	s.a.recover(s.kit, chosen.Hash())
	if err := s.revoked(s.a, d)(); err != nil {
		t.Fatal(err)
	}
	s.wantEpoch(s.a.club.Head(), core, 4, key, false)
	s.currentKey([]*node{s.a, s.b, s.c}, d)
}
