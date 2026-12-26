package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// fieldClocks returns every field clock as one line per column.
func fieldClocks(t *testing.T, conn *sql.DB) string {
	t.Helper()
	rows, err := conn.Query(`SELECT tbl, pk, col, hlc FROM sync_field_clock ORDER BY tbl, pk, col`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var tbl, pk, col, ts string
		if err := rows.Scan(&tbl, &pk, &col, &ts); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "%s %s %s %s\n", tbl, pk, col, ts)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// scopedMember creates a member with data in every member scope and a role,
// and empties the outbox.
func scopedMember(t *testing.T, s *Store, conn *sql.DB) (Member, MemberInput) {
	t.Helper()
	ctx := context.Background()
	role, err := s.CreateNamed(ctx, Roles, "Trainer")
	if err != nil {
		t.Fatal(err)
	}
	in := MemberInput{
		Number: 7, FirstName: "Grace", LastName: "Hopper", Gender: ptr(GenderFemale),
		Birthday: date("1906-12-09"), EntryDate: date("2020-01-01"), Comment: ptr("Gründungsmitglied"),
		Contact: MemberContact{Email: ptr("grace@example.org"), City: ptr("Kiel")},
		Bank:    MemberBank{AccountHolder: ptr("Grace Hopper"), IBAN: ptr("DE02120300000000202051")},
		RoleIDs: &[]string{role.ID},
	}
	m, err := s.CreateMember(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	clearOutbox(t, conn)
	return m, in
}

// A device that may not write members.core saves new contact data: only the
// contact op is recorded, the core columns, links and their field clocks stay
// as they were.
func TestUpdateMemberKeepsReadOnlyCore(t *testing.T) {
	ctx := context.Background()
	s, conn := newTestStore(t)
	m, in := scopedMember(t, s, conn)
	clocks := fieldClocks(t, conn)

	in.Contact.City = ptr("Lübeck")
	got, err := s.UpdateMember(ctx, m.ID, in, db.ScopeMembersCore)
	if err != nil {
		t.Fatalf("UpdateMember: %v", err)
	}
	if got.Contact.City == nil || *got.Contact.City != "Lübeck" {
		t.Errorf("contact = %+v, want city Lübeck", got.Contact)
	}
	ops := readOutbox(t, conn)
	if len(ops) != 1 || ops[0].scope != string(db.ScopeMembersContact) {
		t.Fatalf("ops = %+v, want one members.contact op", ops)
	}
	for _, e := range ops {
		if e.scope == string(db.ScopeMembersCore) {
			t.Errorf("members.core op %+v recorded without write permission", e.op)
		}
	}
	if got.FirstName != m.FirstName || got.Number != m.Number || !reflect.DeepEqual(got.Gender, m.Gender) ||
		!reflect.DeepEqual(got.Comment, m.Comment) || !reflect.DeepEqual(got.Roles, m.Roles) || !got.UpdatedAt.Equal(m.UpdatedAt) {
		t.Errorf("core changed: before %+v, after %+v", m, got)
	}
	after := fieldClocks(t, conn)
	for _, line := range strings.Split(clocks, "\n") {
		if strings.HasPrefix(line, "members ") || strings.HasPrefix(line, "member_roles ") {
			if !strings.Contains(after, line) {
				t.Errorf("core field clock %q changed", line)
			}
		}
	}
}

// A live link to a deleted role, as left by a sync race between deleting the
// role and assigning it, is not shown by GetMember. Saving the links that
// GetMember returned is no change to members.core and must not be refused.
func TestUpdateMemberReadOnlyCoreIgnoresLinksToDeletedEntities(t *testing.T) {
	ctx := context.Background()
	s, conn := newTestStore(t)
	m, in := scopedMember(t, s, conn)
	gone, err := s.CreateNamed(ctx, Roles, "Kassenwart")
	if err != nil {
		t.Fatal(err)
	}
	roleIDs := append(*in.RoleIDs, gone.ID)
	in.RoleIDs = &roleIDs
	if _, err := s.UpdateMember(ctx, m.ID, in); err != nil {
		t.Fatal(err)
	}
	// The role is tombstoned while the link stays live.
	if _, err := conn.Exec(`UPDATE roles SET deleted_at = '2026-01-01T00:00:00Z' WHERE id = ?`, gone.ID); err != nil {
		t.Fatal(err)
	}
	clearOutbox(t, conn)

	shown, err := s.GetMember(ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, r := range shown.Roles {
		ids = append(ids, r.ID)
	}
	in.RoleIDs = &ids
	in.Contact.City = ptr("Lübeck")
	if _, err := s.UpdateMember(ctx, m.ID, in, db.ScopeMembersCore); err != nil {
		t.Fatalf("UpdateMember: %v", err)
	}
	for _, e := range readOutbox(t, conn) {
		if e.scope == string(db.ScopeMembersCore) {
			t.Errorf("members.core op %+v recorded without write permission", e.op)
		}
	}
}

// Input that would change a scope the device may not write is refused with
// ErrReadOnlyScope, and nothing of the save is written: no column, no field
// clock, no op, also not for the scopes the device may write.
func TestUpdateMemberRejectsChangesToReadOnlyScopes(t *testing.T) {
	cases := []struct {
		name   string
		locked db.Scope
		change func(in *MemberInput)
	}{
		{"core column", db.ScopeMembersCore, func(in *MemberInput) { in.FirstName = "Amazing Grace" }},
		{"core gender", db.ScopeMembersCore, func(in *MemberInput) { in.Gender = nil }},
		{"core links", db.ScopeMembersCore, func(in *MemberInput) { in.RoleIDs = &[]string{} }},
		{"contact column", db.ScopeMembersContact, func(in *MemberInput) { in.Contact.Email = ptr("g@example.org") }},
		{"contact removed", db.ScopeMembersContact, func(in *MemberInput) { in.Contact = MemberContact{} }},
		{"bank column", db.ScopeMembersBank, func(in *MemberInput) { in.Bank.IBAN = ptr("DE89370400440532013000") }},
		{"bank removed", db.ScopeMembersBank, func(in *MemberInput) { in.Bank = MemberBank{} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s, conn := newTestStore(t)
			m, in := scopedMember(t, s, conn)
			clocks := fieldClocks(t, conn)

			// A change to a writable scope rides along and must not be
			// written either.
			if tc.locked == db.ScopeMembersBank {
				in.Comment = ptr("geändert")
			} else {
				in.Bank.BankName = ptr("Förde Sparkasse")
			}
			tc.change(&in)
			if _, err := s.UpdateMember(ctx, m.ID, in, tc.locked); !errors.Is(err, ErrReadOnlyScope) {
				t.Fatalf("UpdateMember = %v, want ErrReadOnlyScope", err)
			}
			if ops := readOutbox(t, conn); len(ops) != 0 {
				t.Errorf("ops = %+v, want none", ops)
			}
			if after := fieldClocks(t, conn); after != clocks {
				t.Errorf("field clocks changed:\n%s\nwant\n%s", after, clocks)
			}
			got, err := s.GetMember(ctx, m.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, m) {
				t.Errorf("member changed: before %+v, after %+v", m, got)
			}
		})
	}
}

// Bank columns the input says nothing about keep their stored values; other
// columns are written, and on a device that may not write bank data only those
// count as a change.
func TestUpdateMemberKeepBank(t *testing.T) {
	const iban, other = "DE02120300000000202051", "DE89370400440532013000"
	cases := []struct {
		name     string
		bank     MemberBank
		keep     []string
		readOnly []db.Scope
		wantErr  error
		wantIBAN *string // nil: bank details gone
		wantOps  int
	}{
		{"all kept", MemberBank{IBAN: ptr(other)}, BankColumns, nil, nil, ptr(iban), 0},
		{"others kept", MemberBank{IBAN: ptr(other)}, []string{"account_holder", "bic", "bank_name", "sepa_mandate_date"}, nil, nil, ptr(other), 1},
		{"nothing kept", MemberBank{}, nil, nil, nil, nil, 1},
		{"all kept, read-only", MemberBank{}, BankColumns, []db.Scope{db.ScopeMembersBank}, nil, ptr(iban), 0},
		{"unchanged, read-only", MemberBank{IBAN: ptr(iban)}, []string{"account_holder"}, []db.Scope{db.ScopeMembersBank}, nil, ptr(iban), 0},
		{"changed, read-only", MemberBank{IBAN: ptr(other)}, []string{"account_holder"}, []db.Scope{db.ScopeMembersBank}, ErrReadOnlyScope, ptr(iban), 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, conn := newTestStore(t)
			m, in := scopedMember(t, s, conn)
			in.Bank, in.KeepBank = tc.bank, tc.keep
			if _, err := s.UpdateMember(context.Background(), m.ID, in, tc.readOnly...); !errors.Is(err, tc.wantErr) {
				t.Fatalf("UpdateMember = %v, want %v", err, tc.wantErr)
			}
			want := MemberBank{}
			if tc.wantIBAN != nil {
				want = MemberBank{AccountHolder: ptr("Grace Hopper"), IBAN: tc.wantIBAN}
			}
			got, err := s.GetMember(context.Background(), m.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Bank, want) {
				t.Errorf("bank = %+v, want %+v", got.Bank, want)
			}
			if ops := readOutbox(t, conn); len(ops) != tc.wantOps {
				t.Errorf("ops = %+v, want %d", ops, tc.wantOps)
			}
		})
	}
}

// The same for contact columns, also for a device that may read but not write
// them.
func TestUpdateMemberKeepContact(t *testing.T) {
	stored := MemberContact{Email: ptr("grace@example.org"), City: ptr("Kiel")}
	allButEmail := []string{"phone", "phone_mobile", "street", "postal_code", "city", "state"}
	readOnly := []db.Scope{db.ScopeMembersContact}
	cases := []struct {
		name     string
		contact  MemberContact
		keep     []string
		readOnly []db.Scope
		wantErr  error
		want     MemberContact
		wantOps  int
	}{
		{"all kept", MemberContact{Email: ptr("g@example.org")}, ContactColumns, nil, nil, stored, 0},
		{"others kept", MemberContact{Email: ptr("g@example.org")}, allButEmail, nil, nil, MemberContact{Email: ptr("g@example.org"), City: ptr("Kiel")}, 1},
		{"email cleared", MemberContact{}, allButEmail, nil, nil, MemberContact{City: ptr("Kiel")}, 1},
		{"nothing kept", MemberContact{}, nil, nil, nil, MemberContact{}, 1},
		{"all kept, read-only", MemberContact{}, ContactColumns, readOnly, nil, stored, 0},
		{"unchanged, read-only", MemberContact{Email: ptr("grace@example.org")}, allButEmail, readOnly, nil, stored, 0},
		{"changed, read-only", MemberContact{Email: ptr("g@example.org")}, allButEmail, readOnly, ErrReadOnlyScope, stored, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, conn := newTestStore(t)
			m, in := scopedMember(t, s, conn)
			in.Contact, in.KeepContact = tc.contact, tc.keep
			if _, err := s.UpdateMember(context.Background(), m.ID, in, tc.readOnly...); !errors.Is(err, tc.wantErr) {
				t.Fatalf("UpdateMember = %v, want %v", err, tc.wantErr)
			}
			got, err := s.GetMember(context.Background(), m.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Contact, tc.want) {
				t.Errorf("contact = %+v, want %+v", got.Contact, tc.want)
			}
			if ops := readOutbox(t, conn); len(ops) != tc.wantOps {
				t.Errorf("ops = %+v, want %d", ops, tc.wantOps)
			}
		})
	}
}

// A read-only scope of a missing member is still reported as not found.
func TestUpdateMemberReadOnlyMissing(t *testing.T) {
	s, _ := newTestStore(t)
	_, err := s.UpdateMember(context.Background(), "missing", MemberInput{Number: 1, FirstName: "M", LastName: "M"}, db.ScopeMembersCore)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateMember = %v, want ErrNotFound", err)
	}
}

// Without write permission for members.contact a save does not copy the
// address to the other members of a sharing household.
func TestUpdateMemberReadOnlyContactSkipsHouseholdShare(t *testing.T) {
	ctx := context.Background()
	s, conn := newTestStore(t)
	parent, err := s.CreateMember(ctx, MemberInput{Number: 1, FirstName: "Pia", LastName: "Kite",
		Contact: MemberContact{Street: ptr("Deich 1"), City: ptr("Kiel")}})
	if err != nil {
		t.Fatal(err)
	}
	child, err := s.CreateMember(ctx, MemberInput{Number: 2, FirstName: "Ole", LastName: "Kite"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateHousehold(ctx, HouseholdInput{Name: "Familie Kite", ShareAddress: true,
		MemberIDs: []string{parent.ID, child.ID}}); err != nil {
		t.Fatal(err)
	}
	// The child's address differs, as after a change received from another
	// device.
	if _, err := conn.Exec(`UPDATE member_contacts SET city = 'Sylt' WHERE member_id = ?`, child.ID); err != nil {
		t.Fatal(err)
	}
	clearOutbox(t, conn)

	if _, err := s.UpdateMember(ctx, parent.ID, MemberInput{Number: 1, FirstName: "Pia", LastName: "Kite",
		Comment: ptr("Kassenprüferin"), Contact: MemberContact{Street: ptr("Deich 1"), City: ptr("Kiel")}},
		db.ScopeMembersContact); err != nil {
		t.Fatalf("UpdateMember: %v", err)
	}
	for _, e := range readOutbox(t, conn) {
		if e.scope != string(db.ScopeMembersCore) {
			t.Errorf("%s op %+v recorded without write permission", e.scope, e.op)
		}
	}
	got, _ := s.GetMember(ctx, child.ID)
	if got.Contact.City == nil || *got.Contact.City != "Sylt" {
		t.Errorf("child contact = %+v, want city Sylt kept", got.Contact)
	}
}
