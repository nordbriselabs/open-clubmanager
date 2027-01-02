package engine

import (
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// What a device records per scope for the mark of ADR 0014, section 5: the type of the
// pinned snapshot, and that all floors were reached once. Nothing uses it yet. What the
// mark itself does is in scopemarked_test.go.

// pinnedTypes returns the recorded types of the pinned member data snapshots of n.
func (n *node) pinnedTypes() string {
	n.t.Helper()
	return n.text(`SELECT COALESCE(group_concat(type), '') FROM sync_pinned_types WHERE scope = 'members.core'`)
}

// allReached reports whether n recorded that the member data reached all floors.
func (n *node) allReached() bool {
	n.t.Helper()
	return n.count(`SELECT COUNT(*) FROM sync_scope_marks WHERE scope = 'members.core' AND floors_reached = 1`) == 1
}

// mark returns the mark of the member data of n, or "".
func (n *node) mark() string {
	n.t.Helper()
	return n.text(`SELECT COALESCE(MAX(mark), '') FROM sync_scope_marks WHERE scope = 'members.core'`)
}

func (n *node) put(path string, raw []byte) { n.tr.(*transport.Memory).Put(path, raw) }

// take removes the file at path and returns it.
func (n *node) take(path string) []byte {
	n.t.Helper()
	raw, err := n.tr.Get(ctx, path)
	if err != nil {
		n.t.Fatal(err)
	}
	if err := n.tr.Delete(ctx, path); err != nil {
		n.t.Fatal(err)
	}
	return raw
}

// The type is recorded from the first bytes with the pinned hash, whether the scope
// starts from them or not, and stays when the file is gone.
func TestPinnedTypeRecorded(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, typ, want string }{
		{"ordinary", segment.SnapshotType, "ordinary"},
		{"unverified, not loaded", segment.UnverifiedSnapshotType, "unverified"},
		{"of a later app", unknownType, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, j := pinnedClub(t)
			c := a.writeSnapshot(core, 1, nil)
			if tc.typ != segment.SnapshotType {
				a.retype(c.path, tc.typ)
			}
			a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
			if got := j.pinnedTypes(); got != "" {
				t.Fatalf("type %q before the first sync", got)
			}
			j.sync()
			if got := j.pinnedTypes(); got != tc.want {
				t.Errorf("type %q, want %q", got, tc.want)
			}
			a.take(c.path)
			j.sync()
			if got := j.pinnedTypes(); got != tc.want {
				t.Errorf("type %q without the file, want %q", got, tc.want)
			}
			if got := j.mark(); got != "" {
				t.Errorf("marked %q", got)
			}
		})
	}

	// The scope started from another base, so nothing else would read the file.
	t.Run("the file comes later", func(t *testing.T) {
		a, j := pinnedClub(t)
		c := a.writeSnapshot(core, 1, nil)
		a.retype(c.path, segment.UnverifiedSnapshotType)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		raw := a.take(c.path)
		r := a.writeSnapshot(core, 2, nil)
		wantStarts(t, j.sync(), ScopeStart{Scope: core, Reason: StartPinnedMissing, Replacement: r.path})
		if got := j.pinnedTypes(); got != "" {
			t.Errorf("type %q without the file", got)
		}
		// Another file at its path says nothing, and one that cannot be read does not
		// stop the sync.
		for _, other := range [][]byte{raw[:len(raw)-1], make([]byte, segment.MaxFile+1)} {
			a.put(c.path, other)
			j.sync()
			if got := j.pinnedTypes(); got != "" {
				t.Errorf("type %q from another file", got)
			}
		}
		a.put(c.path, raw)
		if rep := j.sync(); len(rep.Starts)+len(rep.Rebuilt)+len(rep.Incomplete) != 0 || j.coreBase() != r.path {
			t.Errorf("report %+v, base %s", rep, j.coreBase())
		}
		if got := j.pinnedTypes(); got != "unverified" {
			t.Errorf("type %q, want unverified", got)
		}
	})

	// The file arrives while a sync is running, after that looked for it.
	t.Run("read by a check", func(t *testing.T) {
		a, j := pinnedClub(t)
		c := a.writeSnapshot(core, 1, nil)
		a.retype(c.path, segment.UnverifiedSnapshotType)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		raw := a.take(c.path)
		j.sync()
		defer j.eng.withKeys()()
		en, _ := layout.Parse(c.path)
		if _, issue, err := j.eng.checkSnapshot(ctx, j.club.Chain(), en, raw); err != nil || issue != snapInvalid {
			t.Fatalf("issue %d, %v", issue, err)
		}
		if got := j.pinnedTypes(); got != "unverified" {
			t.Errorf("type %q, want unverified", got)
		}
	})
}

// That all floors were reached is recorded at the end of the first sync in which they
// are, and stays when one is found forked later. For one that is lowered see
// TestFloorsReachedOutlastsLoweredFloor.
func TestFloorsReachedRecorded(t *testing.T) {
	t.Parallel()
	a, j := pinnedClub(t)
	c := a.writeSnapshot(core, 1, nil)
	a.member(4, "Mia", "Muster")
	a.sync()
	fl := map[string]checkpoint.Floor{a.dev.ID: segmentFloor(t, a, 4)}
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, fl))
	path := layout.SegmentPath(a.dev.ID, core, 4)
	raw := a.take(path)
	wantCoreIncomplete(t, j.sync())
	if j.coreBase() != c.path || j.allReached() {
		t.Fatalf("base %s, all floors reached: %v", j.coreBase(), j.allReached())
	}
	a.put(path, raw)
	j.sync()
	wantFloor(t, j, a.dev.ID, 4, true)
	if !j.allReached() {
		t.Error("not recorded although every floor is reached")
	}
	j.exec(`UPDATE sync_checkpoint_floors SET reached_at = NULL, fork_seen_at = '2026-12-01'`)
	wantFloorForkOnly(t, j.sync())
	if !j.allReached() {
		t.Error("a fork found later took it back")
	}
}

// wantFloorForkOnly checks that the run reported members.core incomplete for a fork.
func wantFloorForkOnly(t *testing.T, rep *Report) {
	t.Helper()
	if !slices.Equal(rep.Incomplete, []db.Scope{core}) || len(rep.FloorForks) != 1 {
		t.Errorf("incomplete %v, floor forks %+v", rep.Incomplete, rep.FloorForks)
	}
}

// Without a state, nothing is recorded: the floors of the scope may all be reached, or
// there may be none.
func TestFloorsReachedNeedsState(t *testing.T) {
	t.Parallel()
	a, j := pinnedClub(t)
	deleteSnapshots(t, a, core)
	a.admitPinned(j, acl.RoleBoard, nil)
	wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartNoBase})
	if j.allReached() {
		t.Error("recorded without a state")
	}
	if n := j.count(`SELECT COUNT(*) FROM sync_scope_marks WHERE floors_reached = 1`); n == 0 {
		t.Error("not recorded for the scopes that started")
	}
}

// A rebuild, which deletes the row of sync_scopes, keeps all three. While the scope
// waits for it, that all floors were reached is not recorded.
func TestRebuildKeepsScopeMarks(t *testing.T) {
	t.Parallel()
	a, b, j, c := rebuildClub(t, false)
	if !j.allReached() || j.pinnedTypes() != "ordinary" {
		t.Fatalf("all floors reached: %v, type %q", j.allReached(), j.pinnedTypes())
	}
	files := map[string][]byte{}
	for _, f := range []string{c.path, a.initialSnapshot(core)} {
		files[f] = a.take(f)
	}
	revoke(t, a, b)
	j.exec(`UPDATE sync_scope_marks SET mark = 'other_base', floors_reached = 0 WHERE scope = 'members.core'`)
	j.sync()
	if _, waits := j.pending()[core]; !waits || j.allReached() {
		t.Fatalf("waits for a rebuild: %v, all floors reached: %v", waits, j.allReached())
	}

	j.exec(`UPDATE sync_scope_marks SET floors_reached = 1 WHERE scope = 'members.core'`)
	for path, raw := range files {
		a.put(path, raw)
	}
	// One that is lowered by the revocation or found forked is open after the rebuild.
	j.exec(`UPDATE sync_checkpoint_floors SET reached_at = NULL, fork_seen_at = '2026-12-01' WHERE scope = 'members.core'`)
	if rep := j.sync(); !slices.Contains(rep.Rebuilt, core) {
		t.Fatalf("rebuilt %v", rep.Rebuilt)
	}
	if !j.allReached() || j.mark() != "other_base" || j.pinnedTypes() != "ordinary" {
		t.Errorf("after the rebuild: all floors reached %v, mark %q, type %q", j.allReached(), j.mark(), j.pinnedTypes())
	}
}

// before68 turns the database of n into one from before migration 68.
func (n *node) before68() {
	n.t.Helper()
	n.exec(`DROP TABLE sync_scope_marks`)
	n.exec(`DROP TABLE sync_pinned_types`)
	n.exec(`DROP TABLE sync_start_floors`)
	n.exec(`DROP TABLE sync_snapshot_verdicts`)
	n.exec(`DROP TRIGGER IF EXISTS never_fills`)
	n.exec(`ALTER TABLE sync_scopes DROP COLUMN filled_acl`)
	n.exec(`ALTER TABLE sync_scopes DROP COLUMN fill_gap`)
	n.exec(`ALTER TABLE sync_scopes DROP COLUMN oversize_at`)
	n.exec(`ALTER TABLE sync_scopes DROP COLUMN oversize_segments`)
	n.exec(`ALTER TABLE sync_scopes DROP COLUMN oversize_purges`)
	n.exec(`DELETE FROM goose_db_version WHERE version_id >= 68`)
}

// An existing device is updated: nothing is marked, and what it rests on and which
// floors it reached tell the rest.
func TestUpdateRecordsScopeMarks(t *testing.T) {
	t.Parallel()
	t.Run("rests on the pinned file", func(t *testing.T) {
		a, j := pinnedClub(t)
		c := a.writeSnapshot(core, 1, nil)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		j.sync()
		a.take(c.path)
		j.before68()
		j.reopen()
		if j.pinnedTypes() != "ordinary" || !j.allReached() || j.mark() != "" {
			t.Errorf("type %q, all floors reached %v, mark %q", j.pinnedTypes(), j.allReached(), j.mark())
		}
		if rep := j.sync(); len(rep.Incomplete)+len(rep.Starts)+len(rep.Rebuilt) != 0 {
			t.Errorf("report %+v", rep)
		}
	})

	// An app that does not know the type was the new device. It refused the pinned
	// snapshot and started from a replacement, so the type is not known. It is never
	// called ordinary for that, and read from the file if that is still there.
	t.Run("old app started from a replacement", func(t *testing.T) {
		a, j := pinnedClub(t)
		c := a.writeSnapshot(core, 1, nil)
		a.retype(c.path, segment.UnverifiedSnapshotType)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		r := a.writeSnapshot(core, 2, nil)
		wantStarts(t, j.sync(), ScopeStart{Scope: core, Reason: StartPinnedInvalid, SecurityWarning: true, Replacement: r.path})
		raw := a.take(c.path)
		j.before68()
		j.reopen()
		for range 2 {
			if j.pinnedTypes() != "" || !j.allReached() || j.mark() != "" {
				t.Errorf("type %q, all floors reached %v, mark %q", j.pinnedTypes(), j.allReached(), j.mark())
			}
			j.sync()
		}

		a.put(c.path, raw)
		j.before68()
		j.reopen()
		j.sync()
		if j.pinnedTypes() != "unverified" || j.mark() != "" {
			t.Errorf("type %q, mark %q, want unverified from the file and no mark", j.pinnedTypes(), j.mark())
		}
	})
}

// A backup from an app version without the two tables is restored: it is updated first.
func TestRestoreOlderBackupKeepsPinnedType(t *testing.T) {
	t.Parallel()
	a, j := pinnedClub(t)
	c := a.writeSnapshot(core, 1, nil)
	a.retype(c.path, segment.UnverifiedSnapshotType)
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
	r := a.writeSnapshot(core, 2, nil)
	j.sync()
	backup := j.backupOf()
	editBackup(t, backup, `DROP TABLE sync_scope_marks`, `DROP TABLE sync_pinned_types`, `DROP TABLE sync_start_floors`, `DROP TABLE sync_snapshot_verdicts`,
		`ALTER TABLE sync_scopes DROP COLUMN filled_acl`, `ALTER TABLE sync_scopes DROP COLUMN fill_gap`,
		`ALTER TABLE sync_scopes DROP COLUMN oversize_at`, `ALTER TABLE sync_scopes DROP COLUMN oversize_segments`, `ALTER TABLE sync_scopes DROP COLUMN oversize_purges`,
		`DELETE FROM goose_db_version WHERE version_id >= 68`)
	a.take(c.path)
	j.mustRestore(backup)
	if j.pinnedTypes() != "unverified" || !j.allReached() || j.mark() != "" {
		t.Errorf("type %q, all floors reached %v, mark %q", j.pinnedTypes(), j.allReached(), j.mark())
	}
	if rep := j.sync(); len(rep.Incomplete) != 0 || j.coreBase() != r.path {
		t.Errorf("incomplete %v, base %s", rep.Incomplete, j.coreBase())
	}
}
