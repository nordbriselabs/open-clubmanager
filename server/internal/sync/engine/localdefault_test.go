package engine

import (
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/donation"
	"github.com/nordbriselabs/open-clubmanager/server/internal/fees"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The tests of this file cover rows that are created without created_at: every
// device fills in its own time, without a field clock (§15.1). An honest
// snapshot of them is used like any other.

// locallyDated returns the synced tables in which n holds a created_at without
// a field clock.
func (n *node) locallyDated() []string {
	n.t.Helper()
	var out []string
	for _, t := range db.SyncedTables {
		if n.count(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = 'created_at'`, t.Name) == 0 {
			continue
		}
		if n.count(`SELECT (SELECT COUNT(*) FROM `+t.Name+`) - (SELECT COUNT(*) FROM sync_field_clock WHERE tbl = ? AND col = 'created_at')`, t.Name) != 0 {
			out = append(out, t.Name)
		}
	}
	return out
}

// everyday makes a household of member and records its attendance.
func (n *node) everyday(member string) {
	n.t.Helper()
	if _, err := n.store.CreateHousehold(ctx, store.HouseholdInput{Name: "Muster", MemberIDs: []string{member}}); err != nil {
		n.t.Fatal(err)
	}
	present := store.AttendancePresent
	if err := n.store.SetAttendance(ctx, n.newEvent(), eventDay, []store.AttendanceEntry{{MemberID: member, Status: &present}}); err != nil {
		n.t.Fatal(err)
	}
	if got := n.locallyDated(); !slices.Contains(got, "household_members") || !slices.Contains(got, "event_attendance") {
		n.t.Fatalf("tables with a local created_at: %v", got)
	}
}

// periodicNow lets n write its periodic snapshots at once and returns the one
// of members.core.
func (n *node) periodicNow() string {
	n.t.Helper()
	n.eng.SnapshotAge = time.Nanosecond
	n.sync()
	got := n.periodicOf(core, n.dev.ID)
	if len(got) != 1 {
		n.t.Fatalf("%s: periodic snapshots %v", n.name, got)
	}
	return got[0]
}

// wantJoined lets n approve a new device, which has to start members.core from
// the snapshot at path without a warning and to hold all data.
func (n *node) wantJoined(path string) {
	n.t.Helper()
	j := newNode(n.t, "j", n.tr)
	safety := n.request(j, acl.RoleBoard)
	if _, err := n.eng.Approve(ctx, j.dev.ID, safety); err != nil {
		n.t.Fatal(err)
	}
	n.finish(j)
	rep := j.sync()
	if len(rep.Incomplete) != 0 || len(rep.Starts) != 0 {
		n.t.Errorf("incomplete %v, starts %+v", rep.Incomplete, rep.Starts)
	}
	if base := j.coreBase(); base != path {
		n.t.Errorf("members.core started from %q, want %q", base, path)
	}
	// Not converged: j stores the missing clocks of a snapshot as zero clocks.
	for _, s := range db.Scopes {
		if want, got := n.state(s), j.state(s); got != want {
			n.t.Errorf("%s differs:%s", s, "\n"+want+"\n"+got)
		}
	}
}

// state returns the state of scope s as a snapshot holds it.
func (n *node) state(s db.Scope) string {
	n.t.Helper()
	tx, err := n.conn.BeginTx(ctx, nil)
	if err != nil {
		n.t.Fatal(err)
	}
	defer tx.Rollback()
	st, err := replica.ReadState(ctx, tx, s)
	if err != nil {
		n.t.Fatal(err)
	}
	raw, err := st.Encode()
	if err != nil {
		n.t.Fatal(err)
	}
	return string(raw)
}

// A new device joins from a periodic snapshot with a household and an
// attendance entered since the initial one.
func TestJoinWithLocalCreatedAt(t *testing.T) {
	t.Parallel()
	a := newNode(t, "a", transport.NewMemory())
	a.create()
	a.everyday(a.member(1, "Erika", "Muster").ID)
	a.wantJoined(a.periodicNow())
}

// The same with the rows already in S0, which another device wrote: S0 and the
// new snapshot hold different times for them.
func TestJoinWithLocalCreatedAtInBase(t *testing.T) {
	t.Parallel()
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)
	initial := a.initialSnapshot(core)
	a.everyday(a.member(1, "Erika", "Muster").ID)
	a.exec(`UPDATE household_members SET created_at = '2026-01-01T00:00:00.000Z'`)
	s0 := a.periodicNow()
	if err := mem.Delete(ctx, initial); err != nil {
		t.Fatal(err)
	}
	b.sync()
	b.member(2, "Max", "Muster")
	b.sync()
	c := b.periodicNow()
	if res := b.compareReplay(b.validSnapshot(c)); res.Base != s0 || res.Verdict != ReplayEqual {
		t.Errorf("replay from %s, want %s: %+v, %v", res.Base, s0, res, res.Diff)
	}
	b.wantJoined(c)
}

// A rebuild compares the pinned snapshot with its history again.
func TestRebuildWithLocalCreatedAt(t *testing.T) {
	t.Parallel()
	a, j := pinnedClub(t)
	b := newNode(t, "b", a.tr)
	a.admit(b, acl.RoleBoard)
	b.sync()
	a.everyday(a.text(`SELECT id FROM members WHERE number = 1`))
	a.sync()
	c := a.writeSnapshot(core, 1, nil)
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
	wantStarted(t, j, j.sync(), c.path)
	b.member(4, "Beyond", "Cutoff")
	b.sync()
	j.sync()
	revoke(t, a, b)
	own := ownChange(j)
	rep := j.sync()
	if len(rep.Starts) != 0 {
		t.Errorf("starts %+v", rep.Starts)
	}
	wantRebuilt(t, j, rep, c.path, own)
	if n := j.count(`SELECT (SELECT COUNT(*) FROM household_members) * 10 + (SELECT COUNT(*) FROM event_attendance)`); n != 11 {
		t.Errorf("household members and attendances %d, want 11", n)
	}
}

// text returns the single text value q yields.
func (n *node) text(q string) string {
	n.t.Helper()
	var out string
	if err := n.conn.QueryRow(q).Scan(&out); err != nil {
		n.t.Fatal(err)
	}
	return out
}

// An honest snapshot that covers void segments is proven by the replay.
func TestVoidSnapshotWithLocalCreatedAt(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("cvc")
	c.r.sync()
	c.r.everyday("m1")
	c.r.sync()
	c.a.sync()
	c.want(c.a, 3, "2-2 no_write", 1, 3)
	if got := c.voidSnapshot(c.a, 1, nil, c.r.frontiers(core)); got != snapOK {
		t.Errorf("issue %d, want used", got)
	}
}

// fillTables creates at least one row in every synced table that has a
// created_at, with the functions of the store.
func (n *node) fillTables() {
	n.t.Helper()
	s := n.store
	must := func(err error) {
		n.t.Helper()
		if err != nil {
			n.t.Fatal(err)
		}
	}
	day := time.Date(2026, 3, 20, 0, 0, 0, 0, time.UTC)
	const iban = "DE02120300000000202051"

	role, err := s.CreateNamed(ctx, store.Roles, "Trainer")
	must(err)
	group, err := s.CreateNamed(ctx, store.Groups, "Jugend")
	must(err)
	_, err = s.CreateNamed(ctx, store.Sections, "Turnen")
	must(err)
	m, err := s.CreateMember(ctx, store.MemberInput{Number: 1, FirstName: "Erika", LastName: "Muster",
		EntryDate: ptrTo(day.AddDate(-5, 0, 0)), RoleIDs: &[]string{role.ID},
		Bank: store.MemberBank{IBAN: ptrTo(iban), SEPAMandateDate: ptrTo(day)}})
	must(err)
	_, err = s.CreateGuardian(ctx, m.ID, store.GuardianInput{Name: ptrTo("Hans Muster")})
	must(err)
	_, err = s.CreateHonor(ctx, m.ID, store.HonorInput{Kind: store.HonorOther, Title: "Ehrennadel", Date: day})
	must(err)
	must(s.SetMembershipAdjust(ctx, m.ID, 3))
	_, err = s.CreateTask(ctx, store.TaskInput{Title: "Zelt aufbauen", Status: "open", Recurrence: store.RecurNone})
	must(err)
	qt, err := s.CreateQualificationType(ctx, store.QualificationTypeInput{Name: "Erste Hilfe"})
	must(err)
	_, err = s.CreateQualification(ctx, m.ID, store.QualificationInput{TypeID: qt.ID, IssuedDate: day})
	must(err)
	_, err = s.CreateQualificationRule(ctx, group.ID, qt.ID)
	must(err)

	n.everyday(m.ID)
	ev, err := s.CreateEvent(ctx, store.EventInput{Title: "Jugendtraining", Category: store.EventTraining, Start: day.Add(17 * time.Hour),
		End: day.Add(18 * time.Hour), TimeZone: "Europe/Berlin", Recurrence: store.RecurWeekly, GroupIDs: []string{group.ID}})
	must(err)
	_, err = s.SetEventException(ctx, ev.ID, day.AddDate(0, 0, 7), true, true)
	must(err)
	meeting, err := s.CreateEvent(ctx, store.EventInput{Title: "Hauptversammlung", Category: store.EventAssembly, Start: day.Add(18 * time.Hour),
		End: day.Add(20 * time.Hour), TimeZone: "Europe/Berlin", Recurrence: store.RecurNone})
	must(err)
	_, err = s.SetAssemblyNoticeDays(ctx, meeting.ID, 21)
	must(err)
	agenda, err := s.CreateAgendaItem(ctx, meeting.ID, store.AgendaItemInput{Title: "Entlastung"})
	must(err)
	_, err = s.CreateResolution(ctx, meeting.ID, agenda.ID, store.ResolutionInput{Text: "Entlastung", VotesYes: 3, Outcome: store.OutcomeAdopted})
	must(err)

	item, err := s.CreateItem(ctx, store.ItemInput{Name: "Boot", Category: "Sport", Quantity: 1, Location: "Halle"})
	must(err)
	_, err = s.CreateLoan(ctx, store.LoanInput{ItemID: item.ID, MemberID: m.ID, LoanedAt: day})
	must(err)
	_, err = s.SetItemStatus(ctx, item.ID, func(st *store.ItemStatus) { st.Condition = store.ConditionDamaged })
	must(err)
	_, err = s.RecordMaintenance(ctx, item.ID, store.MaintenanceInput{Date: day})
	must(err)

	model, err := s.CreateFeeModel(ctx, fees.Model{Name: "Jahresbeitrag", AmountCents: 1200, Interval: fees.Yearly})
	must(err)
	must(s.SetFeeAssignment(ctx, m.ID, store.FeeAssignment{Mode: store.FeeModeModel, ModelID: &model.ID}))
	_, err = s.CreateFeeRun(ctx, store.FeeRunInput{From: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		To: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), DueDate: day})
	must(err)
	fee, err := s.CreateFee(ctx, store.FeeInput{MemberID: m.ID, Amount: 12, DueDate: day, Year: 2026})
	must(err)
	paid, err := s.ImportTransaction(ctx, store.TransactionInput{Date: day, Description: "Beitrag", Amount: 5, Type: "income"},
		&store.BankEntry{}, store.ImportKey{})
	must(err)
	_, err = s.ConfirmReconciliation(ctx, paid.ID, []store.Allocation{{FeeID: fee.ID, AmountCents: 500}})
	must(err)
	must(s.SetMandateReference(ctx, m.ID, ptrTo("MANDAT-1")))
	_, err = s.SetSEPACreditor(ctx, func(c *store.SEPACreditor) error {
		c.Name, c.CreditorID, c.IBAN = "TSV Test", "DE98ZZZ09999999999", iban
		return nil
	})
	must(err)
	_, err = s.CreateSEPARun(ctx, store.SEPARunInput{CollectionDate: day, FeeIDs: []string{fee.ID}})
	must(err)

	_, err = s.SetDonationSettings(ctx, func(i *donation.Issuer) error {
		*i = donation.Issuer{Name: "TSV Test", Address: "Musterweg 1", TaxOffice: "Musterstadt", TaxNumber: "1/2/3",
			ExemptionKind: donation.ExemptionNotice, ExemptionDate: day, Purposes: "Sport"}
		return nil
	})
	must(err)
	donor, err := s.CreateDonor(ctx, store.DonorInput{Name: "Firma Muster", Street: ptrTo("Musterweg 2"), PostalCode: ptrTo("12345"), City: ptrTo("Musterstadt")})
	must(err)
	gift, err := s.CreateTransaction(ctx, store.TransactionInput{Date: day, Description: "Spende", Amount: 50, Type: "income"})
	must(err)
	must(s.SetDonation(ctx, gift.ID, nil, &donor.ID, false))
	_, err = s.CreateReceipts(ctx, []store.ReceiptRequest{{DonorID: &donor.ID, ItemRefs: []string{gift.ID}}}, day, "")
	must(err)
}

// The rows of every synced table pass the comparison as the store creates
// them. A new table with a created_at must be filled by fillTables, and one
// whose rows leave it to the default be named here.
func TestReplayLocalCreatedAtEveryTable(t *testing.T) {
	t.Parallel()
	a := newNode(t, "a", transport.NewMemory())
	a.create()
	a.fillTables()
	for _, table := range db.SyncedTables {
		// A default that is no constant is an expression in parentheses or
		// CURRENT_TIMESTAMP and the like. updated_at is never compared.
		if a.count(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name <> 'updated_at' AND (dflt_value LIKE '%(%' OR dflt_value LIKE 'CURRENT%')`, table.Name) == 0 {
			continue
		}
		if a.count(`SELECT COUNT(*) FROM `+table.Name) == 0 {
			t.Errorf("fillTables creates no row in %s", table.Name)
		}
	}
	want := []string{"household_members", "event_audiences", "event_exceptions", "event_attendance", "member_sepa_mandates",
		"sepa_creditor", "donation_settings", "finance_transaction_donations", "inventory_item_status"}
	if got := a.locallyDated(); !slices.Equal(got, want) {
		t.Errorf("tables with a local created_at: %v, want %v", got, want)
	}
	path := a.periodicNow()
	chain := a.club.Chain()
	for _, s := range []db.Scope{core, db.ScopeMembersContact, db.ScopeMembersBank, db.ScopeFinance, db.ScopeInventory} {
		snaps := a.periodicOf(s, a.dev.ID)
		if len(snaps) != 1 {
			t.Fatalf("%s: periodic snapshots %v", s, snaps)
		}
		b := a.validSnapshot(snaps[0])
		a.eng.keys = map[keyRef][]byte{}
		res, err := a.eng.compareReplay(ctx, chain, s, b)
		if err != nil || res.Verdict != ReplayEqual {
			t.Errorf("%s: verdict %v, difference %v, %v", s, res.Verdict, res.Diff, err)
		}
	}
	a.wantJoined(path)
}
