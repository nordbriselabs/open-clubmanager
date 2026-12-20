package replica

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

// readScope returns the snapshot state of scope in conn.
func readScope(t *testing.T, conn *sql.DB, scope db.Scope) *Snapshot {
	t.Helper()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	s, err := ReadState(ctx, tx, scope)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// applyIn applies changes in conn like a device does (references checked,
// changes for missing rows kept in sync_pending of scope).
func applyIn(t *testing.T, conn *sql.DB, scope db.Scope, changes ...Change) {
	t.Helper()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	a := NewApplier(ctx, tx)
	for _, ch := range changes {
		res, err := a.Apply(ch)
		if err != nil {
			t.Fatal(err)
		}
		if res.Pending != "" {
			if err := AddPending(ctx, tx, scope, ch, res.Pending); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := a.RetryPending([]db.Scope{scope}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// trackScratch records every scratch database opened during the test.
func trackScratch(t *testing.T) func() []*sql.DB {
	t.Helper()
	var mu sync.Mutex
	var opened []*sql.DB
	prev := openScratch
	openScratch = func(ctx context.Context) (*sql.DB, error) {
		conn, err := prev(ctx)
		if err == nil {
			mu.Lock()
			opened = append(opened, conn)
			mu.Unlock()
		}
		return conn, err
	}
	t.Cleanup(func() { openScratch = prev })
	return func() []*sql.DB {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(opened)
	}
}

func requireClosed(t *testing.T, opened []*sql.DB, want int) {
	t.Helper()
	if len(opened) != want {
		t.Fatalf("%d scratch databases opened, want %d", len(opened), want)
	}
	for i, conn := range opened {
		if err := conn.PingContext(ctx); err == nil || !strings.Contains(err.Error(), "closed") {
			t.Errorf("scratch database %d still open: %v", i, err)
		}
	}
}

const (
	h1 = "0000019a1b2c-0001"
	h2 = "0000019a1b2c-0002"
	h3 = "0000019a1b2c-0003"
	h4 = "0000019a1b2c-0004"
)

func insertMember(id, hlcStr string) Change {
	return member(id, hlcStr, devA, 1, map[string]any{"id": id, "number": int64(1), "first_name": "A", "last_name": "L", "created_at": "2026-01-01T00:00:00.000Z"})
}

// coreCase is a members.core history: S0 holds one member, the segments
// after it rename the member, add a second one and erase it.
type coreCase struct {
	s0, c   *Snapshot
	changes []Change
	pk      string
}

func newCoreCase(t *testing.T) coreCase {
	t.Helper()
	conn := open(t)
	applyIn(t, conn, db.ScopeMembersCore, insertMember("m1", h1))
	s0 := readScope(t, conn, db.ScopeMembersCore)
	changes := []Change{
		member("m1", h2, devB, 1, map[string]any{"first_name": "B"}),
		insertMember("m2", h2),
		purgeChange("m2", h3, devA, "2026-02-01T00:00:00.000Z"),
	}
	applyIn(t, conn, db.ScopeMembersCore, changes...)
	c := readScope(t, conn, db.ScopeMembersCore)
	return coreCase{s0: s0, c: c, changes: changes, pk: op.EncodePK(map[string]any{"id": "m1"})}
}

func (cc coreCase) row(t *testing.T, id string) *Row {
	t.Helper()
	pk := op.EncodePK(map[string]any{"id": id})
	for i := range cc.c.Rows {
		if cc.c.Rows[i].T == "members" && op.EncodePK(cc.c.Rows[i].PK) == pk {
			return &cc.c.Rows[i]
		}
	}
	t.Fatalf("row %s not in C", id)
	return nil
}

// An honestly derived snapshot equals the replay of S0 and the segments
// after it, also when the segments arrive in another order and changes wait
// for their row on one side only (ADR 0004 section 8, condition 2).
func TestCompareReplayHonest(t *testing.T) {
	opened := trackScratch(t)
	cc := newCoreCase(t)
	// The rename before the insert of m2 and its purge first: on the
	// replay side both wait in sync_pending until their row arrives.
	reordered := []Change{cc.changes[2], cc.changes[0], cc.changes[1]}
	for _, changes := range [][]Change{cc.changes, reordered} {
		diff, err := CompareReplay(ctx, db.ScopeMembersCore, cc.c, cc.s0, changes)
		if err != nil {
			t.Fatal(err)
		}
		if diff != nil {
			t.Fatalf("honest snapshot differs: %v", diff)
		}
	}
	requireClosed(t, opened(), 4)
}

// A change of members.contact waits on its author for the member row of
// members.core. Whether C holds it as a row or in its pending part does not
// matter; the replay never waits for a row of another scope.
func TestCompareReplayPendingNormalized(t *testing.T) {
	contact := Change{T: "member_contacts", PK: map[string]any{"member_id": "m1"},
		Set:   map[string]any{"member_id": "m1", "email": "a@example.org"},
		Clock: Clock{Epoch: 1, HLC: h2, Device: devA}}
	empty := &Snapshot{Rows: []Row{}, Pending: []Change{}}

	// Author without the member row: the change is pending in C.
	without := open(t)
	applyIn(t, without, db.ScopeMembersContact, contact)
	cPending := readScope(t, without, db.ScopeMembersContact)
	if len(cPending.Pending) != 1 || len(cPending.Rows) != 0 {
		t.Fatalf("C without member: %d rows, %d pending", len(cPending.Rows), len(cPending.Pending))
	}
	// Author with the member row: the change is a row of C.
	with := open(t)
	applyIn(t, with, db.ScopeMembersCore, insertMember("m1", h1))
	applyIn(t, with, db.ScopeMembersContact, contact)
	cRow := readScope(t, with, db.ScopeMembersContact)
	if len(cRow.Pending) != 0 || len(cRow.Rows) != 1 {
		t.Fatalf("C with member: %d rows, %d pending", len(cRow.Rows), len(cRow.Pending))
	}
	for name, c := range map[string]*Snapshot{"pending in C": cPending, "row in C": cRow} {
		diff, err := CompareReplay(ctx, db.ScopeMembersContact, c, empty, []Change{contact})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if diff != nil {
			t.Errorf("%s: differs at %v", name, diff)
		}
	}
	// A pending change C asserts but the segments do not hold is a
	// difference once it is applied.
	diff, err := CompareReplay(ctx, db.ScopeMembersContact, cPending, empty, nil)
	if err != nil {
		t.Fatal(err)
	}
	if diff == nil || diff.Table != "member_contacts" || diff.Column != "" {
		t.Errorf("extra pending change in C: %v", diff)
	}
}

// Changes that wait even without the reference check (a partial update or a
// purge of a row that never arrived) are compared too: C must not carry one
// that its history does not hold, nor drop one that it does.
func TestCompareReplayRemainingPending(t *testing.T) {
	pkM9 := op.EncodePK(map[string]any{"id": "m9"})
	// Only first_name: the row cannot be created, so the change waits.
	partial := member("m9", h4, devB, 1, map[string]any{"first_name": "X"})
	purge := purgeChange("m8", h4, devA, "2026-02-01T00:00:00.000Z")

	t.Run("honest", func(t *testing.T) {
		opened := trackScratch(t)
		cc := newCoreCase(t)
		conn := open(t)
		applyIn(t, conn, db.ScopeMembersCore, insertMember("m1", h1))
		changes := append(slices.Clone(cc.changes), partial, purge)
		applyIn(t, conn, db.ScopeMembersCore, changes...)
		c := readScope(t, conn, db.ScopeMembersCore)
		if len(c.Pending) != 2 {
			t.Fatalf("C holds %d pending changes, want 2", len(c.Pending))
		}
		diff, err := CompareReplay(ctx, db.ScopeMembersCore, c, cc.s0, changes)
		if err != nil {
			t.Fatal(err)
		}
		if diff != nil {
			t.Fatalf("honest snapshot differs: %v", diff)
		}
		requireClosed(t, opened(), 2)
	})
	t.Run("invented in C", func(t *testing.T) {
		cc := newCoreCase(t)
		cc.c.Pending = append(cc.c.Pending, partial)
		diff, err := CompareReplay(ctx, db.ScopeMembersCore, cc.c, cc.s0, cc.changes)
		if err != nil {
			t.Fatal(err)
		}
		want := Difference{Table: "members", PK: pkM9, Column: PendingChange}
		if diff == nil || *diff != want {
			t.Fatalf("difference %v, want %v", diff, want)
		}
		if s := diff.String(); strings.Contains(s, `"X"`) || !strings.Contains(s, "pending change") {
			t.Errorf("difference text %q", s)
		}
	})
	t.Run("changed in C", func(t *testing.T) {
		cc := newCoreCase(t)
		changes := append(slices.Clone(cc.changes), partial)
		forged := partial
		forged.Clock.HLC = "0000019a1b2c-0099"
		cc.c.Pending = append(cc.c.Pending, forged)
		diff, err := CompareReplay(ctx, db.ScopeMembersCore, cc.c, cc.s0, changes)
		if err != nil {
			t.Fatal(err)
		}
		if want := (Difference{Table: "members", PK: pkM9, Column: PendingChange}); diff == nil || *diff != want {
			t.Fatalf("difference %v, want %v", diff, want)
		}
	})
	t.Run("dropped from C", func(t *testing.T) {
		cc := newCoreCase(t)
		changes := append(slices.Clone(cc.changes), purge)
		diff, err := CompareReplay(ctx, db.ScopeMembersCore, cc.c, cc.s0, changes)
		if err != nil {
			t.Fatal(err)
		}
		want := Difference{Table: "members", PK: op.EncodePK(map[string]any{"id": "m8"}), Column: PendingChange}
		if diff == nil || *diff != want {
			t.Fatalf("difference %v, want %v", diff, want)
		}
	})
}

// Every kind of deviation is reported with table, primary key and column
// only.
func TestCompareReplayDifferences(t *testing.T) {
	pkM2 := op.EncodePK(map[string]any{"id": "m2"})
	for _, tc := range []struct {
		name   string
		mutate func(t *testing.T, cc coreCase)
		pk     string
		column string
	}{
		{"changed value", func(t *testing.T, cc coreCase) {
			r := cc.row(t, "m1")
			cell := r.Cells["first_name"]
			cell.V = "forged"
			r.Cells["first_name"] = cell
		}, "", "first_name"},
		{"changed field clock", func(t *testing.T, cc coreCase) {
			r := cc.row(t, "m1")
			cell := r.Cells["first_name"]
			cell.HLC = h4
			r.Cells["first_name"] = cell
		}, "", "first_name"},
		{"changed field clock author", func(t *testing.T, cc coreCase) {
			r := cc.row(t, "m1")
			cell := r.Cells["first_name"]
			cell.Device = devA
			r.Cells["first_name"] = cell
		}, "", "first_name"},
		{"added purge mark", func(t *testing.T, cc coreCase) {
			r := cc.row(t, "m1")
			r.Purge = []string{PurgeAll}
			r.Cells["deleted_at"] = Cell{V: "2026-03-01T00:00:00.000Z", Clock: Clock{Epoch: 1, HLC: h4, Device: devA}}
		}, "", PurgeAll},
		{"removed purge mark", func(t *testing.T, cc coreCase) {
			cc.row(t, "m2").Purge = nil
		}, pkM2, PurgeAll},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opened := trackScratch(t)
			cc := newCoreCase(t)
			tc.mutate(t, cc)
			diff, err := CompareReplay(ctx, db.ScopeMembersCore, cc.c, cc.s0, cc.changes)
			if err != nil {
				t.Fatal(err)
			}
			want := Difference{Table: "members", PK: cc.pk, Column: tc.column}
			if tc.pk != "" {
				want.PK = tc.pk
			}
			if diff == nil || *diff != want {
				t.Fatalf("difference %v, want %v", diff, want)
			}
			requireClosed(t, opened(), 2)
		})
	}

	t.Run("missing row", func(t *testing.T) {
		cc := newCoreCase(t)
		cc.c.Rows = slices.DeleteFunc(cc.c.Rows, func(r Row) bool { return r.PK["id"] == "m1" })
		diff, err := CompareReplay(ctx, db.ScopeMembersCore, cc.c, cc.s0, cc.changes)
		if err != nil {
			t.Fatal(err)
		}
		if want := (Difference{Table: "members", PK: cc.pk}); diff == nil || *diff != want {
			t.Fatalf("difference %v, want %v", diff, want)
		}
	})
	t.Run("missing segment change", func(t *testing.T) {
		cc := newCoreCase(t)
		diff, err := CompareReplay(ctx, db.ScopeMembersCore, cc.c, cc.s0, cc.changes[1:])
		if err != nil {
			t.Fatal(err)
		}
		if want := (Difference{Table: "members", PK: cc.pk, Column: "first_name"}); diff == nil || *diff != want {
			t.Fatalf("difference %v, want %v", diff, want)
		}
	})
}

// The text of a difference names table, primary key and column, never a
// value.
func TestDifferenceStringHasNoValues(t *testing.T) {
	cc := newCoreCase(t)
	r := cc.row(t, "m1")
	cell := r.Cells["first_name"]
	cell.V = "Geheimwert"
	r.Cells["first_name"] = cell
	diff, err := CompareReplay(ctx, db.ScopeMembersCore, cc.c, cc.s0, cc.changes)
	if err != nil || diff == nil {
		t.Fatalf("diff %v, err %v", diff, err)
	}
	s := diff.String()
	for _, v := range []string{"Geheimwert", `"B"`} {
		if strings.Contains(s, v) {
			t.Errorf("difference %q names a value", s)
		}
	}
	for _, part := range []string{"members", "m1", "first_name"} {
		if !strings.Contains(s, part) {
			t.Errorf("difference %q lacks %s", s, part)
		}
	}
}

// A failure while one of the databases is being built closes both, and the
// error reports no values.
func TestCompareReplayClosesOnError(t *testing.T) {
	for _, tc := range []struct {
		name   string
		opened int
		build  func(cc *coreCase)
	}{
		{"while building C", 1, func(cc *coreCase) {
			cc.c.Pending = append(cc.c.Pending, Change{T: "no_such_table", PK: map[string]any{"id": "x"},
				Set: map[string]any{"v": "Geheimwert"}, Clock: Clock{Epoch: 1, HLC: h4, Device: devA}})
		}},
		{"while building the replay", 2, func(cc *coreCase) {
			cc.changes = append(cc.changes[:1:1], Change{T: "no_such_table", PK: map[string]any{"id": "x"},
				Set: map[string]any{"v": "Geheimwert"}, Clock: Clock{Epoch: 1, HLC: h4, Device: devA}}, cc.changes[1])
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opened := trackScratch(t)
			cc := newCoreCase(t)
			tc.build(&cc)
			diff, err := CompareReplay(ctx, db.ScopeMembersCore, cc.c, cc.s0, cc.changes)
			if err == nil {
				t.Fatalf("no error, difference %v", diff)
			}
			if strings.Contains(err.Error(), "Geheimwert") {
				t.Errorf("error names a value: %v", err)
			}
			requireClosed(t, opened(), tc.opened)
		})
	}
}
