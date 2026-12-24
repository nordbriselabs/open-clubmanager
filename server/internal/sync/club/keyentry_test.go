package club

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// These tests cover which entry of the shared folder the app advises to delete
// (§9, issue #626): only one it has verified to hold no keys of the club.

// put writes a file and the directories above it.
func (s *blockSetup) put(p string) {
	s.t.Helper()
	full := s.path(p)
	if err := errors.Join(os.MkdirAll(filepath.Dir(full), 0o700), os.WriteFile(full, []byte("x"), 0o600)); err != nil {
		s.t.Fatal(err)
	}
}

// Another board device has written the key files of epoch 2, its ACL version has
// not arrived yet, and more epochs behind it are occupied than can be skipped.
func TestTooManyEpochsKeepsKeysOfUnknownVersion(t *testing.T) {
	last := uint64(maxSkippedEpochs + 2)
	for name, tc := range map[string]struct {
		second  func(s *blockSetup) // epoch 2
		foreign func(s *blockSetup, e uint64)
		want    string // "" if nothing may be deleted
	}{
		"behind it files": {nil, func(s *blockSetup, e uint64) { s.plant("file", epochDir(core, e)) }, epochDir(core, 3)},
		"behind it links": {nil, func(s *blockSetup, e uint64) { s.plant("dead link", epochDir(core, e)) }, epochDir(core, 3)},
		"behind it folders": {nil, func(s *blockSetup, e uint64) { s.put(epochDir(core, e) + "/x") },
			epochDir(core, 3)},
		"a file is named before a folder": {nil, func(s *blockSetup, e uint64) {
			if e == last {
				s.plant("file", epochDir(core, e))
				return
			}
			s.put(epochDir(core, e) + "/x")
		}, epochDir(core, last)},
		"behind it folders with key files": {nil, func(s *blockSetup, e uint64) {
			s.put(layout.KeyPath(core, e, layout.RootRecipient))
		}, ""},
		// Of a sync program: the key files themselves may not be here yet.
		"conflict copy of a key file": {func(s *blockSetup) { s.put(epochDir(core, 2) + "/root (Konflikt).AGE") },
			func(s *blockSetup, e uint64) { s.put(epochDir(core, e) + "/x") }, epochDir(core, 3)},
		"key file being written": {func(s *blockSetup) { s.put(epochDir(core, 2) + "/" + transport.TempPrefix + "01") },
			func(s *blockSetup, e uint64) { s.put(epochDir(core, e) + "/x") }, epochDir(core, 3)},
	} {
		t.Run(name, func(t *testing.T) {
			s := newBlockSetup(t)
			before := s.a.club.Head()
			if tc.second != nil {
				tc.second(s)
			} else {
				stop := errors.New("no version arrives")
				s.c.club.tr = failOn(s.c.tr, layout.ACLDir, stop)
				if _, err := s.c.club.Revoke(ctx, s.b.dev.ID, nil); !errors.Is(err, stop) {
					t.Fatalf("setup: %v", err)
				}
				if _, err := os.Stat(s.path(layout.KeyPath(core, 2, layout.RootRecipient))); err != nil {
					t.Fatal(err)
				}
			}
			for e := uint64(3); e <= last; e++ {
				tc.foreign(s, e)
			}
			_, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil)
			s.unchanged(before)
			if tc.want == "" {
				if !errors.Is(err, ErrKeyConflict) || errors.Is(err, ErrKeyEntryBlocked) {
					t.Fatalf("got %v, want no advice to delete", err)
				}
				return
			}
			wantEntry(t, err, ErrKeyEntryBlocked, tc.want)
			if err := os.RemoveAll(s.path(tc.want)); err != nil {
				t.Fatal(err)
			}
			if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The fork is open inside the branch the device does not follow, so its own
// accepted chain belongs to no branch: the epochs of that chain are still ones
// a known version uses.
func TestTooManyEpochsKeepsOwnChain(t *testing.T) {
	const finance = db.ScopeFinance
	for _, arrived := range []bool{true, false} {
		t.Run(fmt.Sprintf("key files arrived=%v", arrived), func(t *testing.T) {
			s := newForkSetup(t)
			// Coaches may read finance; the reset below takes that back.
			s.base = s.signed(s.a, s.base, 6, func(next *acl.ACL) { next.Roles[acl.RoleCoach][finance] = acl.Read })
			s.publish(s.base)
			s.a.refresh()
			own, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			v4b := s.signed(s.c, s.base, 7, nil)
			v5r, v5x := s.rootSigned(v4b, 20), s.signed(s.c, v4b, 21, nil)
			s.publish(v4b, v5r, v5x)
			s.a.refresh()
			s.a.mustFork(own)
			if own.Epochs[finance] != 2 || v5r.Epochs[finance] != 1 || s.a.club.Fork().Tip(own.Hash()) != nil {
				t.Fatalf("setup: epochs %d and %d", own.Epochs[finance], v5r.Epochs[finance])
			}
			if !arrived {
				files, err := s.mem.List(ctx, epochDir(finance, 2)+"/")
				if err != nil {
					t.Fatal(err)
				}
				for _, f := range files {
					if err := s.mem.Delete(ctx, f.Path); err != nil {
						t.Fatal(err)
					}
				}
			}
			for e := uint64(2); e <= maxSkippedEpochs+2; e++ {
				if err := s.mem.Create(ctx, epochDir(finance, e)+"/x", []byte("x")); err != nil {
					t.Fatal(err)
				}
			}
			st, err := s.a.club.PreviewRecovery(ctx, s.kit)
			if err != nil {
				t.Fatal(err)
			}
			var losses []WriteLoss
			_, err = s.a.club.Recover(ctx, s.kit, "", "", v5r.Hash(), Confirmed(st.ID), ResetRoles(nil, &losses))
			wantEntry(t, err, ErrKeyEntryBlocked, epochDir(finance, 3))
		})
	}
}

// A name anyone may have chosen cannot change what the message says, and
// nobody is told to delete an entry whose name is not shown as it is.
func TestKeyEntryNames(t *testing.T) {
	scope := "keys/" + string(core) + "/"
	long := scope + strings.Repeat("0", 200) + "2"
	for name, tc := range map[string]struct{ path, want string }{
		"plain":            {scope + "3", scope + "3"},
		"key file":         {layout.KeyCopyPath(core, 1, strings.Repeat("a", 26), [32]byte{}), layout.KeyCopyPath(core, 1, strings.Repeat("a", 26), [32]byte{})},
		"other names":      {scope + "Neuer_Ordner-2", scope + "Neuer_Ordner-2"},
		"invisible":        {scope + "1\u3164", scope + "1\ufffd"},
		"space":            {scope + "1 ", scope + "1\ufffd"},
		"quotes":           {scope + "3“ und danach der Ordner „keys", scope + "3\ufffd\ufffdund\ufffddanach\ufffdder\ufffdOrdner\ufffd\ufffdkeys"},
		"other digits":     {scope + "\u0663", scope + "\ufffd"},
		"line break":       {scope + "a\nb\u202ec", scope + "a\ufffdb\ufffdc"},
		"no valid UTF-8":   {scope + "a\xff", scope + "a\ufffd"},
		"replacement":      {scope + "a\ufffd", scope + "a\ufffd"},
		"long":             {long, long[:maxEntryLen] + "…"},
		"long and foreign": {scope + strings.Repeat("ä", 200), scope + strings.Repeat("\ufffd", maxEntryLen-len(scope)) + "…"},
	} {
		t.Run(name, func(t *testing.T) {
			denied := keyEntryError(&transport.EntryError{Kind: transport.ErrDenied, Path: tc.path, Err: os.ErrPermission})
			wantEntry(t, denied, ErrKeyEntryDenied, tc.want)
			blocked := keyEntryError(&transport.EntryError{Kind: transport.ErrBlocked, Path: tc.path})
			if tc.want == tc.path && !strings.Contains(tc.path, "\ufffd") {
				wantEntry(t, blocked, ErrKeyEntryBlocked, tc.want)
				return
			}
			var e *KeyEntryError
			if !errors.Is(blocked, ErrKeyConflict) || errors.As(blocked, &e) || !strings.HasSuffix(blocked.Error(), tc.want) {
				t.Errorf("got %v, want no advice to delete", blocked)
			}
		})
	}
}

// An epoch can have a very long name with leading zeros. Among too many it is
// not the one to delete.
func TestTooManyEpochsSkipsUnclearNames(t *testing.T) {
	s := newBlockSetup(t)
	long := "keys/" + string(core) + "/" + strings.Repeat("0", 200) + "2"
	s.plant("file", long)
	for e := uint64(3); e <= maxSkippedEpochs+2; e++ {
		s.plant("file", epochDir(core, e))
	}
	_, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil)
	wantEntry(t, err, ErrKeyEntryBlocked, epochDir(core, 3))
}

// Once the permissions of an epoch nobody uses yet are back, the removal works,
// whatever the directory holds, and that stays.
func TestRevokeAfterPermissionIsBack(t *testing.T) {
	for file, epoch := range map[string]uint64{"": 2, "x": 3, "root.age": 3} {
		t.Run("holds "+file, func(t *testing.T) {
			s := newBlockSetup(t)
			next := epochDir(core, 2)
			if err := os.Mkdir(s.path(next), 0o700); err != nil {
				t.Fatal(err)
			}
			if file != "" {
				s.put(next + "/" + file)
			}
			before := s.a.club.Head()
			s.a.club.tr = deniedList{s.a.tr, &transport.EntryError{Kind: transport.ErrDenied, Path: next, Err: os.ErrPermission}}
			_, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil)
			wantEntry(t, err, ErrKeyEntryDenied, next)
			s.unchanged(before)
			s.a.club.tr = s.a.tr
			if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
				t.Fatal(err)
			}
			s.removed(s.b, epoch)
			s.synced(s.a, s.c)
			if file != "" && !strings.HasSuffix(s.entry(next+"/"+file), "x") {
				t.Error("the foreign file was changed")
			}
		})
	}
}

// Also a change that starts no epoch, such as an admission, writes no keys to
// where a dead link leads.
func TestAdmissionWithDeadLink(t *testing.T) {
	for _, at := range []string{"keys", "keys/" + string(core)} {
		t.Run(at, func(t *testing.T) {
			s := newBlockSetup(t)
			before := s.a.club.Head()
			dir := s.path(at)
			if err := os.Rename(dir, dir+".away"); err != nil {
				t.Fatal(err)
			}
			s.plant("dead link", at)
			job := keyJob{scope: core, epoch: 1, recipient: s.b.dev.ID, ageRcpt: s.b.dev.AgeRecipient(), key: make([]byte, 32)}
			wantEntry(t, keyEntryError(s.a.club.writeKeys(ctx, []keyJob{job})), ErrKeyEntryBlocked, at)
			if _, err := os.Lstat(filepath.Join(filepath.Dir(dir), "nowhere")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the target of the link was created: %v", err)
			}
			s.unchanged(before)
		})
	}
}
