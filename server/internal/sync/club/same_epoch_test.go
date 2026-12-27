package club

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// These tests cover two branches that started the same epoch with different
// keys, because the folder was synced late (§9, ADR 0009, section 5).

// use lets nodes work on the folder tr.
func use(tr transport.Transport, nodes ...*node) {
	for _, n := range nodes {
		n.tr, n.club.tr = tr, tr
	}
}

// split gives nodes a copy of the folder that is not synced with the rest.
func (s *forkSetup) split(nodes ...*node) *transport.Memory {
	s.t.Helper()
	other := transport.NewMemory()
	for p, raw := range s.snapshotOf("") {
		other.Put(p, []byte(raw))
	}
	use(other, nodes...)
	return other
}

// merge syncs the files of other into the folder of the club, as a cloud
// client does: of two files with one name it keeps the one of other if theirs
// says so, and the other one becomes a conflict copy. nodes use the folder of
// the club from then on. It returns the number of such names.
func (s *forkSetup) merge(other *transport.Memory, theirs func(path string) bool, nodes ...*node) int {
	s.t.Helper()
	files, err := other.List(ctx, "")
	if err != nil {
		s.t.Fatal(err)
	}
	have, conflicts := s.snapshotOf(""), 0
	for _, f := range files {
		raw, err := other.Get(ctx, f.Path)
		if err != nil {
			s.t.Fatal(err)
		}
		mine, ok := have[f.Path]
		switch {
		case !ok:
			s.mem.Put(f.Path, raw)
		case mine == string(raw):
		default:
			conflicts++
			if theirs(f.Path) {
				s.mem.Put(f.Path, raw)
				raw = []byte(mine)
			}
			s.mem.Put(strings.TrimSuffix(f.Path, ".age")+" (conflicted copy).age", raw)
		}
	}
	use(s.mem, nodes...)
	return conflicts
}

// unchanged checks that every file in before is still there as it was.
func (s *forkSetup) unchanged(before map[string]string) {
	s.t.Helper()
	now := s.snapshotOf("")
	for p, raw := range before {
		if now[p] != raw {
			s.t.Errorf("%s was changed", p)
		}
	}
}

// sameEpoch lets a revoke b while c, which with d sees another state of the
// folder, revokes e: both versions start epoch 2. It returns them. before is
// called with d while all are still at the same version.
func sameEpoch(t *testing.T, theirs func(path string) bool, before ...func(d *node)) (s *forkSetup, d, e *node, x, y *acl.Version) {
	t.Helper()
	s = newForkSetup(t)
	d, e = s.joins(s.a, "d"), s.joins(s.a, "e")
	for _, n := range []*node{s.a, s.b, s.c, d, e} {
		n.refresh()
	}
	for _, fn := range before {
		fn(d)
	}
	other := s.split(s.c, d)
	var err error
	if x, err = s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	e.refresh()
	if y, err = s.c.club.Revoke(ctx, e.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	d.refresh()
	if x.Epochs[core] != 2 || y.Epochs[core] != 2 || x.KeyChecks[core][1] == y.KeyChecks[core][1] {
		t.Fatal("setup: not the same epoch with two keys")
	}
	if n := s.merge(other, theirs, s.c, d); n == 0 {
		t.Fatal("setup: no key file has two versions")
	}
	return s, d, e, x, y
}

// Until a device that holds the key was online, the others report the wrong
// key file. The copies go to the readers and root only, and a device that is
// no member writes none.
func TestSameEpochWaitsForKeyHolder(t *testing.T) {
	s, d, e, _, y := sameEpoch(t, func(string) bool { return false })
	// Only c and d have the keys of c's branch, and b its key files, since a's
	// version has none for b.
	s.a.refresh()
	s.a.recover(s.kit, y.Hash())
	copies := func() []string {
		var out []string
		for p := range s.snapshotOf(layout.KeysDir + string(core) + "/2/") {
			if entry, ok := layout.Parse(p); ok && entry.Kind == layout.KindKeyCopy {
				out = append(out, entry.Recipient)
			}
		}
		slices.Sort(out)
		return out
	}
	before := copies()
	if r := s.a.refresh(); !slices.Contains(r.BadKeys, KeyRef{core, 2}) {
		t.Errorf("a: bad keys %v", r.BadKeys)
	}
	e.refresh()
	if e.club.Status() != StatusRevoked || !slices.Equal(copies(), before) {
		t.Errorf("copies %v without a holder, e is %s", copies(), e.club.Status())
	}
	// a cannot admit a reader without the key; nothing is published.
	f := newNode(t, "f", s.mem)
	f.join(s.a.invite(acl.RoleBoard))
	safety, head := s.a.exchange(f), s.a.club.Head()
	if _, err := s.a.club.Approve(ctx, f.dev.ID, safety); !errors.Is(err, ErrMissingKey) || s.a.club.Head().Sum != head.Sum {
		t.Errorf("approval without the key: %v", err)
	}

	d.refresh()
	check := s.a.club.Head().KeyChecks[core][1]
	for id, want := range map[string]bool{
		s.a.dev.ID: true, s.b.dev.ID: true, s.c.dev.ID: true, d.dev.ID: true, layout.RootRecipient: true, e.dev.ID: false,
	} {
		p, err := copyPath(core, 2, id, check)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.mem.Get(ctx, p); (err == nil) != want {
			t.Errorf("copy for %s: %v", id, err)
		}
	}
	for _, n := range []*node{s.a, s.b} {
		if r := n.refresh(); len(r.BadKeys) != 0 {
			t.Errorf("%s: bad keys %v", n.name, r.BadKeys)
		}
	}
	s.currentKey([]*node{s.a, s.b, s.c, d}, e)
}

// startsEpoch2 makes a version start epoch 2 of every scope of sc that has
// only one, naming the key check that check returns.
func startsEpoch2(scopes []db.Scope, check func(sc db.Scope) string) func(*acl.ACL) {
	return func(a *acl.ACL) {
		for _, sc := range scopes {
			if a.Epochs[sc] == 1 {
				a.Epochs[sc] = 2
				a.KeyChecks[sc] = append(slices.Clone(a.KeyChecks[sc]), check(sc))
			}
		}
	}
}

// noKeyFor checks that no file under keys/ gives n the key of an epoch from 2
// on that v names.
func (s *forkSetup) noKeyFor(n *node, v *acl.Version, scopes ...db.Scope) {
	s.t.Helper()
	for p, raw := range s.snapshotOf(layout.KeysDir) {
		k, err := keys.Unwrap([]byte(raw), n.dev.Age)
		if err != nil {
			continue
		}
		for _, sc := range scopes {
			for e := uint64(2); e <= v.Epochs[sc]; e++ {
				if keys.Verify(sc, e, k, v.KeyChecks[sc][e-1]) == nil {
					s.t.Errorf("%s gives %s the key of %s/%d", p, n.name, sc, e)
				}
			}
		}
	}
}

// hiddenRevocation lets a revoke the admin c in x. c hides x from d and signs
// a version of its own that names the same new keys and keeps c active; d
// follows it. A second version of c with other keys makes d believe that both
// branches started the epoch. decided says that c signed that one below a
// root-signed version, so that it loses at once instead of opening a fork.
func hiddenRevocation(t *testing.T, decided bool) (s *forkSetup, d *node, x *acl.Version) {
	t.Helper()
	s = newForkSetup(t)
	d = s.joins(s.a, "d")
	below := s.a.club.Head()
	if decided { // the second version decides for the first
		s.a.recover(s.kit, "")
		s.a.recover(s.kit, "")
	}
	for _, n := range []*node{s.a, s.c, d} {
		n.refresh()
	}
	prev := s.a.club.Head()
	x, err := s.a.club.Revoke(ctx, s.c.dev.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.remove(x)
	y := s.signed(s.c, prev, 7, startsEpoch2(db.Scopes, func(sc db.Scope) string {
		if x.Epochs[sc] < 2 {
			return keys.Check(sc, 2, make([]byte, keys.Size))
		}
		return x.KeyChecks[sc][1]
	}))
	s.publish(y)
	d.refresh()
	if d.club.Head().Sum != y.Sum || !bytes.Equal(d.key(core, 2), s.a.key(core, 2)) {
		t.Fatal("setup: d does not follow c with the new key")
	}
	if !decided {
		below = prev
	}
	s.publish(s.signed(s.c, below, 8, startsEpoch2(db.Scopes, func(sc db.Scope) string {
		return keys.Check(sc, 2, bytes.Repeat([]byte{1}, keys.Size))
	})))
	for range 2 {
		d.refresh()
	}
	if open := d.club.Fork() != nil; open == decided {
		t.Fatalf("setup: fork open %v", open)
	}
	return s, d, x
}

// d must not hand the revoked admin c the new key, whether the fork is open
// or decided.
func TestRevokedAdminGetsNoKeyCopy(t *testing.T) {
	for name, decided := range map[string]bool{"open fork": false, "decided fork": true} {
		t.Run(name, func(t *testing.T) {
			s, _, x := hiddenRevocation(t, decided)
			s.noKeyFor(s.c, x, db.Scopes...)
		})
	}
}

// The recovery kit on a device that does not know the revocation keeps the
// revoked admin c, which provoked that use with a fork, and gives it the key
// at once: a known limit (ADR 0009, section 5). On the device that made the
// revocation the kit confirms it, and c gets nothing.
func TestKitAfterHiddenRevocation(t *testing.T) {
	t.Run("on a device that does not know it", func(t *testing.T) {
		s, d, x := hiddenRevocation(t, false)
		d.recover(s.kit, "")
		p, err := copyPath(core, 2, s.c.dev.ID, x.KeyChecks[core][1])
		if err != nil {
			t.Fatal(err)
		}
		raw, err := s.mem.Get(ctx, p)
		if err != nil {
			t.Fatalf("the documented limit no longer holds, adapt ADR 0009 and §17.5: %v", err)
		}
		if k, err := keys.Unwrap(raw, s.c.dev.Age); err != nil || !bytes.Equal(k, s.a.key(core, 2)) {
			t.Errorf("the copy holds another key: %v", err)
		}
	})
	t.Run("on the device that made it", func(t *testing.T) {
		s, d, x := hiddenRevocation(t, false)
		if s.a.refresh(); s.a.club.Fork() == nil {
			t.Fatal("setup: a sees no fork")
		}
		s.a.recover(s.kit, "")
		for range 2 {
			d.refresh()
			s.a.refresh()
		}
		if s.c.refresh(); s.c.club.Status() != StatusRevoked || d.club.Head().Sum != s.a.club.Head().Sum {
			t.Errorf("c is %s", s.c.club.Status())
		}
		s.noKeyFor(s.c, x, db.Scopes...)
	})
}

// An admin whose role may not read finance signs a version that gives itself
// that right, and a competitor with another key: nobody hands it the key. With
// kit, the root key signed a version in between that has the epoch, but does
// not let c read finance.
func TestSelfGrantedReaderGetsNoKeyCopy(t *testing.T) {
	for name, kit := range map[string]bool{"without the kit": false, "with the kit in between": true} {
		t.Run(name, func(t *testing.T) {
			s := newForkSetup(t)
			d := s.joins(s.a, "d")
			s.withoutFinance(s.c)
			s.a.refresh()
			prev := s.a.club.Head()
			x, err := s.a.club.Revoke(ctx, d.dev.ID, nil) // starts finance 2
			if err != nil {
				t.Fatal(err)
			}
			last := x
			if kit {
				last = s.a.recover(s.kit, "")
			}
			y := s.signed(s.c, last, 1<<41+5, func(a *acl.ACL) { a.Device(s.c.dev.ID).Role = acl.RoleBoard })
			s.publish(y)
			s.a.refresh()
			if s.a.club.Head().Sum != y.Sum || !y.Perm(s.c.dev.ID, db.ScopeFinance).CanRead() {
				t.Fatal("setup: a does not follow c")
			}
			s.publish(s.signed(s.c, prev, 1<<41+6, startsEpoch2(db.Scopes, func(sc db.Scope) string {
				return keys.Check(sc, 2, bytes.Repeat([]byte{1}, keys.Size))
			})))
			for range 2 {
				s.a.refresh()
			}
			if open := s.a.club.Fork() != nil; open == kit {
				t.Fatalf("setup: fork open %v", open)
			}
			s.noKeyFor(s.c, x, db.ScopeFinance)
			if kit {
				// c gets no copy, but a device the root key vouches for does.
				p, err := copyPath(db.ScopeFinance, 2, s.a.dev.ID, x.KeyChecks[db.ScopeFinance][1])
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.mem.Get(ctx, p); err != nil {
					t.Errorf("setup: no copies at all: %v", err)
				}
			}
		})
	}
}

// A device that cannot write the copies goes on as usual, reports why and
// tries again.
func TestKeyCopyNotWritable(t *testing.T) {
	s, d, _, x, _ := sameEpoch(t, func(string) bool { return true })
	full := errors.New("no space left")
	tr := &failBefore{Transport: s.mem, part: layout.KeysDir, fn: func(string) error { return full }}
	s.a.club.tr = tr
	s.a.refresh()
	s.a.recover(s.kit, x.Hash())
	// The key files of c's version still name b, which a's revokes. The new
	// epochs this needs cannot start, but that does not stop the kit (ADR 0012).
	s.a.wantHeld("kit in a folder that takes no key files", "inventory "+s.b.dev.ID, "members.core "+s.b.dev.ID)
	if _, unchecked, err := s.a.club.KeyHolders(ctx); err != nil || len(unchecked) != 0 {
		t.Errorf("unchecked %v, %v", unchecked, err)
	}
	if r := s.a.refresh(); !errors.Is(r.CopyErr, full) || len(r.BadKeys) != 0 {
		t.Errorf("copy error %v, bad keys %v", r.CopyErr, r.BadKeys)
	}
	if r := d.refresh(); !slices.Contains(r.BadKeys, KeyRef{core, 2}) {
		t.Errorf("setup: d has the key, bad keys %v", r.BadKeys)
	}
	tr.part = ""
	if r := s.a.refresh(); r.CopyErr != nil {
		t.Fatal(r.CopyErr)
	}
	if r := d.refresh(); len(r.BadKeys) != 0 || !bytes.Equal(d.key(core, 2), s.a.key(core, 2)) {
		t.Errorf("d: bad keys %v", r.BadKeys)
	}
}

// One copy that cannot be written keeps no other from being written, and a
// copy deleted from the folder is written again.
func TestKeyCopyOneFails(t *testing.T) {
	s, d, e, x, _ := sameEpoch(t, func(string) bool { return true })
	path := func(sc db.Scope, id string) string {
		p, err := copyPath(sc, 2, id, x.KeyChecks[sc][1])
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	full := errors.New("no space left")
	tr := &failBefore{Transport: s.mem, part: path(core, s.c.dev.ID), fn: func(string) error { return full }}
	s.a.club.tr = tr
	s.a.refresh()
	s.a.recover(s.kit, x.Hash())
	if r := s.a.refresh(); !errors.Is(r.CopyErr, full) {
		t.Errorf("copy error %v", r.CopyErr)
	}
	for sc := range x.KeyChecks {
		if x.Epochs[sc] != 2 {
			continue
		}
		for _, id := range append(x.Readers(sc), layout.RootRecipient) {
			_, err := s.mem.Get(ctx, path(sc, id))
			if failed := sc == core && id == s.c.dev.ID; (err != nil) != failed {
				t.Errorf("%s: %v", path(sc, id), err)
			}
		}
	}
	tr.part = ""
	if err := s.mem.Delete(ctx, path(core, d.dev.ID)); err != nil {
		t.Fatal(err)
	}
	if r := s.a.refresh(); r.CopyErr != nil {
		t.Fatal(r.CopyErr)
	}
	s.currentKey([]*node{s.a, s.c, d, e}, s.b)
}

// While the fork is open only the root key gets a copy: no root-signed
// version vouches for the devices yet. So the kit can decide everywhere.
func TestKeyCopyBeforeTheDecision(t *testing.T) {
	s, _, _, x, _ := sameEpoch(t, func(string) bool { return true })
	for range 2 {
		s.a.refresh()
	}
	found := 0
	for p := range s.snapshotOf(layout.KeysDir) {
		if entry, ok := layout.Parse(p); ok && entry.Kind == layout.KindKeyCopy {
			if found++; entry.Recipient != layout.RootRecipient {
				t.Errorf("copy for a device: %s", p)
			}
		}
	}
	if found == 0 {
		t.Error("no copy for the root key")
	}
	fresh := newNode(t, "i", s.mem)
	c, _, err := RecoverNew(ctx, fresh.conn, fresh.dev, s.mem, s.kit, "I", "PC", x.Hash())
	if err != nil {
		t.Fatalf("recovery on a new device: %v", err)
	}
	fresh.club = c
	if !bytes.Equal(fresh.key(core, 2), s.a.key(core, 2)) {
		t.Error("the recovered device has another key")
	}
}

// If the epoch started after the newest root-signed version, the devices wait
// until the kit is used once more.
func TestKeyCopyNeedsLaterRootVersion(t *testing.T) {
	s := newForkSetup(t)
	below := s.a.club.Head()
	s.a.recover(s.kit, "")
	s.a.recover(s.kit, "")
	s.c.refresh()
	x, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The files of a lost branch arrive and replace c's key file.
	other := bytes.Repeat([]byte{1}, keys.Size)
	w, err := keys.Wrap(other, s.c.dev.AgeRecipient())
	if err != nil {
		t.Fatal(err)
	}
	s.mem.Put(layout.KeyPath(core, 2, s.c.dev.ID), w)
	s.publish(s.signed(s.c, below, 8, startsEpoch2([]db.Scope{core}, func(sc db.Scope) string { return keys.Check(sc, 2, other) })))
	s.a.refresh()
	if r := s.c.refresh(); s.c.club.Head().Sum != x.Sum || !slices.Contains(r.BadKeys, KeyRef{core, 2}) {
		t.Fatalf("bad keys %v", r.BadKeys)
	}
	s.a.recover(s.kit, "")
	s.a.refresh()
	s.currentKey([]*node{s.a, s.c}, s.b)
}

// Someone with access to the folder plants a file with the name of a copy: it
// is never used, and the device goes on reporting the wrong key.
func TestPlantedKeyCopyIsNotUsed(t *testing.T) {
	s, _, _, _, y := sameEpoch(t, func(string) bool { return false })
	planted, err := keys.New()
	if err != nil {
		t.Fatal(err)
	}
	w, err := keys.Wrap(planted, s.a.dev.AgeRecipient())
	if err != nil {
		t.Fatal(err)
	}
	p, err := copyPath(core, 2, s.a.dev.ID, y.KeyChecks[core][1])
	if err != nil {
		t.Fatal(err)
	}
	s.mem.Put(p, w)
	s.a.refresh()
	s.a.recover(s.kit, y.Hash())
	s.c.refresh()
	if r := s.a.refresh(); !slices.Contains(r.BadKeys, KeyRef{core, 2}) {
		t.Errorf("bad keys %v", r.BadKeys)
	}
	if _, err := s.a.club.ScopeKey(ctx, core, 2); !errors.Is(err, ErrMissingKey) {
		t.Errorf("planted key used: %v", err)
	}
	if raw, err := s.mem.Get(ctx, p); err != nil || !bytes.Equal(raw, w) {
		t.Errorf("file was changed: %v", err)
	}
}

// With a third key of one epoch there is no room for all of them on the
// device. None is overwritten: the one leaving goes to the folder, encrypted
// for this device, and is found again if its branch is chosen after all.
func TestThirdKeyOfAnEpochIsKept(t *testing.T) {
	setup := func(t *testing.T) (s *forkSetup, right, other, draft []byte, path string) {
		s = newForkSetup(t)
		right = s.a.key(core, 1)
		put := func(table string) []byte {
			k, err := keys.New()
			if err != nil {
				t.Fatal(err)
			}
			w, err := keys.Wrap(k, s.a.dev.AgeRecipient())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.a.conn.Exec(`INSERT INTO `+table+` (scope, epoch, wrapped) VALUES (?, 1, ?)
				ON CONFLICT (scope, epoch) DO UPDATE SET wrapped = excluded.wrapped`, core, w); err != nil {
				t.Fatal(err)
			}
			return k
		}
		other, draft = put("sync_keys"), put("sync_key_drafts")
		path, err := copyPath(core, 1, s.a.dev.ID, keys.Check(core, 1, other))
		if err != nil {
			t.Fatal(err)
		}
		return s, right, other, draft, path
	}
	stored := func(s *forkSetup, table string) []byte {
		s.t.Helper()
		var w []byte
		if err := s.a.conn.QueryRow(`SELECT wrapped FROM `+table+` WHERE scope = ? AND epoch = 1`, core).Scan(&w); err != nil {
			s.t.Fatal(err)
		}
		k, err := keys.Unwrap(w, s.a.dev.Age)
		if err != nil {
			s.t.Fatal(err)
		}
		return k
	}
	t.Run("kept", func(t *testing.T) {
		s, right, other, draft, _ := setup(t)
		s.a.refresh()
		if !bytes.Equal(s.a.key(core, 1), right) || !bytes.Equal(stored(s, "sync_key_drafts"), draft) {
			t.Error("the accepted or the drafted key is wrong")
		}
		check := keys.Check(core, 1, other)
		w, err := s.a.club.fetchKey(ctx, core, 1, s.a.dev.ID, check, func(w []byte) error { return s.a.club.verifyWrapped(w, core, 1, check) })
		if err != nil {
			t.Fatalf("the third key is lost: %v", err)
		}
		if k, err := keys.Unwrap(w, s.a.dev.Age); err != nil || !bytes.Equal(k, other) {
			t.Errorf("the third key is another one: %v", err)
		}
	})
	for name, fail := range map[string]func(s *forkSetup, path string) error{
		"folder not writable": func(s *forkSetup, path string) error {
			err := errors.New("no space left")
			s.a.club.tr = &failBefore{Transport: s.mem, part: path, fn: func(string) error { return err }}
			return err
		},
		"name taken by another file": func(s *forkSetup, path string) error {
			s.mem.Put(path, []byte("x"))
			return ErrKeyConflict
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, _, other, draft, path := setup(t)
			want := fail(s, path)
			// Only this epoch waits; the refresh itself goes on.
			r := s.a.refresh()
			if !errors.Is(r.CopyErr, want) || !slices.Equal(r.BadKeys, []KeyRef{{core, 1}}) {
				t.Fatalf("got %v, want %v; bad keys %v", r.CopyErr, want, r.BadKeys)
			}
			if _, err := s.a.club.ScopeKey(ctx, core, 1); !errors.Is(err, ErrMissingKey) {
				t.Errorf("another key is used: %v", err)
			}
			if !bytes.Equal(stored(s, "sync_keys"), other) || !bytes.Equal(stored(s, "sync_key_drafts"), draft) {
				t.Error("a key was overwritten")
			}
		})
	}
}

// crashAfterACL fails everything after an ACL version was written, like a
// crash before the device accepted its own version.
type crashAfterACL struct {
	transport.Transport
	crashed bool
}

var errCrash = errors.New("crashed")

func (f *crashAfterACL) Create(c context.Context, path string, data []byte) error {
	err := f.Transport.Create(c, path, data)
	if e, ok := layout.Parse(path); ok && e.Kind == layout.KindACL {
		f.crashed = true
	}
	return err
}

func (f *crashAfterACL) List(c context.Context, prefix string) ([]transport.FileInfo, error) {
	if f.crashed {
		return nil, errCrash
	}
	return f.Transport.List(c, prefix)
}

// lostAfterCrash lets c, which may not read finance, crash right after it
// published a revocation of b. a competes with it, and the kit decides for a.
func lostAfterCrash(t *testing.T) *forkSetup {
	t.Helper()
	s := newForkSetup(t)
	s.withoutFinance(s.c)
	s.a.refresh()
	d := s.joins(s.a, "d") // reads finance, so that c has to rotate it
	s.c.refresh()
	rival := s.signed(s.a, s.a.club.Head(), 1<<41+1, nil)
	s.c.club.tr = &crashAfterACL{Transport: s.mem}
	if _, err := s.c.club.Revoke(ctx, d.dev.ID, nil, AcceptUnknown(db.ScopeFinance)); !errors.Is(err, errCrash) {
		t.Fatalf("setup: %v", err)
	}
	s.c.club.tr = s.mem
	s.publish(rival)
	if s.c.financeKeys() == 0 {
		t.Fatal("setup: no drafted key")
	}
	s.a.refresh()
	s.a.recover(s.kit, rival.Hash())
	return s
}

// A device without read access to a scope deletes the key it drafted for it
// also when its version lost: others may already have written with that key.
// Drafts of scopes it may read stay.
func TestDraftOfLostVersionWithoutReadRight(t *testing.T) {
	s := lostAfterCrash(t)
	s.c.reopen()
	s.c.refresh()
	if s.c.club.Fork() != nil || s.c.club.Status() != StatusMember {
		t.Fatalf("setup: c is %s", s.c.club.Status())
	}
	if n := s.c.financeKeys(); n != 0 {
		t.Errorf("%d rows for finance left", n)
	}
	if n := queryInt(t, s.c.conn, `SELECT COUNT(*) FROM sync_key_drafts WHERE scope = ?`, core); n != 1 {
		t.Errorf("%d drafts of a scope c may read", n)
	}
	// c can still revoke; the files of the lost version stay as they are.
	before := s.snapshotOf("")
	if _, err := s.c.club.Revoke(ctx, s.b.dev.ID, nil, AcceptUnknown(db.ScopeFinance)); err != nil {
		t.Fatal(err)
	}
	s.unchanged(before)
	s.currentKey([]*node{s.a, s.c}, s.b)
}

// The key a crashed device drafted for a version that lost stays when the
// device starts an epoch again, also if the files of that epoch are gone from
// the folder and sync_keys holds the key of yet another branch: the root key
// may still select its branch, and others may have written with it.
func TestDraftOfLostVersionSurvivesRotation(t *testing.T) {
	for name, another := range map[string]bool{"only the draft": false, "with a key of another branch": true} {
		t.Run(name, func(t *testing.T) {
			s := newForkSetup(t)
			rival := s.signed(s.c, s.a.club.Head(), 1<<41+1, nil)
			s.a.club.tr = &crashAfterACL{Transport: s.mem}
			if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); !errors.Is(err, errCrash) {
				t.Fatalf("setup: %v", err)
			}
			s.a.club.tr = s.mem
			var w []byte
			if err := s.a.conn.QueryRow(`SELECT wrapped FROM sync_key_drafts WHERE scope = ? AND epoch = 2`, core).Scan(&w); err != nil {
				t.Fatal(err)
			}
			draft, err := keys.Unwrap(w, s.a.dev.Age)
			if err != nil {
				t.Fatal(err)
			}
			s.publish(rival)
			s.c.refresh()
			s.c.recover(s.kit, rival.Hash())
			s.a.reopen()
			s.a.refresh()
			if s.a.club.Fork() != nil || s.a.club.Head().Epochs[core] != 1 {
				t.Fatal("setup: a does not follow the kit")
			}

			held := map[string][]byte{keys.Check(core, 2, draft): draft}
			if another {
				k, err := keys.New()
				if err != nil {
					t.Fatal(err)
				}
				w, err := keys.Wrap(k, s.a.dev.AgeRecipient())
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.a.conn.Exec(`INSERT INTO sync_keys (scope, epoch, wrapped) VALUES (?, 2, ?)`, core, w); err != nil {
					t.Fatal(err)
				}
				held[keys.Check(core, 2, k)] = k
			}
			for p := range s.snapshotOf(layout.KeysDir + string(core) + "/2/") {
				if err := s.mem.Delete(ctx, p); err != nil {
					t.Fatal(err)
				}
			}

			if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
				t.Fatal(err)
			}
			s.a.refresh()
			for check, want := range held {
				if k, err := s.a.club.LostKey(ctx, core, 2, check); err != nil || !bytes.Equal(k, want) {
					t.Errorf("a key of another branch is lost (the draft: %v): %v", bytes.Equal(want, draft), err)
				}
			}
			// The key of the lost branch never becomes the current one.
			head := s.a.club.Head()
			if bytes.Equal(s.a.key(core, head.Epochs[core]), draft) {
				t.Error("the key of the lost version is in use")
			}
			s.currentKey([]*node{s.a, s.c}, s.b)
		})
	}
}

// The key of a scope the device could read on the lost branch stays, since
// its own changes there are encrypted with it (ADR 0010).
func TestDraftReadableOnLostBranchStays(t *testing.T) {
	s := newForkSetup(t)
	k, err := keys.New()
	if err != nil {
		t.Fatal(err)
	}
	w, err := keys.Wrap(k, s.c.dev.AgeRecipient())
	if err != nil {
		t.Fatal(err)
	}
	names := func(a *acl.ACL) {
		a.Epochs[db.ScopeFinance]++
		a.KeyChecks[db.ScopeFinance] = append(slices.Clone(a.KeyChecks[db.ScopeFinance]), keys.Check(db.ScopeFinance, 2, k))
	}
	could := s.signed(s.a, s.base, 7, names)
	not := s.signed(s.a, s.base, 8, func(a *acl.ACL) {
		names(a)
		a.Device(s.c.dev.ID).Role = acl.RoleCoach
	})
	for _, tc := range []struct {
		name string
		head *acl.Version
		lost []*acl.Version
		want bool
	}{
		{"unknown version", not, nil, false},
		{"no right anywhere", not, []*acl.Version{not}, true},
		{"right on the lost branch", not, []*acl.Version{not, could}, false},
		{"right now", could, []*acl.Version{not}, false},
	} {
		if got := s.c.club.notForUs(db.ScopeFinance, 2, w, tc.head, tc.lost); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}

// A backup made while c rotated a scope it may not read holds the drafted
// key. After a restore the next refresh deletes it again, whichever branch
// the version belongs to.
func TestRestoreLeavesNoKeyWithoutReadRight(t *testing.T) {
	restored := func(t *testing.T, s *forkSetup, backup string) {
		t.Helper()
		conn, reason := restoreOver(t, s.c.conn, backup)
		if reason != "" {
			t.Fatal(reason)
		}
		s.c.conn = conn
		s.c.reopen()
		if s.c.financeKeys() == 0 {
			t.Fatal("setup: the backup has no key of finance")
		}
		s.c.refresh()
		if n := s.c.financeKeys(); n != 0 {
			t.Errorf("%d rows for finance left", n)
		}
		s.c.key(core, s.c.club.Head().Epochs[core])
	}
	t.Run("accepted version", func(t *testing.T) {
		s := newForkSetup(t)
		s.withoutFinance(s.c)
		s.a.refresh()
		d := s.joins(s.a, "d")
		s.c.refresh()
		backup := ""
		s.c.club.tr = &failBefore{Transport: s.mem, part: layout.ACLDir, fn: func(string) error {
			if backup == "" {
				backup = backupOf(t, s.c.conn)
			}
			return nil
		}}
		if _, err := s.c.club.Revoke(ctx, d.dev.ID, nil, AcceptUnknown(db.ScopeFinance)); err != nil {
			t.Fatal(err)
		}
		if n := s.c.financeKeys(); n != 0 {
			t.Fatalf("%d rows for finance before the restore", n)
		}
		restored(t, s, backup)
	})
	t.Run("lost version", func(t *testing.T) {
		s := lostAfterCrash(t)
		backup := backupOf(t, s.c.conn)
		s.c.reopen()
		s.c.refresh()
		if n := s.c.financeKeys(); n != 0 {
			t.Fatalf("%d rows for finance before the restore", n)
		}
		restored(t, s, backup)
	})
}

// Two admins revoke a device each before they see each other's files. Once
// the kit decided, every device that may read has the keys of the chosen
// branch, whichever key files the cloud client kept, without joining again.
func TestSameEpochOnBothBranches(t *testing.T) {
	folders := map[string]func(string) bool{
		"files of a": func(string) bool { return false },
		"files of c": func(string) bool { return true },
		"mixed":      nil, // every other file, set below
	}
	for name, theirs := range folders {
		for _, chooseA := range []bool{true, false} {
			branch := "c"
			if chooseA {
				branch = "a"
			}
			t.Run(name+", branch of "+branch, func(t *testing.T) {
				if theirs == nil {
					i := 0
					theirs = func(string) bool { i++; return i%2 == 0 }
				}
				s, d, e, x, y := sameEpoch(t, theirs)
				before := s.snapshotOf("")
				rest, out, chosen := []*node{s.a, s.c, d, e}, s.b, x
				if !chooseA {
					rest, out, chosen = []*node{s.a, s.c, d, s.b}, e, y
				}
				for _, n := range append(slices.Clone(rest), out) {
					if n.refresh(); n.club.Fork() == nil {
						t.Fatalf("%s sees no fork", n.name)
					}
				}
				s.a.recover(s.kit, chosen.Hash())
				for range 2 { // the first round may only bring the keys to the folder
					for _, n := range rest {
						n.refresh()
					}
				}
				for _, n := range rest {
					if r := n.refresh(); len(r.BadKeys)+len(r.MissingKeys) != 0 {
						t.Errorf("%s: bad keys %v, missing %v", n.name, r.BadKeys, r.MissingKeys)
					}
				}
				s.currentKey(rest, out)
				s.unchanged(before)

				// Every admin device can admit a reader, and so can the kit.
				s.currentKey([]*node{s.joins(s.a, "f"), s.joins(s.c, "g"), s.joins(d, "h")}, out)
				fresh := newNode(t, "i", s.mem)
				c, _, err := RecoverNew(ctx, fresh.conn, fresh.dev, s.mem, s.kit, "I", "PC", "")
				if err != nil {
					t.Fatalf("recovery on a new device: %v", err)
				}
				fresh.club = c
				if !bytes.Equal(fresh.key(core, 2), s.a.key(core, 2)) {
					t.Error("the recovered device has another key")
				}
			})
		}
	}
}
