package store

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

const ibanThird = "NL91ABNA0417164300"

// ibanFamily is a household that shares its bank details: Grace with
// ibanShared, and Ole and Ida with the given IBANs as stored, "" for no bank
// details. in is the input of Grace as stored.
type ibanFamily struct {
	t               *testing.T
	s               *Store
	conn            *sql.DB
	grace, ole, ida Member
	in              MemberInput
}

func newIBANFamily(t *testing.T, oleIBAN, idaIBAN string) *ibanFamily {
	t.Helper()
	ctx := context.Background()
	s, conn := newTestStore(t)
	f := &ibanFamily{t: t, s: s, conn: conn, in: MemberInput{Number: 1, FirstName: "Grace", LastName: "Hopper",
		Bank: MemberBank{AccountHolder: ptr("Grace Hopper"), IBAN: ptr(ibanShared)}}}
	create := func(in MemberInput) Member {
		t.Helper()
		m, err := s.CreateMember(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	f.grace = create(f.in)
	f.ole = create(MemberInput{Number: 2, FirstName: "Ole", LastName: "Hopper"})
	f.ida = create(MemberInput{Number: 3, FirstName: "Ida", LastName: "Hopper"})
	if _, err := s.CreateHousehold(ctx, HouseholdInput{Name: "Hopper", PayerID: &f.grace.ID,
		MemberIDs: []string{f.grace.ID, f.ole.ID, f.ida.ID}}); err != nil {
		t.Fatal(err)
	}
	f.setIBAN(f.ole, oleIBAN)
	f.setIBAN(f.ida, idaIBAN)
	mustExec(t, conn, `UPDATE households SET share_bank = 1`)
	clearOutbox(t, conn)
	return f
}

// setIBAN stores an IBAN as a sync would, in any spelling.
func (f *ibanFamily) setIBAN(m Member, iban string) {
	f.t.Helper()
	mustExec(f.t, f.conn, `DELETE FROM member_bank_details WHERE member_id = ?`, m.ID)
	if iban != "" {
		mustExec(f.t, f.conn, `INSERT INTO member_bank_details (member_id, account_holder, iban, updated_at)
			VALUES (?, 'own', ?, '2026-01-01T00:00:00.000Z')`, m.ID, iban)
	}
}

func (f *ibanFamily) banks() map[string]string {
	f.t.Helper()
	out := map[string]string{}
	for _, m := range []Member{f.grace, f.ole, f.ida} {
		out[m.FirstName] = storedBank(f.t, f.conn, m.ID)
	}
	return out
}

// refused checks that saving in asks for exactly the members want and leaves
// everything as it was.
func (f *ibanFamily) refused(in MemberInput, want ...Member) {
	f.t.Helper()
	before := f.banks()
	_, err := f.s.UpdateMember(context.Background(), f.grace.ID, in)
	var replaced *IBANReplacementError
	if !errors.As(err, &replaced) {
		f.t.Fatalf("UpdateMember: %v, want an IBANReplacementError", err)
	}
	refs := []MemberRef{}
	for _, m := range want {
		refs = append(refs, MemberRef{ID: m.ID, Number: m.Number, FirstName: m.FirstName, LastName: m.LastName})
	}
	if !reflect.DeepEqual(replaced.Members, refs) {
		f.t.Errorf("affected members = %+v, want %+v", replaced.Members, refs)
	}
	for _, text := range []string{"Hopper", ibanOther, ibanThird, ibanNew} {
		if strings.Contains(err.Error(), text) {
			f.t.Errorf("error text %q contains %s", err, text)
		}
	}
	if after := f.banks(); !maps.Equal(after, before) {
		f.t.Errorf("bank details = %v, want %v", after, before)
	}
	if m, err := f.s.GetMember(context.Background(), f.grace.ID); err != nil || m.Comment != nil || m.Contact.City != nil {
		f.t.Errorf("the refused save changed the member: %+v, %v", m, err)
	}
	if ops := readOutbox(f.t, f.conn); len(ops) != 0 {
		f.t.Errorf("changes recorded for the sync: %+v", ops)
	}
}

func (f *ibanFamily) saved(in MemberInput) {
	f.t.Helper()
	if _, err := f.s.UpdateMember(context.Background(), f.grace.ID, in); err != nil {
		f.t.Fatalf("UpdateMember: %v", err)
	}
}

// A changed or cleared IBAN replaces different ones of the household only once
// they are confirmed (#881).
func TestChangedIBANNeedsConfirmation(t *testing.T) {
	for name, c := range map[string]struct {
		bank MemberBank
		want string
	}{
		"changed":               {MemberBank{AccountHolder: ptr("Grace Hopper"), IBAN: ptr(ibanNew)}, "Grace Hopper|" + ibanNew + "|-|-|-"},
		"only the IBAN cleared": {MemberBank{AccountHolder: ptr("Grace Hopper")}, "Grace Hopper|-|-|-|-"},
		"all cleared":           {MemberBank{}, "none"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newIBANFamily(t, ibanOther, ibanThird)
			mustExec(t, f.conn, `UPDATE households SET share_address = 1`)
			in := f.in
			in.Bank, in.Comment, in.Contact.City = c.bank, ptr("new account"), ptr("Kiel")

			f.refused(in, f.ida, f.ole)
			in.ConfirmedIBANs = []string{f.ole.ID}
			f.refused(in, f.ida, f.ole) // the list is complete, also with a part confirmed

			in.ConfirmedIBANs = []string{f.ole.ID, f.ida.ID}
			f.saved(in)
			if got := f.banks(); got["Ole"] != c.want || got["Ida"] != c.want {
				t.Errorf("bank details = %v, want %s for all", got, c.want)
			}
			if len(bankOps(t, f.conn, f.ole.ID)) != 1 || len(bankOps(t, f.conn, f.ida.ID)) != 1 {
				t.Error("the replaced bank details were not recorded for the sync")
			}
		})
	}
}

// Somebody who got a different IBAN after the question is asked about as well;
// a confirmed member who is not affected any more does no harm (#881).
func TestConfirmationCoversOnlyTheListedMembers(t *testing.T) {
	f := newIBANFamily(t, ibanOther, ibanShared)
	in := f.in
	in.Bank.IBAN = ptr(ibanNew)
	f.refused(in, f.ole)
	in.ConfirmedIBANs = []string{f.ole.ID}

	f.setIBAN(f.ida, ibanThird)
	f.refused(in, f.ida, f.ole)

	in.ConfirmedIBANs = []string{f.ida.ID, f.ole.ID, "somebody else"}
	f.setIBAN(f.ole, "")
	f.saved(in)
	if got := f.banks(); got["Ole"] != got["Grace"] || got["Ida"] != got["Grace"] {
		t.Errorf("bank details = %v, want the same for all", got)
	}
}

// The first IBAN of a member replaces different ones as well.
func TestEnteredIBANNeedsConfirmation(t *testing.T) {
	f := newIBANFamily(t, ibanOther, ibanNew)
	f.setIBAN(f.grace, "")
	in := f.in
	in.Bank.IBAN = ptr(ibanNew)
	f.refused(in, f.ole)
}

// No question when nothing different is replaced (#881).
func TestIBANSaveWithoutQuestion(t *testing.T) {
	setIBAN := func(iban *string) func(*MemberInput) {
		return func(in *MemberInput) { in.Bank.IBAN = iban }
	}
	for _, c := range []struct {
		name     string
		ole, ida string
		change   func(in *MemberInput)
	}{
		{"others have the old or no IBAN", ibanShared, "", setIBAN(ptr(ibanNew))},
		{"others have the old or the new IBAN", ibanShared, ibanNew, setIBAN(ptr(ibanNew))},
		{"other notation", "de02 1203 0000 0000 2020 51", "at61 1904 3002 3457 3201", setIBAN(ptr(ibanNew))},
		{"cleared, others have the old one", "de02 1203 0000 0000 2020 51", "", setIBAN(nil)},
		{"IBAN unchanged", ibanOther, ibanThird, func(in *MemberInput) { in.Bank.AccountHolder = ptr("G. Hopper") }},
		{"IBAN in other notation", ibanOther, ibanThird, setIBAN(ptr("de02 1203 0000 0000 2020 51"))},
		{"only the comment", ibanOther, ibanThird, func(in *MemberInput) { in.Comment = ptr("x") }},
		{"nothing said about bank details", ibanOther, ibanThird, func(in *MemberInput) { in.Bank, in.KeepBank = MemberBank{}, BankColumns }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newIBANFamily(t, c.ole, c.ida)
			in := f.in
			c.change(&in)
			f.saved(in)
		})
	}

	t.Run("bank details not shared", func(t *testing.T) {
		f := newIBANFamily(t, ibanOther, ibanThird)
		mustExec(t, f.conn, `UPDATE households SET share_bank = 0`)
		in := f.in
		in.Bank.IBAN = ptr(ibanNew)
		f.saved(in)
		if got := f.banks(); got["Ole"] != "own|"+ibanOther+"|-|-|-" {
			t.Errorf("bank details = %v", got)
		}
	})

	t.Run("deleted member", func(t *testing.T) {
		f := newIBANFamily(t, ibanOther, "")
		mustExec(t, f.conn, `UPDATE members SET deleted_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, f.ole.ID)
		in := f.in
		in.Bank.IBAN = ptr(ibanNew)
		f.saved(in)
	})
}

// The other reasons to refuse a save come before the question, so nobody
// confirms a save that cannot succeed, and nobody without the right to bank
// details learns who has a different IBAN (#881).
func TestOtherRefusalsComeBeforeTheQuestion(t *testing.T) {
	f := newIBANFamily(t, ibanOther, "")
	in := f.in
	in.Bank.IBAN = ptr(ibanNew)
	for _, c := range []struct {
		name     string
		change   func(in *MemberInput)
		readOnly []db.Scope
		want     error
	}{
		{"outdated state", func(in *MemberInput) {
			in.Expected = &MemberVersion{Token: "old", Visible: MemberParts{Contact: true, Bank: true}}
		}, nil, ErrMemberChanged},
		{"number taken", func(in *MemberInput) { in.Number = 2 }, nil, ErrConflict},
		{"read-only bank details", func(*MemberInput) {}, []db.Scope{db.ScopeMembersBank}, ErrReadOnlyScope},
	} {
		t.Run(c.name, func(t *testing.T) {
			in := in
			c.change(&in)
			if _, err := f.s.UpdateMember(context.Background(), f.grace.ID, in, c.readOnly...); !errors.Is(err, c.want) {
				t.Errorf("UpdateMember: %v, want %v", err, c.want)
			}
		})
	}
}
