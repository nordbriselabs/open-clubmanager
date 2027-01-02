package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// These tests put files into the folder that are larger than any segment or snapshot.
// Everybody who may write there can do that, without any key. They count as damaged at the
// same place, and are never read in full.

// wholeReads keeps the paths of the segments and snapshots read without a limit, or with
// a larger one than segment.MaxFile.
type wholeReads struct {
	transport.Transport
	paths []string
}

func (w *wholeReads) note(path string) {
	if strings.HasPrefix(path, "segments/") || strings.HasPrefix(path, "snapshots/") {
		w.paths = append(w.paths, path)
	}
}

func (w *wholeReads) Get(ctx context.Context, path string) ([]byte, error) {
	w.note(path)
	return w.Transport.Get(ctx, path)
}

func (w *wholeReads) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if limit > segment.MaxFile {
		w.note(path)
	}
	return w.Transport.GetLimited(ctx, path, limit)
}

// watchReads fails the test at its end if n read a segment or snapshot without a limit.
func (n *node) watchReads() {
	w := &wholeReads{Transport: n.tr}
	if n.tr = w; n.eng != nil {
		n.eng.Tr = w
	}
	n.t.Cleanup(func() {
		if len(w.paths) > 0 {
			n.t.Errorf("%s read %d files without the limit, first %s", n.name, len(w.paths), w.paths[0])
		}
	})
}

// badFiles are the two contents whose effect has to be the same: raw with one byte more
// than a file may have, and raw damaged.
func badFiles(raw []byte) map[string][]byte {
	return map[string][]byte{
		"too large": append(slices.Clone(raw), make([]byte, segment.MaxFile+1-len(raw))...),
		"damaged":   append(slices.Clone(raw), 0),
	}
}

// outcome describes what one sync of n reports and where its streams are. The reason of a
// waiting stream may differ, so only its kind counts.
func (n *node) outcome() string {
	n.t.Helper()
	rep := n.sync()
	return fmt.Sprintf("loaded %v incomplete %v rebuilt %v starts %+v streams %s", rep.Loaded, rep.Incomplete, rep.Rebuilt, rep.Starts,
		n.rows(`SELECT scope, seq, status, failures FROM sync_streams ORDER BY device_id, scope`))
}

// A segment that is too large holds up its own stream only, and counts as an attempt like
// a damaged one: the file may still be replaced by the right one.
func TestOversizedSegment(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (b *node, mem *transport.Memory, a *node) {
		mem = transport.NewMemory()
		a, b = newNode(t, "a", mem), newNode(t, "b", mem)
		a.create()
		a.admit(b, acl.RoleBoard)
		syncAll(a, b)
		b.watchReads()
		return b, mem, a
	}
	seen := map[string][]string{}
	for _, kind := range []string{"too large", "damaged"} {
		t.Run(kind, func(t *testing.T) {
			b, mem, a := setup(t)
			a.member(1, "First", "Member")
			income := a.income("fee")
			a.sync()
			path := layout.SegmentPath(a.dev.ID, core, 1)
			raw, err := mem.Get(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			mem.Put(path, badFiles(raw)[kind])
			b.sync()
			if st, seq := b.stream(a.dev.ID, core); st != StatusWaiting || seq != 0 {
				t.Errorf("stream %s at %d, want waiting at 0", st, seq)
			}
			if !b.hasTransaction(income) {
				t.Error("the stream of another scope did not go on")
			}

			mem.Put(path, raw)
			b.sync()
			if st, seq := b.stream(a.dev.ID, core); st != StatusOK || seq != 1 || !b.hasMember(1) {
				t.Errorf("with the right file again: stream %s at %d", st, seq)
			}

			a.member(2, "Second", "Member")
			a.sync()
			path = layout.SegmentPath(a.dev.ID, core, 2)
			if raw, err = mem.Get(ctx, path); err != nil {
				t.Fatal(err)
			}
			mem.Put(path, badFiles(raw)[kind])
			for range DefaultMaxAttempts {
				b.sync()
				st, _ := b.stream(a.dev.ID, core)
				seen[kind] = append(seen[kind], st)
			}
		})
	}
	// It does not go unnoticed: the app shows the stream as stopped.
	want := append(slices.Repeat([]string{StatusWaiting}, DefaultMaxAttempts-1), StatusQuarantined)
	for kind, got := range seen {
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", kind, got, want)
		}
	}
}

// The same below the cutoff of a removed device, where the whole stream up to the cutoff
// is read before anything is applied.
func TestOversizedSegmentBelowCutoff(t *testing.T) {
	t.Parallel()
	mem := transport.NewMemory()
	a, b, c := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "c", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	a.admit(c, acl.RoleBoard)
	syncAll(a, b, c)
	b.member(1, "First", "Member")
	b.sync()
	b.member(2, "Second", "Member")
	b.sync()
	a.sync()
	if _, err := a.club.Revoke(ctx, b.dev.ID, nil, club.AcceptUnknown(db.Scopes...)); err != nil {
		t.Fatal(err)
	}
	a.member(3, "Third", "Member")
	a.sync()
	path := layout.SegmentPath(b.dev.ID, core, 2)
	raw, err := mem.Get(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	mem.Put(path, badFiles(raw)["too large"])
	c.watchReads()
	c.sync()
	if st, seq := c.stream(b.dev.ID, core); st != StatusWaiting || seq != 0 {
		t.Errorf("stream %s at %d, want waiting at 0", st, seq)
	}
	if !c.hasMember(3) {
		t.Error("the stream of another device did not go on")
	}
	mem.Put(path, raw)
	c.sync()
	if st, seq := c.stream(b.dev.ID, core); st != StatusOK || seq != 2 || !c.hasMember(2) {
		t.Errorf("with the right file again: stream %s at %d", st, seq)
	}
}

// A snapshot that is too large is no base, whichever way a device looks for one.
func TestOversizedSnapshot(t *testing.T) {
	t.Parallel()
	t.Run("joining", func(t *testing.T) {
		got := map[string]string{}
		for _, kind := range []string{"too large", "damaged"} {
			a := replayClub(t)
			mem := a.tr.(*transport.Memory)
			for _, s := range db.Scopes {
				first := a.initialSnapshot(s)
				raw, err := mem.Get(ctx, first)
				if err != nil {
					t.Fatal(err)
				}
				// Older than the right one, so it is looked at first.
				mem.Put(layout.SnapshotPath(s, 1, "000000000001-0000", a.dev.ID), badFiles(raw)[kind])
			}
			b := newNode(t, "b", mem)
			b.watchReads()
			a.admit(b, acl.RoleBoard)
			got[kind] = b.outcome() + b.outcome()
			if converged(t, db.Scopes, a, b); !b.hasMember(1) {
				t.Errorf("%s: the member did not arrive", kind)
			}
		}
		if got["too large"] != got["damaged"] {
			t.Errorf("too large: %s\ndamaged:   %s", got["too large"], got["damaged"])
		}
	})
	t.Run("approving and writing one", func(t *testing.T) {
		a := replayClub(t)
		mem := a.tr.(*transport.Memory)
		good := a.writeSnapshot(core, 1, nil)
		raw, err := mem.Get(ctx, good.path)
		if err != nil {
			t.Fatal(err)
		}
		large := layout.SnapshotPath(core, 1, "fffffffffff0-0000", a.dev.ID)
		mem.Put(large, badFiles(raw)["too large"])
		a.watchReads()
		wantPinned(t, mem, a.mustStart(core), good.path)
		en, _ := layout.Parse(large)
		a.eng.seen = map[string]snapSeen{}
		seen, err := a.eng.seeSnapshot(ctx, a.club.Chain(), snapshotFile{path: large, en: en})
		if err != nil || seen == nil || !seen.invalid {
			t.Errorf("seen %+v, %v, want invalid", seen, err)
		}
		if _, err := a.periodic(a.club.Chain()); err != nil {
			t.Error(err)
		}
	})
}

// A file of any size under the name of an own one is another file, as a smaller one is: the
// upload of that stream waits, and the sync goes on.
func TestOversizedFileAtUploadPath(t *testing.T) {
	t.Parallel()
	a := replayClub(t)
	a.tr.(*transport.Memory).Put(layout.SegmentPath(a.dev.ID, core, 4), make([]byte, segment.MaxFile+1))
	a.watchReads()
	a.member(4, "Fourth", "Member")
	if rep, err := a.eng.Sync(ctx); err != nil || !errors.Is(rep.UploadErr, replica.ErrBlocked) {
		t.Errorf("upload: %+v, %v", rep, err)
	}
}

// A file that is too large is no error of the folder: what a check found with it is kept,
// as with a damaged one, until a file changes.
func TestOversizedIsNoReadError(t *testing.T) {
	t.Parallel()
	a := replayClub(t)
	mem := a.tr.(*transport.Memory)
	path := layout.SegmentPath(a.dev.ID, core, 1)
	raw, err := mem.Get(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	ref := segmentRef{a.dev.ID, core, 1, wire.Hash(raw)}
	for kind, bad := range badFiles(raw) {
		mem.Put(path, bad)
		a.eng.readFailed, a.eng.checked = false, nil
		if _, ok, err := a.eng.checkSegment(ctx, a.club.Chain(), ref); ok || err != nil || a.eng.readFailed {
			t.Errorf("%s: checked %v, %v, read error %v", kind, ok, err, a.eng.readFailed)
		}
	}
}
