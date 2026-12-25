package club

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"filippo.io/age"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// These tests cover the new epoch that starts when a device that may not read a
// scope may have its current key (§9, ADR 0012, issue #615).

const (
	finance = db.ScopeFinance
	bank    = db.ScopeMembersBank
	contact = db.ScopeMembersContact
)

func (n *node) role(target *node, role string) error {
	_, err := n.club.ChangeRole(ctx, target.dev.ID, role)
	return err
}

func (n *node) mustRole(target *node, role string) {
	n.t.Helper()
	if err := n.role(target, role); err != nil {
		n.t.Fatalf("%s: role %s for %s: %v", n.name, role, target.name, err)
	}
}

// noVersion makes the change fail between the key files and the ACL version.
func (n *node) noVersion(change func() error) {
	n.t.Helper()
	tr := n.club.tr
	n.club.tr = &failBefore{Transport: tr, part: "acl/", fn: func(string) error { return errAborted }}
	err := change()
	n.club.tr = tr
	if !errors.Is(err, errAborted) {
		n.t.Fatalf("aborted change: %v", err)
	}
}

func epochs(n *node) map[db.Scope]uint64 { return n.club.Head().Epochs }

// treasurerOnly are the scopes a treasurer reads and a coach does not, and
// asTreasurer what KeyHolders names for a coach that has their keys.
var treasurerOnly = []db.Scope{finance, bank, contact}

func asTreasurer(id string) []string {
	var out []string
	for _, sc := range treasurerOnly {
		out = append(out, string(sc)+" "+id)
	}
	return out
}

// asSecretary are the epochs after an aborted change to treasurer and then one
// to secretary. Epoch 2 of finance and members.bank was the aborted attempt's.
// The secretary may read members.contact and gains rw there.
func asSecretary() map[db.Scope]uint64 {
	return map[db.Scope]uint64{finance: 3, bank: 3, core: 2, contact: 2}
}

func (n *node) wantEpochs(when string, want map[db.Scope]uint64) {
	n.t.Helper()
	for _, sc := range db.Scopes {
		w := want[sc]
		if w == 0 {
			w = 1
		}
		if got := epochs(n)[sc]; got != w {
			n.t.Errorf("%s: %s epoch %d, want %d", when, sc, got, w)
		}
	}
}

// held returns "scope device" for every holder n's status names.
func (n *node) held() []string {
	n.t.Helper()
	holders, _, err := n.club.KeyHolders(ctx)
	if err != nil {
		n.t.Fatal(err)
	}
	out := []string{}
	for _, h := range holders {
		out = append(out, fmt.Sprintf("%s %s", h.Scope, h.DeviceID))
	}
	return out
}

func (n *node) wantHeld(when string, want ...string) {
	n.t.Helper()
	got := n.held()
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		n.t.Errorf("%s: %s names %v, want %v", when, n.name, got, want)
	}
}

// cannotOpen checks that no file x could ever have read, those in before and
// those in the folder now, gives it the current key of sc.
func cannotOpen(t *testing.T, tr transport.Transport, head *acl.Version, x age.Identity, before map[string]string, scopes ...db.Scope) {
	t.Helper()
	now := files(t, tr)
	for _, sc := range scopes {
		e := head.Epochs[sc]
		for _, all := range []map[string]string{before, now} {
			for p, raw := range all {
				if !strings.HasPrefix(p, "keys/"+string(sc)+"/") {
					continue
				}
				if k, err := keys.Unwrap([]byte(raw), x); err == nil && keys.Verify(sc, e, k, head.KeyChecks[sc][e-1]) == nil {
					t.Errorf("%s opens %s/%d", p, sc, e)
				}
			}
		}
	}
}

// A role change that fails at the ACL version, then a smaller role: the device
// has the current keys of the first role, so new ones start. That holds if it
// deleted its files (own record), and on another admin device if they are there.
func TestSmallerRoleAfterAbortedChange(t *testing.T) {
	for _, tc := range []struct {
		name    string
		second  func(s *forkSetup) *node
		deleted bool
		missed  bool // the limit of ADR 0012, section 4
	}{
		{name: "same device", second: func(s *forkSetup) *node { return s.a }},
		{name: "same device, files deleted", second: func(s *forkSetup) *node { return s.a }, deleted: true},
		{name: "same device after a restart, files deleted", second: func(s *forkSetup) *node { s.a.reopen(); return s.a }, deleted: true},
		{name: "another admin device", second: func(s *forkSetup) *node { return s.c }},
		{name: "another admin device, files deleted", second: func(s *forkSetup) *node { return s.c }, deleted: true, missed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newForkSetup(t)
			s.a.noVersion(func() error { return s.a.role(s.b, acl.RoleTreasurer) })
			held := asTreasurer(s.b.dev.ID)
			s.a.wantHeld("after the attempt", held...)
			read := files(t, s.mem)
			if tc.deleted {
				for _, sc := range treasurerOnly {
					if err := s.mem.Delete(ctx, layout.KeyPath(sc, 1, s.b.dev.ID)); err != nil {
						t.Fatal(err)
					}
				}
			}
			n := tc.second(s)
			n.wantHeld("before the second change", s.a.heldIf(n, held)...)
			n.mustRole(s.b, acl.RoleSecretary)
			s.a.refresh()
			if tc.missed {
				n.wantEpochs("not known here", map[db.Scope]uint64{core: 2, contact: 2})
				s.a.wantHeld("still", held[:2]...)
				// Whatever the first device changes next ends it.
				s.a.mustRole(s.c, acl.RoleBoard)
				n = s.a
			}
			n.wantEpochs("second change", asSecretary())
			cannotOpen(t, s.mem, n.club.Head(), s.b.dev.Age, read, finance, bank)
			s.currentKey([]*node{s.a, s.b, s.c})
			s.a.wantHeld("after the new epoch")
			// Every authorized device goes on: the next version starts nothing.
			n.mustRole(s.c, acl.RoleBoard)
			n.wantEpochs("next change", asSecretary())
			s.allKeys(s.a, s.b, s.c)
		})
	}
}

// heldIf returns held if n is a, which has the record, else nothing.
func (a *node) heldIf(n *node, held []string) []string {
	if n == a {
		return held
	}
	return nil
}

// The same with the recovery kit: the second reset gives the device a smaller
// role than the first.
func TestSmallerRoleAfterAbortedReset(t *testing.T) {
	s := newForkSetup(t)
	s.manipulated(func(next *acl.ACL) {
		next.Roles["guest"] = acl.Role{core: acl.Read, db.ScopeInventory: acl.Read}
		next.Device(s.b.dev.ID).Role = "guest"
	})
	s.a.refresh()
	s.a.noVersion(func() error {
		_, _, err := s.reset(s.a, "", map[string]string{s.b.dev.ID: acl.RoleTreasurer})
		return err
	})
	read := files(t, s.mem)
	for _, sc := range []db.Scope{finance, bank} {
		_ = s.mem.Delete(ctx, layout.KeyPath(sc, 1, s.b.dev.ID))
	}
	if _, _, err := s.reset(s.a, "", map[string]string{s.b.dev.ID: acl.RoleSecretary}); err != nil {
		t.Fatal(err)
	}
	s.a.wantEpochs("second reset", asSecretary())
	cannotOpen(t, s.mem, s.a.club.Head(), s.b.dev.Age, read, finance, bank)
	s.currentKey([]*node{s.a, s.b, s.c})
}

// A version that let the device read and lost against one of the root key: every
// device that knows it starts new epochs, also without the key files.
func TestSmallerRoleAfterLostVersion(t *testing.T) {
	for _, by := range []string{"author", "another"} {
		t.Run(by, func(t *testing.T) {
			s := newForkSetup(t)
			y := s.signed(s.c, s.base, 8, nil)
			y5 := s.rootSigned(y, 9)
			s.a.club.tr = &onACLCreate{Transport: s.mem, fn: sync.OnceFunc(func() { s.publish(y, y5) })}
			if err := s.a.role(s.b, acl.RoleTreasurer); !errors.Is(err, acl.ErrLostConcurrent) {
				t.Fatalf("setup: %v", err)
			}
			s.a.club.tr = s.mem
			read := files(t, s.mem)
			for _, sc := range treasurerOnly {
				if err := s.mem.Delete(ctx, layout.KeyPath(sc, 1, s.b.dev.ID)); err != nil {
					t.Fatal(err)
				}
			}
			n := s.a
			if by == "another" {
				n = s.c
			}
			n.refresh()
			held := asTreasurer(s.b.dev.ID)
			n.wantHeld("lost version", held...)
			n.reopen()
			n.wantHeld("lost version after a restart", held...)
			n.mustRole(s.b, acl.RoleSecretary)
			n.wantEpochs("second change", asSecretary())
			cannotOpen(t, s.mem, n.club.Head(), s.b.dev.Age, read, finance, bank)
			s.currentKey([]*node{s.a, s.b, s.c})
			n.wantHeld("after the new epoch")
		})
	}
}

// A second try with the same role, an ordinary role change, admission and
// removal start no epoch beyond the ones they start anyway.
func TestNoAdditionalEpoch(t *testing.T) {
	s := newForkSetup(t)
	s.a.noVersion(func() error { return s.a.role(s.b, acl.RoleTreasurer) })
	s.a.mustRole(s.b, acl.RoleTreasurer)
	// The gain of rights takes a new key, not the one of the attempt (ADR 0011).
	raised := map[db.Scope]uint64{finance: 3, bank: 3}
	s.a.wantEpochs("same role again", raised)
	d := s.joins(s.a, "d")
	s.a.wantEpochs("admission", raised)
	if err := s.revoked(s.a, d)(); err != nil {
		t.Fatal(err)
	}
	after := map[db.Scope]uint64{}
	for _, sc := range db.Scopes {
		after[sc] = max(raised[sc], 1) + 1
	}
	s.a.wantEpochs("removal", after)
	s.a.mustRole(s.c, acl.RoleBoard)
	s.a.wantEpochs("change without rights", after)
	s.a.wantHeld("nobody")
	s.currentKey([]*node{s.a, s.b, s.c}, d)
}

// An admission that fails, and another version in between: the device nobody
// lists has the current keys. Repeated at once, nothing starts.
func TestAbortedAdmission(t *testing.T) {
	for _, between := range []bool{false, true} {
		t.Run(fmt.Sprint(between), func(t *testing.T) {
			s := newForkSetup(t)
			d := newNode(t, "d", s.mem)
			d.join(s.a.invite(acl.RoleBoard))
			code := s.a.exchange(d)
			s.a.noVersion(func() error { _, err := s.a.club.Approve(ctx, d.dev.ID, code); return err })
			// Always stored, although no version lists the device.
			var held []string
			for _, sc := range db.Scopes {
				held = append(held, string(sc)+" "+d.dev.ID)
			}
			s.a.wantHeld("aborted admission", held...)
			want := map[db.Scope]uint64{}
			if between {
				read := files(t, s.mem)
				for _, sc := range db.Scopes {
					if err := s.mem.Delete(ctx, layout.KeyPath(sc, 1, d.dev.ID)); err != nil {
						t.Fatal(err)
					}
					want[sc] = 2
				}
				s.a.mustRole(s.c, acl.RoleBoard)
				cannotOpen(t, s.mem, s.a.club.Head(), d.dev.Age, read, db.Scopes...)
			}
			r := d.complete(s.a.approve(d))
			if d.club.Status() != StatusMember || len(r.MissingKeys) != 0 {
				t.Fatalf("d is %s, missing %v", d.club.Status(), r.MissingKeys)
			}
			s.a.wantEpochs("admitted", want)
			s.currentKey([]*node{s.a, s.b, s.c, d})
			s.a.wantHeld("admitted")
		})
	}
}

// Files anybody can put into the folder cost at most one epoch per version.
// Names that are no key file, and copies of another key, cost none.
func TestForeignKeyFiles(t *testing.T) {
	s := newForkSetup(t)
	change := func() { t.Helper(); s.a.mustRole(s.c, acl.RoleBoard) }
	other, err := copyPath(finance, 1, s.b.dev.ID, keys.Check(finance, 1, make([]byte, keys.Size)))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{other, "keys/finance/1/.DS_Store", "keys/finance/1/" + s.b.dev.ID + " (1).age", layout.KeyPath(finance, 2, s.b.dev.ID)} {
		s.mem.Put(p, []byte("x"))
	}
	change()
	s.a.wantEpochs("no key file of the current key", nil)
	want := uint64(1)
	for i := range 3 {
		p := layout.KeyPath(finance, epochs(s.a)[finance], s.b.dev.ID)
		if i == 1 {
			head := s.a.club.Head()
			if p, err = copyPath(finance, head.Epochs[finance], s.b.dev.ID, currentCheck(head.ACL, finance)); err != nil {
				t.Fatal(err)
			}
		}
		s.mem.Put(p, []byte("x"))
		change()
		if want++; i == 0 {
			want++ // epoch 2 is occupied
		}
		s.a.wantEpochs(p, map[db.Scope]uint64{finance: want})
	}
	change()
	s.a.wantEpochs("nothing new", map[db.Scope]uint64{finance: want})
	s.currentKey([]*node{s.a, s.b, s.c})
}

// A gain of rights with a key file already written: the next attempt takes a
// new key and another epoch, although only a write failed (ADR 0011, section 2).
func TestGainAfterWriteErrorTakesNewKey(t *testing.T) {
	s := newForkSetup(t)
	n := 0
	s.a.club.tr = &failBefore{Transport: s.mem, part: "keys/finance/2/", fn: func(string) error {
		if n++; n > 1 {
			return errAborted
		}
		return nil
	}}
	if err := s.a.role(s.b, acl.RoleTreasurer); !errors.Is(err, errAborted) {
		t.Fatal(err)
	}
	s.a.club.tr = s.mem
	old := s.attemptKey(s.a, finance, 2)
	s.a.mustRole(s.b, acl.RoleTreasurer)
	head := s.a.club.Head()
	if head.Epochs[finance] != 3 || keys.Verify(finance, 3, old, head.KeyChecks[finance][2]) == nil {
		t.Errorf("finance epoch %d", head.Epochs[finance])
	}
	s.currentKey([]*node{s.a, s.b, s.c})
}

// hold leaves b with the current keys of treasurerOnly. The files of the epochs
// the attempt began are gone, so that the next one is 2.
func (s *blockSetup) hold() {
	s.t.Helper()
	s.a.noVersion(func() error { return s.a.role(s.b, acl.RoleTreasurer) })
	for _, sc := range treasurerOnly {
		if err := os.RemoveAll(s.path(epochDir(sc, 2))); err != nil {
			s.t.Fatal(err)
		}
	}
}

// wrapped is a folder whose listing or files of some paths fail.
type wrapped struct {
	transport.Transport
	list   func(prefix string) error
	create func(path string) error
	get    func(path string) error
}

func (w *wrapped) List(c context.Context, prefix string) ([]transport.FileInfo, error) {
	if w.list != nil {
		if err := w.list(prefix); err != nil {
			return nil, err
		}
	}
	return w.Transport.List(c, prefix)
}

func (w *wrapped) Create(c context.Context, path string, data []byte) error {
	if w.create != nil {
		if err := w.create(path); err != nil {
			return err
		}
	}
	return w.Transport.Create(c, path, data)
}

func (w *wrapped) GetLimited(c context.Context, path string, limit int64) ([]byte, error) {
	if w.get != nil {
		if err := w.get(path); err != nil {
			return nil, err
		}
	}
	return w.Transport.GetLimited(c, path, limit)
}

var errFolder = errors.New("the folder does not allow it")

// failAt fails for every path below one of dirs.
func failAt(dirs ...string) func(string) error {
	return func(p string) error {
		if slices.ContainsFunc(dirs, func(d string) bool { return strings.HasPrefix(p, d) }) {
			return errFolder
		}
		return nil
	}
}

// Whatever keeps the epoch from starting, an admission and the kit succeed and
// the devices are named, also after a restart and without the files. The next
// version starts the epoch. Removing the device fails instead.
func TestEpochThatCannotStart(t *testing.T) {
	for _, tc := range []struct {
		name  string
		block func(s *blockSetup) transport.Transport
	}{
		{"more than 64 occupied epochs", func(s *blockSetup) transport.Transport {
			for e := uint64(2); e < maxSkippedEpochs+4; e++ {
				s.plant("file", epochDir(finance, e))
			}
			return s.a.tr
		}},
		{"new epoch not writable", func(s *blockSetup) transport.Transport {
			return &wrapped{Transport: s.a.tr, create: failAt(epochDir(finance, 2) + "/")}
		}},
		{"scope not listable", func(s *blockSetup) transport.Transport {
			return &wrapped{Transport: s.a.tr, list: failAt("keys/finance/")}
		}},
		{"files never read back", func(s *blockSetup) transport.Transport {
			return &wrapped{Transport: s.a.tr, get: failAt("keys/finance/")}
		}},
	} {
		for _, change := range []string{"admission", "kit", "removal"} {
			t.Run(tc.name+"/"+change, func(t *testing.T) {
				s := newBlockSetup(t)
				s.hold()
				read := files(t, s.a.tr)
				good := s.a.club.tr
				s.a.club.tr = tc.block(s)
				before := s.a.club.Head()
				var err error
				switch change {
				case "admission":
					d := s.node("d")
					s.a.admit(d, acl.RoleCoach)
				case "kit":
					_, err = s.a.club.Recover(ctx, s.kit, "", "", "")
				case "removal":
					if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil, AcceptUnknown(db.Scopes...)); err == nil {
						t.Fatal("the removal fell back")
					}
					s.a.club.tr = good
					s.unchanged(before)
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if e := epochs(s.a); e[finance] != 1 || e[bank] != 2 {
					t.Fatalf("epochs %v", e)
				}
				s.a.reopen()
				s.a.wantHeld("fallback", "finance "+s.b.dev.ID)
				if err := os.Remove(s.path(layout.KeyPath(finance, 1, s.b.dev.ID))); err != nil {
					t.Fatal(err)
				}
				if tc.name == "more than 64 occupied epochs" {
					for e := uint64(2); e < maxSkippedEpochs+4; e++ {
						if err := os.Remove(s.path(epochDir(finance, e))); err != nil {
							t.Fatal(err)
						}
					}
				}
				s.a.mustRole(s.c, acl.RoleBoard)
				if e := epochs(s.a); e[finance] < 2 {
					t.Fatalf("epochs %v", e)
				}
				cannotOpen(t, s.a.tr, s.a.club.Head(), s.b.dev.Age, read, finance, bank)
				s.a.wantHeld("next version")
				s.synced(s.a, s.b, s.c)
			})
		}
	}
}

// A file or a link in place of the next epoch is skipped, and the new readers
// of later versions sync.
func TestExtraEpochSkipsBlockedOne(t *testing.T) {
	for _, kind := range []string{"file", "dead link"} {
		t.Run(kind, func(t *testing.T) {
			s := newBlockSetup(t)
			s.hold()
			s.plant(kind, epochDir(finance, 2))
			s.a.mustRole(s.c, acl.RoleBoard)
			if e := epochs(s.a); e[finance] != 3 {
				t.Fatalf("epochs %v", e)
			}
			d := s.node("d")
			s.a.admit(d, acl.RoleBoard)
			s.a.mustRole(s.b, acl.RoleTreasurer)
			s.synced(s.a, s.b, s.c, d)
		})
	}
}

// If the epoch is blocked and the folder of keys takes no files at all, an
// admission succeeds only for a device that may not read the scope: a file a
// new reader needs is never left out.
func TestAdmissionNeedsKeyFiles(t *testing.T) {
	for role, works := range map[string]bool{acl.RoleCoach: true, acl.RoleBoard: false} {
		t.Run(role, func(t *testing.T) {
			s := newBlockSetup(t)
			s.hold()
			d := s.node("d")
			d.join(s.a.invite(role))
			code := s.a.exchange(d)
			s.a.club.tr = &wrapped{Transport: s.a.tr, create: failAt("keys/finance/")}
			_, err := s.a.club.Approve(ctx, d.dev.ID, code)
			if (err == nil) != works {
				t.Fatalf("got %v", err)
			}
			if listed := s.a.club.Head().Device(d.dev.ID) != nil; listed != works {
				t.Errorf("listed %v", listed)
			}
		})
	}
}

// A removed device may have the key of a scope it could never read. That epoch
// must start, so the removal fails while it cannot, and also if nobody can look
// who has the key.
func TestRemovalNeverFallsBack(t *testing.T) {
	s := newBlockSetup(t)
	s.hold()
	before := s.a.club.Head()
	for name, w := range map[string]*wrapped{
		"not writable":     {Transport: s.a.tr, create: failAt("keys/finance/")},
		"cannot be listed": {Transport: s.a.tr, list: failAt("keys/finance/")},
	} {
		s.a.club.tr = w
		if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); !errors.Is(err, errFolder) {
			t.Fatalf("%s: %v", name, err)
		}
		s.a.club.tr = s.a.tr
		s.unchanged(before)
	}
	read := files(t, s.a.tr)
	if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.b.refresh()
	cannotOpen(t, s.a.tr, s.a.club.Head(), s.b.dev.Age, read, db.ScopeFinance, bank, core)
	s.a.wantHeld("removed")
	s.synced(s.a, s.c)
}

// Nobody is known, and the folder cannot be listed: the change goes on and says
// so once.
func TestHoldersNotChecked(t *testing.T) {
	s := newBlockSetup(t)
	s.a.club.tr = &wrapped{Transport: s.a.tr, list: failAt("keys/finance/")}
	s.a.mustRole(s.c, acl.RoleBoard)
	if _, unchecked, err := s.a.club.KeyHolders(ctx); err != nil || !slices.Equal(unchecked, []db.Scope{finance}) {
		t.Errorf("unchecked %v, %v", unchecked, err)
	}
	s.a.club.tr = s.a.tr
	s.a.mustRole(s.c, acl.RoleBoard)
	if _, unchecked, err := s.a.club.KeyHolders(ctx); err != nil || len(unchecked) != 0 {
		t.Errorf("unchecked %v, %v", unchecked, err)
	}
	s.a.wantEpochs("nobody", nil)
}

// Something other than a directory in place of the current epoch: nobody can see
// who has the key. A removal starts a new epoch of that scope too, or fails;
// every other change goes on and says so.
func TestCurrentEpochBlocked(t *testing.T) {
	for _, kind := range []string{"file", "dead link"} {
		for _, change := range []string{"admission", "kit", "removal", "removal not possible"} {
			t.Run(kind+"/"+change, func(t *testing.T) {
				s := newBlockSetup(t)
				if err := os.RemoveAll(s.path(epochDir(finance, 1))); err != nil {
					t.Fatal(err)
				}
				s.plant(kind, epochDir(finance, 1))
				before := s.a.club.Head()
				switch change {
				case "admission":
					s.a.admit(s.node("d"), acl.RoleCoach)
				case "kit":
					if _, err := s.a.club.Recover(ctx, s.kit, "", "", ""); err != nil {
						t.Fatal(err)
					}
				case "removal":
					if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
						t.Fatal(err)
					}
					if e := epochs(s.a)[finance]; e != 2 {
						t.Errorf("finance epoch %d", e)
					}
					s.synced(s.a, s.c)
					return
				case "removal not possible":
					s.a.club.tr = &wrapped{Transport: s.a.tr, create: failAt("keys/finance/")}
					if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); !errors.Is(err, errFolder) {
						t.Fatalf("got %v", err)
					}
					s.a.club.tr = s.a.tr
					s.unchanged(before)
					return
				}
				if _, unchecked, err := s.a.club.KeyHolders(ctx); err != nil || !slices.Equal(unchecked, []db.Scope{finance}) {
					t.Errorf("unchecked %v, %v", unchecked, err)
				}
				s.a.wantEpochs("not checked", nil)
			})
		}
	}
}

// The same where the admin device that makes the change may not read the scope
// itself, so that it has no key of it.
func TestCurrentEpochBlockedForNonReader(t *testing.T) {
	for _, kind := range []string{"file", "dead link"} {
		for _, change := range []string{"admission", "kit", "removal with kit", "removal", "removal not possible"} {
			t.Run(kind+"/"+change, func(t *testing.T) {
				s := newBlockSetup(t)
				// Only b reads finance.
				s.a.mustRole(s.b, acl.RoleTreasurer)
				d := s.node("d")
				s.a.admit(d, acl.RoleCoach)
				s.a.club.mu.Lock()
				_, err := s.a.club.mutate(ctx, nil, "", nil, func(next *acl.ACL) error {
					delete(next.Roles[acl.RoleBoard], finance)
					return nil
				})
				s.a.club.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
				s.synced(s.a, s.b, s.c, d)
				before := s.c.club.Head()
				e := before.Epochs[finance]
				if before.Perm(s.c.dev.ID, finance).CanRead() {
					t.Fatal("setup: c reads finance")
				}
				if err := os.RemoveAll(s.path(epochDir(finance, e))); err != nil {
					t.Fatal(err)
				}
				s.plant(kind, epochDir(finance, e))

				switch change {
				case "admission":
					s.c.admit(s.node("e"), acl.RoleCoach)
				case "kit":
					_, err = s.c.club.Recover(ctx, s.kit, "", "", "")
				case "removal with kit":
					_, err = s.c.club.RevokeWithRoot(ctx, s.kit, d.dev.ID, nil)
				case "removal":
					_, err = s.c.club.Revoke(ctx, d.dev.ID, nil)
				case "removal not possible":
					s.c.club.tr = &wrapped{Transport: s.c.tr, create: failAt("keys/finance/")}
					if _, err := s.c.club.Revoke(ctx, d.dev.ID, nil); !errors.Is(err, errFolder) {
						t.Fatalf("got %v", err)
					}
					s.c.club.tr = s.c.tr
					s.c.refresh()
					s.c.mustFollow(before)
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				_, unchecked, err := s.c.club.KeyHolders(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if strings.HasPrefix(change, "removal") {
					// A new epoch, whose key the only reader gets.
					if got := epochs(s.c)[finance]; got != e+1 || len(unchecked) != 0 {
						t.Errorf("finance epoch %d, want %d; unchecked %v", got, e+1, unchecked)
					}
					s.synced(s.c, s.a, s.b)
					return
				}
				if got := epochs(s.c)[finance]; got != e || !slices.Equal(unchecked, []db.Scope{finance}) {
					t.Errorf("finance epoch %d, want %d; unchecked %v", got, e, unchecked)
				}
			})
		}
	}
}

// If the kit gives the device a role that may read the blocked scope, it needs
// the key that is in the blocked place. So the kit fails and publishes nothing.
func TestKitNeedsBlockedCurrentKey(t *testing.T) {
	s := newBlockSetup(t)
	s.a.club.mu.Lock()
	_, err := s.a.club.mutate(ctx, nil, "", nil, func(next *acl.ACL) error {
		next.Roles["office"] = maps.Clone(next.Roles[acl.RoleBoard])
		delete(next.Roles["office"], finance)
		next.Device(s.c.dev.ID).Role = "office"
		return nil
	})
	s.a.club.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	s.synced(s.a, s.b, s.c)
	before := s.c.club.Head()
	if err := os.RemoveAll(s.path(epochDir(finance, before.Epochs[finance]))); err != nil {
		t.Fatal(err)
	}
	s.plant("file", epochDir(finance, before.Epochs[finance]))
	if _, err := s.c.club.Recover(ctx, s.kit, "", "", ""); !errors.Is(err, ErrMissingKey) {
		t.Fatalf("got %v", err)
	}
	s.c.refresh()
	s.c.mustFollow(before)
	// The device that has the key can still make changes.
	s.a.mustRole(s.b, acl.RoleCoach)
}

// The error of a change that failed after it may have written current keys
// names the devices, and only then: the caller has to say that the next change
// belongs on this device (ADR 0012, section 4).
func TestAbortedChangeNamesHolders(t *testing.T) {
	named := func(t *testing.T, err, cause error, want ...string) {
		t.Helper()
		if !errors.Is(err, cause) || err.Error() == "" {
			t.Fatalf("got %v, want %v", err, cause)
		}
		var held *HeldKeysError
		got := []string{}
		if errors.As(err, &held) {
			for _, h := range held.Holders {
				if h.Device == nil || h.Device.Person == "" {
					t.Errorf("%s has no name", h.DeviceID)
				}
				got = append(got, string(h.Scope)+" "+h.DeviceID)
			}
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("names %v, want %v", got, want)
		}
	}
	fail := func(s *forkSetup, part string) {
		s.a.club.tr = &failBefore{Transport: s.mem, part: part, fn: func(string) error { return errAborted }}
	}

	t.Run("role change", func(t *testing.T) {
		s := newForkSetup(t)
		fail(s, "acl/")
		named(t, s.a.role(s.b, acl.RoleTreasurer), errAborted, asTreasurer(s.b.dev.ID)...)
		s.a.club.tr = s.mem
		s.a.wantHeld("as in the status", asTreasurer(s.b.dev.ID)...)
		// b is a reader of all but nothing current is left over: no new names.
		s.a.mustRole(s.b, acl.RoleTreasurer)
		fail(s, "acl/")
		named(t, s.a.role(s.b, acl.RoleTreasurer), errAborted)
	})
	t.Run("at a key file", func(t *testing.T) {
		s := newForkSetup(t)
		fail(s, layout.KeyPath(bank, 1, s.b.dev.ID))
		named(t, s.a.role(s.b, acl.RoleTreasurer), errAborted, asTreasurer(s.b.dev.ID)...)
	})
	t.Run("before the first key file", func(t *testing.T) {
		s := newForkSetup(t)
		fail(s, "acl/")
		if _, err := s.a.conn.Exec(`CREATE TRIGGER no_record BEFORE INSERT ON sync_key_recipients BEGIN SELECT RAISE(ABORT, 'no record'); END`); err != nil {
			t.Fatal(err)
		}
		err := s.a.role(s.b, acl.RoleTreasurer)
		var held *HeldKeysError
		if err == nil || errors.As(err, &held) {
			t.Errorf("got %v, names %v", err, held)
		}
	})
	t.Run("admission", func(t *testing.T) {
		s := newForkSetup(t)
		d := newNode(t, "d", s.mem)
		d.join(s.a.invite(acl.RoleCoach))
		code := s.a.exchange(d)
		fail(s, "acl/")
		_, err := s.a.club.Approve(ctx, d.dev.ID, code)
		named(t, err, errAborted, string(core)+" "+d.dev.ID, string(db.ScopeInventory)+" "+d.dev.ID)
	})
	t.Run("removal", func(t *testing.T) {
		s := newForkSetup(t)
		fail(s, "acl/")
		named(t, s.revoked(s.a, s.c)(), errAborted)
	})
	t.Run("lost version", func(t *testing.T) {
		s := newForkSetup(t)
		y := s.signed(s.c, s.base, 8, nil)
		y5 := s.rootSigned(y, 9)
		s.a.club.tr = &onACLCreate{Transport: s.mem, fn: sync.OnceFunc(func() { s.publish(y, y5) })}
		named(t, s.a.role(s.b, acl.RoleTreasurer), acl.ErrLostConcurrent, asTreasurer(s.b.dev.ID)...)
	})
	// The version that won counts, not the one a's change followed: there the
	// attempt's keys are not current any more, or b may have them.
	for _, tc := range []struct {
		name string
		won  func(s *forkSetup, next *acl.ACL)
		want []db.Scope
	}{
		{"lost to a new epoch", func(_ *forkSetup, next *acl.ACL) {
			next.Epochs[finance]++
			// Not the key a's attempt has for the same number.
			next.KeyChecks[finance] = append(next.KeyChecks[finance], next.KeyChecks[bank][0])
		}, []db.Scope{bank, contact}},
		{"lost to a version that lets the device read", func(s *forkSetup, next *acl.ACL) {
			next.Device(s.b.dev.ID).Role = acl.RoleTreasurer
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newForkSetup(t)
			y := s.signed(s.c, s.base, 8, func(next *acl.ACL) { tc.won(s, next) })
			y5 := s.rootSigned(y, 9)
			s.a.club.tr = &onACLCreate{Transport: s.mem, fn: sync.OnceFunc(func() { s.publish(y, y5) })}
			err := s.a.role(s.b, acl.RoleTreasurer)
			s.a.mustFollow(y5)
			want := []string{}
			for _, sc := range tc.want {
				want = append(want, string(sc)+" "+s.b.dev.ID)
			}
			named(t, err, acl.ErrLostConcurrent, want...)
			s.a.wantHeld("as in the status", want...)
		})
	}
	// Whoever enters the kit may not be the one who uses the device later.
	t.Run("kit on this device", func(t *testing.T) {
		s := newForkSetup(t)
		s.b.club.tr = &failBefore{Transport: s.mem, part: "acl/", fn: func(string) error { return errAborted }}
		_, err := s.b.club.Recover(ctx, s.kit, "", "", "")
		want := append(asTreasurer(s.b.dev.ID), string(db.ScopeAdmin)+" "+s.b.dev.ID)
		named(t, err, errAborted, want...)
		s.b.wantHeld("as in the status", want...)
	})
	t.Run("kit on a board device", func(t *testing.T) {
		s := newForkSetup(t)
		fail(s, "acl/")
		_, err := s.a.club.Recover(ctx, s.kit, "", "", "")
		named(t, err, errAborted)
	})
	t.Run("kit on a new device", func(t *testing.T) {
		s := newForkSetup(t)
		d := newNode(t, "d", s.mem)
		tr := &failBefore{Transport: s.mem, part: "acl/", fn: func(string) error { return errAborted }}
		_, _, err := RecoverNew(ctx, d.conn, d.dev, tr, s.kit, "D", "PC", "")
		var want []string
		for _, sc := range db.Scopes {
			want = append(want, string(sc)+" "+d.dev.ID)
		}
		named(t, err, errAborted, want...)
	})
}

// A holder is known, but the folder cannot be looked into: the status says both,
// unless the new epoch started.
func TestHolderKnownButNotChecked(t *testing.T) {
	for _, starts := range []bool{false, true} {
		t.Run(fmt.Sprint(starts), func(t *testing.T) {
			s := newBlockSetup(t)
			s.hold()
			w := &wrapped{Transport: s.a.tr, list: failAt(epochDir(finance, 1) + "/")}
			want := []db.Scope(nil)
			if !starts {
				w.create = failAt(epochDir(finance, 2) + "/")
				want = []db.Scope{finance}
			}
			s.a.club.tr = w
			s.a.mustRole(s.c, acl.RoleBoard)
			holders, unchecked, err := s.a.club.KeyHolders(ctx)
			if err != nil || !slices.Equal(unchecked, want) || (len(holders) == 0) != starts {
				t.Errorf("holders %v, unchecked %v, %v", holders, unchecked, err)
			}
		})
	}
}

// The second try: a file that is missing once at the read-back costs one more
// epoch, a write that fails once costs none. fn and MakeRoom run once.
func TestExtraEpochSecondTry(t *testing.T) {
	for name, tc := range map[string]struct {
		epoch uint64
		block func(s *forkSetup, once func(string) error) transport.Transport
	}{
		"missing at the read-back": {3, func(s *forkSetup, once func(string) error) transport.Transport {
			return &wrapped{Transport: s.mem, get: func(p string) error {
				if once(p) != nil {
					return transport.ErrNotExist
				}
				return nil
			}}
		}},
		"write error": {2, func(s *forkSetup, once func(string) error) transport.Transport {
			return &wrapped{Transport: s.mem, create: once}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newForkSetup(t)
			s.mem.Put(layout.KeyPath(finance, 1, s.b.dev.ID), []byte("x"))
			failed := false
			s.a.club.tr = tc.block(s, func(p string) error {
				if !failed && strings.HasPrefix(p, "keys/finance/2/") {
					failed = true
					return errFolder
				}
				return nil
			})
			calls := 0
			change := setRole(s.c.dev.ID, acl.RoleBoard)
			s.a.club.mu.Lock()
			v, err := s.a.club.mutate(ctx, nil, "", nil, func(next *acl.ACL) error { calls++; return change(next) })
			s.a.club.mu.Unlock()
			if err != nil || calls != 1 || !failed || v.Epochs[finance] != tc.epoch {
				t.Fatalf("%v, %d calls, failed %v, epoch %d", err, calls, failed, v.Epochs[finance])
			}
			s.currentKey([]*node{s.a, s.b, s.c})
			s.a.wantHeld("started")
		})
	}
	t.Run("new device with the kit", func(t *testing.T) {
		s := newForkSetup(t)
		s.mem.Put(layout.KeyPath(finance, 1, s.b.dev.ID), []byte("x"))
		n := newNode(t, "n", s.mem)
		rooms := 0
		c, v, err := RecoverNew(ctx, n.conn, n.dev, &wrapped{Transport: s.mem, create: failAt("keys/finance/2/")}, s.kit, "N", "PC", "",
			MakeRoom(func(context.Context) error { rooms++; return nil }))
		if err != nil || rooms != 1 || v.Epochs[finance] != 1 {
			t.Fatalf("%v, %d rooms", err, rooms)
		}
		n.club = c
		n.wantHeld("fallback", "finance "+s.b.dev.ID)
	})
}

// Between two signatures the state changes, or the context ends: nothing is
// published.
func TestExtraEpochPublishesNothing(t *testing.T) {
	t.Run("state changed", func(t *testing.T) {
		s := newForkSetup(t)
		s.mem.Put(layout.KeyPath(finance, 1, s.b.dev.ID), []byte("x"))
		id := s.preview(s.a).ID
		done := false
		s.a.club.tr = &wrapped{Transport: s.mem, create: func(p string) error {
			if strings.HasPrefix(p, "keys/finance/2/") {
				if !done {
					done = true
					s.c.mustRole(s.b, acl.RoleSecretary)
				}
				return errFolder
			}
			return nil
		}}
		if _, err := s.a.club.Recover(ctx, s.kit, "", "", "", Confirmed(id)); !errors.Is(err, ErrStateChanged) || !done {
			t.Fatalf("got %v", err)
		}
		s.a.club.tr = s.mem
		s.a.refresh()
		s.a.mustFollow(s.c.club.Head())
	})
	t.Run("context", func(t *testing.T) {
		s := newForkSetup(t)
		s.mem.Put(layout.KeyPath(finance, 1, s.b.dev.ID), []byte("x"))
		before := s.a.club.Head()
		c, cancel := context.WithCancel(ctx)
		tries := 0
		s.a.club.tr = &wrapped{Transport: s.mem, create: func(p string) error {
			if strings.HasPrefix(p, "keys/finance/2/") {
				if tries++; tries == 2 {
					cancel()
				}
				return errFolder
			}
			return nil
		}}
		if _, err := s.a.club.ChangeRole(c, s.c.dev.ID, acl.RoleBoard); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
		s.a.club.tr = s.mem
		s.a.refresh()
		s.a.mustFollow(before)
	})
}

// Of invented ids only a few are stored, and no device of the club is missing.
func TestInventedIDsAreLimited(t *testing.T) {
	s := newForkSetup(t)
	const letters = "abcdefghijklmnopqrstuvwxyz"
	for i := range 2 {
		for _, r := range letters {
			// They sort before and after the id of b.
			s.mem.Put(layout.KeyPath(finance, 1, strings.Repeat(string(r), 25)+string(letters[i])), nil)
		}
	}
	s.mem.Put(layout.KeyPath(finance, 1, s.b.dev.ID), nil)
	s.a.club.tr = &wrapped{Transport: s.mem, create: failAt("keys/finance/2/")}
	for range 2 {
		s.a.mustRole(s.c, acl.RoleBoard)
		if n := queryInt(t, s.a.conn, `SELECT COUNT(*) FROM sync_key_recipients WHERE scope = 'finance' AND found = 1`); n != maxFoundIDs+1 {
			t.Fatalf("%d rows", n)
		}
		if !slices.Contains(s.a.held(), "finance "+s.b.dev.ID) {
			t.Error("b is missing")
		}
	}
	s.a.wantEpochs("fallback", nil)
}

// A restore keeps the records of both databases, also over a blocked one, and
// marks without a row do not go on from marks that have it.
func TestRestoreKeepsKeyRecipients(t *testing.T) {
	s := newForkSetup(t)
	old := backupOf(t, s.a.conn)
	s.a.noVersion(func() error { return s.a.role(s.b, acl.RoleTreasurer) })
	held := asTreasurer(s.b.dev.ID)
	if _, err := s.a.conn.Exec(`INSERT INTO sync_key_recipients (scope, key_check, recipient, found) VALUES ('finance', 'sha256:x', 'y', 1)`); err != nil {
		t.Fatal(err)
	}
	newer, _, err := readMarks(ctx, s.a.conn)
	if err != nil {
		t.Fatal(err)
	}
	less := *newer
	less.KeyRecipients = newer.KeyRecipients[1:]
	if goesOnFrom(&less, newer) || !goesOnFrom(newer, &less) {
		t.Error("the records are not compared")
	}

	conn, reason := restoreOver(t, s.a.conn, old)
	if reason != "" {
		t.Fatal(reason)
	}
	restored := &node{t: t, name: "a", dev: s.a.dev, conn: conn, tr: s.mem}
	restored.reopen()
	restored.wantHeld("restored", held...)

	// Over a database that was blocked and remembers the marks.
	blocked, _ := restoreOver(t, s.a.conn, backupOf(t, s.c.conn))
	if n := queryInt(t, blocked, `SELECT COUNT(*) FROM sync_club WHERE restore_blocked IS NOT NULL`); n != 1 {
		t.Fatal("setup: not blocked")
	}
	conn, reason = restoreOver(t, blocked, old)
	if reason != "" {
		t.Fatal(reason)
	}
	restored = &node{t: t, name: "a", dev: s.a.dev, conn: conn, tr: s.mem}
	restored.reopen()
	restored.wantHeld("restored over a blocked database", held...)
	if n := queryInt(t, conn, `SELECT found FROM sync_key_recipients WHERE recipient = 'y'`); n != 1 {
		t.Errorf("found = %d", n)
	}
	restored.mustRole(s.b, acl.RoleSecretary)
	restored.wantEpochs("after the restore", asSecretary())
}

// Both records are on disk when they are written (db.DurableTx): a power loss
// must not undo them while the key files or the version stay in the folder.
func TestRecordIsDurable(t *testing.T) {
	s := newForkSetup(t)
	// A temporary trigger, since others may not read a pragma. It belongs to the
	// connection, of which db.Open allows only one.
	if _, err := s.a.conn.Exec(`CREATE TEMP TRIGGER durable BEFORE INSERT ON main.sync_key_recipients
		WHEN (SELECT synchronous FROM pragma_synchronous) <> 2
		BEGIN SELECT RAISE(ABORT, 'not durable'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.a.conn.Exec(`INSERT INTO sync_key_recipients (scope, key_check, recipient) VALUES ('finance', 'x', 'x')`); err == nil || !strings.Contains(err.Error(), "not durable") {
		t.Fatalf("setup: the trigger lets an ordinary write pass: %v", err)
	}
	rows := func(found int) int {
		return queryInt(t, s.a.conn, fmt.Sprintf(`SELECT COUNT(*) FROM sync_key_recipients WHERE found = %d`, found))
	}
	before := rows(0)
	// recordRecipients.
	s.a.noVersion(func() error { return s.a.role(s.b, acl.RoleTreasurer) })
	if n := rows(0); n <= before {
		t.Errorf("%d recipients stored, %d before", n, before)
	}
	// recordHolders: the folder names a device, and the epoch cannot start.
	const x = "abcdefghijklmnopqrstuvwxyz"
	s.mem.Put(layout.KeyPath(db.ScopeInventory, 1, x), nil)
	s.a.club.tr = &wrapped{Transport: s.mem, create: failAt("keys/inventory/")}
	s.a.mustRole(s.c, acl.RoleBoard)
	if n := rows(1); n != 1 {
		t.Errorf("%d devices found in the folder stored, want 1", n)
	}
}

// If the record cannot be stored, no key file is written.
func TestRecordComesFirst(t *testing.T) {
	s := newForkSetup(t)
	if _, err := s.a.conn.Exec(`CREATE TRIGGER no_record BEFORE INSERT ON sync_key_recipients BEGIN SELECT RAISE(ABORT, 'no record'); END`); err != nil {
		t.Fatal(err)
	}
	before := s.snapshotOf("keys/")
	if err := s.a.role(s.b, acl.RoleTreasurer); err == nil || !strings.Contains(err.Error(), "no record") {
		t.Fatalf("got %v", err)
	}
	if after := s.snapshotOf("keys/"); len(after) != len(before) {
		t.Errorf("%d key files written", len(after)-len(before))
	}
}
