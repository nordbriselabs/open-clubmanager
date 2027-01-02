//go:build !windows

// Windows refuses to rename a folder that is open, so these tests cannot move
// it there.

package collab

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// syncedClub is a device with a club whose folder is up to date, and a clock
// that advances with every sync.
func syncedClub(t *testing.T) (n *node, dir string) {
	t.Helper()
	n = newNode(t)
	made, err := n.newClub(context.Background(), t.TempDir(), "TSV", "Petra Schmidt", "Laptop", "pw")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	n.svc.Now = func() time.Time { now = now.Add(time.Minute); return now }
	n.member(t, 1, "Erika")
	n.mustBeSynced(t)
	return n, made.Path
}

// mustBeSynced syncs and checks that everything reached the folder.
func (n *node) mustBeSynced(t *testing.T) {
	t.Helper()
	before := n.status(t).LastSync
	st := n.sync(t)
	if st.StorageError || st.LastError != "" || st.PendingChanges != 0 || st.LastSync == nil || before != nil && !st.LastSync.After(*before) {
		t.Fatalf("not synced: storage error %v, last error %q, pending %d, last sync %v (before %v)",
			st.StorageError, st.LastError, st.PendingChanges, st.LastSync, before)
	}
	if left := n.count(t, `SELECT COUNT(*) FROM sync_uploads`); left != 0 {
		t.Fatalf("%d files not uploaded", left)
	}
}

// mustMissFolder syncs and checks that the folder is reported as missing, the
// time of the last sync stays, and the person can go on working.
func (n *node) mustMissFolder(t *testing.T, pending bool) {
	t.Helper()
	before := n.status(t)
	st := n.sync(t)
	if !st.StorageError || st.LastError == "" {
		t.Fatalf("missing folder not reported: storage error %v, last error %q", st.StorageError, st.LastError)
	}
	if (before.LastSync == nil) != (st.LastSync == nil) || st.LastSync != nil && !st.LastSync.Equal(*before.LastSync) {
		t.Fatalf("last sync %v, before %v", st.LastSync, before.LastSync)
	}
	if st.PendingChanges != before.PendingChanges || pending != (st.PendingChanges > 0) {
		t.Fatalf("pending changes %d, before %d", st.PendingChanges, before.PendingChanges)
	}
	if st.Permissions[db.ScopeMembersCore] != PermWrite {
		t.Fatalf("permissions %v", st.Permissions)
	}
}

// mustBeUntouched checks that nothing below dir changed since before (tree).
func mustBeUntouched(t *testing.T, dir string, before map[string]time.Time) {
	t.Helper()
	if got := tree(t, dir); !maps.Equal(got, before) {
		t.Fatalf("%s changed:\n%v\nbefore\n%v", dir, got, before)
	}
}

// segments counts the change files of the club in dir.
func segments(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	for p := range tree(t, dir) {
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			t.Fatal(err)
		}
		if e, ok := layout.Parse(filepath.ToSlash(rel)); ok && e.Kind == layout.KindSegment {
			n++
		}
	}
	return n
}

func rename(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

// TestFolderRenamedWhileOpen: the folder is renamed while the club is open. The
// app reports that, also without waiting changes, writes nothing into the renamed
// folder, and goes on without a restart once the folder is back.
func TestFolderRenamedWhileOpen(t *testing.T) {
	n, dir := syncedClub(t)
	moved := dir + " alt"
	rename(t, dir, moved)
	before, files := tree(t, moved), segments(t, moved)

	n.mustMissFolder(t, false)
	n.member(t, 2, "Erika")
	n.mustMissFolder(t, true)
	if _, err := n.svc.CreateInvite(context.Background(), acl.RoleTreasurer, "Max Muster"); !errors.Is(err, ErrStorageMissing) {
		t.Fatalf("invite: %v", err)
	}
	mustBeUntouched(t, moved, before)
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("folder made at the old path: %v", err)
	}

	rename(t, moved, dir)
	n.mustBeSynced(t)
	if segments(t, dir) <= files {
		t.Fatal("the waiting change is not in the folder")
	}
}

// TestOtherFolderAtPath: something else stands at the path of the renamed
// folder. Neither folder is written to, whether the app runs or was started
// again meanwhile.
func TestOtherFolderAtPath(t *testing.T) {
	for name, put := range map[string]func(t *testing.T, dir string){
		"empty": func(t *testing.T, dir string) {
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		},
		"other club": func(t *testing.T, dir string) {
			_, other := syncedClub(t)
			if err := os.CopyFS(dir, os.DirFS(other)); err != nil {
				t.Fatal(err)
			}
		},
		"file": func(t *testing.T, dir string) {
			if err := os.WriteFile(dir, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			n, dir := syncedClub(t)
			n.member(t, 2, "Erika")
			moved := dir + " alt"
			rename(t, dir, moved)
			put(t, dir)
			beforeMoved, beforeOther := tree(t, moved), tree(t, dir)

			n.mustMissFolder(t, true)
			mustBeUntouched(t, moved, beforeMoved)
			mustBeUntouched(t, dir, beforeOther)

			if name != "file" { // the club is not even opened then
				n.restart(t, "pw")
				n.mustMissFolder(t, true)
				mustBeUntouched(t, dir, beforeOther)
			}

			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			rename(t, moved, dir)
			n.mustBeSynced(t)
		})
	}
}

// TestFolderRecreated: the sync client made the folder anew, e.g. after a new
// login. First it is empty, then the club's files arrive; the app goes on
// there without a restart.
func TestFolderRecreated(t *testing.T) {
	for _, gone := range []bool{false, true} {
		n, dir := syncedClub(t)
		moved := dir + " alt"
		rename(t, dir, moved)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		n.member(t, 2, "Erika")
		n.mustMissFolder(t, true)

		if err := os.CopyFS(dir, os.DirFS(moved)); err != nil {
			t.Fatal(err)
		}
		before, files := tree(t, moved), segments(t, moved)
		if gone {
			if err := os.RemoveAll(moved); err != nil {
				t.Fatal(err)
			}
		}
		n.mustBeSynced(t)
		if segments(t, dir) <= files {
			t.Fatal("the waiting change is not in the new folder")
		}
		if !gone {
			mustBeUntouched(t, moved, before)
		}
	}
}

// TestUnstableFolderIdentity: on a file system that never gives a folder the
// same identity twice, sync works as usual, and a renamed folder is still
// noticed.
func TestUnstableFolderIdentity(t *testing.T) {
	n, dir := syncedClub(t)
	n.svc.tr.sameDir = func(*transport.LocalFolder, string) bool { return false }
	for i := 2; i < 4; i++ {
		n.member(t, i, "Erika")
		n.mustBeSynced(t)
	}
	if _, err := n.svc.CreateInvite(context.Background(), acl.RoleTreasurer, "Max Muster"); err != nil {
		t.Fatal(err)
	}
	moved := dir + " alt"
	rename(t, dir, moved)
	n.mustMissFolder(t, false)
	rename(t, moved, dir)
	n.mustBeSynced(t)
}

// TestFolderWithoutGenesis: a missing club.json is tolerated (§7). The access
// list this device knows then shows that it is the club's folder.
func TestFolderWithoutGenesis(t *testing.T) {
	n, dir := syncedClub(t)
	if err := os.Remove(filepath.Join(dir, layout.Genesis)); err != nil {
		t.Fatal(err)
	}
	n.mustBeSynced(t)
	n.restart(t, "pw")
	n.mustBeSynced(t)

	// Not without that either.
	acls, err := filepath.Glob(filepath.Join(dir, "acl", "*"))
	if err != nil || len(acls) == 0 {
		t.Fatalf("access list files %v, %v", acls, err)
	}
	for _, p := range acls {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	n.restart(t, "pw")
	n.mustMissFolder(t, false)
}

// TestFolderMovedDuringRefusedWrite: a file exists already, and the folder is moved
// before the device can tell where. ErrExists is only the answer if the file is in the
// folder at the path, as callers take it for written.
func TestFolderMovedDuringRefusedWrite(t *testing.T) {
	ctx := context.Background()
	const name = "invites/there.json"
	write := func(t *testing.T, dir string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for what, tc := range map[string]struct {
		cloud func(t *testing.T, dir string) // fills the folder that is at the path then
		want  error
	}{
		"only in the moved folder": {func(*testing.T, string) {}, ErrStorageMissing},
		"in both":                  {write, transport.ErrExists},
		"no folder at the path":    {nil, ErrStorageMissing},
	} {
		t.Run(what, func(t *testing.T) {
			n, dir := syncedClub(t)
			moved, cloud := dir+" alt", dir+" cloud"
			if tc.cloud != nil {
				if err := os.CopyFS(cloud, os.DirFS(dir)); err != nil {
					t.Fatal(err)
				}
				tc.cloud(t, cloud)
			}
			write(t, dir)
			calls := 0
			n.svc.tr.sameDir = func(lf *transport.LocalFolder, at string) bool {
				if calls++; calls == 2 { // the first one is before the write
					rename(t, dir, moved)
					if tc.cloud != nil {
						rename(t, cloud, dir)
					}
				}
				return lf.IsAt(at)
			}
			err := n.svc.tr.Create(ctx, name, []byte("new"))
			if !errors.Is(err, tc.want) || errors.Is(err, transport.ErrExists) && errors.Is(err, ErrStorageMissing) {
				t.Errorf("got %v, want %v", err, tc.want)
			}
		})
	}

	// Without a stable identity every answer is checked. A directory has the name as well.
	t.Run("unstable identity", func(t *testing.T) {
		n, dir := syncedClub(t)
		write(t, dir)
		if err := os.Mkdir(filepath.Join(dir, "invites", "dir.json"), 0o700); err != nil {
			t.Fatal(err)
		}
		n.svc.tr.sameDir = func(*transport.LocalFolder, string) bool { return false }
		for _, p := range []string{name, "invites/dir.json"} {
			if err := n.svc.tr.Create(ctx, p, []byte("new")); !errors.Is(err, transport.ErrExists) || errors.Is(err, ErrStorageMissing) {
				t.Errorf("%s: %v", p, err)
			}
		}
	})
}

// TestFolderMissingForKeyCopies: the folder is gone just while the sync writes copies of
// keys for other devices. The rest of the sync works, but it does not count as a sync.
func TestFolderMissingForKeyCopies(t *testing.T) {
	a, _ := failedKeyCopy(t)
	dir := a.status(t).StoragePath
	moved := dir + " alt"
	now := time.Now().Add(time.Hour)
	a.svc.Now = func() time.Time { now = now.Add(time.Minute); return now }
	a.sync(t)

	// The folder is away for one look at it, each time a later one.
	hit, ended := false, false
	for at := 1; !ended; at++ {
		before, calls := a.status(t).LastSync, 0
		a.svc.tr.sameDir = func(lf *transport.LocalFolder, path string) bool {
			if calls++; calls == at {
				rename(t, dir, moved)
				return false
			}
			if calls == at+1 {
				rename(t, moved, dir)
			}
			return lf.IsAt(path)
		}
		st := a.sync(t)
		a.svc.tr.sameDir = (*transport.LocalFolder).IsAt
		ended = calls < at
		if calls == at {
			rename(t, moved, dir)
		}
		if st.StorageError && !st.LastSync.Equal(*before) {
			t.Errorf("look %d: last sync moved on without the folder: %s", at, st.LastError)
		}
		hit = hit || st.StorageError && strings.Contains(st.LastError, "key copy")
	}
	if !hit {
		t.Error("the folder was never missing for a key copy")
	}
	before := a.status(t).LastSync
	if st := a.sync(t); st.StorageError || !st.LastSync.After(*before) {
		t.Errorf("folder back: storage error %v, last sync %v, before %v", st.StorageError, st.LastSync, before)
	}
}

// TestFolderMovedDuringWrite: the folder is renamed while a change file is
// written. The file may be in the renamed folder, so the device keeps it as
// unsent and writes it again.
func TestFolderMovedDuringWrite(t *testing.T) {
	n, dir := syncedClub(t)
	moved, cloud := dir+" alt", dir+" cloud"
	if err := os.CopyFS(cloud, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	f := n.svc.tr
	// The check after a write is the first one that sees a new change file.
	f.sameDir = func(lf *transport.LocalFolder, at string) bool {
		if _, err := os.Stat(dir); err == nil && segments(t, dir) > segments(t, cloud) {
			rename(t, dir, moved)
		}
		return lf.IsAt(at)
	}
	n.member(t, 2, "Erika")
	if st := n.sync(t); !st.StorageError || st.LastError == "" {
		t.Fatalf("status %+v", st)
	}
	if left := n.count(t, `SELECT COUNT(*) FROM sync_uploads`); left == 0 {
		t.Fatal("the change file counts as uploaded")
	}
	f.sameDir = (*transport.LocalFolder).IsAt

	// The sync client has the club, but without that file.
	rename(t, cloud, dir)
	n.mustBeSynced(t)
	if segments(t, dir) != segments(t, moved) {
		t.Fatal("the change file is not in the new folder")
	}
}
