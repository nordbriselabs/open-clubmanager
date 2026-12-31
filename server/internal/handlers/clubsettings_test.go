package handlers

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

const (
	creditorPath         = "/api/v2/sepa/creditor"
	donationSettingsPath = "/api/v2/donations/settings"
)

// newClubSettingsAPI also serves the creditor data and the donation settings,
// which are not part of the generated routes.
func newClubSettingsAPI(t *testing.T) *memberBankAPI {
	t.Helper()
	b := newMemberBankAPI(t, true)
	router := b.router.(chi.Router)
	wrap := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			auth.Middleware(testJWTSecret)(h).ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), openapi.BearerAuthScopes, []string{})))
		}
	}
	router.Get(creditorPath, wrap(b.api.GetSEPACreditor))
	router.Put(creditorPath, wrap(b.api.SetSEPACreditor))
	router.Get(donationSettingsPath, wrap(b.api.GetDonationSettings))
	router.Put(donationSettingsPath, wrap(b.api.SetDonationSettings))
	return b
}

// clubSetting is one of the two settings with a value in every field.
type clubSetting struct {
	name, path, table string
	body              jsonObject
	required          []string
	changes           []clubSettingChange
	// concurrent changes every field but the one in during.
	concurrent string
	during     clubSettingChange
	after      jsonObject
}

type clubSettingChange struct {
	field string
	value any
	// answer is the value in the answer, nil for none.
	answer any
	// column and recorded are the expected change in sync_outbox.
	column   string
	recorded any
}

// Example IBANs and creditor identifiers from bank documentation, never real ones.
func clubSettings() []clubSetting {
	return []clubSetting{
		{
			name: "creditor", path: creditorPath, table: "sepa_creditor",
			body: jsonObject{"name": "Club", "creditorId": "DE98ZZZ09999999999", "iban": "DE02120300000000202051",
				"bic": "GENODEF1XXX", "remittanceTemplate": "{description}"},
			required: []string{"name", "creditorId", "iban"},
			changes: []clubSettingChange{
				{"name", " New club ", "New club", "name", "New club"},
				{"creditorId", "de98 abc0 9999 9999 99", "DE98ABC09999999999", "creditor_id", "DE98ABC09999999999"},
				{"iban", "de89 3704 0044 0532 0130 00", changedIBAN, "iban", changedIBAN},
				{"bic", "cobadeffxxx", "COBADEFFXXX", "bic", "COBADEFFXXX"},
				{"bic", "", nil, "bic", nil},
				{"bic", nil, nil, "bic", nil},
				{"remittanceTemplate", "{year}", "{year}", "remittance_template", "{year}"},
				{"remittanceTemplate", " ", nil, "remittance_template", nil},
				{"remittanceTemplate", nil, nil, "remittance_template", nil},
			},
			concurrent: `UPDATE sepa_creditor SET iban = 'DE89370400440532013000', creditor_id = 'DE98ABC09999999999',
				bic = 'COBADEFFXXX', remittance_template = '{year}'`,
			during: clubSettingChange{"name", "New club", "New club", "name", "New club"},
			after: jsonObject{"name": "New club", "creditorId": "DE98ABC09999999999", "iban": changedIBAN,
				"bic": "COBADEFFXXX", "remittanceTemplate": "{year}"},
		},
		{
			name: "donations", path: donationSettingsPath, table: "donation_settings",
			body: jsonObject{"issuerName": "Club", "issuerAddress": "Street 1", "taxOffice": "North", "taxNumber": "1/2",
				"exemptionKind": "notice", "exemptionDate": "2023-05-02", "assessmentPeriod": "2022", "purposes": "Sports",
				"feesDeductible": true, "signatory": "Kai", "place": "Sylt"},
			required: []string{"issuerName", "issuerAddress", "taxOffice", "taxNumber", "exemptionKind", "exemptionDate", "purposes"},
			changes: []clubSettingChange{
				{"issuerName", " New club ", "New club", "issuer_name", "New club"},
				{"issuerAddress", "Street 2", "Street 2", "issuer_address", "Street 2"},
				{"taxOffice", "South", "South", "tax_office", "South"},
				{"taxNumber", "3/4", "3/4", "tax_number", "3/4"},
				{"exemptionKind", "assessment", "assessment", "exemption_kind", "assessment"},
				{"exemptionDate", "2024-06-07", "2024-06-07", "exemption_date", "2024-06-07T00:00:00.000Z"},
				{"assessmentPeriod", "2023", "2023", "assessment_period", "2023"},
				{"assessmentPeriod", "", nil, "assessment_period", nil},
				{"assessmentPeriod", nil, nil, "assessment_period", nil},
				{"purposes", "Music", "Music", "purposes", "Music"},
				{"feesDeductible", false, false, "fees_deductible", 0.0},
				{"signatory", "Ada", "Ada", "signatory", "Ada"},
				{"signatory", " ", nil, "signatory", nil},
				{"signatory", nil, nil, "signatory", nil},
				{"place", "Kiel", "Kiel", "place", "Kiel"},
				{"place", "", nil, "place", nil},
				{"place", nil, nil, "place", nil},
			},
			concurrent: `UPDATE donation_settings SET issuer_name = 'New club', issuer_address = 'Street 2', tax_office = 'South',
				tax_number = '3/4', exemption_kind = 'assessment', exemption_date = '2024-06-07T00:00:00.000Z',
				assessment_period = '2023', purposes = 'Music', fees_deductible = 0, signatory = 'Ada'`,
			during: clubSettingChange{"place", "Kiel", "Kiel", "place", "Kiel"},
			after: jsonObject{"issuerName": "New club", "issuerAddress": "Street 2", "taxOffice": "South", "taxNumber": "3/4",
				"exemptionKind": "assessment", "exemptionDate": "2024-06-07", "assessmentPeriod": "2023", "purposes": "Music",
				"feesDeductible": false, "signatory": "Ada", "place": "Kiel"},
		},
	}
}

// setting returns the stored setting without the fields the server computes.
func (b *memberBankAPI) setting(path string) jsonObject {
	b.t.Helper()
	return withoutComputed(b.must(openapi.TREASURER, http.MethodGet, path, nil))
}

func withoutComputed(got jsonObject) jsonObject {
	delete(got, "exemptionExpired")
	delete(got, "validUntil")
	return got
}

func with(body jsonObject, field string, value any) jsonObject {
	out := jsonObject{}
	for k, v := range body {
		out[k] = v
	}
	out[field] = value
	if value == nil {
		delete(out, field)
	}
	return out
}

// The forms send only the fields that were changed: each one changes on its
// own, and only this one is recorded for the sync.
func TestClubSettingsUpdateOfASingleField(t *testing.T) {
	for _, tc := range clubSettings() {
		t.Run(tc.name, func(t *testing.T) {
			b := newClubSettingsAPI(t)
			for _, c := range tc.changes {
				b.must(openapi.TREASURER, http.MethodPut, tc.path, tc.body)
				b.clearOutbox()
				answer := withoutComputed(b.must(openapi.TREASURER, http.MethodPut, tc.path, jsonObject{c.field: c.value}))
				want := with(tc.body, c.field, c.answer)
				if !reflect.DeepEqual(answer, want) {
					t.Errorf("%s = %v: answer %v, want %v", c.field, c.value, answer, want)
				}
				if got := b.setting(tc.path); !reflect.DeepEqual(got, want) {
					t.Errorf("%s = %v: stored %v, want %v", c.field, c.value, got, want)
				}
				b.wantChanges(c.field, jsonObject{c.column: c.recorded})
			}
		})
	}
}

func TestClubSettingsEmptyUpdateChangesNothing(t *testing.T) {
	for _, tc := range clubSettings() {
		t.Run(tc.name, func(t *testing.T) {
			b := newClubSettingsAPI(t)
			b.must(openapi.TREASURER, http.MethodPut, tc.path, tc.body)
			b.clearOutbox()
			b.must(openapi.TREASURER, http.MethodPut, tc.path, jsonObject{})
			if got := b.setting(tc.path); !reflect.DeepEqual(got, tc.body) {
				t.Errorf("stored %v, want %v", got, tc.body)
			}
			b.wantChanges("{}")
		})
	}
}

// A mandatory field cannot be cleared, and nothing of such a request is saved.
func TestClubSettingsRefuseClearedMandatoryFields(t *testing.T) {
	for _, tc := range clubSettings() {
		t.Run(tc.name, func(t *testing.T) {
			b := newClubSettingsAPI(t)
			b.must(openapi.TREASURER, http.MethodPut, tc.path, tc.body)
			b.clearOutbox()
			for _, field := range tc.required {
				for _, value := range []any{nil, "", " "} {
					rec := b.send(openapi.TREASURER, http.MethodPut, tc.path, jsonObject{tc.during.field: tc.during.value, field: value})
					if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), field) {
						t.Errorf("%s = %v: %d %s, want 400 naming it", field, value, rec.Code, rec.Body)
					}
				}
			}
			if got := b.setting(tc.path); !reflect.DeepEqual(got, tc.body) {
				t.Errorf("stored %v, want %v", got, tc.body)
			}
			b.wantChanges("refused")
		})
	}
}

// Before the first save, and after the row was deleted, every mandatory field
// is needed. What a deleted row still holds does not come back.
func TestClubSettingsFirstSaveNeedsMandatoryFields(t *testing.T) {
	for _, tc := range clubSettings() {
		t.Run(tc.name, func(t *testing.T) {
			b := newClubSettingsAPI(t)
			minimal := jsonObject{}
			for _, field := range tc.required {
				minimal[field] = tc.body[field]
			}
			firstSave := func(what string) {
				t.Helper()
				b.clearOutbox()
				for _, field := range tc.required {
					if rec := b.send(openapi.TREASURER, http.MethodPut, tc.path, with(tc.body, field, nil)); rec.Code != http.StatusBadRequest {
						t.Errorf("%s, without %s: %d %s, want 400", what, field, rec.Code, rec.Body)
					}
				}
				if rec := b.send(openapi.TREASURER, http.MethodPut, tc.path, jsonObject{}); rec.Code != http.StatusBadRequest {
					t.Errorf("%s, {}: %d %s, want 400", what, rec.Code, rec.Body)
				}
				if rec := b.send(openapi.TREASURER, http.MethodGet, tc.path, nil); rec.Code != http.StatusNoContent {
					t.Errorf("%s: load %d %s, want 204", what, rec.Code, rec.Body)
				}
				b.wantChanges(what)
				b.must(openapi.TREASURER, http.MethodPut, tc.path, minimal)
				want := minimal
				if tc.path == donationSettingsPath {
					want = with(minimal, "feesDeductible", false)
				}
				if got := b.setting(tc.path); !reflect.DeepEqual(got, want) {
					t.Errorf("%s: stored %v, want %v", what, got, want)
				}
			}
			firstSave("never saved")
			b.must(openapi.TREASURER, http.MethodPut, tc.path, tc.body)
			b.exec(`UPDATE ` + tc.table + ` SET deleted_at = '2024-06-07T00:00:00.000Z'`)
			firstSave("deleted")
		})
	}
}

// A field missing in the request keeps the value it has when the request is
// written, not the one from when it arrived.
func TestClubSettingsKeepConcurrentChanges(t *testing.T) {
	for _, tc := range clubSettings() {
		t.Run(tc.name, func(t *testing.T) {
			b := newClubSettingsAPI(t)
			b.must(openapi.ADMIN, http.MethodPut, tc.path, tc.body)
			b.clearOutbox()
			if rec := b.putDuring(tc.concurrent, tc.path, jsonObject{tc.during.field: tc.during.value}); rec.Code != http.StatusOK {
				t.Fatalf("update: %d %s, want 200", rec.Code, rec.Body)
			}
			if got := b.setting(tc.path); !reflect.DeepEqual(got, tc.after) {
				t.Errorf("stored %v, want %v", got, tc.after)
			}
			b.wantChanges("update", jsonObject{tc.during.column: tc.during.recorded})
		})
	}
}

// The result is checked as a whole: a stored value that is not valid, for
// example from another device, has to be corrected with the next save.
func TestClubSettingsCheckTheWholeResult(t *testing.T) {
	future := time.Now().AddDate(1, 0, 0).Format(dateLayout)
	for _, tc := range []struct {
		name, corrupt, field string
		// fixed is a valid value of field.
		fixed   any
		setting clubSetting
	}{
		{"iban", `UPDATE sepa_creditor SET iban = 'DE00'`, "iban", changedIBAN, clubSettings()[0]},
		{"unreadable date", `UPDATE donation_settings SET exemption_date = 'soon'`, "exemptionDate", "2023-05-02", clubSettings()[1]},
		{"future date", `UPDATE donation_settings SET exemption_date = '` + future + `T00:00:00.000Z'`, "exemptionDate", "2023-05-02", clubSettings()[1]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, path, other := newClubSettingsAPI(t), tc.setting.path, tc.setting.during
			b.must(openapi.TREASURER, http.MethodPut, path, tc.setting.body)
			b.exec(tc.corrupt)
			b.clearOutbox()
			rec := b.send(openapi.TREASURER, http.MethodPut, path, jsonObject{other.field: other.value})
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tc.field) {
				t.Errorf("other field: %d %s, want 400 naming %s", rec.Code, rec.Body, tc.field)
			}
			b.wantChanges("refused")
			b.must(openapi.TREASURER, http.MethodPut, path, jsonObject{other.field: other.value, tc.field: tc.fixed})
			if got, want := b.setting(path), with(with(tc.setting.body, other.field, other.answer), tc.field, tc.fixed); !reflect.DeepEqual(got, want) {
				t.Errorf("corrected: stored %v, want %v", got, want)
			}
		})
	}
}

// A date another device stored in a different notation is not a change.
func TestDonationSettingsKeepTheNotationOfTheDate(t *testing.T) {
	b, tc := newClubSettingsAPI(t), clubSettings()[1]
	b.must(openapi.TREASURER, http.MethodPut, tc.path, tc.body)
	b.exec(`UPDATE donation_settings SET exemption_date = '2023-05-02T00:00:00Z'`)
	b.clearOutbox()
	b.must(openapi.TREASURER, http.MethodPut, tc.path, jsonObject{"place": "Kiel"})
	b.wantChanges("place", jsonObject{"place": "Kiel"})
}

func TestClubSettingsRefuseOtherRoles(t *testing.T) {
	for _, tc := range clubSettings() {
		t.Run(tc.name, func(t *testing.T) {
			b := newClubSettingsAPI(t)
			b.must(openapi.ADMIN, http.MethodPut, tc.path, tc.body)
			b.clearOutbox()
			for _, role := range allAppRoles {
				if mayUseBank(role) {
					continue
				}
				for _, body := range []jsonObject{{}, {tc.during.field: tc.during.value}} {
					if rec := b.send(role, http.MethodPut, tc.path, body); rec.Code != http.StatusForbidden {
						t.Errorf("%s with %v: %d %s, want 403", role, body, rec.Code, rec.Body)
					}
				}
			}
			b.wantChanges("refused")
		})
	}
}
