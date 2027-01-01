package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// Who vouches for a position that may come from the snapshot a scope started from
// (§8.4, "Floors of earlier approvals").

// startedFrom returns a club in which j started from a snapshot of a that covers b's
// stream up to 2.
func startedFrom(t *testing.T) (a, b, j *node) {
	t.Helper()
	a, _, b, j, c := cutoffClub(t)
	if _, err := a.eng.Approve(ctx, j.dev.ID, a.request(j, acl.RoleBoard)); err != nil {
		t.Fatal(err)
	}
	a.finish(j)
	j.sync()
	if _, seq := j.stream(b.dev.ID, core); j.coreBase() != c.path || seq != 2 {
		t.Fatalf("base %s, b's stream at %d", j.coreBase(), seq)
	}
	return a, b, j
}

// The header of the base decides what it covers, and for a base this device proved what
// the proof rests on. What is stored counts only without the file. A position that is
// not known to come from the base is this device's own.
func TestVerifiedFloorsVoucher(t *testing.T) {
	t.Parallel()
	a, b, j := startedFrom(t)
	readable := j.eng.Tr
	offline := &failingGet{Transport: readable, path: j.coreBase()}
	at2, at9 := `{"`+b.dev.ID+`":2}`, `{"`+b.dev.ID+`":9}`
	for _, tc := range []struct {
		name, accepted, stored string
		tr                     transport.Transport
		base                   bool // the author of the base vouches for position 2
	}{
		{"accepted", "accepted", at2, readable, true},
		{"accepted, stored too low", "accepted", `{}`, readable, true},
		{"accepted, stored too high", "accepted", at9, readable, true},
		{"accepted, not stored", "accepted", "", readable, true},
		{"not known how, stored too low", "", `{}`, readable, true},
		{"unproven, stored too low", "unproven", `{}`, readable, true},
		{"proven by this device", "proven", `{}`, readable, false},
		{"proven, resting on the base", "proven", at2, readable, true},
		{"accepted, file not readable", "accepted", at2, offline, true},
		{"accepted, stored too low, file not readable", "accepted", `{}`, offline, false},
		{"accepted, not stored, file not readable", "accepted", "", offline, false},
	} {
		j.exec(`UPDATE sync_scopes SET accepted = NULLIF(?, ''), assumed = NULLIF(?, '') WHERE scope = ?`, tc.accepted, tc.stored, core)
		j.eng.Tr = tc.tr
		// At 3 this device read the stream beyond the base.
		for seq, base := range map[uint64]bool{2: tc.base, 3: false} {
			hash := "x"
			f, err := j.eng.verifiedFloors(ctx, core, map[string]segment.Frontier{b.dev.ID: {Seq: seq, Hash: &hash}})
			if err != nil {
				t.Errorf("%s: %v", tc.name, err)
				continue
			}
			want, other := j.dev.ID, a.dev.ID
			if base {
				want, other = other, want
			}
			if f.pos[b.dev.ID].Seq != seq || f.by[want][b.dev.ID].Seq != seq || f.by[other][b.dev.ID].Seq != 0 {
				t.Errorf("%s: position %d, author of the base vouches %v, want %v", tc.name, seq, !base, base)
			}
		}
	}
}

// A base that cannot be read now does not stop an approval that has a newer snapshot to
// start from. This device read b's stream itself and goes on vouching for it.
func TestApproveBaseUnreadable(t *testing.T) {
	t.Parallel()
	a, x, b, _, c := cutoffClub(t)
	mem := a.tr.(*transport.Memory)
	x.sync()
	if x.coreBase() == c.path {
		t.Fatal("the base is the newest snapshot")
	}
	x.exec(`UPDATE sync_scopes SET assumed = NULL WHERE scope = ?`, core)
	x.eng.Tr = &failingGet{Transport: mem, path: x.coreBase()}
	sc := x.approves(mem).Scopes[core]
	wantPinned(t, mem, sc, c.path)
	wantIssued(t, sc, b.dev.ID, segmentFloor(t, b, 2))
	if n := x.count(`SELECT COUNT(*) FROM sync_start_floors WHERE scope = ? AND device_id = ? AND author = ? AND seq = 2`, core, b.dev.ID, x.dev.ID); n != 1 {
		t.Errorf("not recorded as read by x: %s", x.startFloors())
	}
}

// If this device vouched for a made-up position because its base could not be read, that
// stays so once it can be: removing the author of the base does not help, removing the
// device of the stream does (§8.4, "Limits" and "Ways out of a refused approval").
func TestApproveBaseUnreadableWayOut(t *testing.T) {
	t.Parallel()
	a, b, j, mem, fr := madeUpBase(t)
	low, first := segmentFloor(t, b, 1), a.frontiers(core)[b.dev.ID].Hash
	// A newer snapshot than the base to start from.
	a.sealSnapshot(core, hlcAt(time.Now().Add(time.Minute), 0), nil, fr)
	j.exec(`UPDATE sync_scopes SET assumed = NULL WHERE scope = ?`, core)
	j.eng.Tr = &failingGet{Transport: mem, path: j.coreBase()}
	j.approves(mem)
	j.eng.Tr = mem
	// Another approval, with the file, does not take the word back.
	j.approves(mem)
	if n := j.count(`SELECT COUNT(*) FROM sync_start_floors WHERE device_id = ? AND author = ? AND seq = 1000`, b.dev.ID, j.dev.ID); n != 1 {
		t.Fatalf("j does not vouch for the position: %s", j.startFloors())
	}
	// As after going back to a backup from before that base.
	j.exec(`UPDATE sync_streams SET seq = 1, hash = ? WHERE device_id = ? AND scope = ?`, *first, b.dev.ID, core)
	j.revokes(a)
	j.wantNotApproved(mem, ErrSnapshotGap)
	j.revokes(b)
	wantIssued(t, j.approves(mem).Scopes[core], b.dev.ID, low)
}

// The end of the approval and an error of the database still stop it.
func TestVerifiedFloorsStopped(t *testing.T) {
	t.Parallel()
	_, _, j := startedFrom(t)
	mem := j.eng.Tr
	for _, stored := range []string{"", "{}"} {
		j.exec(`UPDATE sync_scopes SET assumed = NULLIF(?, '') WHERE scope = ?`, stored, core)
		canceled, cancel := context.WithCancel(ctx)
		j.eng.Tr = &cancelAt{mem, j.coreBase(), cancel}
		if _, err := j.eng.verifiedFloors(canceled, core, nil); !errors.Is(err, context.Canceled) {
			t.Errorf("stored %q: %v", stored, err)
		}
		cancel()
	}
	j.eng.Tr = mem
	j.exec(`UPDATE sync_scopes SET assumed = 'broken' WHERE scope = ?`, core)
	if _, err := j.eng.verifiedFloors(ctx, core, nil); err == nil {
		t.Error("a broken record passed")
	}
}
