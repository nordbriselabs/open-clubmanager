package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// rebuildCase is an admin device c that holds members.core with one purge
// mark (on snapPurged, from the snapshot it joined with) and then rebuilds
// the scope after a revocation from a snapshot that carries that mark and
// two more: on snapActive with a clock newer than c's last verified state,
// on snapLeft with an older one.
type rebuildCase struct {
	a, b, c *node
	markDev string
}

// newRebuildCase builds the case up to the point where c's next sync
// rebuilds members.core.
func newRebuildCase(t *testing.T) *rebuildCase {
	t.Helper()
	openPurgeGate(t)
	mem := transport.NewMemory()
	rc := &rebuildCase{a: newNode(t, "a", mem), b: newNode(t, "b", mem), c: newNode(t, "c", mem)}
	rc.markDev = newNode(t, "w", transport.NewMemory()).dev.ID
	a, b, c := rc.a, rc.b, rc.c
	a.create()

	sc, read := newScratch(t, rc.markDev, time.Now().Add(-time.Minute))
	purge := func(id string) {
		sc.apply(replica.Change{T: "members", PK: map[string]any{"id": id}, Clock: sc.clock(),
			Set: map[string]any{"deleted_at": "2027-03-01T10:00:00.000Z"}, Purge: []string{replica.PurgeAll}})
	}
	sc.member(snapLeft, 1, "Ausgetreten", "2025-01-01")
	sc.member(snapActive, 2, "Aktiv", nil)
	sc.member(snapPurged, 3, "Geloescht", nil)
	purge(snapPurged)
	held := read(db.ScopeMembersCore)
	purge(snapLeft) // older than anything c verifies later
	sc.base = time.Now().Add(time.Hour)
	purge(snapActive) // newer
	later := read(db.ScopeMembersCore)

	putSnapshot(t, mem, a, db.ScopeMembersCore, held)
	a.admit(b, acl.RoleBoard)
	a.admit(c, acl.RoleBoard)
	b.sync()
	c.sync()
	if n := c.count(`SELECT COUNT(*) FROM sync_field_clock WHERE col = '*' AND purged = 1`); n != 1 {
		t.Fatalf("c holds %d purge marks before the rebuild, want 1", n)
	}

	// c verifies and applies a segment of a: its last verified state, between
	// the two other marks.
	a.member(11, "Verifiziert", "Stand")
	a.sync()
	c.sync()
	// c writes a change of its own and applies a segment of b that a never
	// sees; a then revokes b with a cutoff before it. Both carry a clock
	// beyond every mark, b's as a compromised device would set it: neither
	// counts as verified, or every mark not received would look older.
	c.setHLC(futureMS(3*time.Hour), 0)
	c.member(12, "Eigene", "Aenderung")
	c.sync()
	b.setHLC(futureMS(3*time.Hour), 0)
	b.member(10, "Nach", "Stichtag")
	b.sync()
	c.sync()
	if _, err := a.club.Revoke(ctx, b.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	// The snapshot c rebuilds from replaces the one it joined with.
	putSnapshot(t, mem, a, db.ScopeMembersCore, later)
	return rc
}

// entries returns c's snapshot entries of members by member id.
func (rc *rebuildCase) entries(t *testing.T) map[string]PurgeEntry {
	t.Helper()
	out := map[string]PurgeEntry{}
	for _, e := range purgeListOf(t, rc.c) {
		if e.Source == replica.PurgeSourceSnapshot && e.Table == "members" && len(e.Members) == 1 {
			out[e.Members[0].ID] = e
		}
	}
	return out
}

func (rc *rebuildCase) check(t *testing.T, got map[string]PurgeEntry, id string, notReceived bool, order string) {
	t.Helper()
	e, ok := got[id]
	if !ok {
		t.Errorf("%s: not listed", id)
		return
	}
	if e.Author != rc.a.dev.ID || e.PurgeDevice != rc.markDev || e.Scope != db.ScopeMembersCore {
		t.Errorf("%s: %+v", id, e)
	}
	if e.NotReceived != notReceived || e.ClockVsVerified != order || e.Warning != notReceived {
		t.Errorf("%s: not received %v, clock %q, warning %v; want %v, %q", id, e.NotReceived, e.ClockVsVerified, e.Warning, notReceived, order)
	}
}

// rebuild syncs c, which must rebuild members.core.
func (rc *rebuildCase) rebuild(t *testing.T) {
	t.Helper()
	rep := rc.c.sync()
	if !strings.Contains(strings.Join(scopeNames(rep.Rebuilt), ","), string(db.ScopeMembersCore)) {
		t.Fatalf("c did not rebuild members.core: %+v", rep.Rebuilt)
	}
	if n := rc.c.count(`SELECT COUNT(*) FROM sync_rebuild_marks`); n != 0 {
		t.Errorf("%d copies left after the rebuild", n)
	}
}

func scopeNames(scopes []db.Scope) []string {
	out := make([]string, len(scopes))
	for i, s := range scopes {
		out[i] = string(s)
	}
	return out
}

// A rebuild from a snapshot compares its purge marks with the copy of the
// marks c held before the rebuild, never with the rebuilt state (which holds
// all of them): the mark c held does not warn; every other one does,
// whatever its clock and whether its member left, saying whether the clock
// is newer or older than c's last verified state (ADR 0004 section 2.1,
// "Rebuild and return"). Everything is taken over all the same.
func TestRebuildComparesSnapshotMarksWithCopy(t *testing.T) {
	rc := newRebuildCase(t)
	rc.rebuild(t)
	got := rc.entries(t)
	if len(got) != 3 {
		t.Fatalf("entries: %+v", got)
	}
	rc.check(t, got, snapPurged, false, "")
	rc.check(t, got, snapActive, true, replica.ClockNewer)
	rc.check(t, got, snapLeft, true, replica.ClockOlder)
	if n := rc.c.count(`SELECT COUNT(*) FROM sync_field_clock WHERE col = '*' AND purged = 1`); n != 3 {
		t.Errorf("c holds %d purge marks after the rebuild, want 3", n)
	}
	if n := rc.c.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Stichtag'`); n != 0 {
		t.Error("the segment beyond the cutoff survived the rebuild")
	}
}

// Fail closed: if the copy is missing or unreadable when the rebuild
// compares, every mark of the snapshot warns, also the one c held.
func TestRebuildWithoutCopyWarnsEveryMark(t *testing.T) {
	for name, trigger := range map[string]string{
		"missing": `CREATE TRIGGER copy_lost AFTER INSERT ON sync_rebuild_marks BEGIN
			DELETE FROM sync_rebuild_marks WHERE scope = NEW.scope; END`,
		"damaged": `CREATE TRIGGER copy_damaged AFTER INSERT ON sync_rebuild_marks BEGIN
			UPDATE sync_rebuild_marks SET marks = 'damaged' WHERE scope = NEW.scope; END`,
	} {
		t.Run(name, func(t *testing.T) {
			rc := newRebuildCase(t)
			rc.c.exec(trigger)
			rc.rebuild(t)
			got := rc.entries(t)
			for _, id := range []string{snapPurged, snapActive, snapLeft} {
				rc.check(t, got, id, true, replica.ClockUnknown)
			}
		})
	}
}

// If the copy cannot be written, the rebuild stops before it resets
// anything; the next sync rebuilds with the copy.
func TestRebuildCopyErrorResetsNothing(t *testing.T) {
	rc := newRebuildCase(t)
	c := rc.c
	before := c.dump()
	c.exec(`CREATE TRIGGER copy_fails BEFORE INSERT ON sync_rebuild_marks BEGIN SELECT RAISE(ABORT, 'copy broken'); END`)
	c.refresh()
	if _, err := c.eng.Sync(ctx); err == nil || !strings.Contains(err.Error(), "copy broken") {
		t.Fatalf("sync: %v", err)
	}
	if after := c.dump(); after != before {
		t.Errorf("state changed by the failed rebuild:\n%s\nwant\n%s", after, before)
	}
	if n := c.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Stichtag'`); n != 1 {
		t.Error("the failed rebuild reset members.core")
	}
	if n := c.count(`SELECT COUNT(*) FROM sync_field_clock WHERE col = '*' AND purged = 1`); n != 1 {
		t.Errorf("c holds %d purge marks after the failed rebuild, want 1", n)
	}
	if st, seq := c.stream(rc.b.dev.ID, db.ScopeMembersCore); st != StatusOK || seq != 1 {
		t.Errorf("b's stream %s at %d after the failed rebuild", st, seq)
	}
	if got := len(rc.entries(t)); got != 1 {
		t.Errorf("%d entries after the failed rebuild, want the one of joining", got)
	}

	c.exec(`DROP TRIGGER copy_fails`)
	rc.rebuild(t)
	got := rc.entries(t)
	rc.check(t, got, snapPurged, false, "")
	rc.check(t, got, snapActive, true, replica.ClockNewer)
	rc.check(t, got, snapLeft, true, replica.ClockOlder)
}
