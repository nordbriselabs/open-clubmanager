package engine

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file cover void segments as a reader sees them (§13.2,
// ADR 0010): validly signed, but without authority.

// voids lists the runs of void segments n recorded for w's stream of scope s,
// as "first-last reasons", separated by commas.
func (n *node) voids(w *node, s db.Scope) string {
	n.t.Helper()
	runs, err := VoidRuns(ctx, n.conn, true)
	if err != nil {
		n.t.Fatal(err)
	}
	var out []string
	for _, r := range runs {
		if r.DeviceID == w.dev.ID && r.Scope == s {
			out = append(out, fmt.Sprintf("%d-%d %s", r.First, r.Last, strings.Join(r.Reasons, "+")))
		}
	}
	return strings.Join(out, ",")
}

// warns reports whether an admin device n warns about w's void segments.
func (n *node) warns(w *node) bool {
	n.t.Helper()
	runs, err := VoidRuns(ctx, n.conn, true)
	if err != nil {
		n.t.Fatal(err)
	}
	return slices.ContainsFunc(runs, func(r VoidRun) bool { return r.DeviceID == w.dev.ID && r.Warning })
}

// voidClub is a club of a, r (board) and w, which writes the segments of its
// members.core stream by hand.
type voidClub struct {
	t       *testing.T
	mem     *transport.Memory
	a, r, w *node
	hashes  []string // of w's segments, from seq 1 on
}

func newVoidClub(t *testing.T, role string) *voidClub {
	t.Helper()
	mem, n := copiedClub(t, "voidClub "+role, func() (*transport.Memory, []*node) {
		mem := transport.NewMemory()
		a, r, w := newNode(t, "a", mem), newNode(t, "r", mem), newNode(t, "w", mem)
		a.create()
		a.admit(r, acl.RoleBoard)
		a.admit(w, role)
		syncAll(a, r, w)
		return mem, []*node{a, r, w}
	})
	return &voidClub{t: t, mem: mem, a: n[0], r: n[1], w: n[2]}
}

func (c *voidClub) path(seq int) string {
	return layout.SegmentPath(c.w.dev.ID, core, uint64(seq))
}

// write adds w's next segments, one per letter: "c" counts, if w may write,
// "v" names ACL version 1, in which w has no rights, "l" a version nobody has
// yet, and "x" is invalid: signed and chained, but its content is no list of
// changes. The segment at seq n creates member mn with number n.
func (c *voidClub) write(kinds string) {
	c.t.Helper()
	for _, k := range kinds {
		seq := len(c.hashes) + 1
		cr := craft{scope: core, seq: uint64(seq), ops: []op.Op{memberOp(fmt.Sprintf("m%d", seq), fmt.Sprintf("0000019a1b2c-%04x", seq), seq)}}
		if seq > 1 {
			cr.prev = &c.hashes[seq-2]
		}
		switch k {
		case 'v':
			cr.aclVersion, cr.epoch = 1, 1
		case 'l':
			cr.aclVersion, cr.epoch = 99, 1
		case 'x':
			cr.plain = []byte("no changes")
		}
		raw := c.w.craft(cr)
		c.mem.Put(c.path(seq), raw)
		c.hashes = append(c.hashes, wire.Hash(raw))
	}
}

// want checks w's stream on n: its position, the void runs and the members.
func (c *voidClub) want(n *node, seq int, voids string, members ...int) {
	c.t.Helper()
	st, got := n.stream(c.w.dev.ID, core)
	if st != StatusOK || got != seq {
		c.t.Errorf("%s: stream %s at %d, want ok at %d: %s", n.name, st, got, seq, n.rows(`SELECT scope, status, detail FROM sync_streams`))
	}
	if got := n.voids(c.w, core); got != voids {
		c.t.Errorf("%s: void segments %q, want %q", n.name, got, voids)
	}
	want := ""
	for _, m := range members {
		want += fmt.Sprintf("id=m%d \n", m)
	}
	if got := n.rows(`SELECT id FROM members WHERE id LIKE 'm%' ORDER BY number`); got != want {
		c.t.Errorf("%s: members %q, want %q", n.name, got, want)
	}
}

// Void segments are passed over and remembered: the position stays at the
// last segment that counts, the files are not needed again, and the stream
// goes on behind them. The result does not depend on what arrived when.
func TestVoidPassedOver(t *testing.T) {
	c := newVoidClub(t, acl.RoleBoard)
	c.write("cvv")
	c.r.sync()
	c.want(c.r, 1, "2-3 no_write", 1)
	if !c.r.warns(c.w) {
		t.Error("no warning on an admin device")
	}
	if runs, err := VoidRuns(ctx, c.r.conn, false); err != nil || len(runs) != 1 || runs[0].Warning {
		t.Errorf("another device: %+v, %v", runs, err)
	}

	putBack := []func(){}
	for _, seq := range []int{2, 3} {
		s := branchClub{t: t, mem: c.mem}
		putBack = append(putBack, s.remove(c.path(seq)))
	}
	c.r.eng = New(c.r.conn, c.r.club, c.r.tr)
	c.write("vcvc")
	c.r.sync()
	c.want(c.r, 7, "2-4 no_write,6-6 no_write", 1, 5, 7)

	for _, put := range putBack {
		put()
	}
	c.a.sync()
	c.want(c.a, 7, "2-4 no_write,6-6 no_write", 1, 5, 7)
	converged(t, nil, c.a, c.r)
	if n := c.r.count(`SELECT COUNT(*) FROM sync_history WHERE seq IN (2, 3, 4, 6)`); n != 0 {
		t.Errorf("%d ops of void segments in the history", n)
	}
}

// After a recorded run, a segment that names another predecessor is refused
// like any wrong prev, and the run warns.
func TestVoidChainBroken(t *testing.T) {
	c := newVoidClub(t, acl.RoleBoard)
	c.write("cv")
	c.r.sync()
	c.r.exec(`UPDATE sync_void_runs SET warning = 0`)
	raw := c.w.craft(craft{scope: core, seq: 3, prev: &c.hashes[0], ops: []op.Op{memberOp("m3", "0000019a1b2c-0003", 3)}})
	c.mem.Put(c.path(3), raw)
	for range DefaultMaxAttempts {
		c.r.sync()
	}
	if st, seq := c.r.stream(c.w.dev.ID, core); st != StatusQuarantined || seq != 1 {
		t.Errorf("stream %s at %d", st, seq)
	}
	if n := c.r.count(`SELECT COUNT(*) FROM sync_void_runs WHERE chain_broken = 1 AND warning = 1`); n != 1 || !c.r.warns(c.w) {
		t.Error("the run does not warn")
	}
}

// A run lists a bounded number of causes, whatever epochs its device names.
func TestVoidCausesBounded(t *testing.T) {
	r := voidRun{}
	for i := range uint64(3 * maxVoidCauses) {
		r.addCause(voidCause{Reason: VoidEpoch, ACL: 2, Epoch: i})
		r.addCause(voidCause{Reason: VoidEpoch, ACL: 2, Epoch: i})
	}
	if len(r.causes) != maxVoidCauses+1 || r.causes[maxVoidCauses].Reason != VoidMore {
		t.Errorf("%d causes, last %+v", len(r.causes), r.causes[len(r.causes)-1])
	}
}

// The first segment of a new device arrives before the ACL version that
// admits the device: it waits for longer than a quarantine takes, and is
// applied once the version is there.
func TestFirstSegmentBeforeAdmission(t *testing.T) {
	t.Parallel()
	mem := transport.NewMemory()
	a, r, w := newNode(t, "a", mem), newNode(t, "r", mem), newNode(t, "w", mem)
	a.create()
	a.admit(r, acl.RoleBoard)
	syncAll(a, r)
	a.admit(w, acl.RoleBoard)
	w.sync()
	m := w.member(1, "Early", "Bird").ID
	w.sync()

	s := branchClub{t: t, mem: mem}
	v := w.club.Head()
	putSig, putBody := s.remove(layout.SigPath(v.Path())), s.remove(v.Path())
	for i := range 3 * DefaultMaxAttempts {
		r.sync()
		if st, seq := r.stream(w.dev.ID, core); st != StatusWaiting || seq != 0 {
			t.Fatalf("sync %d: %s at %d", i, st, seq)
		}
	}
	putSig()
	putBody()
	r.sync()
	if st, seq := r.stream(w.dev.ID, core); st != StatusOK || seq != 1 || !r.has(m) {
		t.Errorf("%s at %d, member %v", st, seq, r.has(m))
	}
}

// A device that may only read writes void segments, an admin a snapshot, and
// the device is revoked. It has no cutoff, yet its stream ends regularly at
// 0: nothing is rebuilt, the snapshot stays valid and further ones follow.
func TestVoidReadOnlyDeviceRevoked(t *testing.T) {
	c := newVoidClub(t, acl.RoleCoach)
	c.write("cv") // both void: a coach has no rw
	c.r.sync()
	c.want(c.r, 0, "1-2 no_write")
	c.r.eng.SnapshotSegments = 1
	c.a.member(10, "Before", "Revocation")
	c.a.sync()
	c.a.member(11, "Before", "Revocation")
	c.a.sync()
	c.r.sync()
	snaps := c.r.periodicOf(core, c.r.dev.ID)
	if len(snaps) != 1 {
		t.Fatalf("snapshots %v", snaps)
	}
	b := c.r.validSnapshot(snaps[0])
	if _, ok := b.hdr.Streams[c.w.dev.ID]; ok || len(b.hdr.Streams) != 1 {
		t.Errorf("frontiers %+v", b.hdr.Streams)
	}

	v, err := c.a.club.Revoke(ctx, c.w.dev.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := v.Device(c.w.dev.ID).Cutoff[core]; ok {
		t.Fatal("the coach has a cutoff for members.core")
	}
	for range DefaultMaxAttempts + 1 {
		if rep := c.r.sync(); len(rep.Rebuilt) != 0 || len(rep.Incomplete) != 0 {
			t.Fatalf("rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
		}
	}
	c.want(c.r, 0, "1-2 no_write")
	if c.r.warns(c.w) {
		t.Error("still warns after the revocation")
	}
	c.r.validSnapshot(snaps[0])
	if sc := c.r.mustStart(core); sc.Snapshot == nil || sc.Snapshot.Path != snaps[0] {
		t.Errorf("checkpoint entry %+v", sc)
	}
	for i := range 2 {
		c.a.member(20+i, "After", "Revocation")
		c.a.sync()
	}
	c.r.sync()
	if n := len(c.r.periodicOf(core, c.r.dev.ID)); n != 2 {
		t.Errorf("%d periodic snapshots, want 2", n)
	}
}

// Without a cutoff a stream that holds a segment which would count is still
// stopped (§17.4), also behind void ones.
func TestVoidNoCutoffSegmentCounts(t *testing.T) {
	c := newVoidClub(t, acl.RoleBoard)
	c.write("vc")
	c.a.lowerRole(c.w, acl.RoleCoach)
	if _, err := c.a.club.Revoke(ctx, c.w.dev.ID, nil, club.AcceptLost(db.Scopes...)); err != nil {
		t.Fatal(err)
	}
	c.r.sync()
	if st, seq := c.r.stream(c.w.dev.ID, core); st != StatusQuarantined || seq != 0 || c.r.has("m2") {
		t.Errorf("%s at %d", st, seq)
	}
}

// Files that prove no right to write do not stop the stream of a revoked
// device without a cutoff: it ends at 0, and the scope still gets snapshots.
func TestVoidNoCutoffOtherFiles(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		put    func(c *voidClub, next []byte) []byte
		before bool   // the file stopped the stream before the revocation
		later  string // void segments once the file is complete
	}{
		{name: "version above the head", put: func(c *voidClub, _ []byte) []byte {
			return c.w.craft(craft{scope: core, seq: 2, prev: &c.hashes[0], aclVersion: 99, epoch: 1, ops: []op.Op{memberOp("m2", "0000019a1b2c-0002", 2)}})
		}},
		{name: "half file", put: func(_ *voidClub, next []byte) []byte { return next[:len(next)/2] }, later: "1-2 no_write"},
		{name: "half file, stopped before", put: func(_ *voidClub, next []byte) []byte { return next[:len(next)/2] }, before: true, later: "1-2 no_write"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newVoidClub(t, acl.RoleCoach)
			c.write("v")
			c.r.sync()
			c.write("v")
			next, err := c.mem.Get(ctx, c.path(2))
			if err != nil {
				t.Fatal(err)
			}
			c.mem.Put(c.path(2), tc.put(c, next))
			if tc.before {
				for range DefaultMaxAttempts {
					c.r.sync()
				}
				if st, _ := c.r.stream(c.w.dev.ID, core); st != StatusQuarantined {
					t.Fatalf("stream %s before the revocation", st)
				}
			}
			if _, err := c.a.club.Revoke(ctx, c.w.dev.ID, nil); err != nil {
				t.Fatal(err)
			}
			for i := range 2 {
				c.a.member(10+i, "Other", "Change")
				c.a.sync()
			}
			c.r.eng.SnapshotSegments = 1
			if n := c.r.written(DefaultMaxAttempts + 1); n != 1 {
				t.Errorf("%d snapshots, want 1", n)
			}
			c.want(c.r, 0, "1-1 no_write")
			if tc.later != "" {
				c.mem.Put(c.path(2), next)
				c.r.sync()
				c.want(c.r, 0, tc.later)
			}
		})
	}
}

// A segment with the right to write stops that stream also if its content is
// refused: only the missing cutoff keeps it from counting.
func TestVoidNoCutoffInvalidContent(t *testing.T) {
	c := newVoidClub(t, acl.RoleBoard)
	c.write("v")
	c.mem.Put(c.path(2), c.w.craft(craft{scope: core, seq: 2, prev: &c.hashes[0], plain: []byte("no ops"), ops: []op.Op{memberOp("m2", "0000019a1b2c-0002", 2)}}))
	c.a.lowerRole(c.w, acl.RoleCoach)
	if _, err := c.a.club.Revoke(ctx, c.w.dev.ID, nil, club.AcceptLost(db.Scopes...)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		c.r.sync()
		if st, seq := c.r.stream(c.w.dev.ID, core); st != StatusQuarantined || seq != 0 {
			t.Errorf("%s at %d", st, seq)
		}
	}
}

// A cutoff of another device may name a void segment: the stream ends at the
// last segment that counts before it, whatever was recorded beyond it.
func TestVoidCutoff(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		cutoff int
		seen   bool // r read the stream before the revocation
		seq    int
		voids  string
		want   []int
	}{
		{"at a run", 3, true, 1, "2-3 no_write", []int{1}},
		{"at the end of a run", 4, true, 1, "2-4 no_write", []int{1}},
		{"not read before", 3, false, 1, "2-3 no_write", []int{1}},
		{"behind a run", 5, false, 5, "2-4 no_write", []int{1, 5}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newVoidClub(t, acl.RoleBoard)
			c.write("cvvv")
			if tc.seen {
				c.r.sync()
				c.want(c.r, 1, "2-4 no_write", 1)
			}
			c.write("cv")
			cut := map[db.Scope]acl.Cutoff{}
			for _, s := range db.Scopes {
				cut[s] = acl.Cutoff{}
			}
			cut[core] = acl.Cutoff{Seq: uint64(tc.cutoff), Hash: &c.hashes[tc.cutoff-1]}
			if _, err := c.a.club.Revoke(ctx, c.w.dev.ID, cut); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if rep := c.r.sync(); len(rep.Rebuilt) != 0 || len(rep.Incomplete) != 0 {
					t.Fatalf("rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
				}
				c.want(c.r, tc.seq, tc.voids, tc.want...)
			}
		})
	}
}

// A rebuild for another reason keeps position and records of a stream with
// void segments, also when the files of the last run are gone.
func TestVoidRebuild(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	x := newNode(t, "x", c.mem)
	c.a.admit(x, acl.RoleBoard)
	syncAll(c.a, c.r, x)
	c.write("cvcv")
	c.r.sync()
	bad := x.member(20, "Beyond", "Cutoff").ID
	x.sync()
	c.r.sync()
	if !c.r.has(bad) {
		t.Fatal("r did not apply x's member")
	}
	if _, err := c.a.club.Revoke(ctx, x.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s := branchClub{t: t, mem: c.mem}
	s.remove(c.path(4))
	if rep := c.r.sync(); !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 {
		t.Fatalf("rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
	}
	c.want(c.r, 3, "2-2 no_write,4-4 no_write", 1, 3)
	c.write("c")
	c.r.sync()
	c.want(c.r, 5, "2-2 no_write,4-4 no_write", 1, 3, 5)
	if c.r.has(bad) {
		t.Error("x's member is left")
	}
}

// A floor of the enrollment checkpoint may name a void segment. It is
// reached once the stream was verified up to it.
func TestVoidFloor(t *testing.T) {
	for _, tc := range []struct {
		floor int
		other bool // the floor names another hash
	}{{floor: 2}, {floor: 3}, {floor: 3, other: true}} {
		t.Run(fmt.Sprintf("%d other hash %v", tc.floor, tc.other), func(t *testing.T) {
			c := newVoidClub(t, acl.RoleBoard)
			c.write("cvv")
			c.r.sync()
			hash := c.hashes[tc.floor-1]
			if tc.other {
				hash = wire.Hash([]byte("other"))
			}
			c.r.exec(`INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash) VALUES (?, ?, ?, ?)`, core, c.w.dev.ID, tc.floor, hash)
			if err := c.r.eng.refreshFloors(ctx, c.r.club.Head(), &Report{}); err != nil {
				t.Fatal(err)
			}
			wantFloor(t, c.r, c.w.dev.ID, tc.floor, !tc.other)

			// A rebuild has to reach the last segment that counts only.
			c.r.eng.keys = map[keyRef][]byte{}
			sum, err := wire.ParseHash(hash)
			if err != nil {
				t.Fatal(err)
			}
			need, err := c.r.eng.rebuildNeed(ctx, c.r.club.Head(), core, checkpoint.Scope{
				Frontiers: map[string]checkpoint.Floor{c.w.dev.ID: {Seq: uint64(tc.floor), Hash: &sum}}})
			if err != nil {
				t.Fatal(err)
			}
			want := target{seq: 1, hash: c.hashes[0]}
			if tc.other {
				want = target{seq: 3, hash: hash}
			}
			if got := need[c.w.dev.ID]; got != want {
				t.Errorf("need %+v, want %+v", got, want)
			}
		})
	}
}

// voidSnapshot writes a snapshot of r's state with the frontiers of its
// positions, unchecked, and returns what n makes of it.
func (c *voidClub) voidSnapshot(n *node, counter int, mutate func(*replica.Snapshot), frontiers map[string]segment.Frontier) snapIssue {
	c.t.Helper()
	path, raw := c.r.sealSnapshot(core, fmt.Sprintf("0000019a1b2d-%04x", counter), mutate, frontiers)
	en, _ := layout.Parse(path)
	n.eng.keys = map[keyRef][]byte{}
	defer func() { n.eng.keys = nil }()
	_, issue, err := n.eng.checkSnapshot(ctx, n.club.Chain(), en, raw)
	if err != nil {
		c.t.Fatal(err)
	}
	if err := c.mem.Delete(ctx, path); err != nil {
		c.t.Fatal(err)
	}
	return issue
}

func (c *voidClub) at(seq int) map[string]segment.Frontier {
	return map[string]segment.Frontier{c.w.dev.ID: {Seq: uint64(seq), Hash: &c.hashes[seq-1]}}
}

// Snapshots and void segments on devices that know no fork (§15.1): one that
// covers a void segment is used only if a replay yields its state, whoever
// wrote it.
func TestVoidSnapshots(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("cvcv")
	c.r.sync()
	c.a.sync()
	c.want(c.a, 3, "2-2 no_write,4-4 no_write", 1, 3)
	rename := func(s *replica.Snapshot) {
		for i := range s.Rows {
			if cell, ok := s.Rows[i].Cells["last_name"]; ok {
				cell.V = "Changed"
				s.Rows[i].Cells["last_name"] = cell
			}
		}
	}
	for _, tc := range []struct {
		name      string
		mutate    func(*replica.Snapshot)
		frontiers map[string]segment.Frontier
		want      snapIssue
	}{
		{"covers one, honest", nil, c.at(3), snapOK},
		{"covers one, other state", rename, c.at(3), snapInvalid},
		{"names the last one", nil, c.at(4), snapInvalid},
		{"names one", nil, c.at(2), snapInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := c.voidSnapshot(c.a, 1, tc.mutate, tc.frontiers); got != tc.want {
				t.Errorf("issue %d, want %d", got, tc.want)
			}
		})
	}
	s := branchClub{t: t, mem: c.mem}
	t.Run("file of the void segment gone", func(t *testing.T) {
		defer s.remove(c.path(2))()
		if got := c.voidSnapshot(c.a, 2, nil, c.at(3)); got != snapUnchecked {
			t.Errorf("issue %d, want unchecked", got)
		}
	})
	t.Run("named file gone", func(t *testing.T) {
		defer s.remove(c.path(4))()
		if got := c.voidSnapshot(c.a, 3, nil, c.at(4)); got != snapInvalid {
			t.Errorf("issue %d, want invalid", got)
		}
	})
	t.Run("no snapshot to replay from", func(t *testing.T) {
		defer s.remove(c.a.initialSnapshot(core))()
		if got := c.voidSnapshot(c.a, 4, nil, c.at(3)); got != snapUnchecked {
			t.Errorf("issue %d, want unchecked", got)
		}
		// Another unproven one is none either.
		path, _ := c.r.sealSnapshot(core, "0000019a1b2d-0009", nil, c.at(3))
		defer s.remove(path)
		if got := c.voidSnapshot(c.a, 5, nil, c.at(3)); got != snapUnchecked {
			t.Errorf("issue %d with a second one, want unchecked", got)
		}
	})
}

// An honest admin device writes periodic snapshots behind void segments, the
// others use them, and a new device joins from one.
func TestVoidPeriodicSnapshot(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("cvcv")
	c.r.eng.SnapshotSegments = 1
	c.r.sync()
	snaps := c.r.periodicOf(core, c.r.dev.ID)
	if len(snaps) != 1 {
		t.Fatalf("snapshots %v", snaps)
	}
	if fr := c.r.validSnapshot(snaps[0]).hdr.Streams[c.w.dev.ID]; fr.Seq != 3 {
		t.Errorf("frontier %+v", fr)
	}
	c.a.sync()
	e := newNode(t, "e", c.mem)
	safety := c.a.request(e, acl.RoleBoard)
	if sc := c.a.mustStart(core); sc.Snapshot == nil || sc.Snapshot.Path != snaps[0] {
		t.Fatalf("checkpoint entry %+v", sc)
	}
	if _, err := c.a.eng.Approve(ctx, e.dev.ID, safety); err != nil {
		t.Fatal(err)
	}
	c.a.finish(e)
	c.write("c")
	if rep := e.sync(); len(rep.Incomplete) != 0 || len(rep.Starts) != 0 {
		t.Errorf("incomplete %v, starts %+v", rep.Incomplete, rep.Starts)
	}
	// The run below the base is known from the replay on joining.
	c.want(e, 5, "2-2 no_write,4-4 no_write", 1, 3, 5)
	syncAll(c.a, c.r, e)
	converged(t, nil, c.a, c.r, e)
	s := branchClub{t: t, mem: c.mem}
	s.remove(c.path(2))
	e.eng = New(e.conn, e.club, e.tr)
	if got := c.voidSnapshot(e, 1, nil, c.at(5)); got != snapOK {
		t.Errorf("snapshot over the run behind the proven base: issue %d, want used", got)
	}
	e.exec(`UPDATE sync_scopes SET accepted = 'accepted' WHERE scope = ?`, core)
	if got := c.voidSnapshot(e, 2, nil, c.at(5)); got != snapUnchecked {
		t.Errorf("snapshot over the run without its file: issue %d, want unchecked", got)
	}
}

// On joining, a covered segment that does not verify holds the scope, also
// behind a void one.
func TestVoidPinnedReplayInvalid(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("cvcc")
	c.r.sync()
	b := c.r.writeSnapshot(core, 1, nil)
	e := newNode(t, "e", c.mem)
	c.a.admitPinned(e, acl.RoleBoard, pinSnapshot(t, c.mem, b, nil))
	c.mem.Put(c.path(3), []byte("partial"))
	wantIncomplete(t, e, e.sync(), ScopeStart{Reason: StartReplayUnverified})
}

// A fork proven by the stream's own device is no reason to check its
// quarantine again after a restore or a change of branch.
func TestQuarantineOfProvenForkStays(t *testing.T) {
	t.Parallel()
	fork := func(n *node, device, column string) {
		n.exec(`INSERT INTO sync_streams (device_id, scope, seq, status, failures) VALUES (?, ?, 0, 'quarantined', 0)
			ON CONFLICT (device_id, scope) DO UPDATE SET status = 'quarantined'`, device, core)
		if column == "fork_seen_at" {
			n.exec(`INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash, fork_seen_at) VALUES (?, ?, 1, 'h', '2026-12-01')`, core, device)
		} else {
			n.exec(`INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash, base_fork_seq, base_fork_author) VALUES (?, ?, 1, 'h', 1, 'x')`, core, device)
		}
	}
	for _, column := range []string{"fork_seen_at", "base_fork_seq"} {
		t.Run(column+", restore", func(t *testing.T) {
			c := newVoidClub(t, acl.RoleBoard)
			fork(c.r, c.w.dev.ID, column)
			backup := filepath.Join(t.TempDir(), "backup.db")
			c.r.exec(`VACUUM INTO ?`, backup)
			if reason := c.r.restoreBackup(backup); reason != "" {
				t.Fatal(reason)
			}
			if st, _ := c.r.stream(c.w.dev.ID, core); st != StatusQuarantined {
				t.Errorf("stream %s", st)
			}
		})
		t.Run(column+", change of branch", func(t *testing.T) {
			s, _ := voidThenCounts(t)
			fork(s.d, s.c.dev.ID, column)
			s.d.refresh()
			if due, _ := s.d.recheck(); due == 0 {
				t.Fatal("d did not leave its branch")
			}
			if st, _ := s.d.stream(s.c.dev.ID, core); st != StatusQuarantined {
				t.Errorf("stream %s", st)
			}
		})
	}
}

// Without the replay that proves its state, an admin device writes no snapshot
// behind a void segment if it cannot vouch for that state itself: here only
// another device did when it joined. It writes one once the file is back.
func TestVoidPeriodicSnapshotUnproven(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("cvc")
	c.r.sync()
	c.r.exec(`UPDATE sync_scopes SET accepted = 'unproven'`)
	s := branchClub{t: t, mem: c.mem}
	putBack := s.remove(c.path(2))
	c.r.eng = New(c.r.conn, c.r.club, c.r.tr)
	c.r.eng.SnapshotSegments = 1
	if n := c.r.written(2); n != 0 {
		t.Errorf("%d snapshots without a proof", n)
	}
	putBack()
	if n := c.r.written(2); n != 1 {
		t.Errorf("%d snapshots with the file, want 1", n)
	}
}

// A quarantine from before the update is checked once more: a stream stopped
// at a void segment goes on, one that is still invalid stops at once.
func TestVoidQuarantineCheckedOnce(t *testing.T) {
	c := newVoidClub(t, acl.RoleBoard)
	c.write("cvc")
	bad := newNode(t, "x", c.mem)
	c.a.admit(bad, acl.RoleBoard)
	syncAll(bad)
	c.mem.Put(layout.SegmentPath(bad.dev.ID, core, 1), []byte("no segment"))
	c.r.refresh()
	for _, d := range []string{c.w.dev.ID, bad.dev.ID} {
		c.r.exec(`INSERT INTO sync_streams (device_id, scope, seq, status, failures) VALUES (?, ?, 0, ?, ?)`, d, core, StatusQuarantined, DefaultMaxAttempts)
	}
	c.r.sync()
	if st, _ := c.r.stream(c.w.dev.ID, core); st != StatusQuarantined {
		t.Fatalf("an ordinary sync lifted a quarantine: %s", st)
	}
	// As migration 46 does.
	c.r.exec(`UPDATE sync_streams SET status = 'waiting' WHERE status = 'quarantined'`)
	c.r.sync()
	c.want(c.r, 3, "2-2 no_write", 1, 3)
	if st, _ := c.r.stream(bad.dev.ID, core); st != StatusQuarantined {
		t.Errorf("the invalid stream is %s after one sync", st)
	}
}

// A restore checks a quarantine again and keeps the records of both
// databases; the stream goes on behind a run the backup did not know.
func TestVoidRestore(t *testing.T) {
	c := newVoidClub(t, acl.RoleBoard)
	c.write("cv")
	c.r.sync()
	backup := filepath.Join(t.TempDir(), "backup.db")
	c.r.exec(`VACUUM INTO ?`, backup)
	c.write("vcv")
	c.r.sync()
	c.want(c.r, 4, "2-3 no_write,5-5 no_write", 1, 4)
	if reason := c.r.restoreBackup(backup); reason != "" {
		t.Fatal(reason)
	}
	c.want(c.r, 1, "2-3 no_write,5-5 no_write", 1)
	s := branchClub{t: t, mem: c.mem}
	for _, seq := range []int{2, 3, 5} {
		s.remove(c.path(seq))
	}
	c.write("c")
	c.r.sync()
	c.want(c.r, 6, "2-3 no_write,5-5 no_write", 1, 4, 6)

	c.r.exec(`UPDATE sync_streams SET status = 'quarantined' WHERE device_id = ? AND scope = ?`, c.w.dev.ID, core)
	stopped := filepath.Join(t.TempDir(), "stopped.db")
	c.r.exec(`VACUUM INTO ?`, stopped)
	if reason := c.r.restoreBackup(stopped); reason != "" {
		t.Fatal(reason)
	}
	c.write("c")
	c.r.sync()
	c.want(c.r, 7, "2-3 no_write,5-5 no_write", 1, 4, 6, 7)
}

// A void segment is explained by the version of the lost branch it names; a
// device that does not know that version warns.
func TestVoidExplainedByLostBranch(t *testing.T) {
	t.Parallel()
	s, bad := promoted(t)
	syncAll(s.a, s.d)
	for _, n := range []*node{s.a, s.d} {
		if got := n.voids(s.c, core); got != "1-1 no_write" || n.warns(s.c) || n.has(bad) {
			t.Errorf("%s: %q, warns %v, member %v", n.name, got, n.warns(s.c), n.has(bad))
		}
	}
	s.a.exec(`DELETE FROM sync_acl_branches`)
	s.a.eng.keys = map[keyRef][]byte{}
	if err := s.a.eng.explainVoids(ctx, s.a.club.Chain()); err != nil || !s.a.warns(s.c) {
		t.Errorf("warns %v without the version, %v", s.a.warns(s.c), err)
	}
}

// Both branches raised the epoch with different keys: the segment does not
// open with the committed key and is void, explained by the lost branch.
func TestVoidOtherKeyOfLostBranch(t *testing.T) {
	s := newBranchClub(t, acl.RoleCoach)
	before := s.b.club.Head().ACL.Version
	if _, err := s.b.club.Revoke(ctx, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.b.sync()
	s.b.member(2, "Other", "Key")
	s.b.sync()
	s.choose(s.b.club.Chain()[before:], func() (*acl.Version, error) {
		// a does not see b's key files, else it would skip the epoch.
		files, err := s.mem.List(ctx, "keys/")
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if strings.Contains(f.Path, "/2/") {
				s.remove(f.Path)
			}
		}
		return s.a.club.Revoke(ctx, s.c.dev.ID, nil)
	})
	s.a.sync()
	if got := s.a.voids(s.b, core); got != "1-1 "+VoidKey || s.a.warns(s.b) {
		t.Errorf("%q, warns %v: %s", got, s.a.warns(s.b), s.a.rows(`SELECT device_id, scope, status, detail FROM sync_streams`))
	}
}

// voidThenCounts lets d record a segment of c as void on the lost branch that
// counts on the selected one: there a promoted c under the same number.
func voidThenCounts(t *testing.T) (s *branchClub, member string) {
	t.Helper()
	s = newBranchClub(t, acl.RoleCoach)
	v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.d)
	s.choose([]*acl.Version{v}, func() (*acl.Version, error) {
		won, err := s.a.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleBoard)
		if err != nil {
			return nil, err
		}
		s.c.sync()
		member = s.c.member(2, "Counts", "Later").ID
		s.c.sync()
		// d sees the segment, but not the version it needs.
		putSig, putBody := s.remove(layout.SigPath(won.Path())), s.remove(won.Path())
		s.d.sync()
		putSig()
		putBody()
		return won, nil
	})
	if got := s.d.voids(s.c, core); got != "1-1 no_write" || s.d.has(member) {
		t.Fatalf("on the lost branch: %q, member %v", got, s.d.has(member))
	}
	return s, member
}

// After a change of branch the recorded void segments are checked as well:
// one that counts now is applied.
func TestBranchLeftVoidCounts(t *testing.T) {
	t.Parallel()
	t.Run("file there", func(t *testing.T) {
		s, member := voidThenCounts(t)
		syncAll(s.d, s.a, s.b)
		if got := s.d.voids(s.c, core); got != "" || !s.d.has(member) {
			t.Errorf("%q, member %v", got, s.d.has(member))
		}
		s.d.wantSettled()
		converged(t, nil, s.a, s.b, s.d)
	})
	t.Run("file gone", func(t *testing.T) {
		s, member := voidThenCounts(t)
		putBack := s.remove(layout.SegmentPath(s.c.dev.ID, core, 1))
		for range 2 {
			if rep := s.d.sync(); !slices.Contains(rep.Incomplete, core) || len(rep.Rebuilt) != 0 {
				t.Fatalf("incomplete %v, rebuilt %v", rep.Incomplete, rep.Rebuilt)
			}
		}
		putBack()
		syncAll(s.d, s.a)
		if !s.d.has(member) {
			t.Error("the member is missing")
		}
		s.d.wantSettled()
	})
}

// A restore takes the position back and keeps the run of void segments ahead
// of it. If the selected branch lets a segment of that run count, it is
// applied and not passed over, whenever the restore happened.
func TestBranchLeftVoidAheadOfRestored(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"before the decision", "while the check is due"} {
		t.Run(when, func(t *testing.T) {
			s := newBranchClub(t, acl.RoleBoard)
			backup := filepath.Join(t.TempDir(), "backup.db")
			s.d.exec(`VACUUM INTO ?`, backup)
			first := s.c.member(2, "Counts", "Everywhere").ID
			s.c.sync()
			v := s.b.lowerRole(s.c, acl.RoleCoach)
			s.follow(s.b, s.d)
			var second string
			s.choose([]*acl.Version{v}, func() (*acl.Version, error) {
				won, err := s.unchanged()
				if err != nil {
					return nil, err
				}
				s.c.sync()
				second = s.c.member(3, "Counts", "Later").ID
				s.c.sync()
				putSig, putBody := s.remove(layout.SigPath(won.Path())), s.remove(won.Path())
				s.d.sync()
				putSig()
				putBody()
				return won, nil
			})
			if got := s.d.voids(s.c, core); got != "2-2 no_write" || !s.d.has(first) {
				t.Fatalf("on the lost branch: %q, first member %v", got, s.d.has(first))
			}
			if when == "while the check is due" {
				s.d.refresh()
			}
			if reason := s.d.restoreBackup(backup); reason != "" {
				t.Fatal(reason)
			}
			if got := s.d.voids(s.c, core); got != "2-2 no_write" {
				t.Fatalf("after the restore: %q", got)
			}
			syncAll(s.d, s.a, s.b)
			if got := s.d.voids(s.c, core); got != "" || !s.d.has(first) || !s.d.has(second) {
				t.Errorf("%q, members %v %v", got, s.d.has(first), s.d.has(second))
			}
			s.d.wantSettled()
			converged(t, nil, s.a, s.b, s.d)
		})
	}
	// The run follows the position 0, but the scope has no base to check.
	t.Run("backup without the scope", func(t *testing.T) {
		s, member := voidThenCounts(t)
		backup := filepath.Join(t.TempDir(), "backup.db")
		s.d.exec(`VACUUM INTO ?`, backup)
		conn, err := db.Open(ctx, backup)
		if err != nil {
			t.Fatal(err)
		}
		for _, table := range []string{"sync_scopes", "sync_streams", "sync_void_runs", "sync_history", "sync_field_clock", "members"} {
			if _, err := conn.Exec(`DELETE FROM ` + table); err != nil {
				t.Fatal(err)
			}
		}
		conn.Close()
		if reason := s.d.restoreBackup(backup); reason != "" {
			t.Fatal(reason)
		}
		syncAll(s.d, s.a, s.b)
		if got := s.d.voids(s.c, core); got != "" || !s.d.has(member) {
			t.Errorf("%q, member %v", got, s.d.has(member))
		}
		converged(t, nil, s.a, s.b, s.d)
	})
}

// While another scope keeps the check open, a scope found fine goes on: it
// does not pass over a run ahead of its position either.
func TestBranchLeftVoidAheadWhilePending(t *testing.T) {
	t.Parallel()
	s, _ := voidThenCounts(t)
	s.d.refresh()
	s.d.exec(`UPDATE sync_void_runs SET first_seq = 5, last_seq = 5, prev_hash = 'other'`)
	s.d.exec(`INSERT INTO sync_void_runs (device_id, scope, first_seq, last_seq, last_hash, causes) VALUES (?, ?, 1, 1, 'gone', '[{"reason":"no_write","acl":4,"epoch":1}]')`, s.c.dev.ID, db.ScopeFinance)
	if rep := s.d.sync(); !slices.Contains(rep.Incomplete, db.ScopeFinance) || slices.Contains(rep.Incomplete, core) {
		t.Fatalf("incomplete %v", rep.Incomplete)
	}
	if got := s.d.voids(s.c, core); got != "" {
		t.Errorf("%q", got)
	}
}

// Leaving a branch checks a quarantine once more: the segment that stopped
// the stream may count on the selected one.
func TestBranchLeftQuarantineCheckedAgain(t *testing.T) {
	t.Parallel()
	s, member := voidThenCounts(t)
	s.d.exec(`DELETE FROM sync_void_runs`)
	s.d.exec(`UPDATE sync_streams SET status = 'quarantined', failures = 3 WHERE device_id = ? AND scope = ?`, s.c.dev.ID, core)
	syncAll(s.d)
	if st, seq := s.d.stream(s.c.dev.ID, core); st != StatusOK || seq != 1 || !s.d.has(member) {
		t.Errorf("%s at %d, member %v", st, seq, s.d.has(member))
	}
}

// ownVoid is a club in which b wrote a segment on the lost branch that is
// void now, as the epoch was raised there.
func ownVoid(t *testing.T) (s *branchClub, member string) {
	t.Helper()
	s = newBranchClub(t, acl.RoleCoach)
	before := s.b.club.Head().ACL.Version
	s.b.member(5, "Before", "Decision")
	s.b.sync()
	if _, err := s.b.club.Revoke(ctx, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.b.sync()
	member = s.b.member(2, "Raised", "Epoch").ID
	s.b.sync()
	s.choose(s.b.club.Chain()[before:], s.unchanged)
	return s, member
}

// This device's own stream: the last segment written and the last one that
// counts are kept apart. The next segment follows the one written, a
// checkpoint names the one that counts, and the state, which holds the void
// changes, does not become a snapshot. That holds while the changes cannot be
// sent again: here one is damaged, and the key of its segment is gone.
func TestVoidOwnStream(t *testing.T) {
	t.Parallel()
	s, member := ownVoid(t)
	s.dropKey(s.b, 2)
	s.b.exec(`UPDATE sync_history SET op = json_set(op, '$.set.unknown', 1) WHERE seq = 2 AND device_id = ?`, s.b.dev.ID)
	s.b.eng.SnapshotSegments = 1
	s.b.sync()
	if got := s.b.voids(s.b, core); got != "2-2 wrong_epoch" {
		t.Fatalf("void segments %q", got)
	}
	if _, seq := s.b.stream(s.b.dev.ID, core); seq != 2 || !s.b.has(member) {
		t.Errorf("b's own stream at %d, member kept %v", seq, s.b.has(member))
	}
	if fr := s.b.mustStart(core).Frontiers[s.b.dev.ID]; fr.Seq != 1 {
		t.Errorf("floor %d, want 1", fr.Seq)
	}
	for i := range 2 {
		s.a.member(10+i, "Other", "Change")
		s.a.sync()
	}
	if n := s.b.written(3); n != 0 {
		t.Errorf("%d snapshots of a state with void changes", n)
	}
	later := s.b.member(3, "After", "Decision").ID
	s.b.sync()
	if got := s.b.voids(s.b, core); got != "2-2 wrong_epoch" {
		t.Errorf("void segments %q", got)
	}
	if fr := s.b.mustStart(core).Frontiers[s.b.dev.ID]; fr.Seq != 3 {
		t.Errorf("floor %d, want 3", fr.Seq)
	}
	for _, n := range []*node{s.a, s.d} {
		n.sync()
		if st, seq := n.stream(s.b.dev.ID, core); st != StatusOK || seq != 3 || !n.has(later) || n.has(member) {
			t.Errorf("%s: %s at %d, later member %v, void one %v", n.name, st, seq, n.has(later), n.has(member))
		}
	}
	converged(t, nil, s.a, s.d)
}

// A restore after the changes of a void segment were sent again: the next
// segment still follows the last one written, and nothing is sent a third time.
// A backup from before the void segment lacks its changes. They are in the
// segment, but if b has no key for it, the scope stays incomplete, while new
// changes are sent.
func TestVoidOwnStreamRestored(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"before the void segment", "before it, without the key", "before it was settled", "between settling and writing", "after it"} {
		t.Run(when, func(t *testing.T) {
			backup := filepath.Join(t.TempDir(), "backup.db")
			s := newBranchClub(t, acl.RoleCoach)
			before := s.b.club.Head().ACL.Version
			s.b.member(5, "Before", "Decision")
			s.b.sync()
			if when == "before the void segment" || when == "before it, without the key" {
				s.b.exec(`VACUUM INTO ?`, backup)
			}
			if _, err := s.b.club.Revoke(ctx, s.c.dev.ID, nil); err != nil {
				t.Fatal(err)
			}
			s.b.sync()
			raised := s.b.member(2, "Raised", "Epoch").ID
			s.b.sync()
			if when == "before it was settled" {
				s.b.exec(`VACUUM INTO ?`, backup)
			}
			s.choose(s.b.club.Chain()[before:], s.unchanged)
			if when == "between settling and writing" {
				s.b.refresh()
				s.b.exec(`CREATE TRIGGER aborted BEFORE INSERT ON sync_uploads BEGIN SELECT RAISE(ABORT, 'aborted'); END`)
				if _, err := s.b.eng.Sync(ctx); err == nil || !s.b.settled() || s.b.unsent() == 0 {
					t.Fatalf("sync: %v, settled %v, %d unsent", err, s.b.settled(), s.b.unsent())
				}
				s.b.exec(`DROP TRIGGER aborted`)
				s.b.exec(`VACUUM INTO ?`, backup)
			}
			s.b.sync()
			if when == "after it" {
				s.b.exec(`VACUUM INTO ?`, backup)
			}
			if reason := s.b.restoreBackup(backup); reason != "" {
				t.Fatal(reason)
			}
			if _, seq := s.b.stream(s.b.dev.ID, core); seq != 3 {
				t.Fatalf("own stream at %d after the restore", seq)
			}
			complete := when != "before it, without the key"
			if !complete {
				s.dropKey(s.b, 2)
			}
			later := s.b.member(3, "After", "Restore").ID
			rep := s.b.sync()
			if _, seq := s.b.stream(s.b.dev.ID, core); seq != 4 {
				t.Errorf("own stream at %d", seq)
			}
			if slices.Contains(rep.Incomplete, core) == complete || (len(s.b.missing()) == 0) != complete || s.b.has(raised) != complete {
				t.Errorf("incomplete %v, missing %v, member %v", rep.Incomplete, s.b.missing(), s.b.has(raised))
			}
			if complete {
				syncAll(s.a, s.b, s.d)
				converged(t, nil, s.a, s.b, s.d)
				if n := s.b.count(`SELECT COUNT(*) FROM sync_history WHERE pk LIKE ? AND tbl = 'members'`, "%"+raised+"%"); n != 1 {
					t.Errorf("the change is %d times in the history", n)
				}
			}
			if got := s.b.voids(s.b, core); got != "2-2 wrong_epoch" {
				t.Errorf("void segments %q", got)
			}
			s.a.sync()
			if st, seq := s.a.stream(s.b.dev.ID, core); st != StatusOK || seq != 4 || !s.a.has(later) {
				t.Errorf("a:%s at %d, member %v", st, seq, s.a.has(later))
			}
		})
	}
}
