package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file cover invalid segments a device finds only by reading
// a file below its own base (§15.1, ADR 0010 section 4): the base is no S0 any
// more, also once the file is gone and nothing is left in memory.

// lateInvalid is a club in which e, a board device, started from the snapshot
// from, which covers w's segment 2 while that file was missing. The segment is
// invalid, so only a manipulated admin device could write such a snapshot. The
// file is there now, but e has not read it yet. The initial snapshot is gone,
// and w wrote segments 4 (void) and 5, which e has read. x is another board
// device.
func lateInvalid(t *testing.T) (c *voidClub, e, x *node, from string) {
	t.Helper()
	return lateBelow(t, "xc")
}

// lateBelow is lateInvalid with the segments below, from seq 2 on, in the place
// of segments 2 and 3. The numbers of the void segment and the one after it move
// accordingly.
func lateBelow(t *testing.T, below string) (c *voidClub, e, x *node, from string) {
	t.Helper()
	c = newVoidClub(t, acl.RoleBoard)
	x = newNode(t, "x", c.mem)
	c.a.admit(x, acl.RoleBoard)
	c.write("c")
	syncAll(c.a, c.r, x)
	c.write(below)
	fr := c.at(len(c.hashes))
	c.remove(c.a.initialSnapshot(core))
	from, _ = c.r.sealSnapshot(core, "0000019a1b2c-0100", nil, fr)
	putBack := c.remove(c.path(2))
	e = newNode(t, "e", c.mem)
	c.a.admitPinned(e, acl.RoleBoard, pinSnapshot(t, c.mem, &base{path: from, hdr: &segment.SnapshotHeader{Streams: fr}}, nil))
	e.neverFills() // it would read the files below its base
	e.believesComplete(from)
	e.sync()
	e.exec(`DELETE FROM sync_snapshot_verdicts`) // a rebuild checks the base like any other
	c.write("vc")
	e.sync()
	n := len(c.hashes)
	c.want(e, n, fmt.Sprintf("%d-%d no_write", n-1, n-1), 1, n)
	if got := e.rows(`SELECT snapshot, accepted FROM sync_scopes WHERE scope = ?`, core); got != "snapshot="+from+" accepted=accepted \n" {
		t.Fatalf("e started from %s", got)
	}
	putBack()
	return c, e, x, from
}

// sealOver writes a snapshot over all segments of w, also the void one e has
// passed over, with the state e has. Only a replay from e's own base can prove
// it. It is not recorded as written by e, so it is like one of another device
// that started from the same base.
func (c *voidClub) sealOver(e *node) (path string, raw []byte) {
	c.t.Helper()
	return e.sealSnapshot(core, "0000019a1b2d-0001", nil, c.at(len(c.hashes)))
}

func (n *node) issueOfRaw(path string, raw []byte) (snapIssue, error) {
	n.t.Helper()
	en, _ := layout.Parse(path)
	n.eng.keys = map[keyRef][]byte{}
	defer func() { n.eng.keys = nil }()
	_, issue, err := n.eng.checkSnapshot(ctx, n.club.Chain(), en, raw)
	return issue, err
}

// proveOver returns what e makes of a new snapshot of sealOver.
func (c *voidClub) proveOver(e *node) snapIssue {
	c.t.Helper()
	path, raw := c.sealOver(e)
	defer c.remove(path)
	issue, err := e.issueOfRaw(path, raw)
	if err != nil {
		c.t.Fatal(err)
	}
	return issue
}

// baseInvalids lists the seqs of w's segments recorded as invalid below the
// present base of e.
func (c *voidClub) baseInvalids(e *node) string {
	c.t.Helper()
	return e.rows(`SELECT i.seq FROM sync_base_invalid i JOIN sync_scopes s ON s.scope = i.scope AND s.hash = i.base_hash
		WHERE i.scope = ? AND i.device_id = ? ORDER BY i.seq`, core, c.w.dev.ID)
}

// The base stays no S0 after the file is deleted, with a new engine and under a
// new ACL version.
func TestBaseInvalidRemembered(t *testing.T) {
	t.Parallel()
	for _, accepted := range []string{baseAccepted, baseProven, baseOwn} {
		t.Run(accepted, func(t *testing.T) {
			t.Parallel()
			c, e, _, _ := lateInvalid(t)
			putBack := c.remove(c.path(2))
			if got := c.proveOver(e); got != snapOK {
				t.Fatalf("nothing found yet: issue %d, want used", got)
			}
			putBack()
			e.exec(`UPDATE sync_scopes SET accepted = ?`, accepted)
			if got := c.proveOver(e); got != snapUnchecked {
				t.Fatalf("with the file: issue %d, want unchecked", got)
			}
			c.remove(c.path(2))
			if got := c.proveOver(e); got != snapUnchecked {
				t.Errorf("file deleted: issue %d, want unchecked", got)
			}
			e.restart()
			if got := c.proveOver(e); got != snapUnchecked {
				t.Errorf("new engine: issue %d, want unchecked", got)
			}
			if _, err := c.a.club.ChangeRole(ctx, c.w.dev.ID, acl.RoleBoard); err != nil {
				t.Fatal(err)
			}
			e.refresh()
			if got := c.proveOver(e); got != snapUnchecked {
				t.Errorf("new ACL version: issue %d, want unchecked", got)
			}
			if got := c.baseInvalids(e); got != "seq=2 \n" {
				t.Errorf("recorded %q", got)
			}
			// It is no void segment, and the stream goes on.
			c.write("c")
			if rep := e.sync(); len(rep.Incomplete) != 0 {
				t.Errorf("incomplete %v", rep.Incomplete)
			}
			c.want(e, 6, "4-4 no_write", 1, 5, 6)
		})
	}
}

// A proof made from the base before the find does not come back once the folder
// looks as it did then.
func TestBaseInvalidDropsProof(t *testing.T) {
	t.Parallel()
	c, e, _, _ := lateInvalid(t)
	putBack := c.remove(c.path(2))
	path, raw := c.sealOver(e)
	c.remove(path) // the name is used again below
	if got, err := e.issueOfRaw(path, raw); err != nil || got != snapOK {
		t.Fatalf("issue %d, %v, want used", got, err)
	}
	putBack()
	if got := c.proveOver(e); got != snapUnchecked {
		t.Fatalf("issue %d, want unchecked", got)
	}
	c.remove(c.path(2))
	if got, err := e.issueOfRaw(path, raw); err != nil || got != snapUnchecked {
		t.Errorf("the same snapshot again: issue %d, %v, want unchecked", got, err)
	}
}

// The segment is remembered as well if only the replay from another snapshot met
// it, so that the base itself was not needed.
func TestBaseInvalidFoundByReplay(t *testing.T) {
	t.Parallel()
	c, e, _, _ := lateInvalid(t)
	old, _ := c.a.sealSnapshot(core, "0000019a1b2c-0001", nil, c.at(1))
	if got := c.proveOver(e); got != snapUnchecked {
		t.Fatalf("issue %d, want unchecked", got)
	}
	if got := c.baseInvalids(e); got != "seq=2 \n" {
		t.Errorf("recorded %q", got)
	}
	c.remove(old)
	c.remove(c.path(2))
	e.restart()
	if got := c.proveOver(e); got != snapUnchecked {
		t.Errorf("both files deleted: issue %d, want unchecked", got)
	}
}

// If the record cannot be written, the check fails, and the next one tries it
// again although nothing is read a second time.
func TestBaseInvalidRecordFails(t *testing.T) {
	t.Parallel()
	c, e, _, _ := lateInvalid(t)
	e.exec(`CREATE TRIGGER fail BEFORE INSERT ON sync_base_invalid BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	path, raw := c.sealOver(e)
	if _, err := e.issueOfRaw(path, raw); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("check: %v", err)
	}
	e.refresh()
	if _, err := e.eng.Sync(ctx); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("sync: %v", err)
	}
	e.exec(`DROP TRIGGER fail`)
	c.remove(path)
	c.remove(c.path(2))
	e.sync()
	if got := c.baseInvalids(e); got != "seq=2 \n" {
		t.Errorf("recorded %q after the next sync", got)
	}
}

// Nothing is recorded that could not be judged for good, that the hash chain does
// not link to the base, or that was checked under a version the device left.
func TestBaseInvalidNotRecorded(t *testing.T) {
	t.Parallel()
	c, e, _, _ := lateInvalid(t)
	e.restart()
	e.eng.keys = map[keyRef][]byte{}
	w := c.w.dev.ID
	look := func(name string, seq uint64, want string) {
		t.Helper()
		e.eng.checked = nil // what was read before counts, also once its file is gone
		e.eng.noteFind(w, core, seq, findInvalid)
		if err := e.eng.rememberBaseFinds(ctx, e.club.Chain(), core); err != nil {
			t.Fatal(err)
		}
		if got := c.baseInvalids(e); got != want {
			t.Errorf("%s: recorded %q, want %q", name, got, want)
		}
	}
	raw, err := c.mem.Get(ctx, c.path(2))
	if err != nil {
		t.Fatal(err)
	}
	putBack := c.remove(c.path(2))
	look("missing", 2, "")
	c.mem.Put(c.path(2), raw[:len(raw)/2])
	look("half synced", 2, "")
	c.mem.Put(c.path(2), c.w.craft(craft{scope: core, seq: 2, prev: &c.hashes[0], plain: []byte("other"), ops: []op.Op{memberOp("m2", "0000019a1b2c-0002", 2)}}))
	look("another segment", 2, "")
	putBack()
	putBack = c.remove(c.path(3))
	look("the segment after it is missing", 2, "")
	putBack()
	e.eng.Tr = &countingTransport{Transport: c.mem, fail: true}
	look("not readable now", 2, "")
	e.eng.Tr, e.eng.found = c.mem, nil
	look("beyond the base", 6, "")
	// Without the key nothing is known about its content.
	for epoch := range e.club.Head().Epochs[core] {
		e.eng.keys[keyRef{core, epoch + 1}] = nil
	}
	look("no key", 2, "")
	e.eng.keys = map[keyRef][]byte{}

	var hash string
	if err := e.conn.QueryRow(`SELECT acl_hash FROM sync_club`).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE sync_club SET acl_hash = 'other'`)
	look("another accepted version", 2, "")
	e.exec(`UPDATE sync_club SET acl_hash = ?`, hash)
	look("in the end", 2, "seq=2 \n")
}

// A segment that names an ACL version this device does not have yet does not
// count, but may be valid: only the other one is recorded.
func TestBaseInvalidLaterVersion(t *testing.T) {
	t.Parallel()
	c, e, _, _ := lateBelow(t, "xlc")
	if got := c.proveOver(e); got != snapUnchecked {
		t.Fatalf("issue %d, want unchecked", got)
	}
	if got := c.baseInvalids(e); got != "seq=2 \n" {
		t.Errorf("recorded %q", got)
	}
}

// A record goes only once its segment counts or is void. One that names a version
// beyond the head, because the root key chose a shorter branch since, is neither:
// a new find in the same stream leaves it alone.
func TestBaseInvalidStaysWhileLater(t *testing.T) {
	t.Parallel()
	c, e, _, _ := lateBelow(t, "lvc")
	// As if segment 2 had been judged on the branch left, which had its version.
	e.exec(`INSERT INTO sync_base_invalid (scope, base_hash, device_id, seq) SELECT scope, hash, ?, 2 FROM sync_scopes WHERE scope = ?`, c.w.dev.ID, core)
	if got := c.proveOver(e); got != snapUnchecked {
		t.Fatalf("issue %d, want unchecked", got)
	}
	if got := c.baseInvalids(e); got != "seq=2 \n" {
		t.Errorf("recorded %q", got)
	}
	c.remove(c.path(2))
	c.remove(c.path(3))
	// The record has to be enough without that of the void segment.
	e.exec(`DELETE FROM sync_void_runs WHERE first_seq = 3`)
	e.restart()
	if got := c.proveOver(e); got != snapUnchecked {
		t.Errorf("files deleted, new engine: issue %d, want unchecked", got)
	}
}

// A void segment is recorded also if one below it is invalid or cannot be judged
// yet. In the second case nothing else keeps the base from being S0 later.
func TestBaseVoidAboveOther(t *testing.T) {
	t.Parallel()
	for below, invalid := range map[string]string{"xvc": "seq=2 \n", "lvc": ""} {
		t.Run(below, func(t *testing.T) {
			t.Parallel()
			c, e, _, _ := lateBelow(t, below)
			if got := c.proveOver(e); got != snapUnchecked {
				t.Fatalf("issue %d, want unchecked", got)
			}
			if got := e.voids(c.w, core); got != "3-3 no_write,5-5 no_write" || c.baseInvalids(e) != invalid {
				t.Errorf("void segments %q, recorded %q", got, c.baseInvalids(e))
			}
			c.remove(c.path(2))
			c.remove(c.path(3))
			e.restart()
			if got := c.proveOver(e); got != snapUnchecked {
				t.Errorf("files deleted, new engine: issue %d, want unchecked", got)
			}
			c.write("c")
			if rep := e.sync(); len(rep.Incomplete) != 0 {
				t.Errorf("incomplete %v", rep.Incomplete)
			}
			c.want(e, 7, "3-3 no_write,5-5 no_write", 1, 6, 7)
		})
	}
}

// cancelAfterRead calls cancel once a file has been read.
type cancelAfterRead struct {
	transport.Transport
	cancel func()
}

func (t *cancelAfterRead) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	defer t.cancel()
	return t.Transport.GetLimited(ctx, path, limit)
}

// inOwnProcess runs the calling test, a top-level one, again in a process of its
// own and reports whether this is that process; the caller returns if not. The
// columns of a table are read from the database once per process: only there it is
// certain that nothing has read them before.
func inOwnProcess(t *testing.T) bool {
	t.Helper()
	const child = "ENGINE_TEST_OWN_PROCESS"
	if os.Getenv(child) != "" {
		return true
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), child+"=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return false
}

// An error of the database says nothing about a segment: the check fails and
// leaves nothing behind that could be recorded as invalid.
func TestDatabaseErrorIsNoVerdict(t *testing.T) {
	if !inOwnProcess(t) {
		return
	}
	c := newVoidClub(t, acl.RoleBoard)
	raw := c.w.craft(craft{scope: core, seq: 1, ops: []op.Op{{T: "roles", PK: map[string]any{"id": "r1"}, HLC: "0000019a1b2c-0001",
		Set: map[string]any{"id": "r1", "name": "Role"}}}})
	c.mem.Put(c.path(1), raw)
	c.r.refresh()
	eng := c.r.eng
	eng.keys = map[keyRef][]byte{}
	if _, err := eng.key(ctx, core, c.r.club.Head().Epochs[core]); err != nil {
		t.Fatal(err)
	}
	ref := segmentRef{c.w.dev.ID, core, 1, wire.Hash(raw)}
	canceled, cancel := context.WithCancel(ctx)
	defer cancel()
	eng.Tr = &cancelAfterRead{c.mem, cancel}
	if got, _, err := eng.checkSegment(canceled, c.r.club.Chain(), ref); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %+v, %v, want the error", got, err)
	}
	if len(eng.checked)+len(eng.found) != 0 {
		t.Errorf("kept %v, %v", eng.checked, eng.found)
	}
	if got, ok, err := eng.checkSegment(ctx, c.r.club.Chain(), ref); err != nil || !ok || !got.valid {
		t.Errorf("afterwards: %+v, %v, %v, want valid", got, ok, err)
	}
}

// The record is judged again whenever the files can be read: after a change of
// branch the segment may count, or be void. Without them it stays.
func TestBaseInvalidJudgedAgain(t *testing.T) {
	t.Parallel()
	// w's segment 2 counts here; as if a lost branch had made it invalid.
	record := func(c *voidClub, e *node) {
		e.exec(`INSERT INTO sync_base_invalid (scope, base_hash, device_id, seq) SELECT scope, hash, ?, 2 FROM sync_scopes WHERE scope = ?`, c.w.dev.ID, core)
	}
	t.Run("counts", func(t *testing.T) {
		t.Parallel()
		c := newVoidClub(t, acl.RoleBoard)
		c.write("ccc")
		c.r.sync()
		c.remove(c.a.initialSnapshot(core))
		fr := c.at(3)
		from, _ := c.r.sealSnapshot(core, "0000019a1b2c-0100", nil, fr)
		e := newNode(t, "e", c.mem)
		c.a.admitPinned(e, acl.RoleBoard, pinSnapshot(t, c.mem, &base{path: from, hdr: &segment.SnapshotHeader{Streams: fr}}, nil))
		e.sync()
		c.write("vc")
		e.sync()
		record(c, e)
		putBack := c.remove(c.path(2))
		if got := c.proveOver(e); got != snapUnchecked || c.baseInvalids(e) != "seq=2 \n" {
			t.Errorf("file gone: issue %d, recorded %q", got, c.baseInvalids(e))
		}
		putBack()
		if got := c.proveOver(e); got != snapOK || c.baseInvalids(e) != "" {
			t.Errorf("file there: issue %d, recorded %q", got, c.baseInvalids(e))
		}
		c.remove(c.path(2))
		e.restart()
		if got := c.proveOver(e); got != snapOK {
			t.Errorf("file gone after that: issue %d, want used", got)
		}
	})
	t.Run("void", func(t *testing.T) {
		t.Parallel()
		c, e, _, _ := lateVoid(t)
		record(c, e)
		if got := c.voidSnapshot(e, 1, nil, c.at(5)); got != snapUnchecked {
			t.Errorf("issue %d, want unchecked", got)
		}
		if got := e.voids(c.w, core); got != "2-2 no_write,4-4 no_write" || c.baseInvalids(e) != "" {
			t.Errorf("void segments %q, recorded %q", got, c.baseInvalids(e))
		}
	})
}

// The record does not keep a scope from being rebuilt: after a revocation the
// device rebuilds from its base just as without it. The base is no S0
// afterwards either.
func TestBaseInvalidRebuild(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(e *node){
		"pinned": func(*node) {},
		"not pinned": func(e *node) {
			e.exec(`UPDATE sync_club SET checkpoint_body = NULL, checkpoint_author = NULL, checkpoint_pinned_at = NULL, checkpoint_required = 0`)
			e.exec(`DELETE FROM sync_checkpoint_floors`)
		},
		"known fork": func(e *node) {
			e.exec(`INSERT INTO sync_acl_branches (hash, version, body, sig, seen_at) SELECT 'lost', version, body, sig, '2026-12-01' FROM sync_acl WHERE version = 2`)
		},
	} {
		for _, found := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, found %v", name, found), func(t *testing.T) {
				t.Parallel()
				c, e, x, from := lateInvalid(t)
				want := ""
				if found {
					want = "seq=2 \n"
					if got := c.proveOver(e); got != snapUnchecked {
						t.Fatalf("issue %d, want unchecked", got)
					}
				}
				c.remove(c.path(2))
				for _, n := range []*node{c.a, c.r, x, e} {
					for _, p := range n.snapshotsBy(core, n.dev.ID) {
						if p != from {
							c.remove(p)
						}
					}
				}
				set(e)
				e.restart()
				rep, bad := c.revokeAfter(e, x)
				if !slices.Contains(rep.Rebuilt, core) || e.has(bad) || len(rep.Incomplete) != 0 || e.coreBase() != from {
					t.Fatalf("rebuilt %v, incomplete %v, starts %+v", rep.Rebuilt, rep.Incomplete, rep.Starts)
				}
				// By the checkpoint the base is completed. While nothing is known about the
				// missing segment 2, what counts above it is added (ADR 0015, sections 1
				// and 6, "Above a gap"); once it is known as invalid, the stream ends there.
				members := []int{1, 5}
				if name != "not pinned" && !found {
					members = []int{1, 3, 5}
				}
				c.want(e, 5, "4-4 no_write", members...)
				if got := c.baseInvalids(e); got != want {
					t.Errorf("recorded %q after the rebuild, want %q", got, want)
				}
				if got := c.proveOver(e); found && got != snapUnchecked {
					t.Errorf("after the rebuild: issue %d, want unchecked", got)
				}
				c.write("c")
				if rep := e.sync(); len(rep.Incomplete) != 0 {
					t.Errorf("incomplete %v", rep.Incomplete)
				}
				c.want(e, 6, "4-4 no_write", append(members, 6)...)
			})
		}
	}
}

// Nor does the record of a void segment above one that is invalid or cannot be
// judged yet.
func TestBaseVoidAboveOtherRebuild(t *testing.T) {
	t.Parallel()
	for _, below := range []string{"xvc", "lvc"} {
		for _, pinned := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, pinned %v", below, pinned), func(t *testing.T) {
				t.Parallel()
				c, e, x, from := lateBelow(t, below)
				if got := c.proveOver(e); got != snapUnchecked {
					t.Fatalf("issue %d, want unchecked", got)
				}
				c.remove(c.path(2))
				for _, n := range []*node{c.a, c.r, x, e} {
					for _, p := range n.snapshotsBy(core, n.dev.ID) {
						if p != from {
							c.remove(p)
						}
					}
				}
				if !pinned {
					e.exec(`UPDATE sync_club SET checkpoint_body = NULL, checkpoint_author = NULL, checkpoint_pinned_at = NULL, checkpoint_required = 0`)
					e.exec(`DELETE FROM sync_checkpoint_floors`)
				}
				e.restart()
				rep, bad := c.revokeAfter(e, x)
				if !slices.Contains(rep.Rebuilt, core) || e.has(bad) || len(rep.Incomplete) != 0 || e.coreBase() != from {
					t.Fatalf("rebuilt %v, incomplete %v, starts %+v", rep.Rebuilt, rep.Incomplete, rep.Starts)
				}
				// As in TestBaseInvalidRebuild: segment 2 of "lvc" is not invalid, so what
				// counts above it is added.
				members := []int{1, 6}
				if pinned && below == "lvc" {
					members = []int{1, 4, 6}
				}
				c.want(e, 6, "3-3 no_write,5-5 no_write", members...)
				if got := c.proveOver(e); got != snapUnchecked {
					t.Errorf("after the rebuild: issue %d, want unchecked", got)
				}
			})
		}
	}
}

// A rebuild that tries an older snapshot first meets the segment on the way to
// what the device verified, and remembers it.
func TestBaseInvalidFoundByRebuild(t *testing.T) {
	t.Parallel()
	c, e, x, from := lateInvalid(t)
	e.exec(`UPDATE sync_club SET checkpoint_body = NULL, checkpoint_author = NULL, checkpoint_pinned_at = NULL, checkpoint_required = 0`)
	e.exec(`DELETE FROM sync_checkpoint_floors`)
	c.a.sealSnapshot(core, "0000019a1b2c-0001", nil, c.at(1))
	e.restart()
	if rep, bad := c.revokeAfter(e, x); !slices.Contains(rep.Rebuilt, core) || e.has(bad) || e.coreBase() != from {
		t.Fatalf("rebuilt %v, incomplete %v, from %s", rep.Rebuilt, rep.Incomplete, e.coreBase())
	}
	if got := c.baseInvalids(e); got != "seq=2 \n" {
		t.Errorf("recorded %q", got)
	}
}

// A restore keeps the record from both databases. It holds for its base only,
// not for another one the scope starts from.
func TestBaseInvalidRestore(t *testing.T) {
	t.Parallel()
	for _, inBackup := range []bool{false, true} {
		t.Run(map[bool]string{false: "only in the replaced database", true: "only in the backup"}[inBackup], func(t *testing.T) {
			t.Parallel()
			c, e, _, from := lateInvalid(t)
			backup := filepath.Join(t.TempDir(), "backup.db")
			if !inBackup {
				e.exec(`VACUUM INTO ?`, backup)
			}
			if got := c.proveOver(e); got != snapUnchecked {
				t.Fatalf("issue %d, want unchecked", got)
			}
			if inBackup {
				e.exec(`VACUUM INTO ?`, backup)
				e.exec(`DELETE FROM sync_base_invalid`)
			}
			c.remove(c.path(2))
			if reason := e.restoreBackup(backup); reason != "" {
				t.Fatal(reason)
			}
			if got := c.baseInvalids(e); got != "seq=2 \n" {
				t.Errorf("recorded %q", got)
			}
			// A restore forgets how the base was accepted; a rebuild accepts it anew.
			e.exec(`UPDATE sync_scopes SET accepted = 'accepted' WHERE scope = ?`, core)
			if got := c.proveOver(e); got != snapUnchecked {
				t.Errorf("issue %d, want unchecked", got)
			}
			rep := e.sync()
			if len(rep.Incomplete) != 0 {
				t.Errorf("incomplete %v", rep.Incomplete)
			}
			c.want(e, 5, "4-4 no_write", 1, 5)

			// Another base, with the same frontiers.
			c.remove(from)
			other, _ := c.r.sealSnapshot(core, "0000019a1b2c-0101", nil, c.at(3))
			e.exec(`UPDATE sync_scopes SET snapshot = ?, hash = ?, accepted = 'accepted' WHERE scope = ?`, other, c.fileHash(other), core)
			if got := c.proveOver(e); got != snapOK {
				t.Errorf("with another base: issue %d, want used", got)
			}
			if n := e.count(`SELECT COUNT(*) FROM sync_base_invalid`); n != 1 {
				t.Errorf("%d records, want that of the first base", n)
			}
		})
	}
}

// pathCounter counts how often the file at path is read.
type pathCounter struct {
	transport.Transport
	path  string
	reads int
}

func (t *pathCounter) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if path == t.path {
		t.reads++
	}
	return t.Transport.GetLimited(ctx, path, limit)
}

// The file of the base is read only for a find that is not recorded yet.
func TestBaseReadOnlyForNewFinds(t *testing.T) {
	t.Parallel()
	for _, f := range []find{findVoid, findInvalid} {
		t.Run(map[find]string{findVoid: "void", findInvalid: "invalid"}[f], func(t *testing.T) {
			t.Parallel()
			late := lateInvalid
			if f == findVoid {
				late = lateVoid
			}
			c, e, _, from := late(t)
			ct := &pathCounter{Transport: c.mem, path: from}
			e.eng.Tr = ct
			e.eng.keys = map[keyRef][]byte{}
			for i := range 3 {
				e.eng.noteFind(c.w.dev.ID, core, 2, f)
				if err := e.eng.rememberBaseFinds(ctx, e.club.Chain(), core); err != nil {
					t.Fatal(err)
				}
				if ct.reads != 1 || len(e.eng.found[core]) != 0 {
					t.Errorf("look %d: base read %d times, want 1; left %v", i+1, ct.reads, e.eng.found[core])
				}
			}
		})
	}
}

// The verdict of a segment that names a later version is not final.
func TestSegmentCheckRefused(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("cvxl")
	c.r.refresh()
	c.r.eng.keys = map[keyRef][]byte{}
	for i, want := range []bool{false, false, true, false} {
		r := segmentRef{c.w.dev.ID, core, uint64(i + 1), c.hashes[i]}
		got, ok, err := c.r.eng.checkSegment(ctx, c.r.club.Chain(), r)
		if err != nil || !ok || got.refused() != want {
			t.Errorf("segment %d: refused %v, checked %v, %v, want refused %v", i+1, got.refused(), ok, err, want)
		}
	}
	raw := wire.Hash(nil)
	if _, ok, err := c.r.eng.checkSegment(ctx, c.r.club.Chain(), segmentRef{c.w.dev.ID, core, 3, raw}); ok || err != nil {
		t.Errorf("another hash: checked %v, %v", ok, err)
	}
}
