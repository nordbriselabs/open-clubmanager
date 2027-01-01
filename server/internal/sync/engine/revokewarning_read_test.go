package engine

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"
)

// After a revocation a file that cannot be read now ends the sync with an error. The
// scopes of the rebuild are kept pending all the same (§17.4), with what was found
// before that file, and what an earlier search found stays.

// syncStopped runs a sync of n that has to end with an error, and returns that.
func (n *node) syncStopped() error {
	n.t.Helper()
	n.refresh()
	rep, err := n.eng.Sync(ctx)
	if err == nil {
		n.t.Fatalf("sync went on: %+v", rep)
	}
	return err
}

// wantHeld checks that every scope j reads is pending for the revocation of b, with
// reason and warning, and that j still has b's member beyond the cutoff.
func wantHeld(t *testing.T, j, b *node, reason string, warning bool) {
	t.Helper()
	rows, may := j.pending(), readable(j.club.Head(), j.dev.ID)
	if len(rows) != len(may) {
		t.Errorf("pending %+v, want %v", rows, may)
	}
	for _, s := range may {
		if r := rows[s]; r.device != b.dev.ID || r.reason != reason || r.warning != warning {
			t.Errorf("pending %s: %+v, want reason %s, warning %v", s, r, reason, warning)
		}
	}
	if n := j.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Cutoff'`); n != 1 {
		t.Errorf("%d members beyond the cutoff, want 1 (nothing reset)", n)
	}
}

func TestRevokedPendingOnReadError(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// club returns b, who is revoked, j, and the file j cannot read.
		club func(t *testing.T) (b, j *node, path string)
	}{
		{"kind streams", func(t *testing.T) (b, j *node, path string) {
			a, b, j := rebuildStreamsClub(t)
			revoke(t, a, b)
			return b, j, a.initialSnapshot(core)
		}},
		{"kind snapshot", func(t *testing.T) (b, j *node, path string) {
			a, b, j, c := rebuildClub(t, false)
			revoke(t, a, b)
			return b, j, c.path
		}},
		{"no checkpoint", func(t *testing.T) (b, j *node, path string) {
			a, b, c, _, _, _ := unpinnedRevocation(t)
			return b, c, a.initialSnapshot(core)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b, j, path := tc.club(t)
			j.eng.Tr = &failingGet{Transport: j.eng.Tr, path: path}
			for range 2 {
				if err := j.syncStopped(); !unreadable(ctx, err) {
					t.Fatalf("%v, want the read error", err)
				}
				wantHeld(t, j, b, StartNoBase, false)
			}
		})
	}
}

// Once the file can be read again, the rebuild is done and nothing stays pending.
func TestRevokedPendingEndsAfterReadError(t *testing.T) {
	t.Parallel()
	a, b, j := rebuildStreamsClub(t)
	first := a.initialSnapshot(core)
	revoke(t, a, b)
	own := ownChange(j)
	tr := j.eng.Tr
	j.eng.Tr = &failingGet{Transport: tr, path: first}
	j.syncStopped()
	wantHeld(t, j, b, StartNoBase, false)
	j.eng.Tr = tr
	wantRebuilt(t, j, j.sync(), first, own)
	if p := j.pending(); len(p) != 0 {
		t.Errorf("pending %+v", p)
	}
}

// A fork found before the file is stored with its warning, also over an earlier reason
// without one.
func TestRevokedForkBeforeReadError(t *testing.T) {
	t.Parallel()
	for _, waits := range []bool{false, true} {
		a, b, j := rebuildStreamsClub(t)
		first := a.initialSnapshot(core)
		revoke(t, a, b)
		j.eng.Tr = &failingGet{Transport: j.eng.Tr, path: first}
		if waits {
			j.syncStopped()
			wantHeld(t, j, b, StartNoBase, false)
		}
		// Older than the first snapshot, so it is looked at first.
		floorConflictX(t, a, 3)
		if err := j.syncStopped(); !unreadable(ctx, err) {
			t.Fatalf("%v, want the read error", err)
		}
		wantHeld(t, j, b, StartFloorHash, true)
	}
}

// A stored warning outlasts a search that cannot read everything.
func TestRevokedWarningKeptOnReadError(t *testing.T) {
	t.Parallel()
	a, b, j := rebuildStreamsClub(t)
	first := a.initialSnapshot(core)
	revoke(t, a, b)
	x := floorConflictX(t, a, 3)
	j.sync()
	wantHeld(t, j, b, StartFloorHash, true)
	before := j.pending()
	// Without the fork, so that only what is stored knows of it.
	if err := a.tr.Delete(ctx, x.path); err != nil {
		t.Fatal(err)
	}
	j.eng.Tr = &failingGet{Transport: j.eng.Tr, path: first}
	for range 2 {
		if err := j.syncStopped(); !unreadable(ctx, err) {
			t.Fatalf("%v, want the read error", err)
		}
		if got := j.pending(); !maps.Equal(got, before) {
			t.Fatalf("pending %+v, want %+v", got, before)
		}
	}
}

// If the state cannot be stored, the sync names both errors. The end of the sync and an
// error of the database are no read errors: they end it and store nothing.
func TestRevokedReadErrorStopped(t *testing.T) {
	t.Parallel()
	a, b, j := rebuildStreamsClub(t)
	first := a.initialSnapshot(core)
	revoke(t, a, b)
	floorConflictX(t, a, 3)
	j.refresh()
	tr := j.eng.Tr
	nothing := func(when string) {
		t.Helper()
		if p := j.pending(); len(p) != 0 {
			t.Errorf("%s: pending %+v", when, p)
		}
	}

	j.exec(`CREATE TRIGGER pending_fails BEFORE INSERT ON sync_rebuild_pending BEGIN SELECT RAISE(ABORT, 'pending broken'); END`)
	j.eng.Tr = &failingGet{Transport: tr, path: first}
	if err := j.syncStopped(); !unreadable(ctx, err) || !strings.Contains(err.Error(), "pending broken") {
		t.Errorf("not stored: %v, want both errors", err)
	}
	nothing("not stored")
	j.exec(`DROP TRIGGER pending_fails`)

	canceled, cancel := context.WithCancel(ctx)
	defer cancel()
	j.eng.Tr = &cancelAt{tr, first, cancel}
	if _, err := j.eng.Sync(canceled); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
	nothing("canceled")

	j.eng.Tr = tr
	repair := j.breakAfter(first)
	if _, err := j.eng.Sync(ctx); err == nil || unreadable(ctx, err) {
		t.Errorf("error of the database: %v", err)
	}
	repair()
	nothing("error of the database")
}
