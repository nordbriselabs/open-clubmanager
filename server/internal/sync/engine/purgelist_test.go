package engine

import (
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
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// purgeListOf returns the purge list of n as its sync status shows it.
func purgeListOf(t *testing.T, n *node) []PurgeEntry {
	t.Helper()
	list, err := PurgeList(ctx, n.conn, n.club.Head().IsAdmin(n.dev.ID))
	if err != nil {
		t.Fatalf("%s: purge list: %v", n.name, err)
	}
	return list
}

// findPurge returns the entry of table whose member ids are ids.
func findPurge(list []PurgeEntry, table string, ids ...string) *PurgeEntry {
	for i, e := range list {
		var got []string
		for _, m := range e.Members {
			got = append(got, m.ID)
		}
		if e.Table == table && slices.Equal(got, ids) {
			return &list[i]
		}
	}
	return nil
}

// Every applied purge op is listed with table, scope, author device, clock
// and the members of the row as the device held it just before the purge
// (ADR 0004 section 2.1). Admin devices warn unless one of these members had
// left (exit date on or before the purge's date) or was deleted; an unknown
// row or member warns too. A device without rw on admin lists the purges
// but does not warn, and the warning changes nothing that is applied.
func TestPurgeListAndWarning(t *testing.T) {
	openPurgeGate(t)
	mem := transport.NewMemory()
	a, w, r, tr := newNode(t, "a", mem), newNode(t, "w", mem), newNode(t, "r", mem), newNode(t, "t", mem)
	a.create()
	a.admit(w, acl.RoleBoard)
	a.admit(r, acl.RoleBoard)
	a.admit(tr, acl.RoleTreasurer)
	syncAll(a, w, r, tr)

	exit := time.Now().AddDate(0, 0, -30)
	iban := "DE02120300000000202051"
	left, err := a.store.CreateMember(ctx, store.MemberInput{Number: 1, FirstName: "Lena", LastName: "Ausgetreten", ExitDate: &exit})
	if err != nil {
		t.Fatal(err)
	}
	active, err := a.store.CreateMember(ctx, store.MemberInput{Number: 2, FirstName: "Anna", LastName: "Aktiv",
		Bank: store.MemberBank{IBAN: &iban}})
	if err != nil {
		t.Fatal(err)
	}
	parent := a.member(3, "Paul", "Aktiv")
	bothActive, err := a.store.CreateGuardian(ctx, active.ID, store.GuardianInput{GuardianMemberID: &parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	oneLeft, err := a.store.CreateGuardian(ctx, parent.ID, store.GuardianInput{GuardianMemberID: &left.ID})
	if err != nil {
		t.Fatal(err)
	}
	syncAll(a, w, r, tr)

	unknown := "0190f0a0-0000-7000-8000-0000000000ff"
	base := time.Now().Add(-time.Minute)
	ts := func(c int) string { return hlcAt(base, c) }
	for _, seg := range []craft{
		{scope: db.ScopeMembersCore, seq: 1, ops: []op.Op{
			purgeOp("members", map[string]any{"id": left.ID}, ts(1)),
			purgeOp("members", map[string]any{"id": unknown}, ts(2)),
		}},
		{scope: db.ScopeMembersBank, seq: 1, ops: []op.Op{
			purgeOp("member_bank_details", map[string]any{"member_id": active.ID}, ts(3)),
			// The member has left, but this device holds no such row.
			purgeOp("member_bank_details", map[string]any{"member_id": left.ID}, ts(4)),
		}},
		{scope: db.ScopeMembersContact, seq: 1, ops: []op.Op{
			purgeOp("member_guardians", map[string]any{"id": bothActive}, ts(5)),
			purgeOp("member_guardians", map[string]any{"id": oneLeft}, ts(6)),
		}},
	} {
		mem.Put(layout.SegmentPath(w.dev.ID, seg.scope, seg.seq), w.craft(seg))
	}
	syncAll(r, tr)
	r.sync()

	type want struct {
		table   string
		scope   db.Scope
		hlc     string
		members []string
		known   []bool
		row     bool
		warn    bool
	}
	wants := []want{
		{"members", db.ScopeMembersCore, ts(1), []string{left.ID}, []bool{true}, true, false},
		{"members", db.ScopeMembersCore, ts(2), []string{unknown}, []bool{false}, false, true},
		{"member_bank_details", db.ScopeMembersBank, ts(3), []string{active.ID}, []bool{true}, true, true},
		{"member_bank_details", db.ScopeMembersBank, ts(4), []string{left.ID}, []bool{true}, false, true},
		{"member_guardians", db.ScopeMembersContact, ts(5), []string{active.ID, parent.ID}, []bool{true, true}, true, true},
		{"member_guardians", db.ScopeMembersContact, ts(6), []string{parent.ID, left.ID}, []bool{true, true}, true, false},
	}
	for _, n := range []*node{r, tr} {
		admin := n.club.Head().IsAdmin(n.dev.ID)
		if admin != (n == r) {
			t.Fatalf("%s: admin %v", n.name, admin)
		}
		list := purgeListOf(t, n)
		if len(list) != len(wants) {
			t.Errorf("%s: %d entries, want %d: %+v", n.name, len(list), len(wants), list)
		}
		for _, wt := range wants {
			e := findPurge(list, wt.table, wt.members...)
			if e == nil {
				t.Errorf("%s: no entry for %s %v", n.name, wt.table, wt.members)
				continue
			}
			var known []bool
			for _, m := range e.Members {
				known = append(known, m.Known)
			}
			if e.Source != replica.PurgeSourceOp || e.Scope != wt.scope || e.Author != w.dev.ID || e.PurgeDevice != w.dev.ID || e.HLC != wt.hlc ||
				e.Time.IsZero() || e.RowKnown != wt.row || !slices.Equal(known, wt.known) {
				t.Errorf("%s: %s %v: %+v, want %+v", n.name, wt.table, wt.members, *e, wt)
			}
			if e.Suspicious != wt.warn {
				t.Errorf("%s: %s %v: suspicious %v, want %v", n.name, wt.table, wt.members, e.Suspicious, wt.warn)
			}
			if e.Warning != (wt.warn && admin) {
				t.Errorf("%s: %s %v: warning %v (admin %v)", n.name, wt.table, wt.members, e.Warning, admin)
			}
		}
		// The list holds ids and clocks only, never an erased value.
		for _, v := range []string{"Ausgetreten", "Aktiv", iban} {
			if c := n.count(`SELECT COUNT(*) FROM sync_purge_list WHERE tbl || pk || members || author LIKE ?`, "%"+v+"%"); c != 0 {
				t.Errorf("%s: %q in the purge list", n.name, v)
			}
		}
		// The purges were applied in full, warning or not.
		if row := n.rows(`SELECT first_name, last_name FROM members WHERE id = ?`, left.ID); row != "first_name= last_name= \n" {
			t.Errorf("%s: purged member %s", n.name, row)
		}
		for _, st := range []db.Scope{db.ScopeMembersCore, db.ScopeMembersBank, db.ScopeMembersContact} {
			if s, seq := n.stream(w.dev.ID, st); s != StatusOK || seq != 1 {
				t.Errorf("%s: stream %s %s at %d", n.name, st, s, seq)
			}
		}
	}
	if row := r.rows(`SELECT iban FROM member_bank_details WHERE member_id = ?`, active.ID); row != "iban=<nil> \n" {
		t.Errorf("bank details after the purge: %s", row)
	}
	converged(t, []db.Scope{db.ScopeMembersCore, db.ScopeMembersBank}, r, tr)

	// Applying again (a later sync) does not list a purge twice.
	r.sync()
	if got := len(purgeListOf(t, r)); got != len(wants) {
		t.Errorf("%d entries after another sync", got)
	}
}

// The date of the purge is compared with the exit date: an exit date after
// the purge's date does not count as having left, a tombstone does.
func TestPurgeWarningExitDateAndTombstone(t *testing.T) {
	openPurgeGate(t)
	mem := transport.NewMemory()
	a, w, r := newNode(t, "a", mem), newNode(t, "w", mem), newNode(t, "r", mem)
	a.create()
	a.admit(w, acl.RoleBoard)
	a.admit(r, acl.RoleBoard)
	syncAll(a, w, r)

	later := time.Now().AddDate(0, 0, 30)
	future, err := a.store.CreateMember(ctx, store.MemberInput{Number: 1, FirstName: "Fritz", LastName: "Später", ExitDate: &later})
	if err != nil {
		t.Fatal(err)
	}
	deleted := a.member(2, "Dora", "Gelöscht")
	if err := a.store.DeleteMember(ctx, deleted.ID); err != nil {
		t.Fatal(err)
	}
	syncAll(a, w, r)

	base := time.Now().Add(-time.Minute)
	ts := func(c int) string { return hlcAt(base, c) }
	mem.Put(layout.SegmentPath(w.dev.ID, db.ScopeMembersCore, 1), w.craft(craft{scope: db.ScopeMembersCore, seq: 1, ops: []op.Op{
		purgeOp("members", map[string]any{"id": future.ID}, ts(1)),
		purgeOp("members", map[string]any{"id": deleted.ID}, ts(2)),
	}}))
	r.sync()
	list := purgeListOf(t, r)
	if e := findPurge(list, "members", future.ID); e == nil || !e.Warning {
		t.Errorf("exit date after the purge: %+v", e)
	}
	if e := findPurge(list, "members", deleted.ID); e == nil || e.Warning || e.Suspicious {
		t.Errorf("deleted member: %+v", e)
	}
}

// An error while storing the entry fails the whole transaction: no purge is
// applied without its entry, and the stream does not move.
func TestPurgeListErrorRollsBack(t *testing.T) {
	openPurgeGate(t)
	mem := transport.NewMemory()
	a, w, r := newNode(t, "a", mem), newNode(t, "w", mem), newNode(t, "r", mem)
	a.create()
	a.admit(w, acl.RoleBoard)
	a.admit(r, acl.RoleBoard)
	syncAll(a, w, r)
	erika := a.member(1, "Erika", "Musterfrau")
	syncAll(a, w, r)

	r.exec(`CREATE TRIGGER purge_list_fails BEFORE INSERT ON sync_purge_list BEGIN SELECT RAISE(ABORT, 'purge list broken'); END`)
	mem.Put(layout.SegmentPath(w.dev.ID, db.ScopeMembersCore, 1), w.craft(craft{scope: db.ScopeMembersCore, seq: 1,
		ops: []op.Op{purgeOp("members", map[string]any{"id": erika.ID}, hlcAt(time.Now().Add(-time.Minute), 0))}}))
	r.refresh()
	if _, err := r.eng.Sync(ctx); err == nil || !strings.Contains(err.Error(), "purge list broken") {
		t.Fatalf("sync: %v", err)
	}
	if got, err := r.store.GetMember(ctx, erika.ID); err != nil || got.LastName != "Musterfrau" {
		t.Errorf("member after a failed purge: %+v, %v", got, err)
	}
	if n := r.count(`SELECT COUNT(*) FROM sync_field_clock WHERE purged = 1`); n != 0 {
		t.Errorf("%d purge marks written", n)
	}
	if n := r.count(`SELECT COUNT(*) FROM sync_history WHERE device_id = ?`, w.dev.ID); n != 0 {
		t.Errorf("%d history entries", n)
	}
	if _, seq := r.stream(w.dev.ID, db.ScopeMembersCore); seq != 0 {
		t.Errorf("stream advanced to %d", seq)
	}

	// Once the entry can be stored, the purge is applied and listed.
	r.exec(`DROP TRIGGER purge_list_fails`)
	r.sync()
	if e := findPurge(purgeListOf(t, r), "members", erika.ID); e == nil || !e.Warning {
		t.Errorf("entry after the retry: %+v", e)
	}
	if row := r.rows(`SELECT last_name FROM members WHERE id = ?`, erika.ID); row != "last_name= \n" {
		t.Errorf("member after the retry: %s", row)
	}
}

// Every table on the purge allowlist names the member of its rows in the
// columns the purge list reads (ADR 0004 section 2.1).
func TestPurgeAllowlistHasMemberColumns(t *testing.T) {
	n := newNode(t, "n", transport.NewMemory())
	for table := range replica.PurgeAllowlist(replica.PurgeSchema) {
		cols := replica.PurgeMemberColumns(table)
		if len(cols) == 0 {
			t.Errorf("%s: no member columns", table)
		}
		for _, c := range cols {
			if n.count(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, table, c) != 1 {
				t.Errorf("%s has no column %s", table, c)
			}
		}
	}
}
