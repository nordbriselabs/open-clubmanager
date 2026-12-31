package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
)

// mountHouseholds adds the household routes, as main mounts them.
func mountHouseholds(router chi.Router, api *API) {
	r := router.With(auth.Middleware(testJWTSecret))
	r.Get("/api/v2/households", func(w http.ResponseWriter, r *http.Request) { api.ListHouseholds(w, r) })
	r.Post("/api/v2/households", func(w http.ResponseWriter, r *http.Request) { api.CreateHousehold(w, r) })
	r.Put("/api/v2/households/{id}", func(w http.ResponseWriter, r *http.Request) { api.UpdateHousehold(w, r) })
	r.Delete("/api/v2/households/{id}", func(w http.ResponseWriter, r *http.Request) { api.DeleteHousehold(w, r) })
}

func newHouseholdAPI(t *testing.T) *memberBankAPI {
	t.Helper()
	b := newMemberBankAPI(t, true)
	mountHouseholds(b.router.(chi.Router), b.api)
	return b
}

// newHouseholdAPIWithoutBank is a device with the role "secretary" in a club:
// it may write members, but neither read nor write bank data.
func newHouseholdAPIWithoutBank(t *testing.T) *memberBankAPI {
	t.Helper()
	_, _, b := newHouseholdClub(t)
	return b
}

// newClubWith is a club of a device with the role "board" and one with the
// given role.
func newClubWith(t *testing.T, role string) (board, device *boardDevice) {
	t.Helper()
	ctx, shared := context.Background(), t.TempDir()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	board, device = newBoardDevice(t), newBoardDevice(t)
	var created openapi.CreateClubResponse
	check(json.Unmarshal(board.must(http.StatusCreated, http.MethodPost, "collaboration/club", map[string]any{"folder": shared,
		"clubName": "TSV", "person": "Petra", "deviceName": "Laptop", "password": "admin-password"}), &created))
	board.must(http.StatusNoContent, http.MethodPost, "collaboration/club/confirm", map[string]any{"clubId": created.ClubId})

	// The new device joins with an invite, the safety code (ADR 0006) and the
	// code of its checkpoint (ADR 0005).
	invite, err := board.api.Collab().CreateInvite(ctx, role, "Max")
	check(err)
	_, err = device.api.Collab().Join(ctx, shared, invite.Code, "Max", "PC", "admin-password", false)
	check(err)
	board.sync()
	device.sync()
	board.sync()
	join, err := device.api.Collab().JoinState(ctx)
	check(err)
	check(board.api.Collab().Approve(ctx, device.deviceID(), join.Code))
	device.sync()
	st, err := device.api.Collab().Status(ctx)
	check(err)
	if st.Checkpoint == nil {
		t.Fatalf("no checkpoint after the approval: %+v", st)
	}
	code, err := board.api.Collab().ReleaseCheckpointCode(ctx, device.deviceID(), st.Checkpoint.Receipt)
	check(err)
	_, err = device.api.Collab().EnterCheckpointCode(ctx, code)
	check(err)
	device.sync()
	return board, device
}

// newHouseholdClub is newClubWith the role "secretary"; b serves the routes of
// that device.
func newHouseholdClub(t *testing.T) (board, device *boardDevice, b *memberBankAPI) {
	t.Helper()
	ctx := context.Background()
	board, device = newClubWith(t, acl.RoleSecretary)
	api, router := device.api, chi.NewRouter()
	api.MountAPI(router, auth.MiddlewareAllowing(testJWTSecret, api.AllowAnonymous))
	mountHouseholds(router, api)
	if !api.collab.CanWrite(ctx, dbpkg.ScopeMembersCore) || !api.collab.CanWrite(ctx, dbpkg.ScopeMembersContact) ||
		api.collab.CanWrite(ctx, dbpkg.ScopeMembersBank) {
		t.Fatal("the device needs write access to members and contacts, but not to bank data")
	}
	return board, device, &memberBankAPI{t: t, conn: activeConn(api), api: api, router: router}
}

// Valid IBANs, one per member of a bankFamily.
var familyIBANs = []string{"DE02120300000000202051", "DE89370400440532013000", "AT611904300234573201",
	"NL91ABNA0417164300", "BE68539007547034"}

// bankFamily is a household of payer, ole and ida that share the bank details
// but have different ones, as after a change received from another device.
// max and eva are in no household. Everybody has their own bank details.
type bankFamily struct {
	*memberBankAPI
	id                        string
	payer, ole, ida, max, eva string
}

func newBankFamily(b *memberBankAPI, share bool) *bankFamily {
	b.t.Helper()
	ctx, st := context.Background(), b.api.store()
	ids := make([]string, len(familyIBANs))
	for i, first := range []string{"Grace", "Ole", "Ida", "Max", "Eva"} {
		holder, iban, bank, ref := first+" Hopper", familyIBANs[i], first+"-Bank", "NW-"+first
		m, err := st.CreateMember(ctx, store.MemberInput{Number: i + 1, FirstName: first, LastName: "Hopper",
			Bank: store.MemberBank{AccountHolder: &holder, IBAN: &iban, BankName: &bank}})
		if err != nil {
			b.t.Fatal(err)
		}
		if err := st.SetMandateReference(ctx, m.ID, &ref); err != nil {
			b.t.Fatal(err)
		}
		ids[i] = m.ID
	}
	h, err := st.CreateHousehold(ctx, store.HouseholdInput{Name: "Familie Hopper", PayerID: &ids[0], MemberIDs: ids[:3]})
	if err != nil {
		b.t.Fatal(err)
	}
	f := &bankFamily{memberBankAPI: b, id: h.ID, payer: ids[0], ole: ids[1], ida: ids[2], max: ids[3], eva: ids[4]}
	if share {
		f.exec(`UPDATE households SET share_bank = 1 WHERE id = ?`, h.ID)
	}
	f.clearOutbox()
	return f
}

func (f *bankFamily) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.conn.Exec(query, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *bankFamily) dropBank(member string) {
	f.t.Helper()
	f.exec(`DELETE FROM member_bank_details WHERE member_id = ?`, member)
}

// rows returns the lines of a query of (key, text).
func (f *bankFamily) rows(query string) map[string]string {
	f.t.Helper()
	rows, err := f.conn.Query(query)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var key, text string
		if err := rows.Scan(&key, &text); err != nil {
			f.t.Fatal(err)
		}
		out[key] = text
	}
	if err := rows.Err(); err != nil {
		f.t.Fatal(err)
	}
	return out
}

// banks returns the live bank details by member.
func (f *bankFamily) banks() map[string]string {
	f.t.Helper()
	return f.rows(`SELECT member_id, COALESCE(account_holder,'-') || '|' || COALESCE(iban,'-') || '|' || COALESCE(bic,'-') || '|' ||
		COALESCE(bank_name,'-') || '|' || COALESCE(sepa_mandate_date,'-') FROM member_bank_details WHERE deleted_at IS NULL`)
}

func (f *bankFamily) mandates() map[string]string {
	f.t.Helper()
	return f.rows(`SELECT member_id, COALESCE(mandate_reference,'-') || '|' || COALESCE(deleted_at,'live') FROM member_sepa_mandates`)
}

// households returns the rows of all households and memberships.
func (f *bankFamily) households() map[string]string {
	f.t.Helper()
	return f.rows(`SELECT id, name || '|' || COALESCE(payer_member_id,'-') || '|' || share_address || '|' || share_bank || '|' ||
		COALESCE(deleted_at,'live') || '|' || updated_at FROM households
		UNION ALL SELECT member_id, household_id || '|' || COALESCE(deleted_at,'live') || '|' || updated_at FROM household_members`)
}

// checkBanks checks that the bank details are those of before, except that the
// members in taken have got the ones of another member. The mandate references
// never change.
func (f *bankFamily) checkBanks(what string, before, mandates, taken map[string]string) {
	f.t.Helper()
	want := maps.Clone(before)
	for member, source := range taken {
		want[member] = before[source]
	}
	if got := f.banks(); !reflect.DeepEqual(got, want) {
		f.t.Errorf("%s: bank details\n%v\nwant\n%v", what, got, want)
	}
	if got := f.mandates(); !reflect.DeepEqual(got, mandates) {
		f.t.Errorf("%s: mandates\n%v\nwant\n%v", what, got, mandates)
	}
	if n := f.ops(dbpkg.ScopeMembersBank); n != len(taken) {
		f.t.Errorf("%s: %d changes of bank data recorded, want %d", what, n, len(taken))
	}
}

func household(name, payer string, shareBank bool, members ...string) jsonObject {
	body := jsonObject{"name": name, "shareBank": shareBank, "memberIds": members}
	if payer != "" {
		body["payerId"] = payer
	}
	return body
}

// update saves the household on its current state.
func (f *bankFamily) update(role openapi.AppRole, body jsonObject) {
	f.t.Helper()
	body["expectedVersionToken"] = f.householdVersion(f.id)
	f.must(role, http.MethodPut, "/api/v2/households/"+f.id, body)
}

// A secretary must not overwrite or erase the bank details of members with a
// household that shares them (#646).
func TestSecretaryHouseholdKeepsBankData(t *testing.T) {
	for _, c := range []struct {
		name       string
		payerEmpty bool
		method     string
		want       int
	}{
		{"overwrite", false, http.MethodPost, http.StatusForbidden},
		{"erase", true, http.MethodPost, http.StatusForbidden},
		{"rename", false, http.MethodPut, http.StatusOK},
		{"rename, payer without bank details", true, http.MethodPut, http.StatusOK},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newBankFamily(newHouseholdAPI(t), true)
			path, body := "/api/v2/households/"+f.id, household("Hopper", f.payer, true, f.payer, f.ole, f.ida)
			source := f.payer
			if c.method == http.MethodPost {
				path, body, source = "/api/v2/households", household("Neu", f.max, true, f.max, f.eva), f.max
			}
			if c.payerEmpty {
				f.dropBank(source)
			}
			body["expectedVersionToken"] = f.householdVersion(f.id)
			banks, mandates := f.banks(), f.mandates()

			rec := f.send(openapi.SECRETARY, c.method, path, body)
			if rec.Code != c.want || (c.want == http.StatusForbidden && errorCode(t, rec.Body.String()) != "BANK_DATA_FORBIDDEN") {
				t.Errorf("%d %s, want %d", rec.Code, rec.Body, c.want)
			}
			f.checkBanks("household saved", banks, mandates, nil)
		})
	}
}

// Every change of a household, by accounts with and without the right to
// change bank data (#646).
func TestHouseholdChangesByBankRight(t *testing.T) {
	actors := []struct {
		name    string
		role    openapi.AppRole
		api     func(*testing.T) *memberBankAPI
		refused string // code of the answer without the right, "" with it
	}{
		{"secretary", openapi.SECRETARY, newHouseholdAPI, "BANK_DATA_FORBIDDEN"},
		{"treasurer", openapi.TREASURER, newHouseholdAPI, ""},
		{"administrator", openapi.ADMIN, newHouseholdAPI, ""},
		{"administrator, device without bank data", openapi.ADMIN, newHouseholdAPIWithoutBank, "READ_ONLY_AREA"},
	}
	type taken = map[string]string
	for _, c := range []struct {
		name      string
		unshared  bool // the household does not share bank details before
		noPayer   bool // the household has no payer before
		method    string
		body      func(f *bankFamily) jsonObject
		needsBank bool
		taken     func(f *bankFamily) taken // who gets whose bank details, with the right
	}{
		{name: "create with shared bank details", method: http.MethodPost, needsBank: true,
			body:  func(f *bankFamily) jsonObject { return household("Neu", f.max, true, f.max, f.eva) },
			taken: func(f *bankFamily) taken { return taken{f.eva: f.max} }},
		{name: "create without", method: http.MethodPost,
			body: func(f *bankFamily) jsonObject { return household("Neu", f.max, false, f.max, f.eva) }},
		{name: "switch on", unshared: true, needsBank: true,
			body:  func(f *bankFamily) jsonObject { return household("Hopper", f.payer, true, f.payer, f.ole, f.ida) },
			taken: func(f *bankFamily) taken { return taken{f.ole: f.payer, f.ida: f.payer} }},
		{name: "add a member", needsBank: true,
			body: func(f *bankFamily) jsonObject {
				return household("Hopper", f.payer, true, f.max, f.payer, f.ole, f.ida)
			},
			taken: func(f *bankFamily) taken { return taken{f.max: f.payer} }},
		{name: "exchange a member", needsBank: true,
			body:  func(f *bankFamily) jsonObject { return household("Hopper", f.payer, true, f.payer, f.ole, f.max) },
			taken: func(f *bankFamily) taken { return taken{f.max: f.payer} }},
		{name: "set the payer", noPayer: true, needsBank: true,
			body:  func(f *bankFamily) jsonObject { return household("Hopper", f.ole, true, f.payer, f.ole, f.ida) },
			taken: func(f *bankFamily) taken { return taken{f.payer: f.ole, f.ida: f.ole} }},
		{name: "change the payer", needsBank: true,
			body:  func(f *bankFamily) jsonObject { return household("Hopper", f.ole, true, f.payer, f.ole, f.ida) },
			taken: func(f *bankFamily) taken { return taken{f.payer: f.ole, f.ida: f.ole} }},
		{name: "remove the payer", needsBank: true,
			body: func(f *bankFamily) jsonObject { return household("Hopper", "", true, f.payer, f.ole, f.ida) }},
		{name: "remove the payer from the members", needsBank: true,
			body: func(f *bankFamily) jsonObject { return household("Hopper", "", true, f.ole, f.ida) }},
		{name: "rename",
			body: func(f *bankFamily) jsonObject { return household("Neu", f.payer, true, f.payer, f.ole, f.ida) }},
		{name: "rename without a payer", noPayer: true,
			body: func(f *bankFamily) jsonObject { return household("Neu", "", true, f.ole, f.payer, f.ida) }},
		{name: "share the address",
			body: func(f *bankFamily) jsonObject {
				b := household("Hopper", f.payer, true, f.payer, f.ole, f.ida)
				b["shareAddress"] = true
				return b
			}},
		{name: "remove another member",
			body: func(f *bankFamily) jsonObject { return household("Hopper", f.payer, true, f.payer, f.ida) }},
		{name: "switch off",
			body: func(f *bankFamily) jsonObject { return household("Hopper", f.payer, false, f.payer, f.ole, f.ida) }},
		{name: "switch off with other changes",
			body: func(f *bankFamily) jsonObject { return household("Neu", f.max, false, f.max, f.ole) }},
		{name: "change a household that does not share", unshared: true,
			body: func(f *bankFamily) jsonObject { return household("Neu", f.max, false, f.max, f.ole) }},
		{name: "delete", method: http.MethodDelete},
	} {
		for _, a := range actors {
			t.Run(c.name+"/"+a.name, func(t *testing.T) {
				f := newBankFamily(a.api(t), !c.unshared)
				if c.noPayer {
					f.exec(`UPDATE households SET payer_member_id = NULL WHERE id = ?`, f.id)
				}
				method, path := c.method, "/api/v2/households/"+f.id
				switch method {
				case "":
					method = http.MethodPut
				case http.MethodPost:
					path = "/api/v2/households"
				}
				var body any
				if c.body != nil {
					b := c.body(f)
					b["expectedVersionToken"] = f.householdVersion(f.id)
					if c.taken != nil { // the others must not ask (#882)
						b["confirmedIbanMemberIds"] = slices.Collect(maps.Keys(c.taken(f)))
					}
					body = b
				}
				banks, mandates, households := f.banks(), f.mandates(), f.households()
				audits := countRows(t, f.conn, "audit_log")

				rec := f.send(a.role, method, path, body)
				if c.needsBank && a.refused != "" {
					if rec.Code != http.StatusForbidden || errorCode(t, rec.Body.String()) != a.refused {
						t.Errorf("%d %s, want 403 %s", rec.Code, rec.Body, a.refused)
					}
					f.checkBanks("refused", banks, mandates, nil)
					if got := f.households(); !reflect.DeepEqual(got, households) {
						t.Errorf("households changed:\n%v\nwant\n%v", got, households)
					}
					if n, au := f.ops(""), countRows(t, f.conn, "audit_log"); n != 0 || au != audits {
						t.Errorf("%d changes recorded and %d audit entries, want 0 and %d", n, au, audits)
					}
					return
				}
				if rec.Code >= 300 {
					t.Errorf("%d %s, want success", rec.Code, rec.Body)
				}
				var want taken
				if c.taken != nil {
					want = c.taken(f)
				}
				f.checkBanks("saved", banks, mandates, want)
				if reflect.DeepEqual(f.households(), households) {
					t.Error("the household was not saved")
				}
			})
		}
	}
}

// What a secretary changed while the bank details were not shared is not made
// up for when the treasurer saves the household or a member later (#646).
func TestTreasurerSaveDoesNotCatchUpSharing(t *testing.T) {
	f := newBankFamily(newHouseholdAPI(t), true)
	banks, mandates := f.banks(), f.mandates()

	f.update(openapi.SECRETARY, household("Hopper", f.payer, false, f.payer, f.ole, f.ida))
	f.update(openapi.SECRETARY, household("Hopper", f.payer, false, f.payer, f.ole, f.ida, f.max))
	f.update(openapi.SECRETARY, household("Hopper", f.ole, false, f.payer, f.ole, f.ida, f.max))
	f.update(openapi.TREASURER, household("Familie", f.ole, false, f.payer, f.ole, f.ida, f.max))
	f.comment(openapi.TREASURER, f.max)
	f.checkBanks("not shared", banks, mandates, nil)

	// The same with a household that arrived like this from another device
	// and still shares its bank details.
	f.exec(`UPDATE households SET share_bank = 1 WHERE id = ?`, f.id)
	f.update(openapi.TREASURER, household("Hopper", f.ole, true, f.payer, f.ole, f.ida, f.max))
	for _, member := range []string{f.payer, f.ole, f.ida, f.max} {
		f.comment(openapi.TREASURER, member)
	}
	f.checkBanks("shared", banks, mandates, nil)
}

// member loads a member as role, applies change and saves it.
func (f *bankFamily) saveMember(role openapi.AppRole, id string, change func(member jsonObject)) {
	f.t.Helper()
	member := expectLoaded(f.must(role, http.MethodGet, "/api/v2/members/"+id, nil))
	change(member)
	f.must(role, http.MethodPut, "/api/v2/members/"+id, member)
}

func (f *bankFamily) comment(role openapi.AppRole, id string) {
	f.t.Helper()
	f.saveMember(role, id, func(m jsonObject) { m["comment"] = fmt.Sprintf("%v!", m["comment"]) })
}

// Saving a household never erases bank details: without a payer, or with one
// without an account, everything stays as it is (#646).
func TestHouseholdSaveNeverErasesBankData(t *testing.T) {
	changes := map[string]func(f *bankFamily, payer string) jsonObject{
		"switch on": func(f *bankFamily, payer string) jsonObject {
			return household("Hopper", payer, true, f.payer, f.ole, f.ida)
		},
		"add member": func(f *bankFamily, payer string) jsonObject {
			return household("Hopper", payer, true, f.max, f.payer, f.ole, f.ida)
		},
	}
	for name, body := range changes {
		for _, c := range []struct {
			name    string
			payer   func(f *bankFamily) string
			prepare func(f *bankFamily)
		}{
			{"no payer", func(*bankFamily) string { return "" }, func(f *bankFamily) {
				f.exec(`UPDATE households SET payer_member_id = NULL`)
			}},
			{"payer without bank details", func(f *bankFamily) string { return f.payer }, func(f *bankFamily) { f.dropBank(f.payer) }},
			{"payer with an empty row", func(f *bankFamily) string { return f.payer }, func(f *bankFamily) {
				f.exec(`UPDATE member_bank_details SET account_holder = NULL, iban = '', bic = NULL, bank_name = NULL WHERE member_id = ?`, f.payer)
			}},
			{"payer without an IBAN", func(f *bankFamily) string { return f.payer }, func(f *bankFamily) {
				f.exec(`UPDATE member_bank_details SET iban = NULL WHERE member_id = ?`, f.payer)
			}},
			{"new payer without bank details", func(f *bankFamily) string { return f.ole }, func(f *bankFamily) { f.dropBank(f.ole) }},
		} {
			t.Run(name+"/"+c.name, func(t *testing.T) {
				f := newBankFamily(newHouseholdAPI(t), name != "switch on")
				c.prepare(f)
				banks, mandates := f.banks(), f.mandates()
				f.update(openapi.TREASURER, body(f, c.payer(f)))
				f.checkBanks("saved", banks, mandates, nil)
			})
		}
	}
}

// Taking over the account a member already has does not erase details of it
// that only the member has, such as the mandate date.
func TestHouseholdKeepsDetailsOfTheSameAccount(t *testing.T) {
	f := newBankFamily(newHouseholdAPI(t), false)
	f.exec(`UPDATE member_bank_details SET iban = ?, bic = 'GENODEF1XXX', sepa_mandate_date = '2024-05-01T00:00:00Z' WHERE member_id = ?`,
		familyIBANs[0], f.ole)
	banks, mandates := f.banks(), f.mandates()
	f.update(openapi.TREASURER, household("Hopper", f.payer, true, f.payer, f.ole))
	banks[f.ole] = "Grace Hopper|" + familyIBANs[0] + "|GENODEF1XXX|Grace-Bank|2024-05-01T00:00:00Z"
	if got := f.banks(); !reflect.DeepEqual(got, banks) {
		t.Errorf("bank details\n%v\nwant\n%v", got, banks)
	}
	if got := f.mandates(); !reflect.DeepEqual(got, mandates) {
		t.Errorf("mandates changed: %v", got)
	}
}

// After the payer was deleted, here or on another device, the household can
// still be renamed without the right to change bank data.
func TestRenameHouseholdOfDeletedPayer(t *testing.T) {
	for name, remove := range map[string]func(f *bankFamily){
		"here": func(f *bankFamily) {
			f.must(openapi.SECRETARY, http.MethodDelete, "/api/v2/members/"+f.payer, nil)
		},
		"on another device, reference left": func(f *bankFamily) {
			f.exec(`UPDATE members SET deleted_at = '2026-01-01T00:00:00Z' WHERE id = ?`, f.payer)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newBankFamily(newHouseholdAPI(t), true)
			remove(f)
			f.clearOutbox()
			banks, mandates := f.banks(), f.mandates()
			f.update(openapi.SECRETARY, household("Neu", "", true, f.ole, f.ida))
			f.checkBanks("renamed", banks, mandates, nil)
		})
	}
}

// Saving a member passes bank details on to the household only when this save
// changed them (#646).
func TestMemberSaveSharesOnlyChangedBankData(t *testing.T) {
	unchanged := map[string]func(f *bankFamily){
		"as stored":       func(*bankFamily) {},
		"no bank details": func(f *bankFamily) { f.dropBank(f.ole) },
		"empty row": func(f *bankFamily) {
			f.exec(`UPDATE member_bank_details SET account_holder = NULL, iban = NULL, bank_name = NULL WHERE member_id = ?`, f.ole)
		},
		// Saving writes these in the usual form, which changes no detail.
		"other notation": func(f *bankFamily) {
			f.exec(`UPDATE member_bank_details SET account_holder = ' Ole ', iban = 'de89 3704 0044 0532 0130 00', bic = '',
				sepa_mandate_date = '2024-05-01' WHERE member_id = ?`, f.ole)
		},
	}
	for name, prepare := range unchanged {
		t.Run(name, func(t *testing.T) {
			f := newBankFamily(newHouseholdAPI(t), true)
			prepare(f)
			banks, mandates := f.banks(), f.mandates()
			f.comment(openapi.TREASURER, f.ole)
			got := f.banks()
			for _, other := range []string{f.payer, f.ida, f.max, f.eva} {
				if got[other] != banks[other] {
					t.Errorf("bank details of another member = %s, want %s", got[other], banks[other])
				}
			}
			if after := f.mandates(); !reflect.DeepEqual(after, mandates) {
				t.Errorf("mandates changed: %v", after)
			}
		})
	}

	const free = "NO9386011117947"
	for name, c := range map[string]struct {
		prepare func(f *bankFamily)
		change  func(member jsonObject)
		want    string // IBAN of the whole household, "" for no bank details
	}{
		"changed": {func(*bankFamily) {}, func(m jsonObject) { m["iban"] = free }, free},
		"entered": {func(f *bankFamily) { f.dropBank(f.ole) }, func(m jsonObject) { m["iban"] = free }, free},
		"cleared": {func(*bankFamily) {}, func(m jsonObject) {
			for k := range memberBankFields {
				m[k] = nil
			}
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := newBankFamily(newHouseholdAPI(t), true)
			c.prepare(f)
			before := f.banks()
			f.saveMember(openapi.TREASURER, f.ole, func(m jsonObject) {
				c.change(m)
				m["confirmedIbanMemberIds"] = []string{f.payer, f.ida}
			})
			got := f.banks()
			for _, member := range []string{f.payer, f.ole, f.ida} {
				if got[member] != got[f.ole] {
					t.Errorf("bank details differ: %s, want %s", got[member], got[f.ole])
				}
			}
			if c.want == "" {
				if got[f.ole] != "" {
					t.Errorf("bank details = %s after clearing", got[f.ole])
				}
			} else if m := f.must(openapi.TREASURER, http.MethodGet, "/api/v2/members/"+f.ida, nil); m["iban"] != c.want {
				t.Errorf("IBAN = %v, want %s", m["iban"], c.want)
			}
			if got[f.max] != before[f.max] || got[f.eva] != before[f.eva] {
				t.Error("bank details outside the household changed")
			}
		})
	}
}
