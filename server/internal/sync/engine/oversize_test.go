package engine

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The tests of this file cover scopes whose state is too large for a snapshot (§11.2,
// issue #533).

// skipped returns the scopes n reports as too large, in the order of their names.
func (n *node) skipped() []db.Scope {
	n.t.Helper()
	list, err := SkippedSnapshots(ctx, n.conn, n.club.Head(), n.dev.ID)
	if err != nil {
		n.t.Fatal(err)
	}
	var out []db.Scope
	for _, k := range list {
		if k.Reason != SkippedTooLarge {
			n.t.Errorf("reason %q of %s", k.Reason, k.Scope)
		}
		out = append(out, k.Scope)
	}
	return out
}

// A scope beyond either limit of §11.2 gets no snapshot, and nothing of it is uploaded. The
// scopes behind it get theirs, and the sync ends without an error.
func TestOversizedScopeDoesNotStopTheSync(t *testing.T) {
	for _, tc := range []struct {
		name string
		text func() string
	}{
		{"plaintext", func() string { return strings.Repeat("a", segment.MaxPlaintext+1) }},
		{"ciphertext", func() string {
			raw := make([]byte, segment.MaxCiphertext+1<<20)
			if _, err := rand.Read(raw); err != nil {
				t.Fatal(err)
			}
			return base64.StdEncoding.EncodeToString(raw)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newNode(t, "a", transport.NewMemory())
			a.create()
			a.member(1, "Erika", "Muster")
			a.transaction("Beitrag")
			a.sync()
			if _, err := a.conn.Exec(`UPDATE members SET comment = ?`, tc.text()); err != nil {
				t.Fatal(err)
			}
			a.eng.SnapshotAge = time.Nanosecond
			rep := a.sync()
			if !slices.Equal(rep.Snapshots, []db.Scope{db.ScopeFinance}) {
				t.Errorf("snapshots %v, want finance", rep.Snapshots)
			}
			if got := a.periodicOf(core, a.dev.ID); len(got) != 0 {
				t.Errorf("snapshots of members.core: %v", got)
			}
			if n := a.count(`SELECT COUNT(*) FROM sync_uploads`); n != 0 {
				t.Errorf("%d files wait for upload", n)
			}
			if got := a.skipped(); !slices.Equal(got, []db.Scope{core}) {
				t.Errorf("reported as too large: %v", got)
			}
		})
	}
}

// oversizedScope returns a device whose state of members.core was too large at the time
// start, while a snapshot of it is due on every sync.
func oversizedScope(t *testing.T) (a *node, start time.Time) {
	t.Helper()
	a = newNode(t, "a", transport.NewMemory())
	a.create()
	a.member(1, "Erika", "Muster")
	a.sync()
	start = time.Now().Add(time.Hour)
	a.eng.Now = func() time.Time { return start }
	a.eng.SnapshotAge = time.Nanosecond
	a.eng.snapshotSize = segment.Limits{Plaintext: 100}
	if rep := a.sync(); len(rep.Snapshots) != 0 || !slices.Equal(a.skipped(), []db.Scope{core}) {
		t.Fatalf("snapshots %v, skipped %v", rep.Snapshots, a.skipped())
	}
	return a, start
}

// restartAt replaces the engine of n as a start of the app at now does. The state fits into
// a snapshot from then on, so that every try shows.
func (n *node) restartAt(now time.Time) {
	n.eng = New(n.conn, n.club, n.tr)
	n.eng.SnapshotAge = time.Nanosecond
	n.eng.Now = func() time.Time { return now }
}

// The device does not read and compress the same state again on every sync, also not after
// a restart. It does after oversizeRetry, and if the clock was set back.
func TestOversizedScopeIsTriedAgainLater(t *testing.T) {
	a, start := oversizedScope(t)
	a.restartAt(start.Add(oversizeRetry - time.Minute))
	for range 2 {
		if rep := a.sync(); len(rep.Snapshots) != 0 || !slices.Equal(a.skipped(), []db.Scope{core}) {
			t.Fatalf("snapshots %v, skipped %v", rep.Snapshots, a.skipped())
		}
	}
	a.restartAt(start.Add(oversizeRetry))
	if rep := a.sync(); !slices.Equal(rep.Snapshots, []db.Scope{core}) || len(a.skipped()) != 0 {
		t.Errorf("after a week: snapshots %v, skipped %v", rep.Snapshots, a.skipped())
	}

	a, start = oversizedScope(t)
	a.restartAt(start.Add(-time.Minute))
	if rep := a.sync(); !slices.Equal(rep.Snapshots, []db.Scope{core}) {
		t.Errorf("with the clock set back: snapshots %v", rep.Snapshots)
	}
}

// It tries again once as many segments were accepted as a snapshot is due for, but not
// before.
func TestOversizedScopeIsTriedAgainAfterSegments(t *testing.T) {
	a, start := oversizedScope(t)
	a.restartAt(start)
	a.eng.SnapshotSegments = 2
	for i := range 3 {
		a.member(i+2, "Max", "Muster")
		rep := a.sync()
		if wrote := slices.Contains(rep.Snapshots, core); wrote != (i == 2) {
			t.Errorf("after %d segments: snapshots %v", i+1, rep.Snapshots)
		}
	}
}

// A final erasure makes a state smaller, so it is tried again at once.
func TestOversizedScopeIsTriedAgainAfterErasure(t *testing.T) {
	openPurgeGate(t)
	mem := transport.NewMemory()
	a, w := newNode(t, "a", mem), newNode(t, "w", mem)
	a.create()
	a.admit(w, acl.RoleBoard)
	syncAll(a, w)
	erika := a.member(1, "Erika", "Musterfrau")
	syncAll(a, w)
	now := time.Now()
	a.eng.Now = func() time.Time { return now }
	a.eng.SnapshotAge = time.Nanosecond
	a.eng.snapshotSize = segment.Limits{Plaintext: 100}
	a.sync()
	a.restartAt(now)
	if rep := a.sync(); len(rep.Snapshots) != 0 || len(a.skipped()) != 1 {
		t.Fatalf("snapshots %v, skipped %v", rep.Snapshots, a.skipped())
	}
	mem.Put(layout.SegmentPath(w.dev.ID, core, 1),
		w.craft(craft{scope: core, seq: 1, ops: []op.Op{purgeOp("members", map[string]any{"id": erika.ID}, hlcAt(now, 0))}}))
	if rep := a.sync(); !slices.Equal(rep.Snapshots, []db.Scope{core}) || len(a.skipped()) != 0 {
		t.Errorf("snapshots %v, skipped %v", rep.Snapshots, a.skipped())
	}
}

// A snapshot of another admin device ends the report.
func TestOversizedScopeWithSnapshotOfAnother(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)
	a.member(1, "Erika", "Muster")
	a.eng.SnapshotAge, b.eng.SnapshotAge = time.Nanosecond, time.Nanosecond
	a.eng.snapshotSize = segment.Limits{Plaintext: 100}
	a.sync()
	if got := a.skipped(); !slices.Equal(got, []db.Scope{core}) {
		t.Fatalf("skipped %v", got)
	}
	if rep := b.sync(); !slices.Equal(rep.Snapshots, []db.Scope{core}) {
		t.Fatalf("b: snapshots %v", rep.Snapshots)
	}
	if rep := a.sync(); len(rep.Snapshots) != 0 || len(a.skipped()) != 0 {
		t.Errorf("snapshots %v, skipped %v", rep.Snapshots, a.skipped())
	}
}

// Only the size is passed over: an error of the database ends the sync, also one while the
// scope is noted.
func TestOversizedScopeKeepsDatabaseErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		limits  segment.Limits
		trigger string
	}{
		"writing the snapshot": {segment.Limits{}, `BEFORE INSERT ON sync_uploads`},
		"noting the scope":     {segment.Limits{Plaintext: 100}, `BEFORE UPDATE OF oversize_at ON sync_scopes`},
	} {
		t.Run(name, func(t *testing.T) {
			a := newNode(t, "a", transport.NewMemory())
			a.create()
			a.member(1, "Erika", "Muster")
			a.sync()
			a.eng.SnapshotAge = time.Nanosecond
			a.eng.snapshotSize = tc.limits
			a.exec(`CREATE TRIGGER fail ` + tc.trigger + ` BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
			a.refresh()
			if _, err := a.eng.Sync(ctx); err == nil || !strings.Contains(err.Error(), "disk full") {
				t.Errorf("error %v, want disk full", err)
			}
			if got := a.skipped(); len(got) != 0 {
				t.Errorf("reported as too large: %v", got)
			}
		})
	}
}

// An approval that needs a new snapshot is refused with the scope and the reason, before
// anything is written. The snapshot stays owed, as none was written.
func TestOversizedScopeStopsApproval(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create()
	a.member(1, "Erika", "Muster")
	a.sync()
	a.exec(`UPDATE sync_streams SET snapshot_owed = 1 WHERE scope = ?`, core)
	a.eng.snapshotSize = segment.Limits{Plaintext: 100}
	plan := func(when string, dry bool) {
		t.Helper()
		a.eng.keys = map[keyRef][]byte{}
		_, err := a.eng.planStart(ctx, a.club.Chain(), core, dry)
		var large *replica.SnapshotTooLargeError
		if !errors.As(err, &large) || large.Scope != core {
			t.Errorf("%s: %v", when, err)
		}
		if got := a.periodicOf(core, a.dev.ID); len(got) != 0 || !a.owed() || a.floor() != "" || a.count(`SELECT COUNT(*) FROM sync_uploads`) != 0 {
			t.Errorf("%s: snapshots %v, owed %v, floor %q", when, got, a.owed(), a.floor())
		}
	}
	// Scopes are planned dry first, and a refusal ends there (scopeStarts).
	plan("dry run", true)
	if got := a.skipped(); !slices.Equal(got, []db.Scope{core}) {
		t.Errorf("a dry run noted %v", got)
	}
	a.eng.snapshotSize = segment.Limits{} // only the note refuses now
	plan("dry run again", true)
	plan("then", false)
	if rep := a.sync(); len(rep.Snapshots) != 0 || !a.owed() {
		t.Errorf("snapshots %v, owed %v", rep.Snapshots, a.owed())
	}

	// The approval tries again as soon as anything changed.
	a.eng.snapshotSize = segment.Limits{}
	a.member(2, "Max", "Muster")
	a.sync()
	a.eng.keys = map[keyRef][]byte{}
	if _, err := a.eng.planStart(ctx, a.club.Chain(), core, false); err != nil || a.owed() || len(a.skipped()) != 0 {
		t.Errorf("after a change: %v, owed %v, skipped %v", err, a.owed(), a.skipped())
	}
}

// wantResumeTooLarge lets n go on with interrupted approvals, which has to fail as
// members.core is too large, and is then reported.
func (n *node) wantResumeTooLarge(when string) {
	n.t.Helper()
	var large *replica.SnapshotTooLargeError
	if err := n.eng.ResumeApprovals(ctx); !errors.As(err, &large) || large.Scope != core {
		n.t.Fatalf("%s: %v", when, err)
	}
	if got := n.skipped(); !slices.Equal(got, []db.Scope{core}) {
		n.t.Errorf("%s: reported as too large: %v", when, got)
	}
}

// An approval that was interrupted and needs a new snapshot does not read and compress the
// state again on every sync either, also if the thresholds ask for no snapshot, and after a
// restart. It does on the first one after a change. Once no approval waits, nothing is
// reported any more.
func TestOversizedScopeWithInterruptedApproval(t *testing.T) {
	t.Parallel()
	interrupted := func(t *testing.T) (a, j *node) {
		a, mem, putBack := gapClub(t)
		putBack()
		j = newNode(t, "j", mem)
		safety := a.request(j, acl.RoleBoard)
		a.exec(`CREATE TRIGGER store_fails BEFORE UPDATE ON sync_issued_checkpoints BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
		if ap, err := a.eng.Approve(ctx, j.dev.ID, safety); ap == nil || err == nil {
			t.Fatalf("approve: %+v, %v", ap, err)
		}
		a.exec(`DROP TRIGGER store_fails`)
		mustDelete(t, mem, layout.SegmentPath(a.dev.ID, core, 4))
		if rep := a.sync(); len(rep.Snapshots) != 0 || len(a.skipped()) != 0 {
			t.Fatalf("a snapshot was due: %v, skipped %v", rep.Snapshots, a.skipped())
		}
		a.eng.snapshotSize = segment.Limits{Plaintext: 100}
		a.wantResumeTooLarge("first")
		if rep := a.sync(); len(rep.Snapshots) != 0 {
			t.Fatalf("snapshots %v", rep.Snapshots)
		}
		// From here on the state fits, so that every try shows.
		a.eng = New(a.conn, a.club, a.tr)
		return a, j
	}
	t.Run("goes on after a change", func(t *testing.T) {
		a, j := interrupted(t)
		for range 2 {
			a.wantResumeTooLarge("unchanged")
			a.sync()
		}
		a.member(5, "Nora", "Muster")
		a.sync()
		if err := a.eng.ResumeApprovals(ctx); err != nil {
			t.Fatalf("after a change: %v", err)
		}
		a.finish(j)
		if rep := j.sync(); len(rep.Incomplete) != 0 || len(a.skipped()) != 0 {
			t.Errorf("incomplete %v, skipped %v", rep.Incomplete, a.skipped())
		}
	})
	t.Run("new device removed", func(t *testing.T) {
		a, j := interrupted(t)
		if _, err := a.club.Revoke(ctx, j.dev.ID, nil); err != nil {
			t.Fatal(err)
		}
		a.sync()
		if got := a.skipped(); len(got) != 0 {
			t.Errorf("reported as too large: %v", got)
		}
	})
}

// A row erased for good after the state was read does not count as known: the next sync
// tries again.
func TestOversizedScopeErasedDuringTheTry(t *testing.T) {
	openPurgeGate(t)
	a := newNode(t, "a", transport.NewMemory())
	a.create()
	a.member(1, "Erika", "Muster")
	a.sync()
	a.eng.SnapshotAge = time.Nanosecond
	a.eng.snapshotSize = segment.Limits{Plaintext: 100}
	erased := 0
	// The last read before the scope is noted is that of a segment at the frontiers, behind
	// the one of the state.
	a.eng.Tr = &readHook{Transport: a.tr, fn: func() {
		if len(a.skipped()) != 0 {
			return
		}
		erased++
		a.exec(`INSERT INTO sync_field_clock (tbl, pk, col, hlc, device_id, purged) VALUES ('members', ?, ?, ?, ?, 1)`,
			op.EncodePK(map[string]any{"id": db.NewID()}), replica.PurgeAll, hlcAt(time.Now(), 0), a.dev.ID)
	}}
	if rep := a.sync(); len(rep.Snapshots) != 0 || erased == 0 || !slices.Equal(a.skipped(), []db.Scope{core}) {
		t.Fatalf("snapshots %v, %d erased, skipped %v", rep.Snapshots, erased, a.skipped())
	}
	a.restartAt(time.Now())
	if rep := a.sync(); !slices.Equal(rep.Snapshots, []db.Scope{core}) {
		t.Errorf("snapshots %v, skipped %v", rep.Snapshots, a.skipped())
	}
}

// Changes below the positions change the state, and no count of segments shows it: after
// own ones were read back, or missing ones of others filled in, it is tried again at once.
func TestOversizedScopeIsTriedAgainAfterChangesBelow(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(t *testing.T) *node{
		"read back": func(t *testing.T) *node { _, a, _, _ := restored(t); return a },
		"filled in": func(t *testing.T) *node { _, _, b, _ := startedLacking(t); return b },
	} {
		t.Run(name, func(t *testing.T) {
			n := prepare(t)
			n.exec(`UPDATE sync_scopes SET oversize_at = ?1, oversize_segments = (SELECT SUM(seq) FROM sync_streams WHERE scope = ?2) WHERE scope = ?2`,
				time.Now().UTC().Format(time.RFC3339), core)
			rep := n.sync()
			if rep.ReadBack+rep.Filled == 0 || !slices.Contains(rep.Snapshots, core) {
				t.Errorf("read back %d, filled %d, snapshots %v, skipped %v", rep.ReadBack, rep.Filled, rep.Snapshots, n.skipped())
			}
		})
	}
}

// Only a device that may write snapshots of the scope reports it.
func TestSkippedSnapshotsFollowTheRole(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleSecretary)
	syncAll(a, b)
	for _, n := range []*node{a, b} {
		n.exec(`UPDATE sync_scopes SET oversize_at = '2026-01-01T00:00:00Z' WHERE scope = ?`, core)
	}
	if got := a.skipped(); !slices.Equal(got, []db.Scope{core}) {
		t.Errorf("a: %v", got)
	}
	if got := b.skipped(); len(got) != 0 {
		t.Errorf("b: %v", got)
	}
}

// TestSnapshotCapacity measures how many members, attendances and bookings fit into a
// snapshot, each alone in its scope, from the size of a sample. Run it with -v for the
// numbers. It fails if a change makes the state so large that a club reaches the limits
// much earlier than in issue #533.
func TestSnapshotCapacity(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create()
	const members, weeks, bookings = 200, 10, 300
	day := time.Date(2026, 1, 5, 18, 0, 0, 0, time.UTC)
	text := func(s string) *string { return &s }
	entries := make([]store.AttendanceEntry, 0, members)
	status := []*string{text(store.AttendancePresent), text(store.AttendanceExcused), text(store.AttendanceUnexcused)}
	for i := range members {
		born := day.AddDate(-10-i%60, i%12, -i%28)
		m, err := a.store.CreateMember(ctx, store.MemberInput{Number: i + 1, FirstName: fmt.Sprintf("Vorname%d", i*7919), LastName: fmt.Sprintf("Nachname%d", i*104729),
			Birthday: &born, Gender: text("female"), EntryDate: &day})
		if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, store.AttendanceEntry{MemberID: m.ID, Status: status[i%len(status)]})
	}
	training, err := a.store.CreateEvent(ctx, store.EventInput{Title: "Training", Category: "training", Start: day, End: day.Add(time.Hour), TimeZone: "UTC", Recurrence: "weekly"})
	if err != nil {
		t.Fatal(err)
	}
	for w := range weeks {
		if err := a.store.SetAttendance(ctx, training.ID, day.AddDate(0, 0, 7*w), entries); err != nil {
			t.Fatal(err)
		}
	}
	for i := range bookings {
		if _, err := a.store.CreateTransaction(ctx, store.TransactionInput{Date: day.AddDate(0, 0, i), Description: fmt.Sprintf("Mitgliedsbeitrag %d", i*7919),
			Amount: float64(i) + 0.5, Type: "income", Category: text("Beiträge")}); err != nil {
			t.Fatal(err)
		}
	}

	tx, err := a.conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, tc := range []struct {
		what, table   string
		scope         db.Scope
		rows, atLeast int
	}{
		{"members", "members", core, members, 20_000},
		{"attendances", "event_attendance", core, members * weeks, 60_000},
		{"bookings", "finance_transactions", db.ScopeFinance, bookings, 20_000},
	} {
		state, err := replica.ReadState(ctx, tx, tc.scope)
		if err != nil {
			t.Fatal(err)
		}
		state.Rows = slices.DeleteFunc(state.Rows, func(r replica.Row) bool { return r.T != tc.table })
		if len(state.Rows) != tc.rows {
			t.Fatalf("%s: %d rows, want %d", tc.what, len(state.Rows), tc.rows)
		}
		plain, err := state.Encode()
		if err != nil {
			t.Fatal(err)
		}
		nonce, err := segment.NewNonce()
		if err != nil {
			t.Fatal(err)
		}
		file, err := segment.Seal(struct{}{}, nonce, plain, make([]byte, 32), a.dev.Sign)
		if err != nil {
			t.Fatal(err)
		}
		byPlain, byCipher := segment.MaxPlaintext/(len(plain)/tc.rows), segment.MaxCiphertext/(len(file)/tc.rows)
		t.Logf("%s: %d bytes each, %d compressed; %d fit into the plaintext, %d into the ciphertext",
			tc.what, len(plain)/tc.rows, len(file)/tc.rows, byPlain, byCipher)
		if got := min(byPlain, byCipher); got < tc.atLeast {
			t.Errorf("only %d %s fit into a snapshot, want at least %d", got, tc.what, tc.atLeast)
		}
	}
}
