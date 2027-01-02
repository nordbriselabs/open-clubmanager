package engine

import (
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// frontiers returns the newest segment of every stream of scope s in the
// folder, with its complete-file hash.
func (n *node) frontiers(s db.Scope) map[string]segment.Frontier {
	n.t.Helper()
	files, err := n.eng.listSegments(ctx)
	if err != nil {
		n.t.Fatal(err)
	}
	out := map[string]segment.Frontier{}
	for d, byScope := range files {
		var newest uint64
		for seq := range byScope[s] {
			newest = max(newest, seq)
		}
		if newest == 0 {
			continue
		}
		raw, err := n.tr.Get(ctx, byScope[s][newest])
		if err != nil {
			n.t.Fatal(err)
		}
		out[d] = segment.Frontier{Seq: newest, Hash: ptrTo(wire.Hash(raw))}
	}
	return out
}

// writeSnapshot writes a snapshot of scope s from n's current state to the
// folder, with the frontiers of the segments in the folder; mutate may
// change the state first (a forged snapshot). It returns the verified base.
func (n *node) writeSnapshot(s db.Scope, counter int, mutate func(*replica.Snapshot)) *base {
	n.t.Helper()
	return n.writeSnapshotAt(s, counter, mutate, n.frontiers(s))
}

// writeSnapshotAt is writeSnapshot with the frontiers streams in its header.
func (n *node) writeSnapshotAt(s db.Scope, counter int, mutate func(*replica.Snapshot), streams map[string]segment.Frontier) *base {
	n.t.Helper()
	return n.writeSnapshotHLC(s, hlcAt(time.Now(), counter), mutate, streams)
}

// writeSnapshotHLC is writeSnapshotAt with the HLC hlc.
func (n *node) writeSnapshotHLC(s db.Scope, hlc string, mutate func(*replica.Snapshot), streams map[string]segment.Frontier) *base {
	n.t.Helper()
	path, data := n.sealSnapshot(s, hlc, mutate, streams)
	en, ok := layout.Parse(path)
	if !ok {
		n.t.Fatalf("unparsable snapshot path %s", path)
	}
	n.eng.keys = map[keyRef][]byte{}
	b, err := n.eng.verifySnapshot(ctx, n.club.Chain(), en, data)
	if err != nil || b == nil {
		n.t.Fatalf("snapshot %s not valid: %v", path, err)
	}
	b.path = path
	return b
}

// sealSnapshot writes n's state of scope s as a snapshot signed by n, with
// the HLC hlc and the frontiers streams, without checking it, and returns
// its path and bytes.
func (n *node) sealSnapshot(s db.Scope, hlc string, mutate func(*replica.Snapshot), streams map[string]segment.Frontier) (string, []byte) {
	n.t.Helper()
	return n.sealSnapshotFor(s, n.club.Head().ACL.Version, hlc, mutate, streams)
}

// sealSnapshotFor is sealSnapshot naming the ACL version aclVersion.
func (n *node) sealSnapshotFor(s db.Scope, aclVersion uint64, hlc string, mutate func(*replica.Snapshot), streams map[string]segment.Frontier) (string, []byte) {
	n.t.Helper()
	return n.sealSnapshotEpoch(s, n.club.Head().Epochs[s], aclVersion, hlc, mutate, streams)
}

// sealSnapshotEpoch is sealSnapshotFor naming the epoch epoch, with its key.
func (n *node) sealSnapshotEpoch(s db.Scope, epoch, aclVersion uint64, hlc string, mutate func(*replica.Snapshot), streams map[string]segment.Frontier) (string, []byte) {
	n.t.Helper()
	return n.sealSnapshotAs(s, segment.SchemaVersion, epoch, aclVersion, hlc, mutate, streams)
}

// sealSnapshotAs is sealSnapshotEpoch naming the schema version schema.
func (n *node) sealSnapshotAs(s db.Scope, schema int, epoch, aclVersion uint64, hlc string, mutate func(*replica.Snapshot), streams map[string]segment.Frontier) (string, []byte) {
	n.t.Helper()
	tx, err := n.conn.BeginTx(ctx, nil)
	if err != nil {
		n.t.Fatal(err)
	}
	state, err := replica.ReadState(ctx, tx, s)
	tx.Rollback()
	if err != nil {
		n.t.Fatal(err)
	}
	if mutate != nil {
		mutate(state)
	}
	plain, err := state.Encode()
	if err != nil {
		n.t.Fatal(err)
	}
	key, err := n.club.ScopeKey(ctx, s, epoch)
	if err != nil {
		n.t.Fatal(err)
	}
	nonce, _ := segment.NewNonce()
	hdr := segment.SnapshotHeader{
		Type: segment.SnapshotType, ClubID: n.club.Genesis().ClubID, DeviceID: n.dev.ID, Scope: s,
		Streams: streams, Epoch: epoch, ACLVersion: aclVersion, Schema: schema,
		Nonce: nonce, HLC: hlc,
	}
	data, err := segment.Seal(hdr, nonce, plain, key, n.dev.Sign)
	if err != nil {
		n.t.Fatal(err)
	}
	path := layout.SnapshotPath(s, epoch, hdr.HLC, n.dev.ID)
	if err := n.tr.Create(ctx, path, data); err != nil {
		n.t.Fatal(err)
	}
	return path, data
}

// initialSnapshot returns the path of the initial snapshot of scope s.
func (n *node) initialSnapshot(s db.Scope) string {
	n.t.Helper()
	files, err := n.eng.snapshotFiles(ctx, s)
	if err != nil || len(files) == 0 {
		n.t.Fatalf("snapshots of %s: %v, %v", s, files, err)
	}
	return files[0].path
}

// dumpAll returns every row of every table of n's database.
func (n *node) dumpAll() string {
	n.t.Helper()
	rows, err := n.conn.Query(`SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`)
	if err != nil {
		n.t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			n.t.Fatal(err)
		}
		tables = append(tables, name)
	}
	rows.Close()
	var b strings.Builder
	for _, t := range tables {
		b.WriteString("== " + t + "\n")
		b.WriteString(n.rows(`SELECT * FROM "` + t + `"`))
	}
	return b.String()
}

// replayClub creates a club on a node and writes three segments of
// members.core, one member each.
func replayClub(t *testing.T) *node {
	t.Helper()
	_, n := copiedClub(t, "replayClub", func() (*transport.Memory, []*node) {
		mem := transport.NewMemory()
		a := newNode(t, "a", mem)
		a.create()
		for i, name := range []string{"Erika", "Max", "Moritz"} {
			a.member(i+1, name, "Muster")
			a.sync()
		}
		if got := a.frontiers(db.ScopeMembersCore)[a.dev.ID].Seq; got != 3 {
			t.Fatalf("members.core stream at %d, want 3", got)
		}
		return mem, []*node{a}
	})
	return n[0]
}

func (n *node) compareReplay(c *base) ReplayResult {
	n.t.Helper()
	n.eng.keys = map[keyRef][]byte{}
	res, err := n.eng.compareReplay(ctx, n.club.Chain(), db.ScopeMembersCore, c)
	if err != nil {
		n.t.Fatal(err)
	}
	return res
}

// An honest snapshot equals the replay of the initial snapshot and the
// segments after it, and the check leaves the device's database unchanged.
func TestReplayHonestSnapshot(t *testing.T) {
	a := replayClub(t)
	c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
	before := a.dumpAll()
	res := a.compareReplay(c)
	if res.Verdict != ReplayEqual || res.Base != a.initialSnapshot(db.ScopeMembersCore) || res.Diff != nil {
		t.Fatalf("result %+v", res)
	}
	if after := a.dumpAll(); after != before {
		t.Fatalf("database changed by the replay check:\n--- before\n%s\n--- after\n%s", before, after)
	}
}

// A snapshot that asserts another value than its history is reported with
// table, primary key and column.
func TestReplayForgedSnapshot(t *testing.T) {
	a := replayClub(t)
	var pk string
	c := a.writeSnapshot(db.ScopeMembersCore, 1, func(s *replica.Snapshot) {
		for i := range s.Rows {
			r := &s.Rows[i]
			if r.T == "members" && r.Cells["first_name"].V == "Max" {
				cell := r.Cells["first_name"]
				cell.V = "Mallory"
				r.Cells["first_name"] = cell
				pk = op.EncodePK(r.PK)
			}
		}
	})
	before := a.dumpAll()
	res := a.compareReplay(c)
	want := replica.Difference{Table: "members", PK: pk, Column: "first_name"}
	if res.Verdict != ReplayDifferent || res.Diff == nil || *res.Diff != want {
		t.Fatalf("result %+v, want difference %v", res, want)
	}
	if after := a.dumpAll(); after != before {
		t.Fatal("database changed by the replay check")
	}
}

// S0 is the oldest usable snapshot that C covers; a snapshot whose
// continuation has a gap is skipped, and so is one that C does not cover.
func TestReplayBaseSelection(t *testing.T) {
	t.Parallel()
	a := replayClub(t)
	s1 := a.writeSnapshot(db.ScopeMembersCore, 1, nil) // frontier 3
	a.member(4, "Lempel", "Muster")
	a.sync()
	c := a.writeSnapshot(db.ScopeMembersCore, 2, nil) // frontier 4
	a.member(5, "Bolte", "Muster")
	a.sync()
	a.writeSnapshot(db.ScopeMembersCore, 3, nil) // frontier 5, not covered by c

	if res := a.compareReplay(c); res.Verdict != ReplayEqual || res.Base != a.initialSnapshot(db.ScopeMembersCore) {
		t.Fatalf("with every segment: %+v", res)
	}
	// Without segment 2 the initial snapshot is no longer usable.
	if err := a.tr.Delete(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 2)); err != nil {
		t.Fatal(err)
	}
	if res := a.compareReplay(c); res.Verdict != ReplayEqual || res.Base != s1.path {
		t.Fatalf("after a gap: %+v, want base %s", res, s1.path)
	}
}

// Without a snapshot to replay from, the check is not applicable; it never
// reports equality.
func TestReplayWithoutBase(t *testing.T) {
	t.Run("only C", func(t *testing.T) {
		a := replayClub(t)
		c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
		if err := a.tr.Delete(ctx, a.initialSnapshot(db.ScopeMembersCore)); err != nil {
			t.Fatal(err)
		}
		if res := a.compareReplay(c); res.Verdict != ReplayNotApplicable || res.Base != "" {
			t.Fatalf("result %+v", res)
		}
	})
	t.Run("gap after the only older snapshot", func(t *testing.T) {
		a := replayClub(t)
		c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
		if err := a.tr.Delete(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 1)); err != nil {
			t.Fatal(err)
		}
		if res := a.compareReplay(c); res.Verdict != ReplayNotApplicable {
			t.Fatalf("result %+v", res)
		}
	})
}

// A covered segment that is not in the folder is reported as missing.
func TestReplaySegmentMissing(t *testing.T) {
	a := replayClub(t)
	c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
	if err := a.tr.Delete(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 3)); err != nil {
		t.Fatal(err)
	}
	res := a.compareReplay(c)
	if res.Verdict != ReplaySegmentMissing || res.Device != a.dev.ID || res.Seq != 3 || res.Diff != nil {
		t.Fatalf("result %+v", res)
	}
}

// A covered segment that fails verification stops the check.
func TestReplaySegmentInvalid(t *testing.T) {
	a := replayClub(t)
	c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
	// Segment 2 replaced by a validly signed one that does not chain to
	// segment 1.
	path := layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 2)
	if err := a.tr.Delete(ctx, path); err != nil {
		t.Fatal(err)
	}
	forged := a.craft(craft{scope: db.ScopeMembersCore, seq: 2, prev: ptrTo("0000"),
		ops: []op.Op{memberOp("0190d000-0000-7000-8000-000000000099", hlcAt(time.Now(), 9), 99)}})
	if err := a.tr.Create(ctx, path, forged); err != nil {
		t.Fatal(err)
	}
	res := a.compareReplay(c)
	if res.Verdict != ReplaySegmentInvalid || res.Device != a.dev.ID || res.Seq != 2 {
		t.Fatalf("result %+v", res)
	}
}

// S0 and C at the same position of a stream must name the same segment
// there, even though no segment lies between them. While that segment is in
// the folder, verifySnapshot already rejects a C with another hash; once it
// is gone, only the comparison with S0 catches it.
func TestReplaySameSeqOtherHash(t *testing.T) {
	a := replayClub(t)
	s1 := a.writeSnapshot(db.ScopeMembersCore, 1, nil) // frontier 3
	// Without the initial snapshot, s1 is the only possible S0.
	if err := a.tr.Delete(ctx, a.initialSnapshot(db.ScopeMembersCore)); err != nil {
		t.Fatal(err)
	}
	streams := a.frontiers(db.ScopeMembersCore)
	if err := a.tr.Delete(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 3)); err != nil {
		t.Fatal(err)
	}
	honest := a.writeSnapshotAt(db.ScopeMembersCore, 2, nil, streams)
	if res := a.compareReplay(honest); res.Verdict != ReplayEqual || res.Base != s1.path {
		t.Fatalf("honest snapshot at the same frontier: %+v", res)
	}
	forged := maps.Clone(streams)
	forged[a.dev.ID] = segment.Frontier{Seq: 3, Hash: ptrTo(wire.Hash([]byte("another segment 3")))}
	c := a.writeSnapshotAt(db.ScopeMembersCore, 3, nil, forged)
	res := a.compareReplay(c)
	if res.Verdict != ReplaySegmentInvalid || res.Base != s1.path || res.Device != a.dev.ID || res.Seq != 3 {
		t.Fatalf("result %+v", res)
	}
}

// A result that was never filled in does not report equality.
func TestReplayVerdictZeroValue(t *testing.T) {
	var r ReplayResult
	if r.Verdict == ReplayEqual {
		t.Fatal("zero ReplayResult reports equality")
	}
}
