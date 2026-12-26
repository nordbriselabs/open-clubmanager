package store

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// unreadableDates are texts another device can store as a date and readTime
// does not accept.
var unreadableDates = []string{"31.12.2020", "9999-12-31T23:59:59-05:00"}

const memberDates = `SELECT COALESCE(m.birthday, '-') || '|' || COALESCE(m.entry_date, '-') || '|' || COALESCE(m.exit_date, '-') || '|' ||
	COALESCE(b.sepa_mandate_date, '-') || '|' || CASE WHEN b.member_id IS NULL THEN 'none' WHEN b.deleted_at IS NULL THEN 'live' ELSE 'deleted' END
	FROM members m LEFT JOIN member_bank_details b ON b.member_id = m.id WHERE m.id = ?`

// storedDates returns birthday, entry, exit and mandate date of a member as
// stored, and whether its bank row is live.
func storedDates(t *testing.T, conn *sql.DB, id string) string {
	t.Helper()
	var dates string
	if err := conn.QueryRow(memberDates, id).Scan(&dates); err != nil {
		t.Fatal(err)
	}
	return dates
}

func mustExec(t *testing.T, conn *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

// memberWithUnreadableDates creates a scoped member and sets all its dates to
// text, as a pull from another device would leave them. The returned input is
// what the member dialog sends for it: the dates are empty.
func memberWithUnreadableDates(t *testing.T, s *Store, conn *sql.DB, text string) (Member, MemberInput) {
	t.Helper()
	m, in := scopedMember(t, s, conn)
	mustExec(t, conn, `UPDATE members SET birthday = ?, entry_date = ?, exit_date = ? WHERE id = ?`, text, text, text, m.ID)
	mustExec(t, conn, `UPDATE member_bank_details SET sepa_mandate_date = ? WHERE member_id = ?`, text, m.ID)
	m, err := s.GetMember(context.Background(), m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m.Birthday != nil || m.EntryDate != nil || m.ExitDate != nil || m.Bank.SEPAMandateDate != nil {
		t.Fatalf("dates of %+v are readable", m)
	}
	in.Birthday, in.EntryDate, in.ExitDate, in.Bank.SEPAMandateDate = nil, nil, nil, nil
	return m, in
}

// forUnreadableDates runs fn for every text of unreadableDates.
func forUnreadableDates(t *testing.T, fn func(t *testing.T, text string)) {
	for _, text := range unreadableDates {
		t.Run(text, func(t *testing.T) { fn(t, text) })
	}
}

// A save that says nothing about the unreadable dates keeps them. Only the
// column that changed gets an op and a field clock.
func TestUpdateMemberKeepsUnreadableDates(t *testing.T) {
	forUnreadableDates(t, func(t *testing.T, text string) {
		s, conn := newTestStore(t)
		m, in := memberWithUnreadableDates(t, s, conn, text)
		clocks := fieldClocks(t, conn)

		in.FirstName = "Amazing Grace"
		all := MemberParts{Contact: true, Bank: true}
		in.Expected = &MemberVersion{Token: m.VersionToken(all), Visible: all}
		got, err := s.UpdateMember(context.Background(), m.ID, in)
		if err != nil {
			t.Fatalf("UpdateMember: %v", err)
		}
		if got.FirstName != "Amazing Grace" {
			t.Errorf("first name = %q", got.FirstName)
		}
		want := strings.Repeat(text+"|", 4) + "live"
		if dates := storedDates(t, conn, m.ID); dates != want {
			t.Errorf("stored dates = %s, want %s", dates, want)
		}
		ops := readOutbox(t, conn)
		if len(ops) != 1 || !reflect.DeepEqual(ops[0].op.Set, map[string]any{"first_name": "Amazing Grace"}) {
			t.Errorf("ops = %+v, want only the first name", ops)
		}
		before := strings.Split(clocks, "\n")
		for i, line := range strings.Split(fieldClocks(t, conn), "\n") {
			if i >= len(before) || (line != before[i] && !strings.Contains(line, " first_name ")) {
				t.Errorf("field clock changed: %q", line)
			}
		}
	})
}

// Every date is decided on its own: a readable one next to unreadable ones can
// be set and cleared, and a new date replaces the unreadable text.
func TestUpdateMemberReplacesUnreadableDates(t *testing.T) {
	const day = "2020-01-01T00:00:00.000Z"
	forUnreadableDates(t, func(t *testing.T, text string) {
		ctx := context.Background()
		s, conn := newTestStore(t)
		m, in := memberWithUnreadableDates(t, s, conn, text)

		steps := []struct {
			name   string
			change func()
			want   string
		}{
			{"set entry", func() { in.EntryDate = date("2020-01-01") }, text + "|" + day + "|" + text + "|" + text + "|live"},
			{"clear entry", func() { in.EntryDate = nil }, text + "|-|" + text + "|" + text + "|live"},
			{"set all", func() {
				d := date("2020-01-01")
				in.Birthday, in.EntryDate, in.ExitDate, in.Bank.SEPAMandateDate = d, d, d, d
			}, day + "|" + day + "|" + day + "|" + day + "|live"},
			{"clear all", func() {
				in.Birthday, in.EntryDate, in.ExitDate, in.Bank.SEPAMandateDate = nil, nil, nil, nil
			}, "-|-|-|-|live"},
		}
		for _, step := range steps {
			step.change()
			if _, err := s.UpdateMember(ctx, m.ID, in); err != nil {
				t.Fatalf("%s: %v", step.name, err)
			}
			if dates := storedDates(t, conn, m.ID); dates != step.want {
				t.Errorf("%s: stored dates = %s, want %s", step.name, dates, step.want)
			}
		}
	})
}

// Bank details that hold nothing but an unreadable mandate date look empty in
// the app; a save does not delete them.
func TestUpdateMemberKeepsBankWithOnlyUnreadableDate(t *testing.T) {
	forUnreadableDates(t, func(t *testing.T, text string) {
		s, conn := newTestStore(t)
		m, in := memberWithUnreadableDates(t, s, conn, text)
		mustExec(t, conn, `UPDATE member_bank_details SET account_holder = NULL, iban = NULL WHERE member_id = ?`, m.ID)

		in.Bank = MemberBank{}
		in.FirstName = "Amazing Grace"
		if _, err := s.UpdateMember(context.Background(), m.ID, in); err != nil {
			t.Fatalf("UpdateMember: %v", err)
		}
		want := strings.Repeat(text+"|", 4) + "live"
		if dates := storedDates(t, conn, m.ID); dates != want {
			t.Errorf("stored dates = %s, want %s", dates, want)
		}
		for _, e := range readOutbox(t, conn) {
			if e.scope == string(db.ScopeMembersBank) {
				t.Errorf("bank op %+v recorded", e.op)
			}
		}
	})
}

// Unreadable dates of a scope the device may not write do not count as a
// change, so the rest of the member can be saved.
func TestUpdateMemberReadOnlyScopeWithUnreadableDates(t *testing.T) {
	for _, onlyDate := range []bool{false, true} {
		for _, locked := range []db.Scope{db.ScopeMembersCore, db.ScopeMembersBank} {
			name := string(locked)
			if onlyDate {
				name += ", bank details with only the date"
			}
			t.Run(name, func(t *testing.T) {
				forUnreadableDates(t, func(t *testing.T, text string) {
					s, conn := newTestStore(t)
					m, in := memberWithUnreadableDates(t, s, conn, text)
					if onlyDate {
						mustExec(t, conn, `UPDATE member_bank_details SET account_holder = NULL, iban = NULL WHERE member_id = ?`, m.ID)
						in.Bank = MemberBank{}
					}
					in.Contact.City = ptr("Lübeck")
					got, err := s.UpdateMember(context.Background(), m.ID, in, locked)
					if err != nil {
						t.Fatalf("UpdateMember: %v", err)
					}
					if got.Contact.City == nil || *got.Contact.City != "Lübeck" {
						t.Errorf("contact = %+v, want city Lübeck", got.Contact)
					}
					want := strings.Repeat(text+"|", 4) + "live"
					if dates := storedDates(t, conn, m.ID); dates != want {
						t.Errorf("stored dates = %s, want %s", dates, want)
					}
					if ops := readOutbox(t, conn); len(ops) != 1 || ops[0].scope != string(db.ScopeMembersContact) {
						t.Errorf("ops = %+v, want one members.contact op", ops)
					}
				})
			})
		}
	}
}

// A real change of a scope the device may not write is still refused, also
// when it replaces an unreadable date, and nothing is written.
func TestUpdateMemberReadOnlyScopeRefusesReplacingUnreadableDates(t *testing.T) {
	cases := []struct {
		name   string
		locked db.Scope
		change func(in *MemberInput)
	}{
		{"name", db.ScopeMembersCore, func(in *MemberInput) { in.FirstName = "Amazing Grace" }},
		{"birthday", db.ScopeMembersCore, func(in *MemberInput) { in.Birthday = date("1906-12-09") }},
		{"entry", db.ScopeMembersCore, func(in *MemberInput) { in.EntryDate = date("2020-01-01") }},
		{"exit", db.ScopeMembersCore, func(in *MemberInput) { in.ExitDate = date("2020-01-01") }},
		{"mandate date", db.ScopeMembersBank, func(in *MemberInput) { in.Bank.SEPAMandateDate = date("2020-01-01") }},
		{"bank details removed", db.ScopeMembersBank, func(in *MemberInput) { in.Bank = MemberBank{} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			forUnreadableDates(t, func(t *testing.T, text string) {
				s, conn := newTestStore(t)
				m, in := memberWithUnreadableDates(t, s, conn, text)
				clocks := fieldClocks(t, conn)

				in.Contact.City = ptr("Lübeck")
				tc.change(&in)
				if _, err := s.UpdateMember(context.Background(), m.ID, in, tc.locked); !errors.Is(err, ErrReadOnlyScope) {
					t.Fatalf("UpdateMember = %v, want ErrReadOnlyScope", err)
				}
				if ops := readOutbox(t, conn); len(ops) != 0 {
					t.Errorf("ops = %+v, want none", ops)
				}
				if after := fieldClocks(t, conn); after != clocks {
					t.Errorf("field clocks changed:\n%s\nwant\n%s", after, clocks)
				}
				got, err := s.GetMember(context.Background(), m.ID)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(got, m) {
					t.Errorf("member changed: before %+v, after %+v", m, got)
				}
			})
		})
	}
}

// The unreadable date a member keeps is not passed on to the household it
// shares its bank details with, just as before: the others get no date.
func TestUpdateMemberDoesNotShareUnreadableDate(t *testing.T) {
	forUnreadableDates(t, func(t *testing.T, text string) {
		ctx := context.Background()
		s, conn := newTestStore(t)
		payer, in := memberWithUnreadableDates(t, s, conn, text)
		child, err := s.CreateMember(ctx, MemberInput{Number: 8, FirstName: "Ole", LastName: "Hopper"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateHousehold(ctx, HouseholdInput{Name: "Hopper", PayerID: &payer.ID, ShareBank: true,
			MemberIDs: []string{payer.ID, child.ID}}); err != nil {
			t.Fatal(err)
		}
		mustExec(t, conn, `UPDATE member_bank_details SET sepa_mandate_date = NULL WHERE member_id = ?`, child.ID)

		in.Bank = MemberBank{IBAN: ptr("DE89370400440532013000")}
		if _, err := s.UpdateMember(ctx, payer.ID, in); err != nil {
			t.Fatalf("UpdateMember: %v", err)
		}
		if dates, want := storedDates(t, conn, payer.ID), strings.Repeat(text+"|", 4)+"live"; dates != want {
			t.Errorf("stored dates of the payer = %s, want %s", dates, want)
		}
		if dates := storedDates(t, conn, child.ID); dates != "-|-|-|-|live" {
			t.Errorf("stored dates of the child = %s, want none", dates)
		}

		in.Bank = MemberBank{}
		if _, err := s.UpdateMember(ctx, payer.ID, in); err != nil {
			t.Fatalf("UpdateMember without bank details: %v", err)
		}
		if dates := storedDates(t, conn, child.ID); dates != "-|-|-|-|deleted" {
			t.Errorf("stored dates of the child = %s, want the bank details deleted", dates)
		}
	})
}

// Saving one member of a household that shares bank details does not delete an
// unreadable mandate date of another one either.
func TestUpdateMemberKeepsUnreadableDateOfHousehold(t *testing.T) {
	const other = "DE89370400440532013000"
	cases := []struct {
		name string
		bank MemberBank
		want string // mandate date and state of the child's bank row; "" keeps the unreadable date
	}{
		{"new account", MemberBank{IBAN: ptr(other)}, ""},
		{"bank details removed", MemberBank{}, ""},
		{"new account with date", MemberBank{IBAN: ptr(other), SEPAMandateDate: date("2020-01-01")}, "2020-01-01T00:00:00.000Z|live"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			forUnreadableDates(t, func(t *testing.T, text string) {
				ctx := context.Background()
				s, conn := newTestStore(t)
				payer, in := scopedMember(t, s, conn)
				child, err := s.CreateMember(ctx, MemberInput{Number: 8, FirstName: "Ole", LastName: "Hopper"})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.CreateHousehold(ctx, HouseholdInput{Name: "Hopper", PayerID: &payer.ID, ShareBank: true,
					MemberIDs: []string{payer.ID, child.ID}}); err != nil {
					t.Fatal(err)
				}
				mustExec(t, conn, `UPDATE member_bank_details SET sepa_mandate_date = ? WHERE member_id = ?`, text, child.ID)

				in.Bank = tc.bank
				if _, err := s.UpdateMember(ctx, payer.ID, in); err != nil {
					t.Fatalf("UpdateMember: %v", err)
				}
				got, err := s.GetMember(ctx, child.ID)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(got.Bank.IBAN, tc.bank.IBAN) {
					t.Errorf("IBAN of the child = %v, want the one of the payer", got.Bank.IBAN)
				}
				want := "-|-|-|" + tc.want
				if tc.want == "" {
					want = "-|-|-|" + text + "|live"
				}
				if dates := storedDates(t, conn, child.ID); dates != want {
					t.Errorf("stored dates of the child = %s, want %s", dates, want)
				}
			})
		})
	}
}
