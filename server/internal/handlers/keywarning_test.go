package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/collab"
	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

// The warning about devices that may have a key (ADR 0012, #615) has a field of
// its own. An administrator reads which device and area it is about; another
// account only that there is one.
func TestKeyWarningInStatus(t *testing.T) {
	d := newBoardDevice(t)
	d.newClub("admin-password")
	d.sync()
	if st := d.status(); st.KeyWarning != nil {
		t.Fatalf("warning %+v without a reason", st.KeyWarning)
	}
	if _, err := activeConn(d.api).Exec(`INSERT INTO sync_key_recipients (scope, key_check, recipient)
		SELECT 'finance', json_extract(CAST(body AS TEXT), '$.key_checks.finance[0]'), 'dev-x' FROM sync_acl WHERE version = 1`); err != nil {
		t.Fatal(err)
	}
	createAccount(t, d.h, d.token, "reader@example.org", openapi.READONLY)
	admin, reader := d.token, loginToken(t, d.h, "reader@example.org", "user-password")
	for _, tc := range []struct {
		name, token string
		want        openapi.KeyWarning
	}{
		{"admin", admin, openapi.KeyWarning{Holders: []openapi.KeyHolder{{DeviceId: "dev-x", Scopes: []string{"finance"}}}, UncheckedScopes: []string{}}},
		{"reader", reader, openapi.KeyWarning{Holders: []openapi.KeyHolder{}, UncheckedScopes: []string{}}},
	} {
		d.token = tc.token
		for _, c := range [][2]string{{http.MethodGet, "collaboration/status"}, {http.MethodPost, "collaboration/sync"}} {
			body := d.must(http.StatusOK, c[0], c[1], nil)
			var st openapi.CollaborationStatus
			if err := json.Unmarshal(body, &st); err != nil {
				t.Fatal(err)
			}
			if st.KeyWarning == nil || !reflect.DeepEqual(*st.KeyWarning, tc.want) || st.LastError != nil {
				t.Errorf("%s, %s: %s", tc.name, c[1], body)
			}
		}
	}
}

// Areas nobody could check are named to administrators only, too.
func TestKeyWarningUnchecked(t *testing.T) {
	a := &API{}
	st := &collab.Status{Mode: "member", KeyWarning: &collab.KeyWarning{Unchecked: []db.Scope{db.ScopeFinance}}}
	if w := a.statusFor(httptest.NewRequest(http.MethodGet, "/", nil), st).KeyWarning; w == nil || len(w.UncheckedScopes) != 0 {
		t.Errorf("without a login: %+v", w)
	}
	for role, want := range map[openapi.AppRole][]string{openapi.ADMIN: {"finance"}, openapi.TREASURER: {}} {
		var got *openapi.KeyWarning
		h := auth.Middleware(publicTestSecret)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = a.statusFor(r, st).KeyWarning }))
		serve(h, http.MethodGet, "/", "", tokenFor(t, role))
		if got == nil || !reflect.DeepEqual(got.UncheckedScopes, want) || len(got.Holders) != 0 {
			t.Errorf("%s: %+v", role, got)
		}
	}
	if w := toStatus(&collab.Status{Mode: "member"}).KeyWarning; w != nil {
		t.Errorf("without a warning: %+v", w)
	}
}

// The error of an aborted change names the devices next to its own code, also
// if it has none, and nothing about this computer.
func TestCollabErrorKeyHolders(t *testing.T) {
	system := errors.New("open /home/anna/club/acl: input/output error")
	max := &acl.Device{DeviceID: "dev-b", Person: "Max", DeviceName: "PC"}
	name, person := "PC", "Max"
	want := []openapi.KeyHolder{{DeviceId: "dev-b", Person: &person, DeviceName: &name, Scopes: []string{"finance", "members.bank"}}}
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{system, http.StatusInternalServerError, "INTERNAL_ERROR"},
		{acl.ErrLostConcurrent, http.StatusConflict, "ACL_CHANGE_LOST"},
		{&club.KeyEntryError{Kind: club.ErrKeyEntryDenied, Entry: "keys/finance", Err: system}, http.StatusConflict, "KEY_ENTRY_DENIED"},
	} {
		held := &club.HeldKeysError{Err: tc.err, Holders: []club.KeyHolder{
			{Scope: db.ScopeFinance, DeviceID: "dev-b", Device: max}, {Scope: db.ScopeMembersBank, DeviceID: "dev-b", Device: max},
		}}
		rec := httptest.NewRecorder()
		collabError(rec, fmt.Errorf("role: %w", held))
		var e openapi.ErrorResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		if rec.Code != tc.status || e.Code == nil || *e.Code != tc.code || e.KeyHolders == nil || !reflect.DeepEqual(*e.KeyHolders, want) ||
			strings.Contains(rec.Body.String(), "anna") {
			t.Errorf("%v: %d %s", tc.err, rec.Code, rec.Body)
		}
	}
	rec := httptest.NewRecorder()
	collabError(rec, acl.ErrLostConcurrent)
	if strings.Contains(rec.Body.String(), "keyHolders") {
		t.Errorf("names devices without a reason: %s", rec.Body)
	}
}
