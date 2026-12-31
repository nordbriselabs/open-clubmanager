package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// storeValidity stores a validity as a sync from another device would, without
// the checks of the API.
func (b *memberBankAPI) storeValidity(typeID string, validity any) {
	b.t.Helper()
	b.exec(`UPDATE qualification_types SET validity_months = ? WHERE id = ?`, validity, typeID)
	b.clearOutbox()
}

// Another device can store a validity that is not allowed here. It does not
// hide the types, qualifications and rules, which report it instead of showing
// the type as unlimited. It is not used: a new qualification needs its own
// expiry date.
func TestQualificationTypeWithUnusableValidity(t *testing.T) {
	const admin = openapi.ADMIN
	for _, validity := range []any{"four years", "", 4.5, 0, -12, 1201, int64(1) << 40} {
		t.Run(fmt.Sprintf("%v", validity), func(t *testing.T) {
			b := newDonorTypeAPI(t)
			member, _ := b.member(1, "Ada")
			group := b.must(admin, http.MethodPost, "/api/v2/groups", jsonObject{"name": "Youth"})["id"].(string)
			typ := b.must(admin, http.MethodPost, qualTypesPath, fullQualType())["id"].(string)
			b.must(admin, http.MethodPost, "/api/v2/qualification-rules", jsonObject{"groupId": group, "typeId": typ})
			b.storeValidity(typ, validity)

			path := "/api/v2/members/" + member + "/qualifications"
			rec := b.send(admin, http.MethodPost, path, jsonObject{"typeId": typ, "issuedDate": "2024-05-06"})
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "expiryDate") {
				t.Errorf("qualification without an expiry date: %d %s, want 400 that names expiryDate", rec.Code, rec.Body)
			}
			b.wantChanges("qualification without an expiry date")
			var list []jsonObject
			if err := json.Unmarshal(b.send(admin, http.MethodGet, "/api/v2/qualifications", nil).Body.Bytes(), &list); err != nil {
				t.Fatal(err)
			}
			if len(list) != 0 {
				t.Fatalf("stored qualifications = %v, want none", list)
			}

			b.must(admin, http.MethodPost, path, jsonObject{"typeId": typ, "issuedDate": "2024-05-06", "expiryDate": "2028-05-06"})
			qualification := b.only("/api/v2/qualifications")
			if qualification["expiryDate"] != "2028-05-06" {
				t.Errorf("expiry date = %v, want the entered one", qualification["expiryDate"])
			}
			for what, got := range map[string]any{
				"type": b.only(qualTypesPath), "qualification": qualification["type"], "rule": b.only("/api/v2/qualification-rules")["type"],
			} {
				got := got.(jsonObject)
				if months, sent := got["validityMonths"]; got["validityInvalid"] != true || sent {
					t.Errorf("%s: validityInvalid = %v, validityMonths = %v, want true and no months", what, got["validityInvalid"], months)
				}
			}
		})
	}
}

// An unusable validity stays until the request sets one. null makes the type
// unlimited, although it has no usable validity before either.
func TestQualificationTypeReplacesUnusableValidity(t *testing.T) {
	const admin = openapi.ADMIN
	b := newDonorTypeAPI(t)
	id := b.must(admin, http.MethodPost, qualTypesPath, fullQualType())["id"].(string)
	path := qualTypesPath + "/" + id
	for _, validity := range []any{"four years", 0, -12, 1201} {
		b.storeValidity(id, validity)
		b.emptyUpdateChangesNothing(fmt.Sprint(validity), "qualification_types", qualTypesPath, id)
		b.must(admin, http.MethodPut, path, jsonObject{"name": "Trainer"})
		b.wantChanges(fmt.Sprintf("%v, same name", validity))
		if got := b.must(admin, http.MethodPut, path, jsonObject{"name": "Coach"}); got["validityInvalid"] != true {
			t.Errorf("%v: renamed type = %v, want the validity still reported", validity, got)
		}
		b.wantChanges(fmt.Sprintf("%v, new name", validity), jsonObject{"name": "Coach"})
		b.must(admin, http.MethodPut, path, jsonObject{"name": "Trainer"})

		for _, tc := range []struct{ sent, recorded any }{{nil, nil}, {24, 24.0}} {
			b.storeValidity(id, validity)
			got := b.must(admin, http.MethodPut, path, jsonObject{"validityMonths": tc.sent})
			if got["validityInvalid"] != false || got["validityMonths"] != tc.recorded {
				t.Errorf("%v replaced by %v: %v", validity, tc.sent, got)
			}
			b.wantChanges(fmt.Sprintf("%v replaced by %v", validity, tc.sent), jsonObject{"validity_months": tc.recorded})
		}
	}
}

// A usable validity gives the expiry date, an empty one means unlimited.
func TestQualificationTypeWithUsableValidity(t *testing.T) {
	const admin = openapi.ADMIN
	for _, tc := range []struct{ validity, months, expiry any }{
		{nil, nil, nil}, {1, 1.0, "2024-06-06"}, {1200, 1200.0, "2124-05-06"},
	} {
		b := newDonorTypeAPI(t)
		member, _ := b.member(1, "Ada")
		typ := b.must(admin, http.MethodPost, qualTypesPath, fullQualType())["id"].(string)
		b.storeValidity(typ, tc.validity)
		if got := b.only(qualTypesPath); got["validityInvalid"] != false || got["validityMonths"] != tc.months {
			t.Errorf("%v: type = %v, want %v months and not invalid", tc.validity, got, tc.months)
		}
		b.must(admin, http.MethodPost, "/api/v2/members/"+member+"/qualifications", jsonObject{"typeId": typ, "issuedDate": "2024-05-06"})
		if got := b.only("/api/v2/qualifications")["expiryDate"]; got != tc.expiry {
			t.Errorf("%v: expiry date = %v, want %v", tc.validity, got, tc.expiry)
		}
	}
}
