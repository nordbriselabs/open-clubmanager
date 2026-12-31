package store

import (
	"context"
	"database/sql"
	"errors"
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
// details, without the first one's details having been taken over. in is the
// input of the first one, with the IBAN of the second confirmed to be replaced.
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
	in.ConfirmedIBANs = []string{b.ID}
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
// one replaces it (#650). A member that gets another IBAN does not keep the
// date of the account it had: it gets the one of the payer, or the one entered
// together with a changed IBAN, or none (#880).
func TestSharedBankDetailsAndUnreadableMandateDate(t *testing.T) {
	const (
		day      = "2024-05-01T00:00:00.000Z"
		otherDay = "2022-02-02T00:00:00.000Z"
		newDay   = "2026-06-01T00:00:00.000Z"
	)
	forUnreadableDates(t, func(t *testing.T, text string) {
		for _, c := range []struct {
			name         string
			source, dest string // mandate dates before
			// Mandate date of dest, "" for none, after the household was saved
			// and after the source got another IBAN with the same date.
			saved, changed string
		}{
			{"unreadable, other readable", text, day, "", ""},
			{"unreadable, other has none", text, "", "", ""},
			{"unreadable, other unreadable too", text, "1.1.21", "1.1.21", "1.1.21"},
			{"none, other unreadable", "", text, text, text},
			{"readable, other unreadable", day, text, day, text},
			{"readable, other readable", day, otherDay, day, ""},
			{"none, other readable", "", otherDay, "", ""},
		} {
			check := func(t *testing.T, conn *sql.DB, id, iban, mandate string) {
				t.Helper()
				want := mandate
				if want == "" {
					want = "-"
				}
				if got := storedBank(t, conn, id); got != "Grace Hopper|"+iban+"|-|-|"+want {
					t.Errorf("bank details = %s, want IBAN %s and mandate date %s", got, iban, want)
				}
				for _, set := range bankOps(t, conn, id) {
					if _, ok := set["sepa_mandate_date"]; ok && mandate == c.dest {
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
					MemberIDs: []string{a.ID, b.ID}, ConfirmedIBANs: []string{b.ID}}); err != nil {
					t.Fatal(err)
				}
				check(t, conn, b.ID, ibanShared, c.saved)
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
				check(t, conn, b.ID, ibanNew, c.changed)
			})
			t.Run("IBAN and date changed/"+c.name, func(t *testing.T) {
				s, conn := newTestStore(t)
				a, b, in := bankPair(t, s, conn, source, dest, c.source, c.dest, true)
				in.Bank.IBAN, in.Bank.SEPAMandateDate = ptr(ibanNew), date("2026-06-01")
				if _, err := s.UpdateMember(context.Background(), a.ID, in); err != nil {
					t.Fatal(err)
				}
				check(t, conn, b.ID, ibanNew, newDay)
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

// A member that already has the IBAN another one changes to keeps what only
// they have about that account (#880).
func TestChangedIBANKeepsDetailsOfMemberWithThatAccount(t *testing.T) {
	const (
		own    = "Ole Hopper|" + ibanNew + "|GENODEF1XXX|Ole-Bank|"
		ownDay = "2022-02-02T00:00:00.000Z"
	)
	dated := MemberBank{IBAN: ptr(ibanShared), SEPAMandateDate: date("2023-01-01")}
	for _, spelling := range []string{ibanNew, "at61 1904 3002 3457 3201"} {
		for _, c := range []struct {
			name         string
			before, bank MemberBank // of the source
			want         string
		}{
			{"nothing else entered", MemberBank{IBAN: ptr(ibanShared)}, MemberBank{IBAN: ptr(ibanNew)}, own + ownDay},
			{"date unchanged", dated, MemberBank{IBAN: ptr(ibanNew), SEPAMandateDate: date("2023-01-01")}, own + ownDay},
			{"date cleared", dated, MemberBank{IBAN: ptr(ibanNew)}, own + ownDay},
			{"date changed", dated, MemberBank{IBAN: ptr(ibanNew), SEPAMandateDate: date("2026-06-01")}, own + "2026-06-01T00:00:00.000Z"},
			{"holder and bank entered", dated, MemberBank{AccountHolder: ptr("Grace Hopper"), IBAN: ptr(ibanNew), BankName: ptr("Neue Bank")},
				"Grace Hopper|" + ibanNew + "|GENODEF1XXX|Neue Bank|" + ownDay},
		} {
			t.Run(spelling+"/"+c.name, func(t *testing.T) {
				s, conn := newTestStore(t)
				a, b, in := bankPair(t, s, conn, c.before, MemberBank{AccountHolder: ptr("Ole Hopper"), IBAN: ptr(ibanNew),
					BIC: ptr("GENODEF1XXX"), BankName: ptr("Ole-Bank"), SEPAMandateDate: date("2022-02-02")}, "", "", true)
				mustExec(t, conn, `UPDATE member_bank_details SET iban = ? WHERE member_id = ?`, spelling, b.ID)
				in.Bank = c.bank
				if _, err := s.UpdateMember(context.Background(), a.ID, in); err != nil {
					t.Fatal(err)
				}
				if got := storedBank(t, conn, b.ID); got != c.want {
					t.Errorf("bank details = %s, want %s", got, c.want)
				}
				if c.want == own+ownDay && spelling == ibanNew {
					if ops := bankOps(t, conn, b.ID); len(ops) != 0 {
						t.Errorf("changes = %v, want none", ops)
					}
				}
			})
		}
	}
}

// Clearing the IBAN and entering another one later does not carry the mandate
// date of an old account to the others either (#880).
func TestClearedThenNewIBANDoesNotCarryOldMandateDate(t *testing.T) {
	for _, c := range []struct {
		name    string
		iban    *string // of the other member
		cleared string  // its bank details once the IBAN is cleared
	}{
		{"same account", ptr(ibanShared), "Grace Hopper|-|-|-|-"},
		{"other account", ptr(ibanOther), "Grace Hopper|-|-|-|-"},
		{"no IBAN", nil, "Grace Hopper|-|-|-|2022-02-02T00:00:00.000Z"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, conn := newTestStore(t)
			a, b, in := bankPair(t, s, conn,
				MemberBank{AccountHolder: ptr("Grace Hopper"), IBAN: ptr(ibanShared), SEPAMandateDate: date("2023-01-01")},
				MemberBank{AccountHolder: ptr("Ole Hopper"), IBAN: c.iban, SEPAMandateDate: date("2022-02-02")}, "", "", true)
			for _, step := range []struct {
				iban *string
				want string
			}{{nil, c.cleared}, {ptr(ibanNew), "Grace Hopper|" + ibanNew + "|-|-|-"}} {
				in.Bank.IBAN = step.iban
				if _, err := s.UpdateMember(context.Background(), a.ID, in); err != nil {
					t.Fatal(err)
				}
				if got := storedBank(t, conn, b.ID); got != step.want {
					t.Errorf("bank details = %s, want %s", got, step.want)
				}
			}
		})
	}
}

// No direct debit run charges the new account of another member of the
// household with the mandate date of an old one (#880).
func TestSEPARunRefusesNewSharedIBANWithOldMandateDate(t *testing.T) {
	ctx := context.Background()
	const readable = "2023-01-01T00:00:00.000Z"
	changeIBAN := func(s *Store, a, _ Member, in MemberInput) error {
		in.Bank.IBAN = ptr(ibanNew)
		_, err := s.UpdateMember(ctx, a.ID, in)
		return err
	}
	saveHousehold := func(s *Store, a, b Member, _ MemberInput) error {
		_, err := s.CreateHousehold(ctx, HouseholdInput{Name: "Hopper", PayerID: &a.ID, ShareBank: true, MemberIDs: []string{a.ID, b.ID},
			ConfirmedIBANs: []string{b.ID}})
		return err
	}
	type testCase struct {
		name, date, iban string // mandate date of the source, IBAN the other member gets
		shared           bool
		save             func(s *Store, a, b Member, in MemberInput) error
	}
	cases := []testCase{{"IBAN changed, readable", readable, ibanNew, true, changeIBAN}}
	for _, text := range unreadableDates {
		cases = append(cases, testCase{"IBAN changed, " + text, text, ibanNew, true, changeIBAN},
			testCase{"household saved, " + text, text, ibanShared, false, saveHousehold})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, conn := newTestStore(t)
			a, b, in := bankPair(t, s, conn, MemberBank{IBAN: ptr(ibanShared)},
				MemberBank{IBAN: ptr(ibanOther), SEPAMandateDate: date("2022-02-02")}, c.date, "", c.shared)
			if c.date == readable {
				in.Bank.SEPAMandateDate = date("2023-01-01")
			}
			if err := s.SetMandateReference(ctx, b.ID, ptr("M-2")); err != nil {
				t.Fatal(err)
			}
			if err := s.SetSEPACreditor(ctx, SEPACreditor{Name: "Club", CreditorID: "DE98ZZZ09999999999", IBAN: ibanOther}); err != nil {
				t.Fatal(err)
			}
			fee, err := s.CreateFee(ctx, FeeInput{MemberID: b.ID, Amount: 12, DueDate: *date("2026-01-01"), Year: 2026})
			if err != nil {
				t.Fatal(err)
			}
			candidate := func() SEPACandidate {
				t.Helper()
				list, err := s.SEPACandidates(ctx)
				if err != nil || len(list) != 1 || list[0].FeeID != fee.ID {
					t.Fatalf("candidates = %+v, %v, want the fee", list, err)
				}
				return list[0]
			}
			if got := candidate(); len(got.Issues) != 0 {
				t.Fatalf("issues before = %v, want none", got.Issues)
			}

			if err := c.save(s, a, b, in); err != nil {
				t.Fatal(err)
			}
			got := candidate()
			if got.IBAN == nil || *got.IBAN != c.iban || !reflect.DeepEqual(got.Issues, []string{IssueMissingMandate}) {
				t.Errorf("candidate = %+v, want IBAN %s and only %s", got, c.iban, IssueMissingMandate)
			}
			run := SEPARunInput{CollectionDate: *date("2026-07-01"), FeeIDs: []string{fee.ID}}
			var invalid *SEPAInvalidError
			if _, err := s.CreateSEPARun(ctx, run); !errors.As(err, &invalid) || !reflect.DeepEqual(invalid.FeeIDs, run.FeeIDs) {
				t.Fatalf("CreateSEPARun = %v, want the fee refused", err)
			}

			// With a date entered for the new account the fee can be collected.
			if _, err := s.UpdateMember(ctx, b.ID, MemberInput{Number: 2, FirstName: "Ole", LastName: "Hopper",
				Bank: MemberBank{IBAN: ptr(c.iban), SEPAMandateDate: date("2026-06-01")}}); err != nil {
				t.Fatal(err)
			}
			created, err := s.CreateSEPARun(ctx, run)
			if err != nil {
				t.Fatalf("CreateSEPARun with a new date: %v", err)
			}
			if item := created.Items[0]; item.IBAN != c.iban || !item.MandateDate.Equal(*date("2026-06-01")) {
				t.Errorf("debit = %+v, want the new account and date", item)
			}
		})
	}
}
