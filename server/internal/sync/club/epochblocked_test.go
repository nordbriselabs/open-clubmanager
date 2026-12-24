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

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// These tests cover entries in the shared folder that stand in the way of a
// new epoch (§9, ADR 0009 section 2, issue #626): whoever may write there must
// not be able to keep a device from being removed for good.

// blockSetup is a club in a real folder with the admin devices a and c and the
// coach b.
type blockSetup struct {
	t       *testing.T
	dir     string
	outside string
	a, b, c *node
	kit     string
}

func newBlockSetup(t *testing.T) *blockSetup {
	t.Helper()
	s := &blockSetup{t: t, dir: t.TempDir(), outside: t.TempDir()}
	s.a, s.b, s.c = s.node("a"), s.node("b"), s.node("c")
	kit := s.a.create("TSV")
	s.kit = kit.Text()
	kit.Wipe()
	s.a.admit(s.b, acl.RoleCoach)
	s.a.admit(s.c, acl.RoleBoard)
	s.b.refresh()
	return s
}

func (s *blockSetup) node(name string) *node { return newNode(s.t, name, folder(s.t, s.dir)) }

func (s *blockSetup) path(p string) string { return filepath.Join(s.dir, filepath.FromSlash(p)) }

func epochDir(sc db.Scope, e uint64) string { return fmt.Sprintf("keys/%s/%d", sc, e) }

// entryKinds are the entries that can stand where a directory belongs.
var entryKinds = []string{"file", "dead link", "link out of the folder", "link inside the folder", "link to itself"}

// plant puts an entry at p, whose parent exists.
func (s *blockSetup) plant(kind, p string) {
	s.t.Helper()
	full := s.path(p)
	var err error
	switch kind {
	case "file":
		err = os.WriteFile(full, []byte("x"), 0o600)
	case "dead link":
		err = os.Symlink("nowhere", full)
	case "link out of the folder":
		err = os.Symlink(s.outside, full)
	case "link inside the folder":
		err = os.Symlink(filepath.Join("..", string(db.ScopeInventory)), full)
	case "link to itself":
		err = os.Symlink(filepath.Base(full), full)
	default:
		s.t.Fatal(kind)
	}
	if err != nil {
		s.t.Fatal(err)
	}
}

// entry describes what lies at p without following it.
func (s *blockSetup) entry(p string) string {
	s.t.Helper()
	info, err := os.Lstat(s.path(p))
	if err != nil {
		s.t.Fatalf("%s is gone: %v", p, err)
	}
	if target, err := os.Readlink(s.path(p)); err == nil {
		return "link to " + target
	}
	raw, err := os.ReadFile(s.path(p))
	if err != nil {
		s.t.Fatal(err)
	}
	return info.Mode().String() + string(raw)
}

// synced checks that all nodes follow the same version with the same current
// keys as the root key, and miss nothing that is in use.
func (s *blockSetup) synced(nodes ...*node) {
	s.t.Helper()
	head := nodes[0].club.Head()
	kit, err := nodes[0].club.openKit(s.kit)
	if err != nil {
		s.t.Fatal(err)
	}
	defer kit.Wipe()
	for _, n := range nodes {
		r := n.refresh()
		if len(r.MissingKeys) != 0 || len(r.BadKeys) != 0 || r.CopyErr != nil || n.club.Status() != StatusMember {
			s.t.Fatalf("%s: %s, missing %v, bad %v, copies %v", n.name, n.club.Status(), r.MissingKeys, r.BadKeys, r.CopyErr)
		}
		if n.club.Head().Sum != head.Sum {
			s.t.Fatalf("%s is at v%d, want v%d", n.name, n.club.Head().ACL.Version, head.ACL.Version)
		}
		for _, sc := range db.Scopes {
			e := head.Epochs[sc]
			var root []byte
			if _, err := n.club.fetchKey(ctx, sc, e, layout.RootRecipient, head.KeyChecks[sc][e-1], func(w []byte) (err error) {
				if root, err = keys.Unwrap(w, kit.Root.Age); err == nil {
					err = keys.Verify(sc, e, root, head.KeyChecks[sc][e-1])
				}
				return err
			}); err != nil {
				s.t.Fatalf("root key of %s/%d: %v", sc, e, err)
			}
			if head.Perm(n.dev.ID, sc).CanRead() && !bytes.Equal(n.key(sc, e), root) {
				s.t.Errorf("%s has another key of %s/%d", n.name, sc, e)
			}
		}
	}
}

// removed checks that the current epoch of core is epoch and that n has no
// key of it.
func (s *blockSetup) removed(n *node, epoch uint64) {
	s.t.Helper()
	head := s.a.club.Head()
	if head.Device(n.dev.ID).Active() || head.Epochs[core] != epoch {
		s.t.Fatalf("active %v, epoch %d, want %d", head.Device(n.dev.ID).Active(), head.Epochs[core], epoch)
	}
	n.refresh()
	if _, err := n.club.ScopeKey(ctx, core, epoch); !errors.Is(err, ErrMissingKey) {
		s.t.Errorf("%s has the new key: %v", n.name, err)
	}
	files, err := s.a.tr.List(ctx, epochDir(core, epoch)+"/")
	if err != nil {
		s.t.Fatal(err)
	}
	for _, f := range files {
		if strings.Contains(f.Path, n.dev.ID) {
			s.t.Errorf("the folder has %s", f.Path)
		}
	}
}

// unchanged checks that a failed change published nothing.
func (s *blockSetup) unchanged(before *acl.Version) {
	s.t.Helper()
	s.a.refresh()
	if head := s.a.club.Head(); head.Sum != before.Sum || !head.Device(s.b.dev.ID).Active() {
		s.t.Fatalf("v%d was published", head.ACL.Version)
	}
	files, err := s.a.tr.List(ctx, layout.ACLDir)
	if err != nil {
		s.t.Fatal(err)
	}
	if len(files) != 2*int(before.ACL.Version) {
		s.t.Fatalf("%d files of the access list for %d versions", len(files), before.ACL.Version)
	}
}

// Whatever lies at the next epochs, the device is removed, the entries stay,
// and everything that writes or reads keys afterwards works.
func TestRevokeWithBlockedEpochs(t *testing.T) {
	for _, kind := range entryKinds {
		for _, n := range []uint64{1, 3} {
			for _, withKit := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%d/kit=%v", kind, n, withKit), func(t *testing.T) {
					s := newBlockSetup(t)
					before := map[string]string{}
					for e := uint64(2); e < 2+n; e++ {
						p := epochDir(core, e)
						s.plant(kind, p)
						before[p] = s.entry(p)
					}
					var err error
					if withKit {
						_, err = s.a.club.RevokeWithRoot(ctx, s.kit, s.b.dev.ID, nil)
					} else {
						_, err = s.a.club.Revoke(ctx, s.b.dev.ID, nil)
					}
					if err != nil {
						t.Fatal(err)
					}
					s.removed(s.b, 2+n)
					s.synced(s.a, s.c)

					// By an admin device that did not skip the epochs itself.
					d := s.node("d")
					s.c.admit(d, acl.RoleCoach)
					s.a.refresh()
					s.synced(s.a, s.c, d)
					if _, err := s.a.club.ChangeRole(ctx, d.dev.ID, acl.RoleBoard); err != nil {
						t.Fatalf("role change: %v", err)
					}
					s.synced(s.a, s.c, d)
					e := s.node("e")
					if e.club, _, err = RecoverNew(ctx, e.conn, e.dev, e.tr, s.kit, "E", "PC", ""); err != nil {
						t.Fatalf("recovery: %v", err)
					}
					s.a.refresh()
					s.synced(s.a, s.c, d, e)
					for p, want := range before {
						if got := s.entry(p); got != want {
							t.Errorf("%s was changed: %s", p, got)
						}
					}
					if left, err := os.ReadDir(s.outside); err != nil || len(left) != 0 {
						t.Errorf("written out of the folder: %v, %v", left, err)
					}
				})
			}
		}
	}
}

// A reset of the roles needs new epochs too.
func TestResetRolesWithBlockedEpoch(t *testing.T) {
	for _, kind := range entryKinds {
		t.Run(kind, func(t *testing.T) {
			s := newBlockSetup(t)
			// Coaches may read finance now; the reset takes that back.
			f := &forkSetup{t: t, a: s.a}
			if err := publish(ctx, s.a.tr, f.signed(s.a, s.a.club.Head(), 7, func(next *acl.ACL) {
				next.Roles[acl.RoleCoach][db.ScopeFinance] = acl.Read
			})); err != nil {
				t.Fatal(err)
			}
			s.a.refresh()
			next := s.a.club.Head().Epochs[db.ScopeFinance] + 1
			s.plant(kind, epochDir(db.ScopeFinance, next))
			st, err := s.a.club.PreviewRecovery(ctx, s.kit)
			if err != nil {
				t.Fatal(err)
			}
			var losses []WriteLoss
			if _, err := s.a.club.Recover(ctx, s.kit, "", "", "", Confirmed(st.ID),
				ResetRoles(nil, &losses)); err != nil {
				t.Fatal(err)
			}
			if got := s.a.club.Head().Epochs[db.ScopeFinance]; got != next+1 {
				t.Errorf("finance epoch %d, want %d", got, next+1)
			}
			s.b.refresh()
			if _, err := s.b.club.ScopeKey(ctx, db.ScopeFinance, next+1); !errors.Is(err, ErrMissingKey) {
				t.Errorf("b has the new key: %v", err)
			}
			s.synced(s.a, s.b, s.c)
		})
	}
}

// failOn returns a folder that fails to create the files whose path contains
// part.
func failOn(tr transport.Transport, part string, err error) *failBefore {
	return &failBefore{Transport: tr, part: part, fn: func(string) error { return err }}
}

// A club whose removal failed with the version before #626 goes on: its
// database has drafts, and for the new epoch also the texts of its files.
func TestRevokeAfterAttemptOfOlderVersion(t *testing.T) {
	stop := errors.New("not a directory")
	for _, kind := range entryKinds {
		t.Run(kind, func(t *testing.T) {
			s := newBlockSetup(t)
			tries := epochDir(core, 2)
			if kind == "file" {
				// Skipped by the older version, which chose the next epoch.
				s.plant(kind, epochDir(core, 2))
				tries = epochDir(core, 3)
			}
			s.a.club.tr = failOn(s.a.tr, tries, stop)
			if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); !errors.Is(err, stop) {
				t.Fatalf("setup: %v", err)
			}
			if kind != "file" {
				s.plant(kind, epochDir(core, 2))
			}
			if n := queryInt(t, s.a.conn, `SELECT COUNT(*) FROM sync_key_drafts WHERE scope = 'members.core'`); n == 0 {
				t.Fatal("setup: no draft")
			}
			s.a.reopen()
			if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
				t.Fatal(err)
			}
			s.removed(s.b, 3)
			s.synced(s.a, s.c)
		})
	}
}

// An entry that appears while the change is written stops it, and the next
// attempt takes another epoch.
func TestEpochBlockedMeanwhile(t *testing.T) {
	for _, kind := range entryKinds {
		for name, part := range map[string]string{
			"before the first file": epochDir(core, 2) + "/",
			// The last file of the change; inventory comes after core.
			"after the files": epochDir(db.ScopeInventory, 2) + "/" + layout.RootRecipient,
		} {
			t.Run(kind+"/"+name, func(t *testing.T) {
				s := newBlockSetup(t)
				before := s.a.club.Head()
				done := false
				s.a.club.tr = &failBefore{Transport: s.a.tr, part: part, fn: func(string) error {
					if !done {
						done = true
						if err := os.RemoveAll(s.path(epochDir(core, 2))); err != nil {
							return err
						}
						s.plant(kind, epochDir(core, 2))
					}
					return nil
				}}
				if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); !errors.Is(err, ErrKeyConflict) || !done {
					t.Fatalf("got %v", err)
				}
				s.unchanged(before)
				if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
					t.Fatal(err)
				}
				s.removed(s.b, 3)
				s.synced(s.a, s.c)
			})
		}
	}
}

// Without a safe new epoch nothing changes, and the removal works once the
// entry is gone.
func TestRevokeFailsClosed(t *testing.T) {
	errDenied := errors.New("permission denied")
	for _, kind := range entryKinds {
		for _, at := range []string{"keys", "keys/" + string(core)} {
			t.Run("in place of "+at+"/"+kind, func(t *testing.T) {
				s := newBlockSetup(t)
				before := s.a.club.Head()
				dir := s.path(at)
				if err := os.Rename(dir, dir+".away"); err != nil {
					t.Fatal(err)
				}
				s.plant(kind, at)
				for range 3 {
					_, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil)
					wantEntry(t, err, ErrKeyEntryBlocked, at)
					s.unchanged(before)
				}
				if err := errors.Join(os.Remove(dir), os.Rename(dir+".away", dir)); err != nil {
					t.Fatal(err)
				}
				if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
					t.Fatal(err)
				}
				s.removed(s.b, 2)
				s.synced(s.a, s.c)
			})
		}
	}
	t.Run("more epochs than can be skipped", func(t *testing.T) {
		s := newBlockSetup(t)
		before := s.a.club.Head()
		for e := range uint64(maxSkippedEpochs + 1) {
			s.plant(entryKinds[e%2], epochDir(core, e+2))
		}
		// Removing the entry the error names is enough.
		_, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil)
		wantEntry(t, err, ErrKeyEntryBlocked, epochDir(core, 2))
		s.unchanged(before)
		if err := os.Remove(s.path(epochDir(core, 2))); err != nil {
			t.Fatal(err)
		}
		if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
			t.Fatal(err)
		}
		s.removed(s.b, 2)
		s.synced(s.a, s.c)
	})
	// Repeated more often than epochs can be skipped: none is used up.
	for name, fault := range map[string]func(s *blockSetup) transport.Transport{
		"folder not listed":   func(s *blockSetup) transport.Transport { return unlistable{s.a.tr, errDenied} },
		"epochs not listed":   func(s *blockSetup) transport.Transport { return deniedList{s.a.tr, errDenied} },
		"folder not writable": func(s *blockSetup) transport.Transport { return failOn(s.a.tr, layout.KeysDir, errDenied) },
		"no file for a reader": func(s *blockSetup) transport.Transport {
			return failOn(s.a.tr, layout.KeyPath(core, 2, s.c.dev.ID), errDenied)
		},
		"no file for root": func(s *blockSetup) transport.Transport {
			return failOn(s.a.tr, layout.KeyPath(core, 2, layout.RootRecipient), errDenied)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newBlockSetup(t)
			before := s.a.club.Head()
			s.a.club.tr = fault(s)
			for range maxSkippedEpochs + 2 {
				if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); !errors.Is(err, errDenied) {
					t.Fatalf("got %v", err)
				}
			}
			s.a.club.tr = s.a.tr
			s.unchanged(before)
			if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
				t.Fatal(err)
			}
			s.removed(s.b, 2)
			s.synced(s.a, s.c)
		})
	}
}

// unlistable is a folder whose key directories cannot be read.
type unlistable struct {
	transport.Transport
	err error
}

func (u unlistable) NonDirs(context.Context, string) ([]string, error) { return nil, u.err }

// deniedList is a folder in which one of the directories of epochs cannot be
// read.
type deniedList struct {
	transport.Transport
	err error
}

func (d deniedList) List(c context.Context, prefix string) ([]transport.FileInfo, error) {
	if strings.HasPrefix(prefix, layout.KeysDir) {
		return nil, d.err
	}
	return d.Transport.List(c, prefix)
}

// deniedGet is a folder in which files under part cannot be read.
type deniedGet struct {
	transport.Transport
	part string
	err  error
}

func (d deniedGet) GetLimited(c context.Context, p string, limit int64) ([]byte, error) {
	if strings.Contains(p, d.part) {
		return nil, d.err
	}
	return d.Transport.GetLimited(c, p, limit)
}

// wantEntry checks that err names entry as the one in the way.
func wantEntry(t *testing.T, err, kind error, entry string) {
	t.Helper()
	var e *KeyEntryError
	if !errors.As(err, &e) || !errors.Is(err, kind) || e.Entry != entry {
		t.Fatalf("got %v, want %v: %s", err, kind, entry)
	}
}

// On a network drive with permissions per person, whoever creates a directory
// can keep others out of it. The error names it, and tells an entry nobody needs
// from one that may hold keys and must not be deleted.
func TestRevokeWithoutPermission(t *testing.T) {
	denied := func(p string) error {
		return &transport.EntryError{Kind: transport.ErrDenied, Path: p, Err: os.ErrPermission}
	}
	next, scope := epochDir(core, 2), "keys/"+string(core)
	for name, tc := range map[string]struct {
		tr    func(tr transport.Transport) transport.Transport
		kind  error
		entry string
	}{
		"next epoch not listed": {func(tr transport.Transport) transport.Transport {
			return deniedList{tr, denied(next)}
		}, ErrKeyEntryBlocked, next},
		"something in the next epoch not listed": {func(tr transport.Transport) transport.Transport {
			return deniedList{tr, denied(next + "/x")}
		}, ErrKeyEntryBlocked, next},
		"foreign directory not listed": {func(tr transport.Transport) transport.Transport {
			return deniedList{tr, denied(scope + "/01")}
		}, ErrKeyEntryBlocked, scope + "/01"},
		"used epoch not listed": {func(tr transport.Transport) transport.Transport {
			return deniedList{tr, denied(epochDir(core, 1))}
		}, ErrKeyEntryDenied, epochDir(core, 1)},
		"scope not listed": {func(tr transport.Transport) transport.Transport {
			return unlistable{tr, denied(scope)}
		}, ErrKeyEntryDenied, scope},
		"next epoch not writable": {func(tr transport.Transport) transport.Transport {
			return failOn(tr, next, denied(next))
		}, ErrKeyEntryBlocked, next},
		"scope not writable": {func(tr transport.Transport) transport.Transport {
			return failOn(tr, next, denied(scope))
		}, ErrKeyEntryDenied, scope},
		"new file not readable": {func(tr transport.Transport) transport.Transport {
			return deniedGet{tr, next, denied(layout.KeyPath(core, 2, layout.RootRecipient))}
		}, ErrKeyEntryBlocked, next},
	} {
		t.Run(name, func(t *testing.T) {
			s := newBlockSetup(t)
			before := s.a.club.Head()
			s.a.club.tr = tc.tr(s.a.tr)
			for range 2 {
				_, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil)
				wantEntry(t, err, tc.kind, tc.entry)
				s.unchanged(before)
			}
		})
	}
}

// An epoch that another branch uses may hold keys somebody needs: nobody is
// told to delete it.
func TestEntryOfAnotherBranchIsKept(t *testing.T) {
	version := func(e uint64) *acl.Version {
		return &acl.Version{ACL: &acl.ACL{Epochs: map[db.Scope]uint64{core: e}}}
	}
	head, others := version(1), []*acl.Version{version(3)}
	for e, kind := range map[uint64]error{1: ErrKeyEntryDenied, 3: ErrKeyEntryDenied, 4: ErrKeyEntryBlocked} {
		err := keyEntryError(head, others, &transport.EntryError{Kind: transport.ErrDenied, Path: epochDir(core, e)})
		wantEntry(t, err, kind, epochDir(core, e))
	}
	for e, want := range map[uint64]string{3: "", 4: epochDir(core, 4)} {
		if got := removableEntry(others, core, []string{epochDir(core, e) + "/x"}); got != want {
			t.Errorf("epoch %d: %q, want %q", e, got, want)
		}
	}
	if err := tooManyEpochs(core, ""); !errors.Is(err, ErrKeyConflict) || errors.Is(err, ErrKeyEntryBlocked) {
		t.Errorf("without an entry: %v", err)
	}
}

// A write error is no reason to use the key of an attempt that a device
// gaining rights may have read (ADR 0011, section 2).
func TestRaiseAfterWriteErrorTakesNewKey(t *testing.T) {
	s := newBlockSetup(t)
	full := errors.New("no space left")
	s.a.club.tr = failOn(s.a.tr, layout.KeyPath(core, 2, layout.RootRecipient), full)
	if _, err := s.a.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard); !errors.Is(err, full) {
		t.Fatalf("setup: %v", err)
	}
	raw, err := s.a.tr.Get(ctx, layout.KeyPath(core, 2, s.b.dev.ID))
	if err != nil {
		t.Fatalf("setup: b got no key: %v", err)
	}
	old, err := keys.Unwrap(raw, s.b.dev.Age)
	if err != nil {
		t.Fatal(err)
	}
	s.a.club.tr = s.a.tr
	if _, err := s.a.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard); err != nil {
		t.Fatal(err)
	}
	if e := s.a.club.Head().Epochs[core]; e != 3 {
		t.Fatalf("epoch %d", e)
	}
	if bytes.Equal(s.a.key(core, 3), old) {
		t.Error("the key of the aborted attempt is used")
	}
	s.synced(s.a, s.b, s.c)
}

// Only files of skipped epochs are left out: a new reader needs the key of
// every epoch that was in use.
func TestApproveNeedsKeysOfUsedEpochs(t *testing.T) {
	s := newBlockSetup(t)
	d := s.node("d")
	d.join(s.a.invite(acl.RoleCoach))
	shown := s.a.exchange(d)
	at := s.path(epochDir(core, 1))
	if err := os.Rename(at, filepath.Join(s.outside, "kept")); err != nil {
		t.Fatal(err)
	}
	s.plant("file", epochDir(core, 1))
	before := s.a.club.Head()
	if _, err := s.a.club.Approve(ctx, d.dev.ID, shown); !errors.Is(err, transport.ErrBlocked) {
		t.Fatalf("got %v", err)
	}
	s.unchanged(before)
}

// A blocked path is a missing key file: only the scope whose epoch is in use
// waits, and it goes on once the file is back.
func TestReadBlockedKeyPath(t *testing.T) {
	for _, kind := range entryKinds {
		for _, whole := range []bool{true, false} {
			if !whole && kind == "file" {
				continue // an ordinary key file with a wrong key
			}
			t.Run(fmt.Sprintf("%s/epoch=%v", kind, whole), func(t *testing.T) {
				s := newBlockSetup(t)
				at := epochDir(core, 1)
				if !whole {
					at = layout.KeyPath(core, 1, s.c.dev.ID)
				}
				if err := os.Rename(s.path(at), filepath.Join(s.outside, "kept")); err != nil {
					t.Fatal(err)
				}
				s.plant(kind, at)
				if _, err := s.c.conn.Exec(`DELETE FROM sync_keys`); err != nil {
					t.Fatal(err)
				}
				want := []KeyRef{{core, 1}}
				if r := s.c.refresh(); !slices.Equal(r.MissingKeys, want) || len(r.BadKeys) != 0 {
					t.Fatalf("missing %v, bad %v", r.MissingKeys, r.BadKeys)
				}
				s.c.key(db.ScopeFinance, 1)
				if _, err := s.c.club.ScopeKey(ctx, core, 1); !errors.Is(err, ErrMissingKey) {
					t.Errorf("key: %v", err)
				}
				if err := errors.Join(os.Remove(s.path(at)), os.Rename(filepath.Join(s.outside, "kept"), s.path(at))); err != nil {
					t.Fatal(err)
				}
				s.synced(s.a, s.c)
			})
		}
	}
}
