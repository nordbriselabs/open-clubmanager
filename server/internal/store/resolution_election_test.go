package store

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"testing"
)

type electionFixture struct {
	s       *Store
	conn    *sql.DB
	eventID string
	itemID  string
	roleID  string
	erika   string
	max     string
	old     string
}

func newElectionFixture(t *testing.T) electionFixture {
	t.Helper()
	s, conn := newTestStore(t)
	ctx := context.Background()
	f := electionFixture{s: s, conn: conn}
	ev, err := s.CreateEvent(ctx, assemblyInput("Jahreshauptversammlung"))
	if err != nil {
		t.Fatal(err)
	}
	item, err := s.CreateAgendaItem(ctx, ev.ID, AgendaItemInput{Title: "Wahlen"})
	if err != nil {
		t.Fatal(err)
	}
	role, err := s.CreateNamed(ctx, Roles, "Kassenwart")
	if err != nil {
		t.Fatal(err)
	}
	f.eventID, f.itemID, f.roleID = ev.ID, item.ID, role.ID
	for i, name := range []string{"Erika", "Max", "Otto"} {
		in := MemberInput{Number: i + 1, FirstName: name, LastName: "Test"}
		if name == "Otto" {
			in.RoleIDs = &[]string{role.ID}
		}
		m, err := s.CreateMember(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		switch name {
		case "Erika":
			f.erika = m.ID
		case "Max":
			f.max = m.ID
		default:
			f.old = m.ID
		}
	}
	return f
}

func (f electionFixture) election(t *testing.T, member, outcome string) Resolution {
	t.Helper()
	in := resolutionInput("Wahl Kassenwart", 30, 2, 1, outcome)
	in.Election = &Election{RoleID: f.roleID, MemberID: member}
	r, err := f.s.CreateResolution(context.Background(), f.eventID, f.itemID, in)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (f electionFixture) holders(t *testing.T) []string {
	t.Helper()
	members, err := f.s.NamedMembers(context.Background(), Roles, f.roleID)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, m := range members {
		ids = append(ids, m.ID)
	}
	slices.Sort(ids)
	return ids
}

func sorted(ids ...string) []string {
	out := slices.Clone(ids)
	slices.Sort(out)
	return out
}

// A resolution can be marked as an election with a live role and member; it
// reads back with names and whether the member holds the office. An update
// without election data keeps the stored election unless asked to clear it.
func TestResolutionElection(t *testing.T) {
	f := newElectionFixture(t)
	ctx := context.Background()
	r := f.election(t, f.erika, OutcomeAdopted)
	e := r.Election
	if e == nil || e.RoleID != f.roleID || e.RoleName != "Kassenwart" || e.MemberID != f.erika || e.MemberFirstName != "Erika" ||
		e.MemberLastName != "Test" || e.RoleRemoved || e.MemberRemoved || e.Held {
		t.Fatalf("election = %+v", e)
	}
	if tables := outboxTables(t, f.conn); tables["assembly_resolutions"] != 1 || tables["member_roles"] != 1 {
		t.Errorf("outbox = %v: marking an election must not touch member_roles", tables)
	}

	keep := resolutionInput("Wahl Kassenwartin", 30, 2, 1, OutcomeAdopted)
	keep.KeepElection = true
	got, err := f.s.UpdateResolution(ctx, f.eventID, r.ID, keep)
	if err != nil || got.Text != "Wahl Kassenwartin" || got.Election == nil || got.Election.MemberID != f.erika {
		t.Fatalf("update keeping the election = %+v, %v", got, err)
	}
	change := resolutionInput("Wahl Kassenwart", 30, 2, 1, OutcomeAdopted)
	change.Election = &Election{RoleID: f.roleID, MemberID: f.max}
	if got, err := f.s.UpdateResolution(ctx, f.eventID, r.ID, change); err != nil || got.Election == nil || got.Election.MemberID != f.max {
		t.Fatalf("update changing the member = %+v, %v", got, err)
	}
	clear := resolutionInput("Entlastung", 30, 2, 1, OutcomeAdopted)
	if got, err := f.s.UpdateResolution(ctx, f.eventID, r.ID, clear); err != nil || got.Election != nil {
		t.Fatalf("update clearing the election = %+v, %v", got, err)
	}
	if list, err := f.s.ListResolutions(ctx, f.eventID); err != nil || len(list) != 1 || list[0].Election != nil {
		t.Errorf("list = %+v, %v", list, err)
	}
}

// An election must name a live role and a live member; nothing is written
// otherwise.
func TestResolutionElectionValidation(t *testing.T) {
	f := newElectionFixture(t)
	ctx := context.Background()
	r := f.election(t, f.erika, OutcomeAdopted)
	gone, err := f.s.CreateNamed(ctx, Roles, "Beisitzer")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.DeleteNamed(ctx, Roles, gone.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.s.DeleteMember(ctx, f.max); err != nil {
		t.Fatal(err)
	}
	before := outboxTables(t, f.conn)["assembly_resolutions"]
	for name, e := range map[string]Election{
		"no role":        {MemberID: f.erika},
		"no member":      {RoleID: f.roleID},
		"unknown role":   {RoleID: "missing", MemberID: f.erika},
		"deleted role":   {RoleID: gone.ID, MemberID: f.erika},
		"unknown member": {RoleID: f.roleID, MemberID: "missing"},
		"deleted member": {RoleID: f.roleID, MemberID: f.max},
	} {
		in := resolutionInput("Wahl", 1, 0, 0, OutcomeAdopted)
		in.Election = &e
		if _, err := f.s.CreateResolution(ctx, f.eventID, f.itemID, in); !errors.Is(err, ErrInvalidElection) {
			t.Errorf("create %s: %v", name, err)
		}
		if _, err := f.s.UpdateResolution(ctx, f.eventID, r.ID, in); !errors.Is(err, ErrInvalidElection) {
			t.Errorf("update %s: %v", name, err)
		}
	}
	if after := outboxTables(t, f.conn)["assembly_resolutions"]; after != before {
		t.Errorf("refused writes made %d ops", after-before)
	}

	// An election whose member was deleted later keeps its values and reads
	// as removed; an update that keeps it is allowed.
	in := resolutionInput("Wahl", 1, 0, 0, OutcomeAdopted)
	in.Election = &Election{RoleID: f.roleID, MemberID: f.old}
	if _, err := f.s.UpdateResolution(ctx, f.eventID, r.ID, in); err != nil {
		t.Fatal(err)
	}
	if err := f.s.DeleteMember(ctx, f.old); err != nil {
		t.Fatal(err)
	}
	in.Election, in.KeepElection = nil, true
	got, err := f.s.UpdateResolution(ctx, f.eventID, r.ID, in)
	if err != nil || got.Election == nil || !got.Election.MemberRemoved || got.Election.MemberFirstName != "" || got.Election.Held {
		t.Errorf("election of a deleted member = %+v, %v", got.Election, err)
	}
}

// Taking over an adopted election adds the member to the office; previous
// holders stay unless removal is asked for. Nothing else changes.
func TestApplyElection(t *testing.T) {
	f := newElectionFixture(t)
	ctx := context.Background()
	r := f.election(t, f.erika, OutcomeAdopted)
	before := outboxTables(t, f.conn)

	res, err := f.s.ApplyElection(ctx, f.eventID, r.ID, ApplyElectionInput{Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.RoleID != f.roleID || res.MemberID != f.erika || res.AlreadyHeld || len(res.RemovedMemberIDs) != 0 {
		t.Errorf("result = %+v", res)
	}
	if got := f.holders(t); !slices.Equal(got, sorted(f.erika, f.old)) {
		t.Errorf("holders = %v, want Erika and the previous holder", got)
	}
	after := outboxTables(t, f.conn)
	for table, n := range after {
		if want := before[table] + map[string]int{"member_roles": 1}[table]; n != want {
			t.Errorf("outbox %s: %d ops, want %d", table, n, want)
		}
	}
	if list, _ := f.s.ListResolutions(ctx, f.eventID); len(list) != 1 || list[0].Election == nil || !list[0].Election.Held {
		t.Errorf("list after apply = %+v", list)
	}

	// Again, now removing the previous holder: Erika already holds it.
	res, err = f.s.ApplyElection(ctx, f.eventID, r.ID, ApplyElectionInput{Confirm: true, RemovePreviousHolders: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.AlreadyHeld || !slices.Equal(res.RemovedMemberIDs, []string{f.old}) {
		t.Errorf("result = %+v", res)
	}
	if got := f.holders(t); !slices.Equal(got, []string{f.erika}) {
		t.Errorf("holders = %v, want only Erika", got)
	}
	// The previous holder's link is tombstoned, not deleted, and comes back
	// when assigned again.
	var tombstoned int
	if err := f.conn.QueryRow(`SELECT COUNT(*) FROM member_roles WHERE member_id = ? AND role_id = ? AND deleted_at IS NOT NULL`,
		f.old, f.roleID).Scan(&tombstoned); err != nil || tombstoned != 1 {
		t.Errorf("tombstoned link of the previous holder: %d, %v", tombstoned, err)
	}

	// A third time changes nothing and writes nothing.
	before = outboxTables(t, f.conn)
	res, err = f.s.ApplyElection(ctx, f.eventID, r.ID, ApplyElectionInput{Confirm: true, RemovePreviousHolders: true})
	if err != nil || !res.AlreadyHeld || len(res.RemovedMemberIDs) != 0 {
		t.Errorf("repeat = %+v, %v", res, err)
	}
	if after := outboxTables(t, f.conn); after["member_roles"] != before["member_roles"] {
		t.Errorf("repeat wrote %d member_roles ops", after["member_roles"]-before["member_roles"])
	}
}

// Without confirmation, for a resolution that is no election or not
// adopted, or when role or member are gone, nothing is written.
func TestApplyElectionRefused(t *testing.T) {
	f := newElectionFixture(t)
	ctx := context.Background()
	adopted := f.election(t, f.erika, OutcomeAdopted)
	rejected := f.election(t, f.erika, OutcomeRejected)
	plain, err := f.s.CreateResolution(ctx, f.eventID, f.itemID, resolutionInput("Entlastung", 1, 0, 0, OutcomeAdopted))
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.s.CreateEvent(ctx, assemblyInput("Andere"))
	if err != nil {
		t.Fatal(err)
	}
	forMax := f.election(t, f.max, OutcomeAdopted)
	if err := f.s.DeleteMember(ctx, f.max); err != nil {
		t.Fatal(err)
	}
	before := outboxTables(t, f.conn)
	yes := ApplyElectionInput{Confirm: true, RemovePreviousHolders: true}
	for _, c := range []struct {
		name    string
		eventID string
		id      string
		in      ApplyElectionInput
		want    error
	}{
		{"not confirmed", f.eventID, adopted.ID, ApplyElectionInput{RemovePreviousHolders: true}, ErrElectionNotConfirmed},
		{"no election", f.eventID, plain.ID, yes, ErrNotAnElection},
		{"rejected", f.eventID, rejected.ID, yes, ErrElectionNotAdopted},
		{"deleted member", f.eventID, forMax.ID, yes, ErrElectionTargetGone},
		{"unknown resolution", f.eventID, "missing", yes, ErrNotFound},
		{"other assembly", other.ID, adopted.ID, yes, ErrNotFound},
		{"unknown assembly", "missing", adopted.ID, yes, ErrNotFound},
	} {
		if _, err := f.s.ApplyElection(ctx, c.eventID, c.id, c.in); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
	if after := outboxTables(t, f.conn); !maps.Equal(after, before) {
		t.Errorf("refused applies wrote ops: %v -> %v", before, after)
	}
	if err := f.s.DeleteNamed(ctx, Roles, f.roleID); err != nil {
		t.Fatal(err)
	}
	before = outboxTables(t, f.conn)
	if _, err := f.s.ApplyElection(ctx, f.eventID, adopted.ID, yes); !errors.Is(err, ErrElectionTargetGone) {
		t.Errorf("deleted role: %v", err)
	}
	if after := outboxTables(t, f.conn); !maps.Equal(after, before) {
		t.Errorf("refused applies wrote ops: %v -> %v", before, after)
	}
	var live int
	if err := f.conn.QueryRow(`SELECT COUNT(*) FROM member_roles WHERE member_id = ? AND deleted_at IS NULL`, f.erika).Scan(&live); err != nil || live != 0 {
		t.Errorf("Erika holds %d roles after refused applies, %v", live, err)
	}
}

// The election columns come through sync without the store's checks:
// references to unknown rows read as removed, half an election reads as
// none, and taking it over is refused.
func TestResolutionElectionFromSync(t *testing.T) {
	f := newElectionFixture(t)
	ctx := context.Background()
	r := f.election(t, f.erika, OutcomeAdopted)
	if _, err := f.conn.Exec(`UPDATE assembly_resolutions SET election_role_id = 'elsewhere', election_member_id = 'unknown' WHERE id = ?`, r.ID); err != nil {
		t.Fatal(err)
	}
	list, err := f.s.ListResolutions(ctx, f.eventID)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if e := list[0].Election; e == nil || !e.RoleRemoved || !e.MemberRemoved || e.RoleName != "" || e.Held {
		t.Errorf("election with unknown references = %+v", e)
	}
	if _, err := f.s.ApplyElection(ctx, f.eventID, r.ID, ApplyElectionInput{Confirm: true}); !errors.Is(err, ErrElectionTargetGone) {
		t.Errorf("apply with unknown references: %v", err)
	}
	if _, err := f.conn.Exec(`UPDATE assembly_resolutions SET election_role_id = ?, election_member_id = NULL WHERE id = ?`, f.roleID, r.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := f.s.ListResolutions(ctx, f.eventID); len(list) != 1 || list[0].Election != nil {
		t.Errorf("half an election reads as %+v", list[0].Election)
	}
	if _, err := f.s.ApplyElection(ctx, f.eventID, r.ID, ApplyElectionInput{Confirm: true}); !errors.Is(err, ErrNotAnElection) {
		t.Errorf("apply half an election: %v", err)
	}
}
