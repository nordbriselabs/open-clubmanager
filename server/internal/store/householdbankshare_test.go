package store

import (
	"context"
	"database/sql"
	"reflect"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

const (
	ibanShared = "DE02120300000000202051"
	ibanOther  = "DE89370400440532013000"
	ibanNew    = "AT611904300234573201"
)

// bankPair creates two members with the given bank details and mandate dates as
// stored, "" for none. With share they form a household that shares its bank
// details, without the first one's details having been taken over.
func bankPair(t *testing.T, s *Store, conn *sql.DB, first, second MemberBank, firstDate, secondDate string, share bool) (a, b Member, in MemberInput) {
	t.Helper()
	ctx := context.Background()
	in = MemberInput{Number: 1, FirstName: "Grace", LastName: "Hopper", Bank: first}
	a, err := s.CreateMember(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	b, err = s.CreateMember(ctx, MemberInput{Number: 2, FirstName: "Ole", LastName: "Hopper", Bank: second})
	if err != nil {
		t.Fatal(err)
	}
	for id, text := range map[string]string{a.ID: firstDate, b.ID: secondDate} {
		if text != "" {
			mustExec(t, conn, `UPDATE member_bank_details SET sepa_mandate_date = ? WHERE member_id = ?`, text, id)
		}
	}
	if share {
		if _, err := s.CreateHousehold(ctx, HouseholdInput{Name: "Hopper", PayerID: &a.ID, MemberIDs: []string{a.ID, b.ID}}); err != nil {
			t.Fatal(err)
		}
		mustExec(t, conn, `UPDATE households SET share_bank = 1`)
	}
	clearOutbox(t, conn)
	return a, b, in
}

// storedBank returns the live bank details of a member as stored.
func storedBank(t *testing.T, conn *sql.DB, id string) string {
	t.Helper()
	var text string
	err := conn.QueryRow(`SELECT COALESCE(account_holder,'-') || '|' || COALESCE(iban,'-') || '|' || COALESCE(bic,'-') || '|' ||
		COALESCE(bank_name,'-') || '|' || COALESCE(sepa_mandate_date,'-') FROM member_bank_details
		WHERE member_id = ? AND deleted_at IS NULL`, id).Scan(&text)
	if err == sql.ErrNoRows {
		return "none"
	}
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// bankOps returns the columns recorded for the sync in the bank details of a
// member, one map per change.
func bankOps(t *testing.T, conn *sql.DB, id string) []map[string]any {
	t.Helper()
	var sets []map[string]any
	for _, e := range readOutbox(t, conn) {
		if e.scope == string(db.ScopeMembersBank) && e.op.PK["member_id"] == id {
			sets = append(sets, e.op.Set)
		}
	}
	return sets
}

// With an unchanged IBAN only the changed details go to the household, and only
// to members with the same IBAN (#650).
func TestUpdateMemberSharesChangedDetailsOfTheSameAccount(t *testing.T) {
	const day = "2024-05-01T00:00:00.000Z"
	source := MemberBank{AccountHolder: ptr("Grace Hopper"), IBAN: ptr(ibanShared), BIC: ptr("GENODEF1XXX"),
		BankName: ptr("Kieler Bank"), SEPAMandateDate: date("2023-01-01")}
	own := func(iban *string) MemberBank {
		return MemberBank{AccountHolder: ptr("Ole Hopper"), IBAN: iban, BankName: ptr("Ole-Bank"), SEPAMandateDate: date("2022-02-02")}
	}
	setDate := func(b *MemberBank) { b.SEPAMandateDate = date("2024-05-01") }
	for _, c := range []struct {
		name   string
		source MemberBank
		target MemberBank
		stored string // spelling of the IBAN in the target's row, "" as entered
		change func(b *MemberBank)
		want   map[string]any // the only change recorded for the target, nil for none
	}{
		{"other IBAN, mandate date", source, own(ptr(ibanOther)), "", setDate, nil},
		{"other IBAN, all but the IBAN", source, own(ptr(ibanOther)), "", func(b *MemberBank) {
			*b = MemberBank{AccountHolder: ptr("G. Hopper"), IBAN: b.IBAN, BIC: ptr("BYLADEM1001"), BankName: ptr("Neue Bank"), SEPAMandateDate: date("2024-05-01")}
		}, nil},
		{"no IBAN", source, own(nil), "", setDate, nil},
		{"no bank details", source, MemberBank{}, "", setDate, nil},
		{"neither has an IBAN", own(nil), own(nil), "", setDate, nil},
		{"same IBAN, mandate date", source, own(ptr(ibanShared)), "", setDate, map[string]any{"sepa_mandate_date": day}},
		{"same IBAN, holder", source, own(ptr(ibanShared)), "", func(b *MemberBank) { b.AccountHolder = ptr("G. Hopper") },
			map[string]any{"account_holder": "G. Hopper"}},
		{"same IBAN, mandate date cleared", source, own(ptr(ibanShared)), "", func(b *MemberBank) { b.SEPAMandateDate = nil },
			map[string]any{"sepa_mandate_date": nil}},
		{"same IBAN stored in another spelling", source, own(ptr(ibanShared)), "de02 1203 0000 0000 2020 51", setDate,
			map[string]any{"sepa_mandate_date": day}},
		{"IBAN entered in another spelling", source, own(ptr(ibanOther)), "", func(b *MemberBank) {
			b.IBAN = ptr("de02 1203 0000 0000 2020 51")
			setDate(b)
		}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, conn := newTestStore(t)
			a, b, in := bankPair(t, s, conn, c.source, c.target, "", "", true)
			if c.stored != "" {
				mustExec(t, conn, `UPDATE member_bank_details SET iban = ? WHERE member_id = ?`, c.stored, b.ID)
			}
			before := storedBank(t, conn, b.ID)

			c.change(&in.Bank)
			if _, err := s.UpdateMember(context.Background(), a.ID, in); err != nil {
				t.Fatalf("UpdateMember: %v", err)
			}
			if len(bankOps(t, conn, a.ID)) != 1 {
				t.Error("the change of the member itself was not recorded")
			}
			ops := bankOps(t, conn, b.ID)
			if c.want == nil {
				if after := storedBank(t, conn, b.ID); after != before {
					t.Errorf("bank details of the other member = %s, want %s", after, before)
				}
				if len(ops) != 0 {
					t.Errorf("changes of the other member = %v, want none", ops)
				}
				return
			}
			if len(ops) != 1 || !reflect.DeepEqual(ops[0], c.want) {
				t.Errorf("changes of the other member = %v, want only %v", ops, c.want)
			}
		})
	}
}

// A changed or cleared IBAN still applies to the whole household, with all
// other details, whatever account the others have.
func TestUpdateMemberSharesChangedIBANWithAll(t *testing.T) {
	for name, c := range map[string]struct {
		bank MemberBank
		want string
	}{
		"changed":               {MemberBank{AccountHolder: ptr("Grace Hopper"), IBAN: ptr(ibanNew)}, "Grace Hopper|" + ibanNew + "|-|-|-"},
		"only the IBAN cleared": {MemberBank{AccountHolder: ptr("Grace Hopper")}, "Grace Hopper|-|-|-|-"},
		"all cleared":           {MemberBank{}, "none"},
	} {
		t.Run(name, func(t *testing.T) {
			s, conn := newTestStore(t)
			a, b, in := bankPair(t, s, conn, MemberBank{AccountHolder: ptr("Grace Hopper"), IBAN: ptr(ibanShared)},
				MemberBank{AccountHolder: ptr("Ole Hopper"), IBAN: ptr(ibanOther), SEPAMandateDate: date("2022-02-02")}, "", "", true)
			in.Bank = c.bank
			if _, err := s.UpdateMember(context.Background(), a.ID, in); err != nil {
				t.Fatalf("UpdateMember: %v", err)
			}
			if got := storedBank(t, conn, b.ID); got != c.want {
				t.Errorf("bank details of the other member = %s, want %s", got, c.want)
			}
		})
	}
}

// A mandate date the app cannot read is no date to pass on, and only a readable
// one replaces it. Taking over the payer's account and sharing a changed one
// follow the same rule (#650).
func TestSharedBankDetailsAndUnreadableMandateDate(t *testing.T) {
	const (
		day      = "2024-05-01T00:00:00.000Z"
		otherDay = "2022-02-02T00:00:00.000Z"
	)
	forUnreadableDates(t, func(t *testing.T, text string) {
		for _, c := range []struct {
			name         string
			source, dest string // mandate dates before
			want         string // mandate date of dest after, "" for none
		}{
			{"unreadable, other readable", text, day, day},
			{"unreadable, other has none", text, "", ""},
			{"unreadable, other unreadable too", text, "1.1.21", "1.1.21"},
			{"none, other unreadable", "", text, text},
			{"readable, other unreadable", day, text, day},
			{"readable, other readable", day, otherDay, day},
			{"none, other readable", "", otherDay, ""},
		} {
			check := func(t *testing.T, conn *sql.DB, id, iban string) {
				t.Helper()
				want := c.want
				if want == "" {
					want = "-"
				}
				if got := storedBank(t, conn, id); got != "Grace Hopper|"+iban+"|-|-|"+want {
					t.Errorf("bank details = %s, want IBAN %s and mandate date %s", got, iban, want)
				}
				for _, set := range bankOps(t, conn, id) {
					if _, ok := set["sepa_mandate_date"]; ok && c.want == c.dest {
						t.Errorf("change %v recorded for a mandate date that stays", set)
					}
				}
			}
			source := MemberBank{AccountHolder: ptr("Grace Hopper"), IBAN: ptr(ibanShared)}
			dest := MemberBank{AccountHolder: ptr("Ole Hopper"), IBAN: ptr(ibanOther)}

			t.Run("household saved/"+c.name, func(t *testing.T) {
				s, conn := newTestStore(t)
				a, b, _ := bankPair(t, s, conn, source, dest, c.source, c.dest, false)
				if _, err := s.CreateHousehold(context.Background(), HouseholdInput{Name: "Hopper", PayerID: &a.ID, ShareBank: true,
					MemberIDs: []string{a.ID, b.ID}}); err != nil {
					t.Fatal(err)
				}
				check(t, conn, b.ID, ibanShared)
			})
			t.Run("IBAN changed/"+c.name, func(t *testing.T) {
				s, conn := newTestStore(t)
				a, b, in := bankPair(t, s, conn, source, dest, c.source, c.dest, true)
				in.Bank.IBAN = ptr(ibanNew)
				if c.source == day {
					in.Bank.SEPAMandateDate = date("2024-05-01")
				}
				if _, err := s.UpdateMember(context.Background(), a.ID, in); err != nil {
					t.Fatal(err)
				}
				check(t, conn, b.ID, ibanNew)
			})
		}

		t.Run("household saved, same IBAN", func(t *testing.T) {
			s, conn := newTestStore(t)
			bank := MemberBank{AccountHolder: ptr("Grace Hopper"), IBAN: ptr(ibanShared)}
			a, b, _ := bankPair(t, s, conn, bank, bank, text, day, false)
			if _, err := s.CreateHousehold(context.Background(), HouseholdInput{Name: "Hopper", PayerID: &a.ID, ShareBank: true,
				MemberIDs: []string{a.ID, b.ID}}); err != nil {
				t.Fatal(err)
			}
			if got, want := storedBank(t, conn, b.ID), "Grace Hopper|"+ibanShared+"|-|-|"+day; got != want {
				t.Errorf("bank details = %s, want %s", got, want)
			}
			if ops := bankOps(t, conn, b.ID); len(ops) != 0 {
				t.Errorf("changes = %v, want none", ops)
			}
		})

		t.Run("other detail changed, same IBAN", func(t *testing.T) {
			s, conn := newTestStore(t)
			bank := MemberBank{AccountHolder: ptr("Grace Hopper"), IBAN: ptr(ibanShared)}
			a, b, in := bankPair(t, s, conn, bank, bank, text, day, true)
			in.Bank.BankName = ptr("Kieler Bank")
			if _, err := s.UpdateMember(context.Background(), a.ID, in); err != nil {
				t.Fatal(err)
			}
			if ops := bankOps(t, conn, b.ID); len(ops) != 1 || !reflect.DeepEqual(ops[0], map[string]any{"bank_name": "Kieler Bank"}) {
				t.Errorf("changes = %v, want only the bank", ops)
			}
		})

		t.Run("readable date cleared, other unreadable", func(t *testing.T) {
			s, conn := newTestStore(t)
			bank := MemberBank{AccountHolder: ptr("Grace Hopper"), IBAN: ptr(ibanShared)}
			a, b, in := bankPair(t, s, conn, bank, bank, day, text, true)
			if _, err := s.UpdateMember(context.Background(), a.ID, in); err != nil {
				t.Fatal(err)
			}
			if ops := bankOps(t, conn, b.ID); len(ops) != 0 {
				t.Errorf("changes = %v, want none", ops)
			}
		})
	})
}
