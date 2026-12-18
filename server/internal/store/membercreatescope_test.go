package store

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// memberTables are the tables a member create may write, with the sync
// bookkeeping that records the write.
var memberTables = []string{
	"members", "member_contacts", "member_bank_details", "member_roles",
	"sync_outbox", "sync_field_clock",
}

// tableCounts returns the number of rows of each member table.
func tableCounts(t *testing.T, conn *sql.DB) map[string]int {
	t.Helper()
	counts := map[string]int{}
	for _, table := range memberTables {
		var n int
		if err := conn.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		counts[table] = n
	}
	return counts
}

// fullMemberInput returns a member input with data in every member scope and
// a role link.
func fullMemberInput(t *testing.T, s *Store) MemberInput {
	t.Helper()
	role, err := s.CreateNamed(context.Background(), Roles, "Trainer")
	if err != nil {
		t.Fatal(err)
	}
	return MemberInput{
		Number: 7, FirstName: "Grace", LastName: "Hopper", Gender: ptr(GenderFemale),
		Contact: MemberContact{Email: ptr("grace@example.org"), City: ptr("Kiel")},
		Bank:    MemberBank{AccountHolder: ptr("Grace Hopper"), IBAN: ptr("DE02120300000000202051")},
		RoleIDs: &[]string{role.ID},
	}
}

// A device that may not write members.core may not create a member at all,
// whatever else it may write: nothing is written.
func TestCreateMemberRefusesReadOnlyCore(t *testing.T) {
	for _, tc := range []struct {
		name     string
		readOnly []db.Scope
		strip    func(in *MemberInput)
	}{
		// e.g. a treasurer: only members.bank is writable.
		{"only bank writable", []db.Scope{db.ScopeMembersCore, db.ScopeMembersContact}, func(in *MemberInput) { in.Contact = MemberContact{} }},
		{"contact and bank writable", []db.Scope{db.ScopeMembersCore}, func(*MemberInput) {}},
		{"core only, empty input", []db.Scope{db.ScopeMembersCore}, func(in *MemberInput) {
			in.Contact, in.Bank, in.RoleIDs = MemberContact{}, MemberBank{}, nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, conn := newTestStore(t)
			in := fullMemberInput(t, s)
			tc.strip(&in)
			clearOutbox(t, conn)
			before := tableCounts(t, conn)

			if _, err := s.CreateMember(context.Background(), in, tc.readOnly...); !errors.Is(err, ErrReadOnlyScope) {
				t.Fatalf("CreateMember = %v, want ErrReadOnlyScope", err)
			}
			if after := tableCounts(t, conn); !maps.Equal(before, after) {
				t.Errorf("rows changed: before %v, after %v", before, after)
			}
		})
	}
}

// With members.core writable, data for a members.contact or members.bank
// scope the device may not write is refused, and nothing is written, also not
// the core row.
func TestCreateMemberRefusesDataOfReadOnlyScope(t *testing.T) {
	for _, tc := range []struct {
		name   string
		locked db.Scope
		input  func(in *MemberInput)
	}{
		{"iban", db.ScopeMembersBank, func(in *MemberInput) {}},
		{"sepa mandate date only", db.ScopeMembersBank, func(in *MemberInput) {
			in.Bank = MemberBank{SEPAMandateDate: date("2024-01-01")}
		}},
		{"email", db.ScopeMembersContact, func(in *MemberInput) { in.Bank = MemberBank{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, conn := newTestStore(t)
			in := fullMemberInput(t, s)
			tc.input(&in)
			clearOutbox(t, conn)
			before := tableCounts(t, conn)

			if _, err := s.CreateMember(context.Background(), in, tc.locked); !errors.Is(err, ErrReadOnlyScope) {
				t.Fatalf("CreateMember = %v, want ErrReadOnlyScope", err)
			}
			if after := tableCounts(t, conn); !maps.Equal(before, after) {
				t.Errorf("rows changed: before %v, after %v", before, after)
			}
		})
	}
}

// With members.core writable, a member without data for a read-only scope is
// created without any row or op of that scope.
func TestCreateMemberWithoutDataOfReadOnlyScope(t *testing.T) {
	for _, tc := range []struct {
		name   string
		locked db.Scope
		table  string
		strip  func(in *MemberInput)
	}{
		{"bank", db.ScopeMembersBank, "member_bank_details", func(in *MemberInput) { in.Bank = MemberBank{IBAN: ptr("")} }},
		{"contact", db.ScopeMembersContact, "member_contacts", func(in *MemberInput) { in.Contact = MemberContact{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s, conn := newTestStore(t)
			in := fullMemberInput(t, s)
			tc.strip(&in)
			clearOutbox(t, conn)

			m, err := s.CreateMember(ctx, in, tc.locked)
			if err != nil {
				t.Fatalf("CreateMember: %v", err)
			}
			if m.FirstName != "Grace" || len(m.Roles) != 1 {
				t.Errorf("member = %+v, want Grace with one role", m)
			}
			ops := readOutbox(t, conn)
			if len(ops) == 0 {
				t.Fatal("no ops recorded for the created member")
			}
			for _, e := range ops {
				if e.scope == string(tc.locked) {
					t.Errorf("%s op %+v recorded without write permission", e.scope, e.op)
				}
			}
			var n int
			if err := conn.QueryRow(`SELECT COUNT(*) FROM `+tc.table+` WHERE member_id = ?`, m.ID).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 0 {
				t.Errorf("%d rows in %s, want 0", n, tc.table)
			}
		})
	}
}
