package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The tests of this file cover changes taken back from a void segment that lost
// columns to a final erasure, when that segment or the one with the rest of the
// change changes its state later: gone from the folder, without a key in the
// selected chain, or void too.

// selects lets n, which has seen none of others, win every fork against them: it
// writes more versions than they have, the last one with the recovery kit.
func (s *branchClub) selects(n *node, others []*acl.Version) {
	s.t.Helper()
	var back []func()
	for _, v := range others {
		back = append(back, s.remove(v.Path()), s.remove(layout.SigPath(v.Path())))
	}
	for range others {
		if _, err := n.club.ChangeRole(ctx, n.dev.ID, acl.RoleBoard); err != nil {
			s.t.Fatal(err)
		}
	}
	if _, err := n.club.Recover(ctx, s.a.kit, "", "", ""); err != nil {
		s.t.Fatal(err)
	}
	for _, f := range back {
		f()
	}
	n.refresh()
	if n.club.Fork() != nil {
		s.t.Fatal("the fork is open")
	}
}

// fadingFile is a folder in which one file can be read a number of times only, as
// if the cloud client then took it away.
type fadingFile struct {
	transport.Transport
	path  string
	reads int
}

func (f *fadingFile) gone(path string) bool {
	if path != f.path {
		return false
	}
	f.reads--
	return f.reads < 0
}

func (f *fadingFile) Get(ctx context.Context, path string) ([]byte, error) {
	if f.gone(path) {
		return nil, transport.ErrNotExist
	}
	return f.Transport.Get(ctx, path)
}

func (f *fadingFile) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if f.gone(path) {
		return nil, transport.ErrNotExist
	}
	return f.Transport.GetLimited(ctx, path, limit)
}

// takenBack returns the entries of sync_outbox with their marks.
func (n *node) takenBack() string {
	n.t.Helper()
	return n.rows(`SELECT taken_back, taken_from, json_extract(op, '$.t'), json_extract(op, '$.set') FROM sync_outbox ORDER BY seq`)
}

// The void segment is in the folder, but no key of the selected chain opens it:
// the branch that wins last knows nothing of the revocation that started its
// epoch. If d has the key of the other branch, the change is whole again.
// Otherwise the changes in it count as never sent. The rebuild does not wait for
// a key that never comes, and d goes on receiving.
func TestTakenBackChangeWithoutKeyDoesNotWait(t *testing.T) {
	openPurgeGate(t)
	for name, c := range map[string]struct{ gone, key bool }{
		"file there": {}, "file missing first": {gone: true}, "key of the lost branch there": {key: true},
	} {
		gone := c.gone
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newBranchClub(t, acl.RoleBoard)
			member := s.b.former(2, "Musterfrau")
			s.b.adjust(member, 5)
			syncAll(s.b, s.a, s.c, s.d)
			start := s.a.club.Head().ACL.Version
			if _, err := s.a.club.Revoke(ctx, s.c.dev.ID, nil); err != nil {
				t.Fatal(err)
			}
			syncAll(s.a, s.b, s.d)
			v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
			if err != nil {
				t.Fatal(err)
			}
			s.follow(s.b, s.d)
			s.d.edit(member, 2, "Musterfrau", "Edited", nil)
			s.d.adjust(member, 7)
			s.d.sync()
			s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleCoach), nil })
			syncAll(s.d, s.a, s.b)
			if s.d.count(`SELECT COUNT(*) FROM sync_outbox WHERE taken_back = 1`) == 0 {
				t.Fatalf("nothing taken back: %s", s.d.takenBack())
			}
			s.b.erase(member, "Musterfrau")
			syncAll(s.b, s.d)
			if s.d.count(`SELECT COUNT(*) FROM sync_outbox WHERE taken_back = 3`) == 0 {
				t.Fatalf("nothing emptied: %s", s.d.takenBack())
			}

			s.selects(s.c, append(slices.Clone(s.a.club.Chain()[start:]), v))
			if !c.key {
				s.dropKey(s.d, 2)
			}
			if gone {
				// Which key it needs is not known then: this may pass.
				putBack := s.remove(layout.SegmentPath(s.d.dev.ID, core, 1))
				if rep := s.d.sync(); !slices.Contains(rep.Incomplete, core) {
					t.Errorf("incomplete %v", rep.Incomplete)
				}
				putBack()
			}
			s.d.sync()
			later := s.c.member(3, "Made", "Later").ID
			s.c.sync()
			if rep := s.d.sync(); len(rep.Incomplete) != 0 || len(s.d.pending()) != 0 || !s.d.has(later) {
				t.Errorf("incomplete %v, pending %+v, later member %v", rep.Incomplete, s.d.pending(), s.d.has(later))
			}
			if n := s.d.count(`SELECT COUNT(*) FROM sync_outbox WHERE taken_back != 0`); n != 0 {
				t.Errorf("still marked: %s", s.d.takenBack())
			}
			// Without the key the purged columns are lost, and nobody gets erased
			// ones.
			first, years := "Erika", 5
			if c.key {
				first, years = "Edited", 7
			}
			syncAll(s.c, s.d, s.c)
			nodes := []*node{s.c, s.d}
			wantCount(t, 1, nodes, hasName, member, first)
			wantCount(t, 1, nodes, hasYears, member, years)
			converged(t, nil, nodes...)
		})
	}
}

// Only the membership years were changed, so no other change of d waits for its
// file. The rest of the correction, created_at, was sent while the erasure
// counted. While the void segment is missing, that copy in the later segment must
// not pass for the whole change.
func TestTakenBackRestIsNotTheWholeChange(t *testing.T) {
	s, member := sentChange(t, false, func(s *branchClub, member string) { s.d.adjust(member, 7) }, nil)
	syncAll(s.d, s.a, s.b)
	s.b.erase(member, "Musterfrau")
	syncAll(s.b, s.d)
	s.role(s.d, acl.RoleSecretary)
	if rep := s.d.sync(); rep.Written != 1 {
		t.Fatalf("%d segments written", rep.Written)
	}
	if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	// The file cannot be read any more at each point of a sync in turn: the one
	// that still rebuilds must have had it.
	folder := s.d.eng.Tr
	rebuilt := false
	for reads := 0; !rebuilt; reads++ {
		if reads > 50 {
			t.Fatal("never rebuilt")
		}
		s.d.eng.Tr = &fadingFile{folder, layout.SegmentPath(s.d.dev.ID, core, 1), reads}
		rep := s.d.sync()
		if rebuilt = slices.Contains(rep.Rebuilt, core); !rebuilt && (!slices.Contains(rep.Incomplete, core) || rep.Written != 0) {
			t.Errorf("%d reads: incomplete %v, %d written: %s", reads, rep.Incomplete, rep.Written, s.d.takenBack())
		}
	}
	s.d.eng.Tr = folder
	syncAll(s.d, s.a)
	nodes := []*node{s.d, s.a}
	wantCount(t, 1, nodes, hasYears, member, 7)
	if s.d.unsent() != 0 {
		t.Errorf("unsent: %s", s.d.takenBack())
	}
	converged(t, nil, nodes...)
}

// What a rebuild makes of a waiting change whose erasure does not count any more,
// by what can be read of its void segment 1. Segment 2 holds the rest that the
// erasure had left, and can always be read: it never passes for the change.
func TestCompleteOutbox(t *testing.T) {
	s, _ := sentChange(t, false, func(s *branchClub, member string) { s.d.adjust(member, 7) }, nil)
	s.d.sync()
	entries, err := readOutbox(ctx, s.d.conn)
	if err != nil || len(entries) != 1 || entries[0].taken != replica.OutboxTakenBack || entries[0].from != 1 {
		t.Fatalf("outbox %+v, %v", entries, err)
	}
	whole := entries[0]
	rest := whole.op
	rest.Set = map[string]any{"created_at": whole.op.Set["created_at"]}
	empty := whole.op
	empty.Set = map[string]any{}

	readable := ownSent{at: map[ownRef]op.Op{{1, rest.HLC}: whole.op, {2, rest.HLC}: rest}, read: map[uint64]bool{1: true, 2: true}}
	missing := ownSent{at: map[ownRef]op.Op{{2, rest.HLC}: rest}, read: map[uint64]bool{2: true}}
	noKey := ownSent{at: missing.at, read: readable.read}
	for _, c := range []struct {
		name  string
		own   ownSent
		op    op.Op
		taken int
		// want is taken_back after it, -1 without the entry. waits: nothing changes.
		want  int
		set   map[string]any
		waits bool
	}{
		{"readable, whole", readable, whole.op, replica.OutboxTakenBack, replica.OutboxTakenBack, whole.op.Set, false},
		{"readable, reduced", readable, rest, replica.OutboxReduced, replica.OutboxTakenBack, whole.op.Set, false},
		{"readable, empty", readable, empty, replica.OutboxEmpty, replica.OutboxTakenBack, whole.op.Set, false},
		{"missing, whole", missing, whole.op, replica.OutboxTakenBack, replica.OutboxTakenBack, whole.op.Set, false},
		{"missing, reduced", missing, rest, replica.OutboxReduced, replica.OutboxReduced, rest.Set, true},
		{"missing, empty", missing, empty, replica.OutboxEmpty, replica.OutboxEmpty, empty.Set, true},
		{"no key, whole", noKey, whole.op, replica.OutboxTakenBack, replica.OutboxTakenBack, whole.op.Set, false},
		{"no key, reduced", noKey, rest, replica.OutboxReduced, replica.OutboxOwn, rest.Set, false},
		{"no key, empty", noKey, empty, replica.OutboxEmpty, -1, nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s.d.exec(`DELETE FROM sync_outbox`)
			raw, err := json.Marshal(c.op)
			if err != nil {
				t.Fatal(err)
			}
			s.d.exec(`INSERT INTO sync_outbox (scope, hlc, op, clock_epoch, taken_back, taken_from) VALUES (?, ?, ?, ?, ?, 1)`, core, c.op.HLC, string(raw), whole.clockEpoch, c.taken)
			err = s.d.eng.inTx(ctx, func(tx *sql.Tx) error {
				return completeOutbox(ctx, tx, s.d.dev.ID, []db.Scope{core}, map[db.Scope]*base{core: {own: c.own}})
			})
			var short errGapLost
			if errors.As(err, &short) != c.waits || (err != nil && !c.waits) {
				t.Fatalf("waits: %v, want %v", err, c.waits)
			}
			got, err := readOutbox(ctx, s.d.conn)
			if err != nil {
				t.Fatal(err)
			}
			if c.want < 0 {
				if len(got) != 0 {
					t.Errorf("kept %+v", got)
				}
				return
			}
			if len(got) != 1 || got[0].taken != c.want || (got[0].from == 1) != (c.want != replica.OutboxOwn) || !maps.Equal(got[0].op.Set, c.set) {
				t.Errorf("outbox %+v", got)
			}
		})
	}
}

// Without its key an own segment is given up only if the selected chain does not
// use the epoch: otherwise the key may still come.
func TestOwnOpsWithoutKey(t *testing.T) {
	s := newBranchClub(t, acl.RoleCoach)
	s.d.member(2, "Synthetic", "Member")
	s.d.sync()
	s.d.eng.scopeKey = func(context.Context, db.Scope, uint64) ([]byte, error) { return nil, club.ErrMissingKey }
	defer s.d.eng.withKeys()()
	other := *s.d.club.Head()
	body := *other.ACL
	body.Epochs = maps.Clone(body.Epochs)
	body.Epochs[core]++
	other.ACL = &body
	for name, c := range map[string]struct {
		chain []*acl.Version
		final bool
	}{
		"epoch in use":     {s.d.club.Chain(), false},
		"epoch not in use": {[]*acl.Version{&other}, true},
	} {
		own, err := s.d.eng.ownOps(ctx, c.chain, core)
		if err != nil || len(own.at) != 0 || own.read[1] != c.final {
			t.Errorf("%s: %+v, %v", name, own, err)
		}
	}
}

// The rest of a change was sent, and only an empty entry stayed. Then the
// segment with the rest gets void too: the rest goes back into the outbox, and
// the change can still be completed.
func TestTakenBackRestVoidToo(t *testing.T) {
	openPurgeGate(t)
	for name, undone := range map[string]bool{"erasure counts": false, "erasure stops counting": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, member := sentEdit(t, false, nil)
			syncAll(s.d, s.a, s.b)
			s.b.erase(member, "Musterfrau")
			// If a has not seen the erasure, its revocation of b leaves it out.
			nodes := []*node{s.d, s.b, s.a}
			if undone {
				nodes = nodes[:2]
			}
			s.b.sync()
			syncAll(nodes...)
			v, err := s.b.club.ChangeRole(ctx, s.d.dev.ID, acl.RoleSecretary)
			if err != nil {
				t.Fatal(err)
			}
			s.b.refresh()
			if rep := s.d.sync(); rep.Written != 1 {
				t.Fatalf("%d segments written", rep.Written)
			}
			s.choose([]*acl.Version{v}, s.unchanged)
			syncAll(nodes...)
			if got := s.b.voids(s.d, core); got != "1-2 no_write" {
				t.Fatalf("void segments %q", got)
			}
			if !s.d.settled() || s.d.unsent() == 0 {
				t.Errorf("settled %v, outbox: %s", s.d.settled(), s.d.takenBack())
			}
			if n := s.d.count(`SELECT COUNT(*) FROM (SELECT hlc FROM sync_outbox GROUP BY hlc HAVING COUNT(*) > 1)`); n != 0 {
				t.Errorf("twice in the outbox: %s", s.d.takenBack())
			}
			if undone {
				if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
					t.Fatal(err)
				}
				nodes = []*node{s.d, s.a}
				s.d.sync()
			}
			s.role(s.d, acl.RoleSecretary)
			syncAll(s.d, s.a)
			syncAll(nodes...)
			if undone {
				wantCount(t, 1, nodes, hasName, member, "Edited")
				wantCount(t, 1, nodes, hasYears, member, 7)
			}
			converged(t, nil, nodes...)
		})
	}
}
