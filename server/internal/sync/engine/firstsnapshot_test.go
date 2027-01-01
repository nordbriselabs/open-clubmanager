package engine

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The first snapshot of the club, and two of them that contradict each other (ADR 0014,
// section 5, "The anchor and the proof").

// noPositions are the frontiers of a first snapshot.
var noPositions = map[string]segment.Frontier{}

// firstClub is a club of a, which created it with one member, and j, which has started.
func firstClub(t *testing.T) (a, j *node, mem *transport.Memory) {
	t.Helper()
	mem, n := copiedClub(t, "firstClub", func() (*transport.Memory, []*node) {
		mem := transport.NewMemory()
		a, j := newNode(t, "a", mem), newNode(t, "j", mem)
		a.member(1, "Erika", "Muster")
		a.create()
		a.admit(j, acl.RoleCoach)
		syncAll(a, j)
		return mem, []*node{a, j}
	})
	return n[0], n[1], mem
}

// putFirst writes another first snapshot of scope s, signed by n, with the content of
// n's state now.
func (n *node) putFirst(s db.Scope, counter int) string {
	n.t.Helper()
	path, _ := n.sealSnapshotEpoch(s, 1, 1, hlcAt(time.Now(), counter), nil, noPositions)
	return path
}

// wantFirstConflict checks that rep warns about scopes, each with first snapshots by a.
func wantFirstConflict(t *testing.T, n *node, rep *Report, a *node, scopes ...db.Scope) {
	t.Helper()
	var want []FirstSnapshotConflict
	for _, s := range scopes {
		want = append(want, FirstSnapshotConflict{Scope: s, Authors: []string{a.dev.ID}})
	}
	if !reflect.DeepEqual(rep.FirstSnapshots, want) {
		t.Errorf("%s: warnings %+v, want %+v", n.name, rep.FirstSnapshots, want)
	}
	if got := n.count(`SELECT COUNT(*) FROM sync_scope_marks WHERE mark IS NOT NULL`); got != 0 {
		t.Errorf("%s: %d scopes marked", n.name, got)
	}
}

// Only a valid snapshot that names version 1 and covers no segment is a first one.
// Whatever else has another content is none beside it.
func TestFirstSnapshotRecognised(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		put  func(a, j *node)
		want bool
	}{
		"first one": {func(a, j *node) { a.putFirst(core, 1) }, true},
		"positions at 0": {func(a, j *node) {
			a.sealSnapshotEpoch(core, 1, 1, hlcAt(time.Now(), 1), nil, map[string]segment.Frontier{a.dev.ID: {}})
		}, true},
		"later version": {func(a, j *node) {
			a.sealSnapshotEpoch(core, 1, a.club.Head().ACL.Version, hlcAt(time.Now(), 1), nil, noPositions)
		}, false},
		"covers a segment": {func(a, j *node) {
			a.sealSnapshotEpoch(core, 1, 1, hlcAt(time.Now(), 1), nil, a.frontiers(core))
		}, false},
		"other type":   {func(a, j *node) { a.retype(a.putFirst(core, 1), segment.UnverifiedSnapshotType) }, false},
		"author later": {func(a, j *node) { j.putFirst(core, 1) }, false},
		"damaged": {func(a, j *node) {
			path := a.putFirst(core, 1)
			raw := a.take(path)
			raw[len(raw)-1] ^= 1
			a.put(path, raw)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, j, _ := firstClub(t)
			a.member(2, "Later", "Change")
			a.sync()
			if rep := j.sync(); len(rep.FirstSnapshots) != 0 {
				t.Fatalf("warnings %+v with one first snapshot", rep.FirstSnapshots)
			}
			tc.put(a, j)
			var want []db.Scope
			if tc.want {
				want = []db.Scope{core}
			}
			for range 2 {
				wantFirstConflict(t, j, j.sync(), a, want...)
			}
			wantFirstConflict(t, a, a.sync(), a, want...)
		})
	}
}

// Several with the same content contradict nothing, whatever else is different. A third
// one with another content does.
func TestFirstSnapshotSameContent(t *testing.T) {
	t.Parallel()
	a, j, _ := firstClub(t)
	a.putFirst(core, 1)
	wantFirstConflict(t, j, j.sync(), a)
	a.member(2, "Later", "Change")
	a.putFirst(core, 2)
	wantFirstConflict(t, j, j.sync(), a, core)
}

// The second one may be there before the start or turn up later, in every scope the
// device may read, also one no checkpoint names, and it does not matter whether the
// scope is marked. Without the second one there is no warning any more.
func TestFirstSnapshotConflictReported(t *testing.T) {
	t.Parallel()
	a, j, mem := firstClub(t)
	s := &branchClub{t: t, mem: mem}
	a.member(2, "Later", "Change")
	second := a.putFirst(core, 1)
	a.putFirst(db.ScopeFinance, 1) // the same content, and nothing j may read
	base := j.coreBase()

	x := newNode(t, "x", mem)
	a.admit(x, acl.RoleBoard)
	rep := x.sync()
	if !x.hasMember(1) {
		t.Error("x has not started")
	}
	wantFirstConflict(t, x, rep, a, core)
	rep = j.sync()
	wantFirstConflict(t, j, rep, a, core)
	if len(rep.Incomplete)+len(rep.Rebuilt) != 0 || j.coreBase() != base {
		t.Errorf("incomplete %v, rebuilt %v, base %s: the scope has to stay as it is", rep.Incomplete, rep.Rebuilt, j.coreBase())
	}
	j.reopen()
	wantFirstConflict(t, j, j.sync(), a, core)

	j.setMark(core, MarkHandover)
	if rep := j.sync(); len(rep.FirstSnapshots) != 1 || j.mark() != MarkHandover {
		t.Errorf("marked: warnings %+v, mark %q", rep.FirstSnapshots, j.mark())
	}
	j.setMark(core, "")
	s.remove(second)
	wantFirstConflict(t, j, j.sync(), a)
}

// A conflict in a scope the device may not read is not its business.
func TestFirstSnapshotConflictNotReadable(t *testing.T) {
	t.Parallel()
	a, j, _ := firstClub(t)
	if _, err := a.store.CreateTransaction(ctx, store.TransactionInput{Date: time.Now(), Description: "Fee", Amount: 1, Type: "income"}); err != nil {
		t.Fatal(err)
	}
	a.putFirst(db.ScopeFinance, 1)
	wantFirstConflict(t, a, a.sync(), a, db.ScopeFinance)
	wantFirstConflict(t, j, j.sync(), a)
}

// A snapshot can pass every check and still hold a state no device can build, here a row
// without any clock. It stops no sync, causes no warning and hides none, also if it is the
// oldest one.
func TestFirstSnapshotNotBuilt(t *testing.T) {
	t.Parallel()
	a, j, _ := firstClub(t)
	path, _ := a.sealSnapshotEpoch(core, 1, 1, "000000000001-0000", func(s *replica.Snapshot) {
		for i := range s.Rows {
			for col, c := range s.Rows[i].Cells {
				s.Rows[i].Cells[col] = replica.Cell{V: c.V}
			}
		}
	}, noPositions)
	if got := j.issueOf(path); got != snapOK {
		t.Fatalf("issue %d: nothing is tested", got)
	}
	wantFirstConflict(t, j, j.sync(), a)
	a.member(2, "Later", "Change")
	second := a.putFirst(core, 1)
	wantFirstConflict(t, j, j.sync(), a, core)
	// Nor does it keep a warning that is over.
	a.take(second)
	wantFirstConflict(t, j, j.sync(), a)
}

// While a file cannot be read, a warning stays, and the sync goes on. Without one there
// is none for that reason.
func TestFirstSnapshotNotReadable(t *testing.T) {
	t.Parallel()
	a, j, mem := firstClub(t)
	tr := &getFails{Transport: mem}
	j.tr = tr
	j.reopen()
	wantFirstConflict(t, j, j.sync(), a)
	a.member(2, "Later", "Change")
	second := a.putFirst(core, 1)
	tr.fail = second
	wantFirstConflict(t, j, j.sync(), a)
	tr.fail = ""
	wantFirstConflict(t, j, j.sync(), a, core)
	tr.fail = second
	for range 2 {
		wantFirstConflict(t, j, j.sync(), a, core)
	}
	// A third one that can never be read hides nothing.
	tr.fail = a.putFirst(core, 2)
	j.reopen()
	wantFirstConflict(t, j, j.sync(), a, core)
}

// The other snapshots of the device that created the club are read once, not on every
// sync. Another file in the place of one is read again.
func TestFirstSnapshotOthersReadOnce(t *testing.T) {
	t.Parallel()
	a, j, mem := firstClub(t)
	a.member(2, "Later", "Change")
	a.sync()
	later := a.writeSnapshot(core, 1, nil).path
	ct := j.countReads(mem)
	for range 3 {
		j.sync()
	}
	if got := ct.reads[later]; got != 1 {
		t.Errorf("read %d times, want once", got)
	}
	a.exec(`UPDATE members SET last_name = 'Changed'`)
	a.reseal(later, func(h *segment.SnapshotHeader) { h.ACLVersion, h.Streams = 1, noPositions })
	wantFirstConflict(t, j, j.sync(), a, core)
}

// snapshotReads counts how often each snapshot is read, and keeps those read without a
// limit.
type snapshotReads struct {
	transport.Transport
	reads     map[string]int
	unlimited []string
}

func (r *snapshotReads) Get(ctx context.Context, path string) ([]byte, error) {
	if strings.HasPrefix(path, "snapshots/") {
		r.unlimited = append(r.unlimited, path)
	}
	return r.Transport.Get(ctx, path)
}

func (r *snapshotReads) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if strings.HasPrefix(path, "snapshots/") {
		r.reads[path]++
	}
	return r.Transport.GetLimited(ctx, path, limit)
}

// countReads lets n use the folder through a new snapshotReads, as after a restart.
func (n *node) countReads(tr transport.Transport) *snapshotReads {
	n.t.Helper()
	ct := &snapshotReads{Transport: tr, reads: map[string]int{}}
	n.tr = ct
	n.reopen()
	return ct
}

// firstPath returns the name of a snapshot of the member data by n at the given counter,
// as anybody who may write to the folder can choose it.
func (n *node) firstPath(counter int) string {
	return layout.SnapshotPath(core, 1, hlcAt(time.Now(), counter), n.dev.ID)
}

// A file larger than any snapshot is never read in full. It is none, so a conflict that
// is over is over.
func TestFirstSnapshotOversized(t *testing.T) {
	t.Parallel()
	a, j, mem := firstClub(t)
	a.member(2, "Later", "Change")
	second := a.putFirst(core, 1)
	huge := a.firstPath(2)
	mem.Put(huge, make([]byte, segment.MaxFile+1))
	ct := j.countReads(mem)
	wantFirstConflict(t, j, j.sync(), a, core)
	// The same under the name of one that was checked before.
	mem.Put(second, make([]byte, segment.MaxFile+1))
	for range 3 {
		wantFirstConflict(t, j, j.sync(), a)
	}
	if len(ct.unlimited) != 0 || ct.reads[huge] != 1 {
		t.Errorf("read without a limit %v; huge file read %d times, want once", ct.unlimited, ct.reads[huge])
	}
}

// Copies of a first snapshot under other names are none, and read once. Only files that
// look damaged are read again, as their content may still arrive: one in each sync,
// however many there are. Nobody can make a header count without the signature.
func TestFirstSnapshotManyFiles(t *testing.T) {
	t.Parallel()
	a, j, mem := firstClub(t)
	raw, err := mem.Get(ctx, a.initialSnapshot(core))
	if err != nil {
		t.Fatal(err)
	}
	var copies, damaged []string
	for i := range 4 {
		copies = append(copies, a.firstPath(i))
		mem.Put(copies[i], raw)
	}
	for i := range 4 {
		path := a.putFirst(core, 10+i)
		unsigned := a.take(path)
		unsigned[len(unsigned)-1] ^= 1
		mem.Put(path, unsigned)
		damaged = append(damaged, path)
	}
	ct := j.countReads(mem)
	j.sync()
	for range 3 {
		clear(ct.reads)
		wantFirstConflict(t, j, j.sync(), a)
		reads := 0
		for _, p := range append(damaged, copies...) {
			reads += ct.reads[p]
		}
		if reads != 1 {
			t.Errorf("read %v, want one damaged file", ct.reads)
		}
	}
	// Nothing is remembered about files that are gone.
	for _, p := range append(damaged, copies...) {
		mem.Delete(ctx, p)
	}
	j.sync()
	if got := len(j.eng.firsts); got != len(readable(j.club.Head(), j.dev.ID)) {
		t.Errorf("%d files remembered", got)
	}
}

// A cloud client may create a file with its final size and time before it has the
// content. Once that is there the warning comes, also with other damaged files around.
func TestFirstSnapshotArrivesLater(t *testing.T) {
	t.Parallel()
	a, j, mem := firstClub(t)
	for i := range 2 {
		mem.Put(a.firstPath(i), []byte("no snapshot"))
	}
	a.member(2, "Later", "Change")
	second := a.putFirst(core, 5)
	raw := a.take(second)
	mem.Put(second, make([]byte, len(raw)))
	wantFirstConflict(t, j, j.sync(), a)
	half := append(slices.Clone(raw[:len(raw)/2]), make([]byte, len(raw)-len(raw)/2)...)
	mem.Put(second, half)
	for range 3 {
		wantFirstConflict(t, j, j.sync(), a)
	}
	mem.Put(second, raw)
	j.sync()
	j.sync()
	wantFirstConflict(t, j, j.sync(), a, core)
}
