package engine

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// A snapshot of a lost branch may lack the changes of a segment that was void
// there and counts on the selected branch (§8.3, ADR 0010 section 4).

// omitted lets d pass over segment 1 of c on the lost branch, apply its segment
// 2 and write two snapshots of that state, older by their HLC than any other. On
// the selected branch both segments count. It returns the snapshots' paths and
// the members of the two segments.
func omitted(t *testing.T) (s *branchClub, paths, members [2]string) {
	t.Helper()
	s = newBranchClub(t, acl.RoleBoard)
	// Raised without a new epoch, as older app versions did: a new one alone
	// would make the snapshots invalid.
	lost := []*acl.Version{s.b.lowerRole(s.c, acl.RoleCoach), s.b.oldRaise(s.c, acl.RoleBoard)}
	s.follow(s.b, s.d)
	s.choose(lost, func() (*acl.Version, error) {
		var won []*acl.Version
		for i, name := range []string{"First", "Second"} {
			v, err := s.unchanged()
			if err != nil {
				return nil, err
			}
			won = append(won, v)
			s.c.sync()
			members[i] = s.c.member(2+i, name, "Counts").ID
			s.c.sync()
		}
		// d sees the segments, but not the versions they were written under.
		var putBack []func()
		for _, v := range won {
			putBack = append(putBack, s.remove(layout.SigPath(v.Path())), s.remove(v.Path()))
		}
		s.d.sync()
		for _, put := range putBack {
			put()
		}
		return won[1], nil
	})
	if got := s.d.voids(s.c, core); got != "1-1 no_write" || s.d.has(members[0]) || !s.d.has(members[1]) {
		t.Fatalf("on the lost branch: %q, members %v %v", got, s.d.has(members[0]), s.d.has(members[1]))
	}
	for i, at := range []string{"000000000001-0000", "000000000002-0000"} {
		paths[i] = s.d.writeSnapshotHLC(core, at, nil, s.d.frontiers(core)).path
	}
	return s, paths, members
}

// Such a snapshot is no base: no device may lose the changes, whether it
// followed the lost branch or not.
func TestBranchLeftSnapshotOmitsSegment(t *testing.T) {
	t.Parallel()
	s, paths, members := omitted(t)
	syncAll(s.a, s.d, s.b)
	if got := s.d.coreBase(); slices.Contains(paths[:], got) {
		t.Error("rebuilt from a snapshot of the lost branch")
	}
	good := s.a.writeSnapshot(core, 0, nil).path
	for _, n := range []*node{s.a, s.b, s.d} {
		if !n.has(members[0]) || !n.has(members[1]) {
			t.Errorf("%s: members %v %v", n.name, n.has(members[0]), n.has(members[1]))
		}
		if got := n.issueOf(paths[0]); got != snapInvalid {
			t.Errorf("%s: issue %d, want invalid", n.name, got)
		}
		if got := n.issueOf(good); got != snapOK {
			t.Errorf("%s: issue %d of a snapshot that lacks nothing, want none", n.name, got)
		}
	}
	if got := s.d.voids(s.c, core); got != "" {
		t.Errorf("void segments %q", got)
	}
	s.d.wantSettled()
	converged(t, nil, s.a, s.b, s.d)
}

// If nothing proves the snapshots wrong, the device waits and keeps its record
// of the void segment, instead of using one. They do not confirm each other.
func TestBranchLeftSnapshotOmitsSegmentNoReplay(t *testing.T) {
	t.Parallel()
	s, paths, members := omitted(t)
	putBack := s.remove(s.a.snapshotsBy(core, s.a.dev.ID)[0])
	for range 2 {
		if rep := s.d.sync(); !slices.Contains(rep.Incomplete, core) || len(rep.Rebuilt) != 0 {
			t.Fatalf("incomplete %v, rebuilt %v", rep.Incomplete, rep.Rebuilt)
		}
		if got := s.d.voids(s.c, core); got != "1-1 no_write" || !s.d.has(members[1]) {
			t.Fatalf("void segments %q, second member %v", got, s.d.has(members[1]))
		}
	}
	for _, p := range paths {
		if got := s.d.issueOf(p); got != snapUnchecked {
			t.Errorf("issue %d, want not checkable", got)
		}
	}
	putBack()
	syncAll(s.d, s.a)
	if !s.d.has(members[0]) || !s.d.has(members[1]) {
		t.Errorf("members %v %v", s.d.has(members[0]), s.d.has(members[1]))
	}
	s.d.wantSettled()
	converged(t, nil, s.a, s.d)
}

// Nor does one confirm the other as the snapshot the device itself started
// from, unless a replay had proven that one.
func TestBranchLeftSnapshotOmitsSegmentOwnBase(t *testing.T) {
	t.Parallel()
	for accepted, want := range map[string]snapIssue{baseAccepted: snapUnchecked, baseProven: snapOK} {
		t.Run(accepted, func(t *testing.T) {
			s, paths, _ := omitted(t)
			s.a.sync()
			s.remove(s.a.snapshotsBy(core, s.a.dev.ID)[0])
			raw, err := s.mem.Get(ctx, paths[0])
			if err != nil {
				t.Fatal(err)
			}
			s.a.exec(`UPDATE sync_scopes SET snapshot = ?, hash = ?, accepted = ?, assumed = '{}' WHERE scope = ?`, paths[0], wire.Hash(raw), accepted, core)
			if got := s.a.issueOf(paths[1]); got != want {
				t.Errorf("issue %d, want %d", got, want)
			}
		})
	}
}

// A device that verified a stream knows that its segments count, but not that a
// snapshot has their changes: without a file it cannot tell.
func TestBranchLeftSnapshotOmitsSegmentFileGone(t *testing.T) {
	t.Parallel()
	s, paths, _ := omitted(t)
	s.a.sync()
	putBack := s.remove(layout.SegmentPath(s.c.dev.ID, core, 1))
	if got := s.a.issueOf(paths[0]); got != snapUnchecked {
		t.Errorf("without the file: issue %d, want not checkable", got)
	}
	putBack()
	if got := s.a.issueOf(paths[0]); got != snapInvalid {
		t.Errorf("with the file: issue %d, want invalid", got)
	}
}

// A device that joined with such a snapshot, for which only the approving
// device vouched, writes none of its own: neither while a replay is impossible,
// nor when it shows that the changes are missing.
func TestJoinedWithOmittingSnapshotWritesNone(t *testing.T) {
	t.Parallel()
	t.Run("no replay", func(t *testing.T) { joinedWritesNone(t, false) })
	t.Run("replay differs", func(t *testing.T) { joinedWritesNone(t, true) })
}

func joinedWritesNone(t *testing.T, replay bool) {
	t.Helper()
	s, paths, members := omitted(t)
	s.a.sync()
	streams := s.a.frontiers(core)
	putBack := s.remove(s.a.snapshotsBy(core, s.a.dev.ID)[0])
	e := newNode(t, "e", s.mem)
	s.a.admitPinned(e, acl.RoleBoard, pinSnapshot(t, s.mem, &base{path: paths[0], hdr: &segment.SnapshotHeader{Streams: streams}}, nil))
	e.neverFills() // the member would be back otherwise
	e.believesComplete(paths[0])
	e.sync()
	var accepted string
	if err := e.conn.QueryRow(`SELECT accepted FROM sync_scopes WHERE scope = ?`, core).Scan(&accepted); err != nil {
		t.Fatal(err)
	}
	if accepted != baseUnproven || e.coreBase() != paths[0] || e.has(members[0]) || !e.has(members[1]) {
		t.Fatalf("base %s (%s), members %v %v", e.coreBase(), accepted, e.has(members[0]), e.has(members[1]))
	}
	s.a.member(9, "After", "Joining")
	s.a.sync()
	// The ones a wrote meanwhile lack nothing: with them none would be due.
	for _, p := range s.a.snapshotsBy(core, s.a.dev.ID) {
		s.remove(p)
	}
	if replay {
		putBack()
	}
	e.eng.SnapshotSegments = 1
	if n := e.written(2); n != 0 {
		t.Errorf("%d snapshots written", n)
	}
	e.eng.keys = map[keyRef][]byte{}
	if due, err := e.eng.snapshotDue(ctx, e.club.Chain(), core); err != nil || !due {
		t.Errorf("due %v, %v: nothing was tested", due, err)
	}
	if e.has(members[0]) || e.count(`SELECT COUNT(*) FROM members WHERE number = 9`) != 1 {
		t.Error("the state is not the one to be tested")
	}
}

// An own snapshot vouches only for what the device passed over itself: if its
// state rests on a base that may lack changes, it needs a replay like any
// other, and as the device's own base it is no S0.
func TestOwnSnapshotOmittingBase(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		seq   int // of c's stream, up to which the state rests on its base
		issue snapIssue
	}{
		{"segment in the base", 2, snapUnchecked},
		{"segment after the base", 0, snapOK},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, paths, _ := omitted(t)
			s.a.member(9, "After", "Fork")
			s.a.sync()
			own := (&voidClub{t: t, mem: s.mem}).ownSnapshot(s.a)
			s.remove(s.a.snapshotsBy(core, s.a.dev.ID)[0])
			raw, err := s.mem.Get(ctx, own)
			if err != nil {
				t.Fatal(err)
			}
			rests := fmt.Sprintf(`{%q:%d}`, s.c.dev.ID, c.seq)
			s.a.exec(`UPDATE sync_scopes SET snapshot = ?, accepted = 'accepted', assumed = ? WHERE scope = ?`, paths[0], rests, core)
			s.a.exec(`UPDATE sync_own_snapshots SET assumed = ? WHERE path = ?`, rests, own)
			if got := s.a.issueOf(own); got != c.issue {
				t.Errorf("own snapshot: issue %d, want %d", got, c.issue)
			}
			other, _ := s.a.sealSnapshot(core, hlcAt(time.Now(), 5), nil, s.a.frontiers(core))
			for _, accepted := range []string{baseOwn, baseProven} {
				s.a.exec(`UPDATE sync_scopes SET snapshot = ?, hash = ?, accepted = ?, assumed = ? WHERE scope = ?`, own, wire.Hash(raw), accepted, rests, core)
				if got := s.a.issueOf(other); got != c.issue {
					t.Errorf("replay from the %s base: issue %d, want %d", accepted, got, c.issue)
				}
			}
		})
	}
}

// A segment that counts on both branches, but with another clock epoch, makes a
// snapshot over it need the replay too.
func TestBranchLeftSnapshotOtherClockEpoch(t *testing.T) {
	t.Parallel()
	s, _, _ := epochClub(t)
	syncAll(s.a, s.d)
	path, _ := s.a.sealSnapshot(core, hlcAt(time.Now(), 5), nil, s.a.frontiers(core))
	if got := s.d.issueOf(path); got != snapOK {
		t.Errorf("issue %d, want none", got)
	}
	s.remove(s.a.snapshotsBy(core, s.a.dev.ID)[0])
	if got := s.d.issueOf(path); got != snapUnchecked {
		t.Errorf("without a replay: issue %d, want not checkable", got)
	}
}

// What a checked segment names includes whether it holds a purge.
func TestCheckSegmentNamesPurge(t *testing.T) {
	openPurgeGate(t)
	c := newVoidClub(t, acl.RoleBoard)
	c.write("c")
	raw := c.w.craft(craft{scope: core, seq: 2, prev: &c.hashes[0],
		ops: []op.Op{purgeOp("members", map[string]any{"id": "m1"}, "0000019a1b2c-0002")}})
	c.mem.Put(c.path(2), raw)
	c.hashes = append(c.hashes, wire.Hash(raw))
	c.a.sync()
	c.a.eng.keys = map[keyRef][]byte{}
	head := c.a.club.Head().ACL.Version
	for i, hash := range c.hashes {
		got, ok, err := c.a.eng.checkSegment(ctx, c.a.club.Chain(), segmentRef{c.w.dev.ID, core, uint64(i + 1), hash})
		if want := (namedVersion{head, i == 1}); err != nil || !ok || !got.valid || got.named != want {
			t.Errorf("segment %d: %+v, %v, %v, want %+v", i+1, got, ok, err, want)
		}
	}
}

// Only a snapshot opened with the keys of the lost branch can stem from it, and
// only what decides about a segment there matters.
func TestMayOmitRules(t *testing.T) {
	version := func(change func(*acl.ACL)) *acl.ACL {
		a := &acl.ACL{
			Roles: map[string]acl.Role{
				"rw":    {core: acl.ReadWrite, db.ScopeAdmin: acl.ReadWrite},
				"plain": {core: acl.ReadWrite},
				"ro":    {core: acl.Read},
			},
			Devices:     []acl.Device{{DeviceID: "d", Role: "rw", Status: acl.StatusActive}},
			Epochs:      map[db.Scope]uint64{core: 1},
			ClockEpochs: map[db.Scope]uint64{core: 1},
			KeyChecks:   map[db.Scope][]string{core: {"k1"}},
		}
		if change != nil {
			change(a)
		}
		return a
	}
	selected := version(nil)
	head := version(func(a *acl.ACL) { a.Epochs[core], a.KeyChecks[core] = 2, []string{"k1", "k2"} })
	for name, c := range map[string]struct {
		change       func(*acl.ACL)
		epoch        uint64 // of the snapshot
		stems        bool
		ops, purging bool // counts only on the selected chain
	}{
		"same rights":        {nil, 1, true, false, false},
		"later epoch":        {nil, 2, true, false, false},
		"read only":          {func(a *acl.ACL) { a.Devices[0].Role = "ro" }, 1, true, true, true},
		"revoked":            {func(a *acl.ACL) { a.Devices[0].Status = acl.StatusRevoked }, 1, true, true, true},
		"no admin":           {func(a *acl.ACL) { a.Devices[0].Role = "plain" }, 1, true, false, true},
		"other clock epoch":  {func(a *acl.ACL) { a.ClockEpochs[core] = 2 }, 1, true, true, true},
		"new epoch there":    {func(a *acl.ACL) { a.Epochs[core], a.KeyChecks[core] = 2, []string{"k1", "k2"} }, 1, false, true, true},
		"other key":          {func(a *acl.ACL) { a.Epochs[core], a.KeyChecks[core] = 2, []string{"k1", "x"} }, 2, false, true, true},
		"same key, same one": {func(a *acl.ACL) { a.Epochs[core], a.KeyChecks[core] = 2, []string{"k1", "k2"} }, 2, true, true, true},
	} {
		lost := version(c.change)
		if got := mayStemFrom(lost, head, &segment.SnapshotHeader{Scope: core, Epoch: c.epoch}); got != c.stems {
			t.Errorf("%s: may stem %v, want %v", name, got, c.stems)
		}
		for purge, want := range map[bool]bool{false: c.ops, true: c.purging} {
			if got := countsOnlyIn(selected, lost, "d", core, purge); got != want {
				t.Errorf("%s, purge %v: counts only here %v, want %v", name, purge, got, want)
			}
		}
	}
	// The other way round, a segment of the lost branch does not count (mayHoldVoid).
	readOnly := version(func(a *acl.ACL) { a.Devices[0].Role = "ro" })
	if !countsOnlyIn(selected, readOnly, "d", core, false) || countsOnlyIn(readOnly, selected, "d", core, false) {
		t.Error("a right only the lost branch gives makes no segment void")
	}
	// What does not count on the selected chain either is void, not omitted.
	if countsOnlyIn(version(func(a *acl.ACL) { a.Devices[0].Role = "ro" }), selected, "d", core, false) {
		t.Error("a void segment counts as omitted")
	}
}
