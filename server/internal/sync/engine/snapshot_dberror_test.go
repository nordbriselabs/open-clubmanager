package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// withRow adds a row with a name, written by device, to a snapshot of members.core.
func withRow(table, device string) func(*replica.Snapshot) {
	clk := replica.Clock{Epoch: 1, HLC: "0000019a1b2c-0000", Device: device}
	return func(s *replica.Snapshot) {
		s.Rows = append(s.Rows, replica.Row{T: table, PK: map[string]any{"id": "x1"}, Cells: map[string]replica.Cell{
			"id": {V: "x1", Clock: clk}, "name": {V: "Name", Clock: clk}, "created_at": {V: "2026-01-01T00:00:00.000Z", Clock: clk}}})
	}
}

// brokenDB makes every query of eng fail from the moment the file at path was read
// until the folder is listed again, like an error that passes.
type brokenDB struct {
	transport.Transport
	eng          *Engine
	path         string
	works, fails *sql.DB
}

func (t *brokenDB) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if path == t.path {
		t.eng.DB = t.fails
	}
	return t.Transport.GetLimited(ctx, path, limit)
}

func (t *brokenDB) List(ctx context.Context, prefix string) ([]transport.FileInfo, error) {
	t.eng.DB = t.works
	return t.Transport.List(ctx, prefix)
}

// breakAfter lets the database of n fail after the file at path was read. The
// function it returns ends that.
func (n *node) breakAfter(path string) (repair func()) {
	n.t.Helper()
	closed, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		n.t.Fatal(err)
	}
	closed.Close()
	eng, tr := n.eng, n.eng.Tr
	eng.Tr = &brokenDB{Transport: tr, eng: eng, path: path, works: eng.DB, fails: closed}
	works := eng.DB
	return func() { eng.Tr, eng.DB = tr, works }
}

// An error of the database or a cancellation says nothing about a snapshot (§15.1):
// the check fails, and the next one uses the snapshot. Each part needs a table of
// its own whose columns were not read yet.
func TestDatabaseErrorIsNoSnapshotVerdict(t *testing.T) {
	if !inOwnProcess(t) {
		return
	}
	mem := transport.NewMemory()
	a, j := newNode(t, "a", mem), newNode(t, "j", mem)
	a.create()
	if err := mem.Delete(ctx, a.initialSnapshot(core)); err != nil {
		t.Fatal(err)
	}
	none := map[string]segment.Frontier{}
	isClosed := func(err error) bool {
		return err != nil && strings.Contains(err.Error(), "database is closed")
	}

	// A joining device that starts from its pinned snapshot.
	pinned, _ := a.sealSnapshot(core, "0000019a1b2c-0001", withRow("roles", a.dev.ID), none)
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, mem, &base{path: pinned, hdr: &segment.SnapshotHeader{Streams: none}}, nil))
	j.refresh()
	repair := j.breakAfter(pinned)
	if rep, err := j.eng.Sync(ctx); !isClosed(err) {
		t.Errorf("sync on a broken database: %v, report %+v, want the error", err, rep)
	}
	repair()
	if got := j.coreBase(); got != "" {
		t.Errorf("started from %s", got)
	}
	if rep := j.sync(); len(rep.Starts) != 0 || len(rep.Incomplete) != 0 || j.coreBase() != pinned {
		t.Errorf("next sync: starts %+v, incomplete %v, base %q", rep.Starts, rep.Incomplete, j.coreBase())
	}

	// What periodic snapshots remember of the files.
	eng, chain := a.eng, a.club.Chain()
	eng.keys, eng.seen = map[keyRef][]byte{}, map[string]snapSeen{}
	if _, err := eng.key(ctx, core, a.club.Head().Epochs[core]); err != nil {
		t.Fatal(err)
	}
	path, _ := a.sealSnapshot(core, "0000019a1b2c-0002", withRow("groups", a.dev.ID), none)
	en, _ := layout.Parse(path)
	file := snapshotFile{path: path, en: en}
	repair = a.breakAfter(path)
	if seen, err := eng.seeSnapshot(ctx, chain, file); !isClosed(err) {
		t.Errorf("look on a broken database: %+v, %v, want the error", seen, err)
	}
	repair()
	if len(eng.seen)+len(eng.proofs) != 0 {
		t.Errorf("kept %+v, %+v", eng.seen, eng.proofs)
	}
	if seen, err := eng.seeSnapshot(ctx, chain, file); err != nil || !seen.valid {
		t.Errorf("next look: %+v, %v, want valid", seen, err)
	}

	// A cancellation.
	path, raw := a.sealSnapshot(core, "0000019a1b2c-0003", withRow("sections", a.dev.ID), none)
	en, _ = layout.Parse(path)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, issue, err := eng.checkSnapshot(canceled, chain, en, raw); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: issue %d, %v, want the error", issue, err)
	}
	if _, issue, err := eng.checkSnapshot(ctx, chain, en, raw); err != nil || issue != snapOK {
		t.Errorf("afterwards: issue %d, %v, want used", issue, err)
	}
}

// The reverse: whatever is wrong with the content of a snapshot, it is invalid and
// never an error, or one file in the folder could stop every sync.
func TestInvalidSnapshotContentIsNoError(t *testing.T) {
	t.Parallel()
	mem := transport.NewMemory()
	a, j := newNode(t, "a", mem), newNode(t, "j", mem)
	a.create()
	a.member(1, "Erika", "Muster")
	a.sync()
	pending := func(set map[string]any, clk replica.Clock, purge []string) func(*replica.Snapshot) {
		return func(s *replica.Snapshot) {
			s.Pending = append(s.Pending, replica.Change{T: "members", PK: map[string]any{"id": "m9"}, Set: set, Clock: clk, Purge: purge})
		}
	}
	clock := replica.Clock{Epoch: 1, HLC: "0000019a1b2c-0300", Device: a.dev.ID}
	cell := func(col string, c replica.Cell) func(*replica.Snapshot) {
		return func(s *replica.Snapshot) { s.Rows[0].Cells[col] = c }
	}
	fr := a.frontiers(core)
	var bad []string
	for i, tc := range []struct {
		name   string
		mutate func(*replica.Snapshot)
	}{
		{"JSON", cell("comment", replica.Cell{V: json.RawMessage(`{"a":1,"a":2}`)})},
		{"number", cell("comment", replica.Cell{V: json.RawMessage(`1e700`)})},
		{"table", func(s *replica.Snapshot) { s.Rows[0].T = "nothing" }},
		{"table of another scope", func(s *replica.Snapshot) { s.Rows[0].T = "donors" }},
		{"column", cell("nothing", replica.Cell{V: "x"})},
		{"key", func(s *replica.Snapshot) { s.Rows[0].PK = map[string]any{"id": int64(1)} }},
		{"clock", cell("comment", replica.Cell{V: "x", Clock: replica.Clock{Epoch: 1, HLC: "x", Device: a.dev.ID}})},
		{"value", cell("first_name", replica.Cell{})},
		{"purge", func(s *replica.Snapshot) { s.Rows[0].Purge = []string{"first_name"} }},
		{"waiting, column", pending(map[string]any{"nothing": "x"}, clock, nil)},
		{"waiting, clock", pending(map[string]any{"comment": "x"}, replica.Clock{}, nil)},
		{"waiting, value", pending(map[string]any{"first_name": nil}, clock, nil)},
		{"waiting, purge", pending(map[string]any{"comment": "x"}, clock, []string{"*"})},
	} {
		// Older than any other, so that a joining device tries them first.
		path, raw := a.sealSnapshot(core, "000000000001-000"+string("0123456789abcdef"[i]), tc.mutate, fr)
		if issue, err := a.issueOfRaw(path, raw); err != nil || issue != snapInvalid {
			t.Errorf("%s: issue %d, %v, want invalid", tc.name, issue, err)
		}
		bad = append(bad, path)
	}
	a.sync()
	a.admit(j, acl.RoleBoard)
	if rep := j.sync(); len(rep.Incomplete) != 0 || j.count(`SELECT COUNT(*) FROM members`) != 1 || slices.Contains(bad, j.coreBase()) {
		t.Errorf("incomplete %v, starts %+v, base %s", rep.Incomplete, rep.Starts, j.coreBase())
	}
}
