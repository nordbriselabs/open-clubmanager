package engine

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The tests of this file change the access list while a sync runs, after it
// read the ACL chain and before it writes (#791): nothing is written under the
// version that no longer is the newest one.

// whenKey runs fn once, right before the engine of n fetches a scope key for
// which when holds: outside every transaction, after the sync read the ACL
// chain. ran reports whether it did, and takes the hook away.
func (n *node) whenKey(when func() bool, fn func()) (ran func() bool) {
	done := false
	n.eng.scopeKey = func(ctx context.Context, s db.Scope, epoch uint64) ([]byte, error) {
		if !done && when() {
			done = true
			fn()
		}
		return n.club.ScopeKey(ctx, s, epoch)
	}
	return func() bool {
		n.eng.scopeKey = nil
		return done
	}
}

func always() bool { return true }

// listHook runs fn right before the at-th listing of the directory prefix.
type listHook struct {
	transport.Transport
	prefix string
	at     int
	fn     func()
}

func (h *listHook) List(ctx context.Context, prefix string) ([]transport.FileInfo, error) {
	if prefix == h.prefix {
		if h.at--; h.at == 0 {
			h.fn()
		}
	}
	return h.Transport.List(ctx, prefix)
}

func (n *node) revoke(m *node) {
	n.t.Helper()
	if _, err := n.club.Revoke(ctx, m.dev.ID, nil); err != nil {
		n.t.Fatalf("%s revokes %s: %v", n.name, m.name, err)
	}
}

// sending is everything a flush changes on n: outbox, own history, positions
// of the own streams and the files that wait for upload.
func (n *node) sending() string {
	n.t.Helper()
	return n.rows(`SELECT * FROM sync_outbox ORDER BY seq`) +
		n.rows(`SELECT * FROM sync_history WHERE device_id = ? ORDER BY scope, seq, hlc`, n.dev.ID) +
		n.rows(`SELECT scope, seq, hash FROM sync_streams WHERE device_id = ? ORDER BY scope`, n.dev.ID) +
		n.rows(`SELECT path FROM sync_uploads ORDER BY path`)
}

// waiting returns the number of changes in n's outbox, in all scopes.
func (n *node) waiting() int {
	n.t.Helper()
	return n.count(`SELECT COUNT(*) FROM sync_outbox`)
}

// writtenFiles returns the paths of the segments and snapshots n wrote, in the
// folder.
func (n *node) writtenFiles() []string {
	n.t.Helper()
	files, err := n.tr.List(ctx, "")
	if err != nil {
		n.t.Fatal(err)
	}
	var out []string
	for _, f := range files {
		if en, ok := layout.Parse(f.Path); ok && en.DeviceID == n.dev.ID && (en.Kind == layout.KindSegment || en.Kind == layout.KindSnapshot) {
			out = append(out, f.Path)
		}
	}
	slices.Sort(out)
	return out
}

// newFiles returns the files n wrote that are not in before.
func (n *node) newFiles(before []string) []string {
	n.t.Helper()
	return slices.DeleteFunc(n.writtenFiles(), func(p string) bool { return slices.Contains(before, p) })
}

// opens reports whether n can decrypt a segment or snapshot with any of the
// scope keys it has, and returns the epoch and ACL version the file names.
func (n *node) opens(path string) (ok bool, epoch, version uint64) {
	n.t.Helper()
	en, _ := layout.Parse(path)
	raw, err := n.tr.Get(ctx, path)
	if err != nil {
		n.t.Fatal(err)
	}
	f, err := segment.Parse(raw)
	if err != nil {
		n.t.Fatal(err)
	}
	var nonce string
	if en.Kind == layout.KindSnapshot {
		h, err := f.SnapshotHeader()
		if err != nil {
			n.t.Fatal(err)
		}
		nonce, epoch, version = h.Nonce, h.Epoch, h.ACLVersion
	} else {
		h, err := f.SegmentHeader()
		if err != nil {
			n.t.Fatal(err)
		}
		nonce, epoch, version = h.Nonce, h.Epoch, h.ACLVersion
	}
	for ep := uint64(1); ep <= epoch; ep++ {
		if k, err := n.club.ScopeKey(ctx, en.Scope, ep); err == nil {
			if _, err := f.Open(k, nonce); err == nil {
				ok = true
			}
		}
	}
	return ok, epoch, version
}

// wantHidden fails if one of the files names another ACL version or epoch than
// n's head, or if the removed device can open it, before or after it learns of
// its removal.
func (n *node) wantHidden(removed *node, files []string) {
	n.t.Helper()
	head := n.club.Head()
	check := func(when string) {
		n.t.Helper()
		for _, p := range files {
			en, _ := layout.Parse(p)
			opened, epoch, version := removed.opens(p)
			if opened {
				n.t.Errorf("%s: the removed device opens %s (version %d, epoch %d)", when, p, version, epoch)
			}
			if version != head.ACL.Version || epoch != head.Epochs[en.Scope] {
				n.t.Errorf("%s: %s names version %d and epoch %d, want %d and %d", when, p, version, epoch, head.ACL.Version, head.Epochs[en.Scope])
			}
		}
	}
	check("before the refresh")
	removed.refresh()
	check("after the refresh")
}

// A device is removed while a sync runs, after the sync read the ACL chain and
// before flush writes, in the first or the second call of send. Nothing is
// written, and the next sync sends every change once under the new version, so
// that the removed device cannot read it.
func TestFlushAfterRevocationDuringSync(t *testing.T) {
	t.Parallel()
	type setup struct {
		self, removed *node
		others        []*node
		when          func() bool
	}
	for name, prepare := range map[string]func(t *testing.T) setup{
		"first send": func(t *testing.T) setup {
			mem := transport.NewMemory()
			a, b, c := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "c", mem)
			a.create()
			a.admit(b, acl.RoleBoard)
			a.admit(c, acl.RoleBoard)
			syncAll(a, b, c)
			a.transaction("After removal") // a second scope
			return setup{a, c, []*node{b}, always}
		},
		// b left a branch of the ACL: members.core is only sent after its own
		// stream was settled, in the second call.
		"second send": func(t *testing.T) setup {
			s := newBranchClub(t, acl.RoleCoach)
			before := s.b.club.Head().ACL.Version
			s.b.revoke(s.c)
			s.b.sync()
			s.b.member(5, "Void", "Segment")
			s.b.sync()
			s.choose(s.b.club.Chain()[before:], func() (*acl.Version, error) {
				return s.a.club.Revoke(ctx, s.c.dev.ID, nil)
			})
			s.d.refresh() // has the key of the chosen branch
			return setup{s.b, s.d, []*node{s.a}, s.b.settled}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := prepare(t)
			n := s.self
			n.member(8, "After", "Removal")
			files := n.writtenFiles()
			var before string
			ran := n.whenKey(s.when, func() {
				n.revoke(s.removed)
				before = n.sending()
			})
			rep := n.sync()
			if !ran() {
				t.Fatal("setup: the device was not removed during the sync")
			}
			if got := n.newFiles(files); len(got) != 0 || rep.Written != 0 {
				for _, p := range got {
					opened, epoch, version := s.removed.opens(p)
					t.Errorf("%s written under version %d, epoch %d; the removed device opens it: %v", p, version, epoch, opened)
				}
				t.Fatalf("%d segments written after the removal", rep.Written)
			}
			if after := n.sending(); after != before {
				t.Errorf("the sync changed what waits:\n%s\nbefore:\n%s", after, before)
			}
			if w := n.waiting(); w == 0 || rep.Unwritten != w {
				t.Errorf("reported %d changes not written, %d wait", rep.Unwritten, w)
			}

			if rep := n.sync(); rep.Written == 0 || rep.Unwritten != 0 || n.waiting() != 0 {
				t.Errorf("next sync: written %d, not written %d, %d wait", rep.Written, rep.Unwritten, n.waiting())
			}
			sent := n.newFiles(files)
			if len(sent) == 0 {
				t.Error("nothing sent")
			}
			n.wantHidden(s.removed, sent)
			all := append(s.others, n)
			syncAll(all...)
			if name == "first send" { // the other setup has a void segment, too
				n.ownSegmentOps() // no change twice
			}
			for _, o := range s.others {
				if !o.hasMember(8) {
					t.Errorf("%s lacks the change", o.name)
				}
			}
			converged(t, nil, all...)
		})
	}
}

// The same for a periodic snapshot, which holds the whole scope: the device is
// removed after the checks of writePeriodic and before its transaction.
func TestPeriodicSnapshotAfterRevocationDuringSync(t *testing.T) {
	t.Parallel()
	for name, fail := range map[string]bool{"removed": false, "ACL version not readable": true} {
		t.Run(name, func(t *testing.T) {
			mem := transport.NewMemory()
			a, b, c := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "c", mem)
			a.create()
			a.admit(b, acl.RoleBoard)
			a.admit(c, acl.RoleBoard)
			syncAll(a, b, c)
			b.member(1, "In", "Snapshot")
			b.sync()
			a.refresh()

			files := a.writtenFiles()
			var before, clock string
			removed := false
			// First snapshotDue lists the snapshots, then wroteSame, the last check.
			a.eng.Tr = &listHook{Transport: mem, prefix: "snapshots/" + string(core) + "/", at: 2, fn: func() {
				removed = true
				if fail {
					a.exec(`ALTER TABLE sync_club RENAME COLUMN acl_hash TO gone`)
				} else {
					a.revoke(c)
				}
				before, clock = a.sending(), a.rows(`SELECT hlc FROM sync_device`)
			}}
			a.eng.SnapshotAge = time.Nanosecond
			rep, err := a.eng.Sync(ctx)
			a.eng.Tr = mem
			if !removed {
				t.Fatal("setup: nothing happened during the sync")
			}
			if fail {
				if err == nil || !strings.Contains(err.Error(), "acl_hash") {
					t.Errorf("sync error %v", err)
				}
				a.exec(`ALTER TABLE sync_club RENAME COLUMN gone TO acl_hash`)
			} else if err != nil {
				t.Fatal(err)
			} else if len(rep.Snapshots) != 0 {
				t.Errorf("snapshots reported: %v", rep.Snapshots)
			}
			for _, p := range a.newFiles(files) {
				opened, epoch, version := c.opens(p)
				t.Errorf("%s written under version %d, epoch %d; the removed device opens it: %v", p, version, epoch, opened)
			}
			if after := a.sending(); after != before {
				t.Errorf("the sync changed what waits:\n%s\nbefore:\n%s", after, before)
			}
			if after := a.rows(`SELECT hlc FROM sync_device`); after != clock {
				t.Errorf("clock moved from %s to %s", clock, after)
			}
			if t.Failed() {
				return
			}

			if fail {
				a.revoke(c)
			}
			if rep := a.sync(); !slices.Contains(rep.Snapshots, core) {
				t.Errorf("snapshots of the next sync: %v", rep.Snapshots)
			}
			a.wantHidden(c, a.newFiles(files))
			syncAll(a, b)
			converged(t, nil, a, b)
		})
	}
}

// The device leaves its branch of the ACL between reading the chain and
// fetching the key, and the other branch has another key for the same epoch: no
// segment names a version of the one with the key of the other.
func TestFlushAfterBranchChangeDuringSync(t *testing.T) {
	t.Parallel()
	mem, late := transport.NewMemory(), transport.NewMemory()
	folder := &lateFolder{mem}
	a, b, c := newNode(t, "a", mem), newNode(t, "b", folder), newNode(t, "c", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	a.admit(c, acl.RoleCoach)
	a.member(1, "Before", "Fork")
	syncAll(a, b, c)
	copyFiles(t, mem, late, func(string) bool { return true })
	folder.Transport = late
	a.revoke(c)
	b.revoke(c)
	b.sync()
	left := b.club.Head()
	epoch := left.Epochs[core]
	if chosen := a.club.Head(); chosen.Epochs[core] != epoch || chosen.KeyChecks[core][epoch-1] == left.KeyChecks[core][epoch-1] {
		t.Fatal("setup: not the same epoch with different keys")
	}

	b.member(2, "During", "Change")
	ran := b.whenKey(always, func() {
		copyFiles(t, late, mem, func(p string) bool { return strings.HasPrefix(p, layout.KeysDir) })
		folder.Transport = mem
		a.refresh()
		if _, err := a.club.Recover(ctx, a.kit, "", "", ""); err != nil {
			t.Fatal(err)
		}
		a.refresh() // writes the key copies
		b.refresh()
		k, err := b.club.ScopeKey(ctx, core, epoch)
		if err != nil || keys.Verify(core, epoch, k, left.KeyChecks[core][epoch-1]) == nil {
			t.Fatalf("setup: b has no key of the chosen branch: %v", err)
		}
	})
	rep := b.sync()
	if !ran() {
		t.Fatal("setup: no key fetched")
	}
	if _, seq := b.stream(b.dev.ID, core); rep.Written != 0 || seq != 0 || b.waiting() == 0 || rep.Unwritten != b.waiting() {
		t.Fatalf("written %d, stream at %d, not written %d of %d", rep.Written, seq, rep.Unwritten, b.waiting())
	}
	if rep := b.sync(); rep.Unwritten != 0 || b.waiting() != 0 {
		t.Errorf("next sync: not written %d, %d wait", rep.Unwritten, b.waiting())
	}
	syncAll(a, b)
	if !a.hasMember(2) {
		t.Error("a lacks the change")
	}
	b.ownSegmentOps()
	converged(t, nil, a, b)
}

// A key that is not the one the version commits to is never used, also if the
// device is on the same head again when it writes: it may have been on another
// branch when it fetched the key.
func TestNothingWrittenWithKeyOfOtherBranch(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)
	b.member(1, "From", "B")
	b.sync()
	a.sync()
	a.member(2, "Not", "Sent")
	before := a.sending()
	other := bytes.Repeat([]byte{7}, keys.Size)
	a.eng.scopeKey = func(context.Context, db.Scope, uint64) ([]byte, error) { return bytes.Clone(other), nil }
	rep := &Report{}
	func() {
		defer a.eng.withKeys()()
		if err := a.eng.flush(ctx, a.club.Chain(), nil, rep); err != nil {
			t.Fatal(err)
		}
	}()
	a.eng.scopeKey = nil
	if after := a.sending(); rep.Written != 0 || rep.Unwritten != a.waiting() || after != before {
		t.Errorf("written %d, not written %d, now waiting:\n%s", rep.Written, rep.Unwritten, after)
	}

	a.sync()
	before = a.sending()
	defer a.eng.withKeys()()
	if wrote, err := a.eng.writePeriodic(ctx, a.club.Chain(), core, other, nil, snapWrite{again: true}); err != nil || wrote || a.sending() != before {
		t.Errorf("snapshot written: %v, %v", wrote, err)
	}
	// Only the key kept it from being written: the same call with the right one
	// writes it.
	right, err := a.eng.key(ctx, core, a.club.Head().Epochs[core])
	if err != nil {
		t.Fatal(err)
	}
	if wrote, err := a.eng.writePeriodic(ctx, a.club.Chain(), core, right, nil, snapWrite{again: true}); err != nil || !wrote {
		t.Errorf("no snapshot with the right key: %v, %v", wrote, err)
	}
}

// Every sync in which another ACL version arrives leaves the changes waiting;
// the first one without sends them all, also after a restart.
func TestFlushAfterSeveralACLChanges(t *testing.T) {
	t.Parallel()
	for name, restart := range map[string]bool{"same run": false, "after a restart": true} {
		t.Run(name, func(t *testing.T) {
			mem := transport.NewMemory()
			a, b := newNode(t, "a", mem), newNode(t, "b", mem)
			a.create()
			a.admit(b, acl.RoleBoard)
			syncAll(a, b)
			for i := range 3 {
				a.member(i+1, "Change", "Waiting")
				ran := a.whenKey(always, func() {
					if _, err := a.club.ChangeRole(ctx, a.dev.ID, acl.RoleBoard); err != nil {
						t.Fatal(err)
					}
				})
				rep := a.sync()
				if !ran() {
					t.Fatal("setup: no ACL change during the sync")
				}
				if rep.Written != 0 || a.waiting() == 0 || rep.Unwritten != a.waiting() {
					t.Fatalf("sync %d: written %d, not written %d of %d", i, rep.Written, rep.Unwritten, a.waiting())
				}
			}
			if restart {
				c, err := club.Open(ctx, a.conn, a.dev, a.tr)
				if err != nil {
					t.Fatal(err)
				}
				a.attach(c)
			}
			if rep := a.sync(); rep.Written != 1 || rep.Unwritten != 0 || a.waiting() != 0 {
				t.Errorf("written %d, not written %d, %d wait", rep.Written, rep.Unwritten, a.waiting())
			}
			a.ownSegmentOps()
			syncAll(a, b)
			if n := b.count(`SELECT COUNT(*) FROM members`); n != 3 {
				t.Errorf("%d of 3 members", n)
			}
			converged(t, nil, a, b)
		})
	}
}

// This device itself loses the right to write, or is removed, while it syncs:
// it writes nothing any more, and its changes stay in the outbox.
func TestFlushAfterOwnRightsLostDuringSync(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(a, b *node){
		"role lowered": func(a, b *node) { a.lowerRole(b, acl.RoleCoach) },
		"removed":      func(a, b *node) { a.revoke(b) },
	} {
		t.Run(name, func(t *testing.T) {
			mem := transport.NewMemory()
			a, b := newNode(t, "a", mem), newNode(t, "b", mem)
			a.create()
			a.admit(b, acl.RoleBoard)
			syncAll(a, b)
			b.member(1, "Too", "Late")
			files, before := b.writtenFiles(), b.sending()
			ran := b.whenKey(always, func() {
				change(a, b)
				b.refresh()
			})
			rep := b.sync()
			if !ran() {
				t.Fatal("setup: no ACL change during the sync")
			}
			if rep.Written != 0 || rep.Unwritten != b.waiting() {
				t.Errorf("written %d, not written %d of %d", rep.Written, rep.Unwritten, b.waiting())
			}
			b.sync()
			if got := b.newFiles(files); len(got) != 0 {
				t.Errorf("written: %v", got)
			}
			if after := b.sending(); after != before {
				t.Errorf("the sync changed what waits:\n%s\nbefore:\n%s", after, before)
			}
		})
	}
}

// If the accepted version cannot be read, nothing is written and the sync
// reports the error.
func TestFlushACLVersionNotReadable(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)
	a.member(1, "Waits", "Here")
	a.refresh()
	files, before := a.writtenFiles(), a.sending()
	ran := a.whenKey(always, func() { a.exec(`ALTER TABLE sync_club RENAME COLUMN acl_hash TO gone`) })
	_, err := a.eng.Sync(ctx)
	if !ran() {
		t.Fatal("setup: no key fetched")
	}
	if err == nil || !strings.Contains(err.Error(), "engine: flush") || !strings.Contains(err.Error(), "acl_hash") {
		t.Errorf("sync error %v", err)
	}
	a.exec(`ALTER TABLE sync_club RENAME COLUMN gone TO acl_hash`)
	if got := a.newFiles(files); len(got) != 0 || a.sending() != before {
		t.Errorf("written: %v, now waiting:\n%s", got, a.sending())
	}
	syncAll(a, b)
	converged(t, nil, a, b)
}

// A device that does not know the new version yet writes under the old one, and
// the others accept that (§9, §13.2).
func TestOfflineChangesOfOldEpochAccepted(t *testing.T) {
	t.Parallel()
	mem := transport.NewMemory()
	a, b, c := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "c", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	a.admit(c, acl.RoleBoard)
	syncAll(a, b, c)
	a.revoke(c)
	b.member(1, "Written", "Offline")
	files := b.writtenFiles()
	if rep, err := b.eng.Sync(ctx); err != nil || rep.Written != 1 || rep.Unwritten != 0 {
		t.Fatalf("%+v, %v", rep, err)
	}
	for _, p := range b.newFiles(files) {
		if _, epoch, _ := b.opens(p); epoch >= a.club.Head().Epochs[core] {
			t.Errorf("%s names epoch %d", p, epoch)
		}
	}
	syncAll(a, b)
	if !a.hasMember(1) {
		t.Error("a did not accept the change")
	}
	converged(t, nil, a, b)
}
