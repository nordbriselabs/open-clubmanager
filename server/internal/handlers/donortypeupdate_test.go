package handlers

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

const (
	donorsPath    = "/api/v2/donations/donors"
	qualTypesPath = "/api/v2/qualification-types"
)

// newDonorTypeAPI also serves the donors and the qualifications, which are not
// part of the generated routes.
func newDonorTypeAPI(t *testing.T) *memberBankAPI {
	t.Helper()
	b := newMemberBankAPI(t, true)
	router := b.router.(chi.Router)
	wrap := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			auth.Middleware(testJWTSecret)(h).ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), openapi.BearerAuthScopes, []string{})))
		}
	}
	router.Get(donorsPath, wrap(b.api.ListDonors))
	router.Post(donorsPath, wrap(b.api.CreateDonor))
	router.Put(donorsPath+"/{id}", wrap(b.api.UpdateDonor))
	router.Get(qualTypesPath, wrap(b.api.ListQualificationTypes))
	router.Post(qualTypesPath, wrap(b.api.CreateQualificationType))
	router.Put(qualTypesPath+"/{id}", wrap(b.api.UpdateQualificationType))
	router.Get("/api/v2/qualifications", wrap(b.api.ListQualifications))
	router.Post("/api/v2/members/{id}/qualifications", wrap(b.api.CreateQualification))
	router.Get("/api/v2/qualification-rules", wrap(b.api.ListQualificationRules))
	router.Post("/api/v2/qualification-rules", wrap(b.api.CreateQualificationRule))
	return b
}

// fullDonor and fullQualType are requests with a value in every field.
func fullDonor() jsonObject {
	return jsonObject{"name": "Harbour Ltd", "street": "Quay 5", "postalCode": "24103", "city": "Kiel", "notes": "Calls first"}
}

func fullQualType() jsonObject {
	return jsonObject{"name": "Trainer", "validityMonths": 48, "inspectionOnly": true}
}

// Every field is accepted on its own and is the only one that changes and that
// is recorded for the sync. An update without any field changes nothing.
func TestDonorAndQualificationTypeUpdateOfASingleField(t *testing.T) {
	const admin = openapi.ADMIN
	type change struct{ body, recorded jsonObject }
	for _, tc := range []struct {
		table, path string
		full        jsonObject
		changes     []change
	}{
		{"donors", donorsPath, fullDonor(), []change{
			{jsonObject{"name": " Dock Ltd "}, jsonObject{"name": "Dock Ltd"}},
			{jsonObject{"street": " Pier 1 "}, jsonObject{"street": "Pier 1"}},
			{jsonObject{"street": ""}, jsonObject{"street": nil}},
			{jsonObject{"street": nil}, jsonObject{"street": nil}},
			{jsonObject{"postalCode": "24105"}, jsonObject{"postal_code": "24105"}},
			{jsonObject{"postalCode": ""}, jsonObject{"postal_code": nil}},
			{jsonObject{"postalCode": nil}, jsonObject{"postal_code": nil}},
			{jsonObject{"city": "Husum"}, jsonObject{"city": "Husum"}},
			{jsonObject{"city": ""}, jsonObject{"city": nil}},
			{jsonObject{"city": nil}, jsonObject{"city": nil}},
			{jsonObject{"notes": "Writes"}, jsonObject{"notes": "Writes"}},
			{jsonObject{"notes": " "}, jsonObject{"notes": nil}},
			{jsonObject{"notes": nil}, jsonObject{"notes": nil}},
		}},
		{"qualification_types", qualTypesPath, fullQualType(), []change{
			{jsonObject{"name": " Referee "}, jsonObject{"name": "Referee"}},
			{jsonObject{"validityMonths": 24}, jsonObject{"validity_months": 24.0}},
			{jsonObject{"validityMonths": nil}, jsonObject{"validity_months": nil}},
			{jsonObject{"inspectionOnly": false}, jsonObject{"inspection_only": 0.0}},
		}},
	} {
		t.Run(tc.table, func(t *testing.T) {
			b := newDonorTypeAPI(t)
			id := b.must(admin, http.MethodPost, tc.path, tc.full)["id"].(string)
			b.emptyUpdateChangesNothing("every field set", tc.table, tc.path, id)
			for _, c := range tc.changes {
				b.must(admin, http.MethodPut, tc.path+"/"+id, tc.full)
				b.clearOutbox()
				b.must(admin, http.MethodPut, tc.path+"/"+id, c.body)
				b.wantChanges(fmt.Sprint(c.body), c.recorded)
				b.emptyUpdateChangesNothing(fmt.Sprint(c.body), tc.table, tc.path, id)
			}
		})
	}
}

// Nothing of a refused update is saved, and a new row still needs a name.
func TestDonorAndQualificationTypeRefuseInvalidValues(t *testing.T) {
	const admin = openapi.ADMIN
	b := newDonorTypeAPI(t)
	b.must(admin, http.MethodPost, qualTypesPath, jsonObject{"name": "Referee"})
	for _, tc := range []struct {
		table, path   string
		full, invalid jsonObject
		status        int
	}{
		{"donors", donorsPath, fullDonor(), jsonObject{"city": "Husum", "name": nil}, http.StatusBadRequest},
		{"donors", donorsPath, fullDonor(), jsonObject{"city": "Husum", "name": " "}, http.StatusBadRequest},
		{"donors", donorsPath, fullDonor(), jsonObject{"city": "Husum", "name": strings.Repeat("x", 201)}, http.StatusBadRequest},
		{"qualification_types", qualTypesPath, fullQualType(), jsonObject{"inspectionOnly": false, "name": nil}, http.StatusBadRequest},
		{"qualification_types", qualTypesPath, fullQualType(), jsonObject{"inspectionOnly": false, "name": ""}, http.StatusBadRequest},
		{"qualification_types", qualTypesPath, fullQualType(), jsonObject{"inspectionOnly": false, "name": strings.Repeat("x", 101)}, http.StatusBadRequest},
		{"qualification_types", qualTypesPath, fullQualType(), jsonObject{"inspectionOnly": false, "validityMonths": 0}, http.StatusBadRequest},
		{"qualification_types", qualTypesPath, fullQualType(), jsonObject{"inspectionOnly": false, "validityMonths": 1201}, http.StatusBadRequest},
		{"qualification_types", qualTypesPath, fullQualType(), jsonObject{"inspectionOnly": false, "name": "Referee"}, http.StatusConflict},
	} {
		b.exec(`DELETE FROM ` + tc.table + ` WHERE name != 'Referee'`)
		id := b.must(admin, http.MethodPost, tc.path, tc.full)["id"].(string)
		b.clearOutbox()
		stored := b.storedRow(tc.table, id)
		if rec := b.send(admin, http.MethodPut, tc.path+"/"+id, tc.invalid); rec.Code != tc.status {
			t.Errorf("%v: %d %s, want %d", tc.invalid, rec.Code, rec.Body, tc.status)
		}
		if got := b.storedRow(tc.table, id); got != stored {
			t.Errorf("%v: row is %s, want %s", tc.invalid, got, stored)
		}
		if rec := b.send(admin, http.MethodPost, tc.path, tc.invalid); rec.Code != tc.status {
			t.Errorf("new %v: %d %s, want %d", tc.invalid, rec.Code, rec.Body, tc.status)
		}
		b.wantChanges(fmt.Sprint(tc.invalid))
	}
	for _, path := range []string{donorsPath, qualTypesPath} {
		if rec := b.send(admin, http.MethodPost, path, jsonObject{}); rec.Code != http.StatusBadRequest {
			t.Errorf("new row at %s without a name: %d %s, want 400", path, rec.Code, rec.Body)
		}
		if rec := b.send(admin, http.MethodPut, path+"/unknown", jsonObject{}); rec.Code != http.StatusNotFound {
			t.Errorf("unknown row at %s: %d %s, want 404", path, rec.Code, rec.Body)
		}
	}
	if got := b.must(admin, http.MethodPost, qualTypesPath, jsonObject{"name": "Swimmer"}); got["validityMonths"] != nil || got["inspectionOnly"] != false {
		t.Errorf("new type with only a name = %v, want unlimited and with notes", got)
	}
}

// Another change that is saved while a request waits for it is kept.
func TestDonorAndQualificationTypeKeepConcurrentChanges(t *testing.T) {
	const admin = openapi.ADMIN
	b := newDonorTypeAPI(t)
	for _, tc := range []struct {
		table, path, change string
		full, body          jsonObject
		want                jsonObject
	}{
		{"donors", donorsPath, `UPDATE donors SET street = 'Pier 1', postal_code = '25813', city = 'Husum', notes = NULL`, fullDonor(),
			jsonObject{"name": "Dock Ltd"}, jsonObject{"name": "Dock Ltd", "street": "Pier 1", "postalCode": "25813", "city": "Husum"}},
		{"qualification_types", qualTypesPath, `UPDATE qualification_types SET validity_months = 24, inspection_only = 0`, fullQualType(),
			jsonObject{"name": "Referee"}, jsonObject{"name": "Referee", "validityMonths": 24.0, "inspectionOnly": false}},
	} {
		id := b.must(admin, http.MethodPost, tc.path, tc.full)["id"].(string)
		b.clearOutbox()
		if rec := b.putDuring(tc.change, tc.path+"/"+id, tc.body); rec.Code != http.StatusOK {
			t.Errorf("%s: %d %s, want 200", tc.table, rec.Code, rec.Body)
		}
		b.wantChanges(tc.table, tc.body)
		tc.want["id"] = id
		if got := b.only(tc.path); fmt.Sprint(got) != fmt.Sprint(tc.want) {
			t.Errorf("%s = %v, want %v", tc.table, got, tc.want)
		}
	}
}

// Values of another device that this version cannot read or would refuse stay
// until somebody enters new ones, and the other fields stay editable.
func TestDonorAndQualificationTypeKeepForeignValues(t *testing.T) {
	const admin = openapi.ADMIN
	b := newDonorTypeAPI(t)
	id := b.must(admin, http.MethodPost, donorsPath, fullDonor())["id"].(string)
	put := func(path string, body jsonObject, recorded ...map[string]any) {
		t.Helper()
		b.clearOutbox()
		if rec := b.send(admin, http.MethodPut, path+"/"+id, body); rec.Code != http.StatusOK {
			t.Errorf("%v: %d %s, want 200", body, rec.Code, rec.Body)
		}
		b.wantChanges(fmt.Sprint(body), recorded...)
	}
	b.exec(`UPDATE donors SET name = ?, street = ' Quay 5 '`, strings.Repeat("x", 201))
	b.emptyUpdateChangesNothing("long name", "donors", donorsPath, id)
	put(donorsPath, jsonObject{"city": "Husum"}, jsonObject{"city": "Husum"})

	b.must(admin, http.MethodPost, qualTypesPath, jsonObject{"name": "Referee"})
	id = b.must(admin, http.MethodPost, qualTypesPath, fullQualType())["id"].(string)
	for _, set := range []string{"name = 'Referee'", "name = ''", "validity_months = 0", "validity_months = 5000", "validity_months = 'four years'",
		"inspection_only = 2", "inspection_only = 'maybe'"} {
		b.exec(`UPDATE qualification_types SET name = 'Trainer', validity_months = 48, inspection_only = 1 WHERE id = ?`, id)
		b.exec(`UPDATE qualification_types SET `+set+` WHERE id = ?`, id)
		b.emptyUpdateChangesNothing(set, "qualification_types", qualTypesPath, id)
		if strings.HasPrefix(set, "name") {
			put(qualTypesPath, jsonObject{"validityMonths": 24}, jsonObject{"validity_months": 24.0})
		} else {
			put(qualTypesPath, jsonObject{"name": "Coach"}, jsonObject{"name": "Coach"})
		}
		put(qualTypesPath, jsonObject{"validityMonths": 36}, jsonObject{"validity_months": 36.0})
		put(qualTypesPath, jsonObject{"inspectionOnly": false}, jsonObject{"inspection_only": 0.0})
	}
}

// A validity this version cannot read does not hide the types, qualifications
// and rules. It is not taken for "unlimited": a new qualification then needs
// its own expiry date.
func TestQualificationTypeWithUnreadableValidity(t *testing.T) {
	const admin = openapi.ADMIN
	b := newDonorTypeAPI(t)
	member, _ := b.member(1, "Ada")
	group := b.must(admin, http.MethodPost, "/api/v2/groups", jsonObject{"name": "Youth"})["id"].(string)
	typ := b.must(admin, http.MethodPost, qualTypesPath, fullQualType())["id"].(string)
	b.must(admin, http.MethodPost, "/api/v2/qualification-rules", jsonObject{"groupId": group, "typeId": typ})
	b.exec(`UPDATE qualification_types SET validity_months = 'four years'`)

	path := "/api/v2/members/" + member + "/qualifications"
	if rec := b.send(admin, http.MethodPost, path, jsonObject{"typeId": typ, "issuedDate": "2024-05-06"}); rec.Code < 400 {
		t.Errorf("qualification without an expiry date: %d %s, want it refused", rec.Code, rec.Body)
	}
	b.must(admin, http.MethodPost, path, jsonObject{"typeId": typ, "issuedDate": "2024-05-06", "expiryDate": "2028-05-06"})
	for _, path := range []string{qualTypesPath, "/api/v2/qualifications", "/api/v2/qualification-rules"} {
		b.only(path)
	}
}
