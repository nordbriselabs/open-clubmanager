package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// An update of some fields is checked together with the stored ones, as they
// are when it is written. Nothing of a refused update is saved.
func TestFeeModelUpdateChecksTheWholeResult(t *testing.T) {
	const admin = openapi.ADMIN
	b := newFeeModelAPI(t)
	b.must(admin, http.MethodPost, feeModelsPath, jsonObject{"name": "Adults", "amount": 120, "interval": "yearly"})
	id := b.must(admin, http.MethodPost, feeModelsPath, jsonObject{"name": "Youth", "amount": 12, "interval": "yearly",
		"minAge": 6, "maxAge": 17, "proRata": true})["id"].(string)
	path := feeModelsPath + "/" + id
	b.clearOutbox()
	stored := b.storedRow("fee_models", id)
	refused := func(body jsonObject, rec *httptest.ResponseRecorder, status int, text string) {
		t.Helper()
		if rec.Code != status || !strings.Contains(rec.Body.String(), text) {
			t.Errorf("%v: %d %s, want %d with %q", body, rec.Code, rec.Body, status, text)
		}
		if got := b.storedRow("fee_models", id); got != stored {
			t.Errorf("%v: row is %s, want %s", body, got, stored)
		}
		b.wantChanges("refused")
	}
	for _, tc := range []struct {
		field  string
		value  any
		status int
		text   string
	}{
		{"name", nil, http.StatusBadRequest, "name is required"},
		{"name", " ", http.StatusBadRequest, "name is required"},
		{"name", "Adults", http.StatusConflict, "FEE_MODEL_NAME_TAKEN"},
		{"amount", nil, http.StatusBadRequest, "amount must be"},
		{"amount", 0, http.StatusBadRequest, "amount must be"},
		{"interval", nil, http.StatusBadRequest, "interval must be"},
		{"interval", "weekly", http.StatusBadRequest, "interval must be"},
		{"minAge", 18, http.StatusBadRequest, "minAge must not be greater"},
		{"maxAge", 5, http.StatusBadRequest, "minAge must not be greater"},
		{"maxAge", 151, http.StatusBadRequest, "between 0 and 150"},
	} {
		body := jsonObject{"proRata": false, tc.field: tc.value}
		refused(body, b.send(admin, http.MethodPut, path, body), tc.status, tc.text)
	}
	if rec := b.send(admin, http.MethodPut, feeModelsPath+"/unknown", jsonObject{}); rec.Code != http.StatusNotFound {
		t.Errorf("unknown model: %d %s, want 404", rec.Code, rec.Body)
	}

	// The lower limit rises above the new upper one while the request runs.
	body := jsonObject{"maxAge": 10}
	rec := b.putDuring(`UPDATE fee_models SET min_age = 12 WHERE name = 'Youth'`, path, body)
	stored = b.storedRow("fee_models", id)
	refused(body, rec, http.StatusBadRequest, "minAge must not be greater")

	// Both limits together are valid, although the lower one alone is not.
	b.must(admin, http.MethodPut, path, jsonObject{"minAge": 20, "maxAge": 30})
	b.wantChanges("both limits", jsonObject{"min_age": 20.0, "max_age": 30.0})
}

// Two devices can give two models the same name. Until one of them is renamed,
// the other fields stay editable.
func TestFeeModelWithDuplicateNameStaysEditable(t *testing.T) {
	const admin = openapi.ADMIN
	b := newFeeModelAPI(t)
	b.must(admin, http.MethodPost, feeModelsPath, jsonObject{"name": "Adults", "amount": 120, "interval": "yearly"})
	id := b.must(admin, http.MethodPost, feeModelsPath, jsonObject{"name": "Youth", "amount": 12, "interval": "yearly"})["id"].(string)
	b.exec(`UPDATE fee_models SET name = 'Adults' WHERE id = ?`, id)
	b.emptyUpdateChangesNothing("duplicate name", "fee_models", feeModelsPath, id)
	b.must(admin, http.MethodPut, feeModelsPath+"/"+id, jsonObject{"amount": 15})
	b.wantChanges("amount", jsonObject{"amount_cents": 1500.0})
}
