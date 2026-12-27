package club

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"filippo.io/age"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// These tests cover new epochs whose key files collide with others (§9,
// ADR 0009): no ACL version may commit to a key the remaining readers and
// the root key do not get.

const core = db.ScopeMembersCore

// currentKey checks that every one of nodes, and the root key, has the same
// current key of every scope it may read, and that the others have none.
func (s *forkSetup) currentKey(with []*node, without ...*node) {
	s.t.Helper()
	for _, n := range with {
		n.refresh()
	}
	head := with[0].club.Head()
	kit, err := with[0].club.openKit(s.kit)
	if err != nil {
		s.t.Fatal(err)
	}
	defer kit.Wipe()
	for _, sc := range db.Scopes {
		e := head.Epochs[sc]
		k := s.rootKey(kit.Root.Age, sc, e, head.KeyChecks[sc][e-1])
		if k == nil {
			s.t.Errorf("root has no key of %s/%d", sc, e)
		}
		for _, n := range with {
			if n.club.Head().Sum != head.Sum {
				s.t.Fatalf("%s is at another version", n.name)
			}
			if !head.Perm(n.dev.ID, sc).CanRead() {
				continue
			}
			if got := n.key(sc, e); !bytes.Equal(got, k) {
				s.t.Errorf("%s has another key of %s/%d", n.name, sc, e)
			}
		}
	}
	for _, n := range without {
		n.refresh()
		for _, sc := range db.Scopes {
			if _, err := n.club.ScopeKey(ctx, sc, head.Epochs[sc]); head.Epochs[sc] > 1 && !errors.Is(err, ErrMissingKey) {
				s.t.Errorf("%s has the current key of %s: %v", n.name, sc, err)
			}
		}
	}
}

// rootKey returns the key with the given check from the root's key file or
// its copy, or nil.
func (s *forkSetup) rootKey(root age.Identity, sc db.Scope, e uint64, check string) []byte {
	s.t.Helper()
	second, err := copyPath(sc, e, layout.RootRecipient, check)
	if err != nil {
		s.t.Fatal(err)
	}
	for _, p := range []string{layout.KeyPath(sc, e, layout.RootRecipient), second} {
		if raw, err := s.mem.Get(ctx, p); err == nil {
			if k, err := keys.Unwrap(raw, root); err == nil && keys.Verify(sc, e, k, check) == nil {
				return k
			}
		}
	}
	return nil
}

// joins admits a new board device on admin and returns it.
func (s *forkSetup) joins(admin *node, name string) *node {
	s.t.Helper()
	n := newNode(s.t, name, s.mem)
	n.join(admin.invite(acl.RoleBoard))
	r := n.complete(admin.approve(n))
	if n.club.Status() != StatusMember || len(r.MissingKeys) != 0 {
		s.t.Fatalf("%s: %s, missing %v", name, n.club.Status(), r.MissingKeys)
	}
	return n
}

func (s *forkSetup) snapshotOf(prefix string) map[string]string {
	s.t.Helper()
	files, err := s.mem.List(ctx, prefix)
	if err != nil {
		s.t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range files {
		raw, err := s.mem.Get(ctx, f.Path)
		if err != nil {
			s.t.Fatal(err)
		}
		out[f.Path] = string(raw)
	}
	return out
}

// A revocation whose branch the kit decided against is repeated: its key
// files still lie at the next epoch.
func TestRepeatRevocationAfterLosingFork(t *testing.T) {
	for _, tc := range []struct {
		name string
		// x is the lost revocation of b, on a's branch or (byC) on c's.
		byC bool
		// target is revoked on the chosen branch, withKit by the root key.
		target  func(s *forkSetup) *node
		withKit bool
	}{
		{name: "same device", target: func(s *forkSetup) *node { return s.b }},
		{name: "another device", target: func(s *forkSetup) *node { return s.c }},
		{name: "lost one by the device now revoked", byC: true, target: func(s *forkSetup) *node { return s.c }},
		{name: "with the kit", target: func(s *forkSetup) *node { return s.b }, withKit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newForkSetup(t)
			d := s.joins(s.a, "d")
			for _, n := range []*node{s.a, s.b, s.c} {
				n.refresh()
			}
			base := s.a.club.Head()
			author, other := s.a, s.c
			if tc.byC {
				author, other = s.c, s.a
			}
			if _, err := author.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
				t.Fatal(err)
			}
			lostKeys := s.snapshotOf("keys/")
			y := s.signed(other, base, 7, nil)
			s.publish(y)
			s.a.refresh()
			s.a.recover(s.kit, y.Hash())
			target := tc.target(s)
			// a left its branch and has not synced since (§17.4).
			agreed := AcceptUnknown(db.Scopes...)
			if tc.withKit {
				if _, err := s.a.club.RevokeWithRoot(ctx, s.kit, target.dev.ID, nil, agreed); err != nil {
					t.Fatal(err)
				}
			} else if _, err := s.a.club.Revoke(ctx, target.dev.ID, nil, agreed); err != nil {
				t.Fatal(err)
			}
			head := s.a.club.Head()
			if head.Epochs[core] != 3 || len(head.KeyChecks[core]) != 3 {
				t.Fatalf("epoch %d, %d checks", head.Epochs[core], len(head.KeyChecks[core]))
			}
			for p, raw := range lostKeys {
				if got, err := s.mem.Get(ctx, p); err != nil || string(got) != raw {
					t.Fatalf("%s was changed: %v", p, err)
				}
			}
			rest := []*node{s.a, d}
			for _, n := range []*node{s.b, s.c} {
				if n != target {
					rest = append(rest, n)
				}
			}
			s.currentKey(rest, target)
			if n := queryInt(t, s.a.conn, `SELECT COUNT(*) FROM sync_key_files`); n != 0 {
				t.Errorf("%d key file texts left", n)
			}
			// Any admin device can admit a reader, and so can the kit.
			s.currentKey(append(rest, s.joins(s.a, "e"), s.joins(d, "f"))[len(rest):], target)
			fresh := newNode(t, "g", s.mem)
			if _, _, err := RecoverNew(ctx, fresh.conn, fresh.dev, s.mem, s.kit, "G", "PC", ""); err != nil {
				t.Fatalf("recovery on a new device: %v", err)
			}
			if !tc.byC {
				// The author still had the lost key, so its files keep matching.
				if r := d.refresh(); len(r.BadKeys) != 0 {
					t.Errorf("d warns about %v", r.BadKeys)
				}
			}
		})
	}
}

// failBefore fails the creation of the first file whose path contains part.
type failBefore struct {
	transport.Transport
	part string
	fn   func(path string) error
}

func (f *failBefore) Create(c context.Context, path string, data []byte) error {
	if f.part != "" && strings.Contains(path, f.part) {
		if err := f.fn(path); err != nil {
			return err
		}
	}
	return f.Transport.Create(c, path, data)
}

// An attempt that ends between the key files and the ACL version is repeated
// with exactly the same files, or, if a reader of them is now to be
// revoked, with a new key.
func TestRotationAbortedBeforeTheACL(t *testing.T) {
	errAbort := errors.New("aborted")
	for _, other := range []bool{false, true} {
		s := newForkSetup(t)
		tr := &failBefore{Transport: s.mem, part: "acl/", fn: func(string) error { return errAbort }}
		s.a.club.tr = tr
		if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); !errors.Is(err, errAbort) {
			t.Fatalf("aborted attempt: %v", err)
		}
		first := s.snapshotOf("keys/" + string(core) + "/2/")
		tr.part = ""
		s.a.club.tr = s.mem
		s.a.reopen()
		target, rest, epoch := s.b, []*node{s.a, s.c}, uint64(2)
		if other {
			// c already has a file with the first key.
			target, rest, epoch = s.c, []*node{s.a, s.b}, 3
		}
		if _, err := s.a.club.Revoke(ctx, target.dev.ID, nil); err != nil {
			t.Fatal(err)
		}
		if e := s.a.club.Head().Epochs[core]; e != epoch {
			t.Fatalf("epoch %d, want %d", e, epoch)
		}
		for p, raw := range first {
			if got, _ := s.mem.Get(ctx, p); string(got) != raw {
				t.Errorf("%s was changed", p)
			}
		}
		s.currentKey(rest, target)
		s.currentKey([]*node{s.joins(s.a, "e")}, target)
	}
}

// After a restore the texts of an aborted attempt are gone, so its files
// count as foreign: the revocation is repeated in the next epoch.
func TestRotationAfterRestore(t *testing.T) {
	s := newForkSetup(t)
	backup := backupOf(t, s.a.conn)
	s.a.club.tr = &failBefore{Transport: s.mem, part: "acl/", fn: func(string) error { return errors.New("aborted") }}
	if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err == nil {
		t.Fatal("setup")
	}
	conn, reason := restoreOver(t, s.a.conn, backup)
	if reason != "" {
		t.Fatal(reason)
	}
	s.a.conn = conn
	s.a.reopen()
	if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	if e := s.a.club.Head().Epochs[core]; e != 3 {
		t.Fatalf("epoch %d", e)
	}
	s.currentKey([]*node{s.a, s.c}, s.b)
}

// Someone with access to the folder plants a key file, or replaces one, at
// any moment before the ACL version: either another epoch is taken or
// nothing is published, and the next attempt succeeds.
func TestNewEpochKeyConflict(t *testing.T) {
	planted, err := keys.New()
	if err != nil {
		t.Fatal(err)
	}
	forge := func(s *forkSetup, n *node) []byte {
		w, err := keys.Wrap(planted, n.dev.AgeRecipient())
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	check := func(t *testing.T, s *forkSetup, epoch uint64) {
		t.Helper()
		head := s.a.club.Head()
		if head.Epochs[core] != epoch {
			t.Fatalf("epoch %d, want %d", head.Epochs[core], epoch)
		}
		for e, check := range head.KeyChecks[core] {
			if keys.Verify(core, uint64(e+1), planted, check) == nil {
				t.Fatal("the ACL commits to the planted key")
			}
		}
		s.currentKey([]*node{s.a, s.c}, s.b)
		s.currentKey([]*node{s.joins(s.a, "e"), s.joins(s.c, "f")}, s.b)
	}
	t.Run("before the attempt", func(t *testing.T) {
		s := newForkSetup(t)
		path := layout.KeyPath(core, 2, s.c.dev.ID)
		s.mem.Put(path, forge(s, s.c))
		if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
			t.Fatal(err)
		}
		check(t, s, 3)
		// c cannot use the planted key. Nothing needs the skipped epoch, so
		// there is no warning; a wrong key of the current one still warns.
		if r := s.c.refresh(); len(r.BadKeys) != 0 {
			t.Errorf("warning about a skipped epoch: %+v", r.BadKeys)
		}
		if _, err := s.c.club.ScopeKey(ctx, core, 2); !errors.Is(err, ErrMissingKey) {
			t.Errorf("planted key used: %v", err)
		}
		if _, err := s.c.conn.Exec(`DELETE FROM sync_keys WHERE scope = ? AND epoch = 3`, core); err != nil {
			t.Fatal(err)
		}
		s.mem.Put(layout.KeyPath(core, 3, s.c.dev.ID), forge(s, s.c))
		if r := s.c.refresh(); !slices.Equal(r.BadKeys, []KeyRef{{core, 3}}) {
			t.Errorf("wrong key of the current epoch: %+v", r.BadKeys)
		}
	})
	for name, part := range map[string]string{
		"while the files are written": "keys/" + string(core) + "/2/",
		"after the files are written": "keys/" + string(db.ScopeInventory) + "/2/" + layout.RootRecipient,
	} {
		t.Run(name, func(t *testing.T) {
			s := newForkSetup(t)
			done := false
			s.a.club.tr = &failBefore{Transport: s.mem, part: part, fn: func(string) error {
				if !done {
					done = true
					s.mem.Put(layout.KeyPath(core, 2, s.c.dev.ID), forge(s, s.c))
				}
				return nil
			}}
			before := s.a.club.Head()
			if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); !errors.Is(err, ErrKeyConflict) || !done {
				t.Fatalf("got %v", err)
			}
			if s.a.refresh(); s.a.club.Head().Sum != before.Sum {
				t.Fatal("ACL published despite the conflict")
			}
			if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
				t.Fatal(err)
			}
			check(t, s, 3)
		})
	}
	t.Run("more epochs than can be skipped", func(t *testing.T) {
		s := newForkSetup(t)
		for e := range uint64(maxSkippedEpochs) {
			s.mem.Put(fmt.Sprintf("keys/%s/%d/x (conflicted copy)", core, e+2), nil)
		}
		s.mem.Put(layout.KeyPath(core, maxSkippedEpochs+2, "x"), nil)
		if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); !errors.Is(err, ErrKeyConflict) {
			t.Fatalf("one too many: %v", err)
		}
		if err := s.mem.Delete(ctx, layout.KeyPath(core, maxSkippedEpochs+2, "x")); err != nil {
			t.Fatal(err)
		}
		if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
			t.Fatal(err)
		}
		check(t, s, maxSkippedEpochs+2)
	})
}

// A directory with the name of a key file is not listed, but no file can be
// created there: the attempt fails, and the next one takes another epoch.
func TestRotationWithDirectoryInPlaceOfKeyFile(t *testing.T) {
	for _, all := range []bool{false, true} {
		dir := t.TempDir()
		a, b := newNode(t, "a", folder(t, dir)), newNode(t, "b", folder(t, dir))
		a.create("TSV").Wipe()
		a.admit(b, acl.RoleCoach)
		blocked := []string{layout.RootRecipient}
		if all {
			blocked = append(blocked, a.dev.ID)
		}
		for _, id := range blocked {
			if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(layout.KeyPath(core, 2, id))), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := a.club.Revoke(ctx, b.dev.ID, nil); !errors.Is(err, ErrKeyConflict) {
			t.Fatalf("got %v", err)
		}
		if _, err := a.club.Revoke(ctx, b.dev.ID, nil); err != nil {
			t.Fatalf("next attempt: %v", err)
		}
		if e := a.club.Head().Epochs[core]; e != 3 {
			t.Fatalf("epoch %d", e)
		}
		a.key(core, 3)
	}
}

// withoutFinance makes n an admin device that may not read finance and never
// had its key.
func (s *forkSetup) withoutFinance(n *node) {
	s.t.Helper()
	kit, err := s.a.club.openKit(s.kit)
	if err != nil {
		s.t.Fatal(err)
	}
	defer kit.Wipe()
	next := s.a.club.Head().Next(acl.AuthorRoot, hlc.Timestamp{MS: 1 << 41})
	role := acl.Role{}
	for sc, p := range next.Roles[acl.RoleBoard] {
		if sc != db.ScopeFinance {
			role[sc] = p
		}
	}
	next.Roles["office"] = role
	next.Device(n.dev.ID).Role = "office"
	raw, sig, err := acl.Sign(next, kit.Root.Sign)
	if err != nil {
		s.t.Fatal(err)
	}
	v, err := acl.Verify(s.a.club.Genesis(), s.a.club.Head(), raw, sig)
	if err != nil {
		s.t.Fatal(err)
	}
	s.publish(v)
	n.refresh()
	if _, err := n.conn.Exec(`DELETE FROM sync_keys WHERE scope = 'finance'`); err != nil {
		s.t.Fatal(err)
	}
}

// financeKeys counts what n stores of finance keys, in any table.
func (n *node) financeKeys() int {
	n.t.Helper()
	sum := 0
	for _, table := range []string{"sync_keys", "sync_key_drafts", "sync_key_files", "sync_spare_keys"} {
		sum += queryInt(n.t, n.conn, `SELECT COUNT(*) FROM `+table+` WHERE scope = 'finance'`)
	}
	return sum
}

// An admin device whose role may not read a scope creates its new key, but
// keeps none once the readers and root have it, and can revoke again.
func TestRotationKeepsNoKeyWithoutReadRight(t *testing.T) {
	s := newForkSetup(t)
	d := s.joins(s.a, "d")
	s.withoutFinance(s.c)
	// Finance 2 is occupied, so a skipped epoch is involved too.
	s.mem.Put(layout.KeyPath(db.ScopeFinance, 2, "x"), []byte("x"))
	noKeys := func() {
		t.Helper()
		if n := s.c.financeKeys(); n != 0 {
			t.Errorf("%d rows for finance", n)
		}
	}
	// c could read finance under the same key before, so the version that admits
	// e starts epoch 3 (ADR 0012).
	e := s.joins(s.a, "e")
	s.c.refresh()
	// Now c itself skips an epoch, whose key it creates.
	s.mem.Put(layout.KeyPath(db.ScopeFinance, 4, "x"), []byte("x"))
	for i, target := range []*node{d, e} {
		if _, err := s.c.club.Revoke(ctx, target.dev.ID, nil, AcceptUnknown(db.ScopeFinance)); err != nil {
			t.Fatal(err)
		}
		if got := s.c.club.Head().Epochs[db.ScopeFinance]; got != uint64(5+i) {
			t.Fatalf("finance epoch %d", got)
		}
		noKeys()
		s.currentKey([]*node{s.a, s.c}, target)
	}

	// The texts of an aborted attempt and its key go as well, once a later
	// one stands.
	f := s.joins(s.a, "f")
	s.c.club.tr = &failBefore{Transport: s.mem, part: "acl/", fn: func(string) error { return errors.New("aborted") }}
	if _, err := s.c.club.Revoke(ctx, f.dev.ID, nil, AcceptUnknown(db.ScopeFinance)); err == nil || errors.Is(err, ErrRevokeLosesChanges) {
		t.Fatalf("setup: %v", err)
	}
	s.c.club.tr = s.mem
	s.mem.Put(layout.KeyPath(db.ScopeFinance, 7, "x"), []byte("x"))
	if _, err := s.c.club.Revoke(ctx, f.dev.ID, nil, AcceptUnknown(db.ScopeFinance)); err != nil {
		t.Fatal(err)
	}
	noKeys()
	s.currentKey([]*node{s.a, s.c}, f)
}

// A draft is dropped only when its key is in sync_keys and is the one the
// ACL commits to; a key of another branch survives in either table.
func TestSettleDraftsKeepsKeys(t *testing.T) {
	s := newForkSetup(t)
	right := s.a.key(core, 1)
	wrap := func(k []byte) []byte {
		w, err := keys.Wrap(k, s.a.dev.AgeRecipient())
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	wrong, err := keys.New()
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DELETE FROM sync_keys WHERE scope = 'members.core'`, `DELETE FROM sync_key_drafts`} {
		if _, err := s.a.conn.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.a.conn.Exec(`INSERT INTO sync_keys VALUES ('members.core', 1, ?)`, wrap(wrong)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.a.conn.Exec(`INSERT INTO sync_key_drafts VALUES ('members.core', 1, ?)`, wrap(right)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s.a.refresh()
		if !bytes.Equal(s.a.key(core, 1), right) {
			t.Fatal("the drafted key is not used")
		}
		var w []byte
		if err := s.a.conn.QueryRow(`SELECT wrapped FROM sync_key_drafts WHERE scope = 'members.core' AND epoch = 1`).Scan(&w); err != nil {
			t.Fatal(err)
		}
		if k, err := keys.Unwrap(w, s.a.dev.Age); err != nil || !bytes.Equal(k, wrong) {
			t.Fatal("the key of the other branch is lost")
		}
	}
}
