package store

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// unknownGender is a gender a newer version could write and sync; this
// version does not know it.
const unknownGender = "nonbinary"

// memberWithUnknownGender creates a scoped member whose stored gender was
// set to unknownGender, as a pull from another device would leave it, and
// empties the outbox.
func memberWithUnknownGender(t *testing.T, s *Store, conn *sql.DB) (Member, MemberInput) {
	t.Helper()
	m, in := scopedMember(t, s, conn)
	if _, err := conn.Exec(`UPDATE members SET gender = ? WHERE id = ?`, unknownGender, m.ID); err != nil {
		t.Fatal(err)
	}
	m, err := s.GetMember(context.Background(), m.ID)
	if err != nil {
		t.Fatal(err)
	}
	in.Gender = ptr(unknownGender)
	return m, in
}

// A device that may not write members.core saves new contact data of a
// member with an unknown stored gender. Sending the stored gender unchanged
// is accepted, and only the contact op is recorded.
func TestUpdateMemberReadOnlyCoreKeepsUnknownGender(t *testing.T) {
	ctx := context.Background()
	s, conn := newTestStore(t)
	m, in := memberWithUnknownGender(t, s, conn)

	in.Contact.City = ptr("Lübeck")
	got, err := s.UpdateMember(ctx, m.ID, in, db.ScopeMembersCore)
	if err != nil {
		t.Fatalf("UpdateMember: %v", err)
	}
	if got.Contact.City == nil || *got.Contact.City != "Lübeck" {
		t.Errorf("contact = %+v, want city Lübeck", got.Contact)
	}
	if got.Gender == nil || *got.Gender != unknownGender {
		t.Errorf("gender = %v, want %q", got.Gender, unknownGender)
	}
	ops := readOutbox(t, conn)
	if len(ops) != 1 || ops[0].scope != string(db.ScopeMembersContact) {
		t.Fatalf("ops = %+v, want one members.contact op", ops)
	}
}

// A device that may write members.core can keep an unknown stored gender
// unchanged while it edits other master data.
func TestUpdateMemberKeepsUnknownGender(t *testing.T) {
	ctx := context.Background()
	s, conn := newTestStore(t)
	m, in := memberWithUnknownGender(t, s, conn)

	in.FirstName = "Amazing Grace"
	got, err := s.UpdateMember(ctx, m.ID, in)
	if err != nil {
		t.Fatalf("UpdateMember: %v", err)
	}
	if got.FirstName != "Amazing Grace" || got.Gender == nil || *got.Gender != unknownGender {
		t.Errorf("member = %+v, want new first name and gender %q", got, unknownGender)
	}
}

// An unknown gender that differs from the stored one is still invalid, with
// or without write permission on members.core, and nothing of the save is
// written.
func TestUpdateMemberRejectsChangedUnknownGender(t *testing.T) {
	for _, tc := range []struct {
		name     string
		stored   *string
		readOnly []db.Scope
	}{
		{"unknown to other unknown", ptr(unknownGender), nil},
		{"unknown to other unknown, core read-only", ptr(unknownGender), []db.Scope{db.ScopeMembersCore}},
		{"known to unknown", nil, nil},
		{"known to unknown, core read-only", nil, []db.Scope{db.ScopeMembersCore}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s, conn := newTestStore(t)
			var m Member
			var in MemberInput
			if tc.stored != nil {
				m, in = memberWithUnknownGender(t, s, conn)
			} else {
				m, in = scopedMember(t, s, conn)
			}
			clocks := fieldClocks(t, conn)

			in.Gender = ptr("agender")
			in.Contact.City = ptr("Lübeck")
			_, err := s.UpdateMember(ctx, m.ID, in, tc.readOnly...)
			var ve *ValidationError
			if !errors.As(err, &ve) || !reflect.DeepEqual(ve.Fields, []FieldError{{Field: "gender", Code: CodeInvalid}}) {
				t.Fatalf("UpdateMember = %v, want gender: invalid", err)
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

// A new member never gets an unknown gender, even when another member
// already carries that value.
func TestCreateMemberRejectsUnknownGender(t *testing.T) {
	ctx := context.Background()
	s, conn := newTestStore(t)
	memberWithUnknownGender(t, s, conn)

	_, err := s.CreateMember(ctx, MemberInput{Number: 8, FirstName: "Ada", LastName: "Lovelace", Gender: ptr(unknownGender)})
	var ve *ValidationError
	if !errors.As(err, &ve) || !reflect.DeepEqual(ve.Fields, []FieldError{{Field: "gender", Code: CodeInvalid}}) {
		t.Fatalf("CreateMember = %v, want gender: invalid", err)
	}
	if ops := readOutbox(t, conn); len(ops) != 0 {
		t.Errorf("ops = %+v, want none", ops)
	}
}
