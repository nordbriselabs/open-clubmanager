package replica

import (
	"context"
	"errors"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Changes a snapshot holds change nothing when they are applied once more, in any order,
// and those it lacks are in the completed state. The scratch databases are closed.
func TestCompletion(t *testing.T) {
	tc := newCoreCase(t)
	opened := trackScratch(t)
	for name, c := range map[string]struct {
		snap   *Snapshot
		lacks  bool
		opened int
	}{
		"complete": {snap: tc.c, opened: 1},
		"lacking":  {snap: tc.s0, lacks: true, opened: 2},
	} {
		for _, backwards := range []bool{false, true} {
			before := len(opened())
			got, err := NewCompletion(ctx, db.ScopeMembersCore, c.snap)
			if err != nil {
				t.Fatal(err)
			}
			changed := false
			for i := range tc.changes {
				if backwards {
					i = len(tc.changes) - 1 - i
				}
				ch, err := got.Add(tc.changes[i : i+1])
				if err != nil {
					t.Fatal(err)
				}
				changed = changed || ch
			}
			st, differs, err := got.State()
			if err != nil || changed != c.lacks || differs != c.lacks {
				t.Errorf("%s, backwards %v: changed %v, differs %v, %v", name, backwards, changed, differs, err)
			}
			if err := got.Close(); err != nil {
				t.Error(err)
			}
			if diff, err := CompareReplay(ctx, db.ScopeMembersCore, tc.c, st, nil); err != nil || diff != nil {
				t.Errorf("%s, backwards %v: completed state: %v, %v", name, backwards, diff, err)
			}
			requireClosed(t, opened()[before:], c.opened+2)
		}
	}
}

// A change that waits already is not missing, and one that has to wait is.
func TestCompletionWaitingChange(t *testing.T) {
	rename := member("m9", h2, devB, 1, map[string]any{"first_name": "B"})
	for _, waits := range []bool{false, true} {
		snap := &Snapshot{Rows: []Row{}, Pending: []Change{}}
		if waits {
			snap.Pending = append(snap.Pending, rename)
		}
		c, err := NewCompletion(ctx, db.ScopeMembersCore, snap)
		if err != nil {
			t.Fatal(err)
		}
		changed, err := c.Add([]Change{rename, rename})
		if err != nil || changed == waits {
			t.Errorf("waiting %v: changed %v, %v", waits, changed, err)
		}
		st, differs, err := c.State()
		if err != nil || differs == waits || len(st.Pending) != 1 {
			t.Errorf("waiting %v: differs %v, %d waiting, %v", waits, differs, len(st.Pending), err)
		}
		c.Close()
	}
}

// Errors close the scratch database and are no result.
func TestCompletionErrors(t *testing.T) {
	tc := newCoreCase(t)
	opened := trackScratch(t)
	if _, err := NewCompletion(ctx, db.ScopeMembersCore, nil); err == nil {
		t.Error("no error without a snapshot")
	}
	stop, cancel := context.WithCancel(ctx)
	c, err := NewCompletion(stop, db.ScopeMembersCore, tc.s0)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := c.Add(tc.changes); err == nil {
		t.Error("no error after the end")
	}
	c.Close()
	if _, err := NewCompletion(stop, db.ScopeMembersCore, tc.s0); !errors.Is(err, context.Canceled) {
		t.Errorf("%v, want canceled", err)
	}
	requireClosed(t, opened(), 1)
}
