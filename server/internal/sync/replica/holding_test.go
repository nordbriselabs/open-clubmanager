package replica

import (
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// lacks returns what a state of own lacks of other, as text, or "".
func lacks(t *testing.T, scope db.Scope, own, other *Snapshot, changes ...Change) string {
	t.Helper()
	h, err := NewHolding(ctx, scope, own, changes)
	if err != nil {
		t.Fatal(err)
	}
	o, err := NewHolding(ctx, scope, other, nil)
	if err != nil {
		t.Fatal(err)
	}
	diff, err := h.Lacks(o)
	if err != nil {
		t.Fatal(err)
	}
	// What lacks nothing in both directions is the same.
	back, err := o.Lacks(h)
	if err != nil {
		t.Fatal(err)
	}
	if differs, err := h.Differs(o); err != nil || (differs == nil && (diff != nil || back != nil)) {
		t.Errorf("no difference, but lacks %v and %v, %v", diff, back, err)
	}
	if diff == nil {
		return ""
	}
	return diff.Table + " " + diff.Column
}

// stateWith returns the member data after changes, in this order.
func stateWith(t *testing.T, changes ...Change) *Snapshot {
	t.Helper()
	conn := open(t)
	applyIn(t, conn, db.ScopeMembersCore, changes...)
	return readScope(t, conn, db.ScopeMembersCore)
}

// A later state holds an earlier one and not the other way round. What it holds beyond that
// does not count.
func TestHoldingLaterState(t *testing.T) {
	opened := trackScratch(t)
	cc := newCoreCase(t)
	if got := lacks(t, db.ScopeMembersCore, cc.c, cc.s0); got != "" {
		t.Errorf("the later one lacks %q", got)
	}
	if got := lacks(t, db.ScopeMembersCore, cc.s0, cc.c); got != "members first_name" {
		t.Errorf("the earlier one lacks %q", got)
	}
	if got := lacks(t, db.ScopeMembersCore, cc.s0, cc.c, cc.changes...); got != "" {
		t.Errorf("the earlier one with the changes lacks %q", got)
	}
	requireClosed(t, opened(), 6)
}

// Every way in which something is missing, and every one in which something only differs
// because the state is further.
func TestHoldingRules(t *testing.T) {
	const gone, later = "2026-02-01T00:00:00.000Z", "2026-03-01T00:00:00.000Z"
	insert := insertMember("m1", h1)
	name := func(value, hlc, dev string) Change {
		return member("m1", hlc, dev, 1, map[string]any{"first_name": value})
	}
	waiting := member("m9", h2, devB, 1, map[string]any{"first_name": "Waits"})
	for what, tc := range map[string]struct {
		own, other []Change
		want       string
	}{
		"same clock, same value":    {[]Change{insert, name("B", h2, devA)}, []Change{insert, name("B", h2, devA)}, ""},
		"same clock, other value":   {[]Change{insert, name("B", h2, devA)}, []Change{insert, name("C", h2, devA)}, "members first_name"},
		"older value":               {[]Change{insert, name("B", h2, devA)}, []Change{insert, name("C", h2, devB)}, "members first_name"},
		"newer value":               {[]Change{insert, name("B", h2, devB)}, []Change{insert, name("C", h2, devA)}, ""},
		"no row":                    {nil, []Change{insert}, "members "},
		"more rows":                 {[]Change{insert, insertMember("m2", h1)}, []Change{insert}, ""},
		"erased":                    {[]Change{insert, purgeChange("m1", h2, devA, gone)}, []Change{insert, name("B", h3, devB)}, ""},
		"not erased":                {[]Change{insert, name("B", h3, devB)}, []Change{insert, purgeChange("m1", h2, devA, gone)}, "members *"},
		"erased later":              {[]Change{insert, purgeChange("m1", h3, devA, later)}, []Change{insert, purgeChange("m1", h2, devA, gone)}, ""},
		"erased earlier":            {[]Change{insert, purgeChange("m1", h2, devA, gone)}, []Change{insert, purgeChange("m1", h3, devA, later)}, "members *"},
		"same erasure, other time":  {[]Change{insert, purgeChange("m1", h2, devA, gone)}, []Change{insert, purgeChange("m1", h2, devA, later)}, "members deleted_at"},
		"waits in both":             {[]Change{waiting}, []Change{waiting}, ""},
		"waits only in the other":   {nil, []Change{waiting}, "members " + PendingChange},
		"has arrived":               {[]Change{insertMember("m9", h1), waiting}, []Change{waiting}, ""},
		"its row arrived without":   {[]Change{insertMember("m9", h1)}, []Change{waiting}, "members " + PendingChange},
		"erasure waits":             {[]Change{insertMember("m9", h1)}, []Change{purgeChange("m9", h2, devA, gone)}, "members " + PendingChange},
		"waiting erasure is in":     {[]Change{insertMember("m9", h1), purgeChange("m9", h2, devA, gone)}, []Change{purgeChange("m9", h2, devA, gone)}, ""},
		"waiting change was erased": {[]Change{insertMember("m9", h1), purgeChange("m9", h3, devA, gone)}, []Change{waiting}, ""},
	} {
		if got := lacks(t, db.ScopeMembersCore, stateWith(t, tc.own...), stateWith(t, tc.other...)); got != tc.want {
			t.Errorf("%s: lacks %q, want %q", what, got, tc.want)
		}
	}
}

// Only another value with the same clock clashes, whichever of the two states is asked, and
// nothing that one of them lacks.
func TestHoldingClashes(t *testing.T) {
	const gone, later = "2026-02-01T00:00:00.000Z", "2026-03-01T00:00:00.000Z"
	insert := insertMember("m1", h1)
	set := func(pk, hlc string, values map[string]any) Change { return member(pk, hlc, devA, 1, values) }
	name := func(value, hlc string) Change { return set("m1", hlc, map[string]any{"first_name": value}) }
	number := set("m9", h2, map[string]any{"number": int64(7), "first_name": "Waits"})
	for what, tc := range map[string]struct {
		a, b []Change
		want string
	}{
		"same value":                 {[]Change{insert, name("B", h2)}, []Change{insert, name("B", h2)}, ""},
		"other value, same clock":    {[]Change{insert, name("B", h2)}, []Change{insert, name("C", h2)}, "members first_name"},
		"other value, other clock":   {[]Change{insert, name("B", h2)}, []Change{insert, name("C", h3)}, ""},
		"no row":                     {nil, []Change{insert}, ""},
		"beside other rows":          {[]Change{insertMember("m2", h1), insert, name("B", h2)}, []Change{insert, name("C", h2)}, "members first_name"},
		"erased on one side":         {[]Change{insert, purgeChange("m1", h3, devA, gone)}, []Change{insert, name("C", h2)}, ""},
		"same erasure, other time":   {[]Change{insert, purgeChange("m1", h2, devA, gone)}, []Change{insert, purgeChange("m1", h2, devA, later)}, "members deleted_at"},
		"waits, and is in the other": {[]Change{number}, []Change{insertMember("m9", h1), number}, ""},
		"waits with another value": {[]Change{number}, []Change{insertMember("m9", h1),
			set("m9", h2, map[string]any{"first_name": "Other"})}, "members first_name"},
		"both wait": {[]Change{number}, []Change{set("m9", h2, map[string]any{"first_name": "Other"})}, "members first_name"},
	} {
		var side [2]*Holding
		for i, changes := range [][]Change{tc.a, tc.b} {
			h, err := NewHolding(ctx, db.ScopeMembersCore, stateWith(t, changes...), nil)
			if err != nil {
				t.Fatal(err)
			}
			side[i] = h
		}
		for i := range side {
			got := ""
			if diff := side[i].Clashes(side[1-i]); diff != nil {
				got = diff.Table + " " + diff.Column
			}
			if got != tc.want {
				t.Errorf("%s: %q, want %q", what, got, tc.want)
			}
		}
	}
	// Times a device filled in itself.
	sc := newStatusCase(t, nil)
	own, err := NewHolding(ctx, db.ScopeInventory, sc.c, nil)
	if err != nil {
		t.Fatal(err)
	}
	other, err := NewHolding(ctx, db.ScopeInventory, sc.s0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if diff := own.Clashes(other); diff != nil {
		t.Errorf("local times: %v", diff)
	}
}

// Times each device filled in itself differ and do not count. The same value with a clock
// does.
func TestHoldingLocalTimes(t *testing.T) {
	sc := newStatusCase(t, nil)
	if got := lacks(t, db.ScopeInventory, sc.c, sc.s0); got != "" {
		t.Errorf("lacks %q", got)
	}
	setCell(t, sc.s0, "i1", "created_at", func(c *Cell) { c.Clock = Clock{Epoch: 1, HLC: h1, Device: devA} })
	if got := lacks(t, db.ScopeInventory, sc.c, sc.s0); got != "inventory_item_status created_at" {
		t.Errorf("lacks %q", got)
	}
}
