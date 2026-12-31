package store

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// householdIBANCase is a save of a household in which Ole and Ida have other
// IBANs than Grace, who pays.
type householdIBANCase struct {
	name    string
	prepare string // SQL for the household before the save
	create  bool   // it is created anew instead of updated
	payer   string // first name of the payer after the save, "" for none
	members []string
	share   bool
	replace []string // whose IBAN the save would replace, ordered by name
}

const (
	unshared   = `UPDATE households SET share_bank = 0`
	noPayer    = `UPDATE households SET payer_member_id = NULL`
	withoutOle = `UPDATE household_members SET deleted_at = '2026-01-01T00:00:00.000Z' WHERE member_id = (SELECT id FROM members WHERE first_name = 'Ole')`
	noFamily   = `UPDATE households SET deleted_at = '2026-01-01T00:00:00.000Z'`
)

var allThree = []string{"Grace", "Ole", "Ida"}

func (f *ibanFamily) member(first string) Member {
	return map[string]Member{"Grace": f.grace, "Ole": f.ole, "Ida": f.ida}[first]
}

// input returns the save of c on the current state, and the id of the
// household, "" for a new one.
func (f *ibanFamily) input(c householdIBANCase) (string, HouseholdInput) {
	f.t.Helper()
	in := HouseholdInput{Name: "Neu", ShareBank: c.share}
	for _, first := range c.members {
		in.MemberIDs = append(in.MemberIDs, f.member(first).ID)
	}
	if c.payer != "" {
		in.PayerID = ptr(f.member(c.payer).ID)
	}
	if c.create {
		return "", in
	}
	list, err := f.s.ListHouseholds(context.Background())
	if err != nil || len(list) != 1 {
		f.t.Fatalf("households = %v, %v; want one", list, err)
	}
	in.Expected = list[0].VersionToken()
	return list[0].ID, in
}

func (f *ibanFamily) saveHousehold(id string, in HouseholdInput, readOnly ...db.Scope) error {
	var err error
	if id == "" {
		_, err = f.s.CreateHousehold(context.Background(), in, readOnly...)
	} else {
		_, err = f.s.UpdateHousehold(context.Background(), id, in, readOnly...)
	}
	return err
}

// householdRows returns all rows of households and memberships, also deleted
// ones.
func (f *ibanFamily) householdRows() []string {
	f.t.Helper()
	rows, err := f.conn.Query(`SELECT id || name || COALESCE(payer_member_id,'-') || share_bank || COALESCE(deleted_at,'-') || updated_at FROM households
		UNION ALL SELECT member_id || household_id || COALESCE(deleted_at,'-') || updated_at FROM household_members ORDER BY 1`)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, text)
	}
	if err := rows.Err(); err != nil {
		f.t.Fatal(err)
	}
	return out
}

// refusedHousehold checks that the save asks for exactly the members want and
// leaves everything as it was.
func (f *ibanFamily) refusedHousehold(id string, in HouseholdInput, want ...string) {
	f.t.Helper()
	banks, households := f.banks(), f.householdRows()
	err := f.saveHousehold(id, in)
	var replaced *IBANReplacementError
	if !errors.As(err, &replaced) {
		f.t.Fatalf("save: %v, want an IBANReplacementError", err)
	}
	var names []string
	for _, m := range replaced.Members {
		if m != (MemberRef{ID: f.member(m.FirstName).ID, Number: f.member(m.FirstName).Number, FirstName: m.FirstName, LastName: "Hopper"}) {
			f.t.Errorf("affected member = %+v", m)
		}
		names = append(names, m.FirstName)
	}
	if !reflect.DeepEqual(names, want) {
		f.t.Errorf("affected members = %v, want %v", names, want)
	}
	if after := f.banks(); !reflect.DeepEqual(after, banks) {
		f.t.Errorf("bank details = %v, want %v", after, banks)
	}
	if after := f.householdRows(); !reflect.DeepEqual(after, households) {
		f.t.Errorf("households = %v, want %v", after, households)
	}
	if ops := readOutbox(f.t, f.conn); len(ops) != 0 {
		f.t.Errorf("changes recorded for the sync: %+v", ops)
	}
}

// Saving a household replaces different IBANs only once they are confirmed
// (#882).
func TestHouseholdIBANsNeedConfirmation(t *testing.T) {
	for _, c := range []householdIBANCase{
		{"create", noFamily, true, "Grace", allThree, true, []string{"Ida", "Ole"}},
		{"switch on", unshared, false, "Grace", allThree, true, []string{"Ida", "Ole"}},
		{"change the payer", "", false, "Ole", allThree, true, []string{"Grace", "Ida"}},
		{"set the payer", noPayer, false, "Ole", allThree, true, []string{"Grace", "Ida"}},
		{"add a member", withoutOle, false, "Grace", allThree, true, []string{"Ole"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newIBANFamily(t, ibanOther, ibanThird)
			if c.prepare != "" {
				mustExec(t, f.conn, c.prepare)
			}
			before := f.banks()
			id, in := f.input(c)
			f.refusedHousehold(id, in, c.replace...)

			for _, first := range c.replace {
				in.ConfirmedIBANs = append(in.ConfirmedIBANs, f.member(first).ID)
			}
			if len(c.replace) > 1 {
				part := in
				part.ConfirmedIBANs = in.ConfirmedIBANs[:1]
				f.refusedHousehold(id, part, c.replace...) // the list stays complete
			}

			if err := f.saveHousehold(id, in); err != nil {
				t.Fatalf("confirmed save: %v", err)
			}
			want := before
			for _, first := range c.replace {
				want[first] = before[c.payer]
				if len(bankOps(t, f.conn, f.member(first).ID)) != 1 {
					t.Errorf("the replaced bank details of %s were not recorded for the sync", first)
				}
			}
			if got := f.banks(); !reflect.DeepEqual(got, want) {
				t.Errorf("bank details = %v, want %v", got, want)
			}
		})
	}
}

// Somebody who got a different IBAN after the question is asked about as well;
// a confirmed member who is not affected any more does no harm (#882).
func TestHouseholdConfirmationCoversOnlyTheListedMembers(t *testing.T) {
	f := newIBANFamily(t, ibanOther, "")
	mustExec(t, f.conn, unshared)
	id, in := f.input(householdIBANCase{payer: "Grace", members: allThree, share: true})
	f.refusedHousehold(id, in, "Ole")
	in.ConfirmedIBANs = []string{f.ole.ID}

	f.setIBAN(f.ida, ibanThird)
	f.refusedHousehold(id, in, "Ida", "Ole")

	in.ConfirmedIBANs = []string{f.ida.ID, f.ole.ID, "somebody else"}
	f.setIBAN(f.ole, "")
	if err := f.saveHousehold(id, in); err != nil {
		t.Fatal(err)
	}
	if got := f.banks(); got["Ole"] != got["Grace"] || got["Ida"] != got["Grace"] {
		t.Errorf("bank details = %v, want the same for all", got)
	}
}

// No question when nothing different is replaced (#882).
func TestHouseholdSaveWithoutQuestion(t *testing.T) {
	const spelled = "de02 1203 0000 0000 2020 51"
	graceWithoutIBAN := unshared + `; UPDATE member_bank_details SET iban = NULL WHERE member_id = (SELECT id FROM members WHERE first_name = 'Grace')`
	for _, c := range []struct {
		householdIBANCase
		ole, ida string
	}{
		{householdIBANCase{"same or no IBAN, switch on", unshared, false, "Grace", allThree, true, nil}, ibanShared, ""},
		{householdIBANCase{"same or no IBAN, create", noFamily, true, "Grace", allThree, true, nil}, ibanShared, ""},
		{householdIBANCase{"other notation", unshared, false, "Grace", allThree, true, nil}, spelled, ibanShared},
		{householdIBANCase{"other notation of the payer", unshared, false, "Ole", []string{"Grace", "Ole"}, true, nil}, spelled, ""},
		{householdIBANCase{"no payer, switch on", unshared, false, "", allThree, true, nil}, ibanOther, ibanThird},
		{householdIBANCase{"no payer, create", noFamily, true, "", allThree, true, nil}, ibanOther, ibanThird},
		{householdIBANCase{"payer removed", "", false, "", allThree, true, nil}, ibanOther, ibanThird},
		{householdIBANCase{"payer without an IBAN", graceWithoutIBAN, false, "Grace", allThree, true, nil}, ibanOther, ibanThird},
		{householdIBANCase{"rename", "", false, "Grace", allThree, true, nil}, ibanOther, ibanThird},
		{householdIBANCase{"remove a member", "", false, "Grace", []string{"Grace", "Ida"}, true, nil}, ibanOther, ibanThird},
		{householdIBANCase{"switch off", "", false, "Grace", allThree, false, nil}, ibanOther, ibanThird},
		{householdIBANCase{"create without sharing", noFamily, true, "Grace", allThree, false, nil}, ibanOther, ibanThird},
		{householdIBANCase{"add a member with the same IBAN", withoutOle, false, "Grace", allThree, true, nil}, ibanShared, ibanThird},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newIBANFamily(t, c.ole, c.ida)
			if c.prepare != "" {
				mustExec(t, f.conn, c.prepare)
			}
			id, in := f.input(c.householdIBANCase)
			if err := f.saveHousehold(id, in); err != nil {
				t.Errorf("save: %v", err)
			}
		})
	}
}

// The other reasons to refuse a save come before the question, so nobody
// confirms a save that cannot succeed, and nobody without the right to bank
// details learns who has a different IBAN (#882).
func TestOtherHouseholdRefusalsComeBeforeTheQuestion(t *testing.T) {
	bankReadOnly := []db.Scope{db.ScopeMembersBank}
	for _, c := range []struct {
		name     string
		prepare  string
		create   bool
		change   func(in *HouseholdInput)
		readOnly []db.Scope
		want     error
	}{
		{"outdated state", unshared, false, func(in *HouseholdInput) { in.Expected = "old" }, nil, ErrHouseholdChanged},
		{"outdated state, read-only bank details", unshared, false, func(in *HouseholdInput) { in.Expected = "old" }, bankReadOnly, ErrHouseholdChanged},
		{"read-only bank details", unshared, false, func(*HouseholdInput) {}, bankReadOnly, ErrReadOnlyScope},
		{"create with read-only bank details", noFamily, true, func(*HouseholdInput) {}, bankReadOnly, ErrReadOnlyScope},
		{"member of another household", "", true, func(*HouseholdInput) {}, nil, ErrMemberInOtherHousehold},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newIBANFamily(t, ibanOther, ibanThird)
			if c.prepare != "" {
				mustExec(t, f.conn, c.prepare)
			}
			id, in := f.input(householdIBANCase{create: c.create, payer: "Grace", members: allThree, share: true})
			c.change(&in)
			if err := f.saveHousehold(id, in, c.readOnly...); !errors.Is(err, c.want) {
				t.Errorf("save: %v, want %v", err, c.want)
			}
		})
	}
}
