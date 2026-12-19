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
	scratch := newNode(t, "scratch", transport.NewMemory())
	tx, err := scratch.conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	ap := replica.NewApplier(ctx, tx)
	base := time.Now().Add(-time.Minute)
	n := 0
	clk := func() replica.Clock {
		n++
		return replica.Clock{Epoch: 1, HLC: hlcAt(base, n), Device: markDev}
	}
	marks := map[string]string{}
	apply := func(ch replica.Change) {
		t.Helper()
		if res, err := ap.Apply(ch); err != nil || res.Pending != "" {
			t.Fatalf("apply %s: %+v, %v", ch.T, res, err)
		}
	}
	member := func(id string, number int64, last string, exit any) {
		apply(replica.Change{T: "members", PK: map[string]any{"id": id}, Clock: clk(), Set: map[string]any{"id": id,
			"number": number, "first_name": "Synth", "last_name": last, "exit_date": exit, "created_at": "2026-01-01T00:00:00.000Z"}})
	}
	purge := func(table string, pk map[string]any, id string) {
		c := clk()
		marks[id] = c.HLC
		apply(replica.Change{T: table, PK: pk, Clock: c, Set: map[string]any{"deleted_at": "2027-03-01T10:00:00.000Z"}, Purge: []string{replica.PurgeAll}})
	}
	member(snapLeft, 1, "Ausgetreten", "2025-01-01")
	member(snapActive, 2, "Aktiv", nil)
	member(snapPurged, 3, "Geloescht", nil)
	purge("members", map[string]any{"id": snapPurged}, snapPurged)
	core, err := replica.ReadState(ctx, tx, db.ScopeMembersCore)
	if err != nil {
		t.Fatal(err)
	}
	// The bank details of a member that the members.core snapshot does not
	// hold: the row needs its member here, but only in members.bank.
	member(snapUnknown, 4, "Unbekannt", nil)
	for _, id := range []string{snapLeft, snapActive, snapUnknown} {
		pk := map[string]any{"member_id": id}
		apply(replica.Change{T: "member_bank_details", PK: pk, Clock: clk(), Set: map[string]any{"member_id": id, "iban": "DE02120300000000202051"}})
		purge("member_bank_details", pk, id)
	}
	bank, err := replica.ReadState(ctx, tx, db.ScopeMembersBank)
	if err != nil {
		t.Fatal(err)
	}
	if err := ap.Finish(); err != nil {
		t.Fatal(err)
	}
	for _, st := range []struct {
		scope db.Scope
		state *replica.Snapshot
	}{{db.ScopeMembersCore, core}, {db.ScopeMembersBank, bank}} {
		if !st.state.HasPurges() {
			t.Fatalf("%s: snapshot without purge marks", st.scope)
		}
		plain, err := st.state.Encode()
		if err != nil {
			t.Fatal(err)
		}
		key, err := a.club.ScopeKey(ctx, st.scope, 1)
		if err != nil {
			t.Fatal(err)
		}
		nonce, _ := segment.NewNonce()
		hdr := segment.SnapshotHeader{Type: segment.SnapshotType, ClubID: a.club.Genesis().ClubID, DeviceID: a.dev.ID,
			Scope: st.scope, Streams: map[string]segment.Frontier{}, Epoch: 1, ACLVersion: 1,
			Schema: segment.SchemaVersion, Nonce: nonce, HLC: "000000000001-0000"}
		data, err := segment.Seal(hdr, nonce, plain, key, a.dev.Sign)
		if err != nil {
			t.Fatal(err)
		}
		mem.Put(layout.SnapshotPath(st.scope, 1, hdr.HLC, a.dev.ID), data)
	}
	return marks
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
