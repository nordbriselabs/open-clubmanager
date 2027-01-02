package engine

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// The tests of this file cover void and invalid segments below the positions of a device
// that looks for missing changes (fillbelow.go), and what an approval reports about it.

// Without a sync before it, an approval finds a void segment below the base as well. It is
// recorded before a snapshot is chosen: the one that covers it has no proof, so there is no
// start.
func TestFillBeforeApprovalRecordsVoids(t *testing.T) {
	t.Parallel()
	c, e, _, from := lateVoid(t)
	// A later one covers segment 4, which is known to be void, so it needs a proof anyway.
	for _, p := range c.r.snapshotsBy(core, c.r.dev.ID) {
		if p != from {
			c.remove(p)
		}
	}
	if sc, err := e.startOf(core, e.club.Chain()); !errors.Is(err, ErrSnapshotUnchecked) {
		t.Errorf("entry %+v, %v, want ErrSnapshotUnchecked", sc, err)
	}
	if got := e.voids(c.w, core); got != "2-2 no_write,4-4 no_write" {
		t.Errorf("void segments %q", got)
	}
}

// Void segments are recorded without the file of the base too, so that nothing vouches for
// what covers them once their own file is gone.
func TestFillRecordsVoidsWithoutTheBase(t *testing.T) {
	t.Parallel()
	c, e, _, from := lateVoid(t)
	c.remove(from)
	e.sync()
	e.restart()
	if got := e.voids(c.w, core); got != "2-2 no_write,4-4 no_write" {
		t.Errorf("void segments %q", got)
	}
	c.remove(c.path(2))
	if got := c.voidSnapshot(e, 1, nil, c.at(5)); got != snapUnchecked {
		t.Errorf("issue %d, want unchecked", got)
	}
}

// If the find cannot be stored, the next sync looks again, although the file it waited for
// did not change since.
func TestFillLooksAgainAfterAnError(t *testing.T) {
	t.Parallel()
	c, e, _, from := lateVoid(t)
	c.remove(from)
	e.exec(`CREATE TRIGGER fail BEFORE INSERT ON sync_void_runs BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	e.refresh()
	if _, err := e.eng.Sync(ctx); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("sync: %v", err)
	}
	if st := e.filled(); !st.gap {
		t.Errorf("%+v after the error, want a gap", st)
	}
	e.exec(`DROP TRIGGER fail`)
	e.sync()
	if got := e.voids(c.w, core); got != "2-2 no_write,4-4 no_write" {
		t.Errorf("void segments %q", got)
	}
}

// An invalid segment below the base ends the stream before it: nothing above it is taken,
// and nothing is missing.
func TestFillStopsAtAnInvalidSegment(t *testing.T) {
	t.Parallel()
	c, e, _, _ := lateInvalid(t)
	e.exec(`UPDATE sync_scopes SET filled_acl = ''`)
	if rep := e.sync(); rep.Filled != 0 || e.has("m2") || e.has("m3") {
		t.Errorf("filled %d, m2 %v, m3 %v", rep.Filled, e.has("m2"), e.has("m3"))
	}
	if st := e.filled(); !st.done || st.gap {
		t.Errorf("%+v, want looked at without a gap", st)
	}
	c.want(e, 5, "4-4 no_write", 1, 5)
}

// An invalid segment that is remembered ends the stream too while it cannot be read or
// judged, below whatever base it was found.
func TestFillStopsAtARememberedInvalidSegment(t *testing.T) {
	t.Parallel()
	const present, other = `(SELECT hash FROM sync_scopes WHERE scope = 'members.core')`, `'another base'`
	for _, tc := range []struct {
		name, below, base string
		remove            int // 0: no file
	}{
		{"its file is missing", "xc", present, 2},
		{"found below another base", "xc", other, 2},
		{"a file above it is missing", "xcc", present, 3},
		{"its version is not here", "lc", present, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, e, _, _ := lateBelow(t, tc.below)
			e.exec(`INSERT INTO sync_base_invalid (scope, base_hash, device_id, seq) VALUES (?, `+tc.base+`, ?, 2)`, core, c.w.dev.ID)
			putBack := func() {}
			if tc.remove != 0 {
				putBack = c.remove(c.path(tc.remove))
			}
			e.exec(`UPDATE sync_scopes SET filled_acl = ''`)
			for range 2 {
				if n := e.fill(); n != 0 || e.has("m3") || e.has("m4") {
					t.Errorf("filled %d, m3 %v, m4 %v", n, e.has("m3"), e.has("m4"))
				}
				if st := e.filled(); !st.done || !st.gap {
					t.Errorf("%+v, want looked at with a gap", st)
				}
				e.restart()
			}
			putBack()
			if n := e.fill(); n != 0 || e.filled().gap != (tc.remove == 0) {
				t.Errorf("filled %d with the file, %+v", n, e.filled())
			}
		})
	}
}

// An approval that took missing changes reports them, also if it fails after that: an
// erasure among them has to leave the WAL (ADR 0004 section 2.2).
func TestFillInApprovalReported(t *testing.T) {
	t.Parallel()
	for _, fails := range []bool{false, true} {
		t.Run(fmt.Sprintf("fails %v", fails), func(t *testing.T) {
			t.Parallel()
			_, _, b, _ := startedLacking(t)
			if b.eng.TakeFilled() {
				t.Fatal("reported before")
			}
			if fails {
				b.eng.Tr = &failingCreate{Transport: b.tr, fail: "snapshots/"}
			}
			_, err := b.startOf(core, b.club.Chain())
			if (err != nil) != fails || !b.hasMember(2) {
				t.Fatalf("%v, member 2 %v", err, b.hasMember(2))
			}
			if !b.eng.TakeFilled() || b.eng.TakeFilled() {
				t.Error("not reported exactly once")
			}
			b.eng.Tr = b.tr
			b.mustStart(core)
			if b.eng.TakeFilled() {
				t.Error("reported although nothing was taken")
			}
		})
	}
}
