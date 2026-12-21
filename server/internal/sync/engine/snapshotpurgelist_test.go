package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// Synthetic member ids of the snapshot purge tests.
const (
	snapLeft    = "0190f0a0-0000-7000-8000-000000000101" // exit date in the past
	snapActive  = "0190f0a0-0000-7000-8000-000000000102" // no exit date
	snapPurged  = "0190f0a0-0000-7000-8000-000000000103" // purged members row
	snapUnknown = "0190f0a0-0000-7000-8000-000000000104" // not in members.core
)

// snapshotsWithMarks builds, on a database outside the club and with the
// real applier, the states of members.core and members.bank that carry
// purge marks, and puts them into the folder as snapshots by the admin a.
// The marks carry clocks of markDev, the device the snapshots claim wrote
// the purges. The snapshots are older than a's initial snapshots, so a
// joining device takes them over. It returns the clocks of the marks by
// member id (members.core mark on snapPurged, members.bank marks on the
// others).
func snapshotsWithMarks(t *testing.T, mem *transport.Memory, a *node, markDev string) map[string]string {
	t.Helper()
	sc, read := newScratch(t, markDev, time.Now().Add(-time.Minute))
	marks := map[string]string{}
	purge := func(table string, pk map[string]any, id string) {
		c := sc.clock()
		marks[id] = c.HLC
		sc.apply(replica.Change{T: table, PK: pk, Clock: c, Set: map[string]any{"deleted_at": "2027-03-01T10:00:00.000Z"}, Purge: []string{replica.PurgeAll}})
	}
	sc.member(snapLeft, 1, "Ausgetreten", "2025-01-01")
	sc.member(snapActive, 2, "Aktiv", nil)
	sc.member(snapPurged, 3, "Geloescht", nil)
	purge("members", map[string]any{"id": snapPurged}, snapPurged)
	core := read(db.ScopeMembersCore)
	// The bank details of a member that the members.core snapshot does not
	// hold: the row needs its member here, but only in members.bank.
	sc.member(snapUnknown, 4, "Unbekannt", nil)
	for _, id := range []string{snapLeft, snapActive, snapUnknown} {
		sc.bank(id)
		purge("member_bank_details", map[string]any{"member_id": id}, id)
	}
	bank := read(db.ScopeMembersBank)
	for _, st := range []struct {
		scope db.Scope
		state *replica.Snapshot
	}{{db.ScopeMembersCore, core}, {db.ScopeMembersBank, bank}} {
		if !st.state.HasPurges() {
			t.Fatalf("%s: snapshot without purge marks", st.scope)
		}
		putSnapshot(t, mem, a, st.scope, st.state)
	}
	return marks
}

// putSnapshot seals state as a snapshot of scope by the admin a and puts it
// into the folder. It is older than a's initial snapshots, so a joining
// device takes it over.
func putSnapshot(t *testing.T, mem *transport.Memory, a *node, scope db.Scope, state *replica.Snapshot) {
	t.Helper()
	plain, err := state.Encode()
	if err != nil {
		t.Fatal(err)
	}
	key, err := a.club.ScopeKey(ctx, scope, 1)
	if err != nil {
		t.Fatal(err)
	}
	nonce, _ := segment.NewNonce()
	hdr := segment.SnapshotHeader{Type: segment.SnapshotType, ClubID: a.club.Genesis().ClubID, DeviceID: a.dev.ID,
		Scope: scope, Streams: map[string]segment.Frontier{}, Epoch: 1, ACLVersion: 1,
		Schema: segment.SchemaVersion, Nonce: nonce, HLC: "000000000001-0000"}
	data, err := segment.Seal(hdr, nonce, plain, key, a.dev.Sign)
	if err != nil {
		t.Fatal(err)
	}
	mem.Put(layout.SnapshotPath(scope, 1, hdr.HLC, a.dev.ID), data)
}

// scratch builds snapshot states on a database outside the club with the
// real applier.
type scratch struct {
	t    *testing.T
	ap   *replica.Applier
	base time.Time
	n    int
	dev  string
}

// clock returns the next clock of the scratch device.
func (s *scratch) clock() replica.Clock {
	s.n++
	return replica.Clock{Epoch: 1, HLC: hlcAt(s.base, s.n), Device: s.dev}
}

// newScratch opens a scratch database; changes get clocks of dev, counting
// up from base. The returned function reads the state of a scope. The
// transaction is rolled back when the test ends.
func newScratch(t *testing.T, dev string, base time.Time) (*scratch, func(db.Scope) *replica.Snapshot) {
	t.Helper()
	sn := newNode(t, "scratch", transport.NewMemory())
	tx, err := sn.conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tx.Rollback() })
	s := &scratch{t: t, ap: replica.NewApplier(ctx, tx), base: base, dev: dev}
	read := func(scope db.Scope) *replica.Snapshot {
		t.Helper()
		st, err := replica.ReadState(ctx, tx, scope)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	return s, read
}

func (s *scratch) apply(ch replica.Change) {
	s.t.Helper()
	if res, err := s.ap.Apply(ch); err != nil || res.Pending != "" {
		s.t.Fatalf("apply %s: %+v, %v", ch.T, res, err)
	}
}

func (s *scratch) member(id string, number int64, last string, exit any) {
	s.t.Helper()
	s.apply(replica.Change{T: "members", PK: map[string]any{"id": id}, Clock: s.clock(), Set: map[string]any{"id": id,
		"number": number, "first_name": "Synth", "last_name": last, "exit_date": exit, "created_at": "2026-01-01T00:00:00.000Z"}})
}

func (s *scratch) bank(id string) {
	s.t.Helper()
	s.apply(replica.Change{T: "member_bank_details", PK: map[string]any{"member_id": id}, Clock: s.clock(),
		Set: map[string]any{"member_id": id, "iban": "DE02120300000000202051"}})
}

// bankPurge returns a purge of the bank details of member id with clock clk.
func bankPurge(id string, clk replica.Clock) replica.Change {
	return replica.Change{T: "member_bank_details", PK: map[string]any{"member_id": id}, Clock: clk,
		Set: map[string]any{"deleted_at": "2027-03-01T10:00:00.000Z"}, Purge: []string{replica.PurgeAll}}
}

// A snapshot can carry a purge in its pending part instead of as a row mark:
// the load puts it into sync_pending and the retry right after applies it,
// so no purge op is ever seen for it. It is listed like a mark, with the
// snapshot as source and author and the clock of the change; an honest
// snapshot carries an applied purge as a row mark, so it is always
// suspicious (admin devices warn). The member comes from the key; the row
// is known only when the purge was applied to a row in its table.
func TestSnapshotPendingPurgeListedOnJoin(t *testing.T) {
	openPurgeGate(t)
	mem := transport.NewMemory()
	a, r, tr := newNode(t, "a", mem), newNode(t, "r", mem), newNode(t, "t", mem)
	markDev := newNode(t, "w", transport.NewMemory()).dev.ID
	a.create()

	sc, read := newScratch(t, markDev, time.Now().Add(-time.Minute))
	sc.member(snapLeft, 1, "Ausgetreten", "2025-01-01")
	sc.member(snapActive, 2, "Aktiv", nil)
	core := read(db.ScopeMembersCore)
	// The bank details of the active member are in the snapshot unmarked;
	// the purges of them and of the (absent) bank details of the member who
	// left wait in the pending part.
	sc.bank(snapActive)
	bank := read(db.ScopeMembersBank)
	if bank.HasPurges() {
		t.Fatal("bank state already carries a purge mark")
	}
	applied, waiting := bankPurge(snapActive, sc.clock()), bankPurge(snapLeft, sc.clock())
	bank.Pending = append(bank.Pending, applied, waiting)
	putSnapshot(t, mem, a, db.ScopeMembersCore, core)
	putSnapshot(t, mem, a, db.ScopeMembersBank, bank)

	a.admit(r, acl.RoleBoard)
	a.admit(tr, acl.RoleTreasurer)
	r.sync()
	tr.sync()

	for _, n := range []*node{r, tr} {
		admin := n.club.Head().IsAdmin(n.dev.ID)
		if admin != (n == r) {
			t.Fatalf("%s: admin %v", n.name, admin)
		}
		list := purgeListOf(t, n)
		if len(list) != 2 {
			t.Errorf("%s: %d entries, want 2: %+v", n.name, len(list), list)
		}
		for _, wt := range []struct {
			ch    replica.Change
			id    string
			known bool
		}{{applied, snapActive, true}, {waiting, snapLeft, false}} {
			e := findPurge(list, "member_bank_details", wt.id)
			if e == nil {
				t.Errorf("%s: no entry for %s", n.name, wt.id)
				continue
			}
			if e.Source != replica.PurgeSourceSnapshot || e.Scope != db.ScopeMembersBank || e.Author != a.dev.ID ||
				e.PurgeDevice != markDev || e.HLC != wt.ch.Clock.HLC || e.RowKnown != wt.known ||
				len(e.Members) != 1 || !e.Members[0].Known {
				t.Errorf("%s: %s: %+v, want row known %v", n.name, wt.id, *e, wt.known)
			}
			// Suspicious even for the member who left: fail closed.
			if !e.Suspicious || e.Warning != admin {
				t.Errorf("%s: %s: suspicious %v, warning %v (admin %v)", n.name, wt.id, e.Suspicious, e.Warning, admin)
			}
		}
		// The purge was applied all the same; the other one still waits.
		if row := n.rows(`SELECT COUNT(*) AS n FROM member_bank_details WHERE iban IS NULL AND deleted_at IS NOT NULL`); row != "n=1 \n" {
			t.Errorf("%s: purged bank details %s", n.name, row)
		}
		if c := n.count(`SELECT COUNT(*) FROM sync_pending WHERE scope = ?`, db.ScopeMembersBank); c != 1 {
			t.Errorf("%s: %d pending bank changes, want the purge of the absent row", n.name, c)
		}
	}
}

// A mark whose clock lies in the future is compared at this device's
// present: a member with an exit date still ahead has not left, so the
// mark is suspicious even though its date is after the exit date.
func TestSnapshotFutureMarkComparedAtNow(t *testing.T) {
	openPurgeGate(t)
	mem := transport.NewMemory()
	a, r := newNode(t, "a", mem), newNode(t, "r", mem)
	a.create()

	sc, read := newScratch(t, a.dev.ID, time.Now().Add(-time.Minute))
	exit := time.Now().AddDate(0, 0, 30).Format(time.DateOnly)
	sc.member(snapActive, 1, "Kuendigt", exit)
	core := read(db.ScopeMembersCore)
	sc.bank(snapActive)
	sc.base = time.Now().AddDate(0, 0, 60)
	future := sc.clock()
	sc.apply(bankPurge(snapActive, future))
	bank := read(db.ScopeMembersBank)
	putSnapshot(t, mem, a, db.ScopeMembersCore, core)
	putSnapshot(t, mem, a, db.ScopeMembersBank, bank)

	a.admit(r, acl.RoleBoard)
	r.sync()
	e := findPurge(purgeListOf(t, r), "member_bank_details", snapActive)
	if e == nil || e.HLC != future.HLC || !e.RowKnown {
		t.Fatalf("entry: %+v", e)
	}
	if !e.Suspicious || !e.Warning {
		t.Errorf("mark dated after a planned exit: suspicious %v, warning %v", e.Suspicious, e.Warning)
	}
}

// A device that joins and takes over snapshots with purge marks lists every
// mark with table, snapshot author, the clock of the mark (HLC and device)
// and the member, resolved against members.core after the takeover (ADR 0004
// section 2.1, "Purge marks taken over from a snapshot"). Admin devices warn
// about a mark whose member has neither left before the mark's date nor a
// tombstone, or is unknown; a device without rw on admin lists without
// warning. The warning changes nothing that is taken over.
func TestSnapshotPurgeMarksListedOnJoin(t *testing.T) {
	openPurgeGate(t)
	mem := transport.NewMemory()
	a, r, tr := newNode(t, "a", mem), newNode(t, "r", mem), newNode(t, "t", mem)
	markDev := newNode(t, "w", transport.NewMemory()).dev.ID
	a.create()
	marks := snapshotsWithMarks(t, mem, a, markDev)
	a.admit(r, acl.RoleBoard)
	a.admit(tr, acl.RoleTreasurer)
	r.sync()
	tr.sync()

	type want struct {
		table  string
		scope  db.Scope
		member string
		known  bool // the member, and with it the row
		warn   bool
	}
	wants := []want{
		// A ["*"] mark on members comes with its tombstone: listed only.
		{"members", db.ScopeMembersCore, snapPurged, true, false},
		{"member_bank_details", db.ScopeMembersBank, snapLeft, true, false},
		{"member_bank_details", db.ScopeMembersBank, snapActive, true, true},
		// The row waits for its member in sync_pending.
		{"member_bank_details", db.ScopeMembersBank, snapUnknown, false, true},
	}
	for _, n := range []*node{r, tr} {
		admin := n.club.Head().IsAdmin(n.dev.ID)
		if admin != (n == r) {
			t.Fatalf("%s: admin %v", n.name, admin)
		}
		for _, s := range []db.Scope{db.ScopeMembersCore, db.ScopeMembersBank} {
			var base string
			n.conn.QueryRow(`SELECT snapshot FROM sync_scopes WHERE scope = ?`, s).Scan(&base)
			if !strings.Contains(base, "000000000001-0000") {
				t.Fatalf("%s: %s started from %q, not the snapshot with marks", n.name, s, base)
			}
		}
		list := purgeListOf(t, n)
		if len(list) != len(wants) {
			t.Errorf("%s: %d entries, want %d: %+v", n.name, len(list), len(wants), list)
		}
		for _, wt := range wants {
			e := findPurge(list, wt.table, wt.member)
			if e == nil {
				t.Errorf("%s: no entry for %s %s", n.name, wt.table, wt.member)
				continue
			}
			if e.Source != replica.PurgeSourceSnapshot || e.Scope != wt.scope || e.Author != a.dev.ID ||
				e.PurgeDevice != markDev || e.HLC != marks[wt.member] || e.Time.IsZero() || e.RowKnown != wt.known ||
				len(e.Members) != 1 || e.Members[0].Known != wt.known {
				t.Errorf("%s: %s %s: %+v, want %+v", n.name, wt.table, wt.member, *e, wt)
			}
			if e.Suspicious != wt.warn || e.Warning != (wt.warn && admin) {
				t.Errorf("%s: %s %s: suspicious %v, warning %v, want %v (admin %v)",
					n.name, wt.table, wt.member, e.Suspicious, e.Warning, wt.warn, admin)
			}
		}
		// The list holds ids and clocks only, never an erased value.
		for _, v := range []string{"Geloescht", "DE02120300000000202051"} {
			if c := n.count(`SELECT COUNT(*) FROM sync_purge_list WHERE tbl || pk || members || author || purge_device LIKE ?`, "%"+v+"%"); c != 0 {
				t.Errorf("%s: %q in the purge list", n.name, v)
			}
		}
		// Everything was taken over, warning or not.
		if row := n.rows(`SELECT last_name FROM members WHERE id = ?`, snapPurged); row != "last_name= \n" {
			t.Errorf("%s: purged member %s", n.name, row)
		}
		if row := n.rows(`SELECT COUNT(*) AS n FROM member_bank_details WHERE iban IS NULL AND deleted_at IS NOT NULL`); row != "n=2 \n" {
			t.Errorf("%s: purged bank details %s", n.name, row)
		}
		if c := n.count(`SELECT COUNT(*) FROM sync_pending WHERE scope = ?`, db.ScopeMembersBank); c != 1 {
			t.Errorf("%s: %d pending bank changes, want the row of the unknown member", n.name, c)
		}
	}
	converged(t, []db.Scope{db.ScopeMembersCore, db.ScopeMembersBank}, r, tr)

	// A later sync takes over nothing again and lists nothing twice.
	r.sync()
	if got := len(purgeListOf(t, r)); got != len(wants) {
		t.Errorf("%d entries after another sync", got)
	}
}

// An error while storing the list fails the takeover as a whole: the scope
// keeps no partial state, and the next sync takes it over with its entries.
func TestSnapshotPurgeListErrorRollsBack(t *testing.T) {
	openPurgeGate(t)
	mem := transport.NewMemory()
	a, r := newNode(t, "a", mem), newNode(t, "r", mem)
	a.create()
	snapshotsWithMarks(t, mem, a, a.dev.ID)
	a.admit(r, acl.RoleBoard)

	r.exec(`CREATE TRIGGER purge_list_fails BEFORE INSERT ON sync_purge_list BEGIN SELECT RAISE(ABORT, 'purge list broken'); END`)
	r.refresh()
	if _, err := r.eng.Sync(ctx); err == nil || !strings.Contains(err.Error(), "purge list broken") {
		t.Fatalf("sync: %v", err)
	}
	if n := r.count(`SELECT COUNT(*) FROM sync_scopes`); n != 0 {
		t.Errorf("%d scopes taken over", n)
	}
	if n := r.count(`SELECT COUNT(*) FROM members`); n != 0 {
		t.Errorf("%d members taken over", n)
	}
	if n := r.count(`SELECT COUNT(*) FROM sync_field_clock`); n != 0 {
		t.Errorf("%d field clocks written", n)
	}
	if n := r.count(`SELECT COUNT(*) FROM sync_streams`); n != 0 {
		t.Errorf("%d stream positions written", n)
	}

	r.exec(`DROP TRIGGER purge_list_fails`)
	r.sync()
	if e := findPurge(purgeListOf(t, r), "member_bank_details", snapActive); e == nil || !e.Warning || e.Source != replica.PurgeSourceSnapshot {
		t.Errorf("entry after the retry: %+v", e)
	}
	if got := len(purgeListOf(t, r)); got != 4 {
		t.Errorf("%d entries after the retry, want 4", got)
	}
}
