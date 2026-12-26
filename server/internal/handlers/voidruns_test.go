package handlers

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/collab"
	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/engine"
)

// The sync status lists the change files that were passed over, and an empty
// list without any.
func TestStatusVoidRuns(t *testing.T) {
	data, err := json.Marshal(toStatus(&collab.Status{Mode: "member"}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"voidRuns":[]`) {
		t.Errorf("status without void files: %s", data)
	}
	data, err = json.Marshal(toStatus(&collab.Status{Mode: "member", Voids: []engine.VoidRun{{
		DeviceID: "dev-b", Scope: db.ScopeFinance, First: 2, Last: 5, Reasons: []string{engine.VoidNoWrite}, Warning: true}}}).VoidRuns)
	if err != nil {
		t.Fatal(err)
	}
	const want = `[{"deviceId":"dev-b","firstSeq":2,"lastSeq":5,"reasons":["no_write"],"scope":"finance","warning":true}]`
	if string(data) != want {
		t.Errorf("got %s, want %s", data, want)
	}
}

// The sync status names the rows whose deletion has to be repeated, by id or,
// without one, by key.
func TestStatusUndonePurges(t *testing.T) {
	for want, list := range map[string][]engine.UndonePurge{
		`"undonePurges":[]`: nil,
		`"undonePurges":[{"own":true,"rowId":"m1","scope":"members.core","table":"members"},{"own":false,"rowId":"{\"group_id\":\"g\",\"member_id\":\"m1\"}","scope":"members.core","table":"member_groups"}]`: {
			{Table: "members", PK: `{"id":"m1"}`, Scope: db.ScopeMembersCore, Own: true},
			{Table: "member_groups", PK: `{"group_id":"g","member_id":"m1"}`, Scope: db.ScopeMembersCore},
		},
	} {
		data, err := json.Marshal(toStatus(&collab.Status{Mode: "member", Undone: list}))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), want) {
			t.Errorf("status %s, want %s", data, want)
		}
	}
}

// The sync status names the keys own changes cannot be read back without, and
// where their files belong.
func TestStatusMissingOwnKeys(t *testing.T) {
	for want, list := range map[string][]club.KeyRef{
		`"missingOwnKeys":[]`: nil,
		`"missingOwnKeys":[{"epoch":2,"folder":"keys/members.core/2","scope":"members.core"}]`: {{Scope: db.ScopeMembersCore, Epoch: 2}},
	} {
		data, err := json.Marshal(toStatus(&collab.Status{Mode: "member", MissingOwnKeys: list}))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), want) {
			t.Errorf("status %s, want %s", data, want)
		}
	}
}

// The sync status names the areas whose changes this device may not send.
func TestStatusUnsentAreas(t *testing.T) {
	for want, list := range map[string][]engine.UnsentArea{
		`"unsentAreas":[]`: nil,
		`"unsentAreas":[{"changes":3,"scope":"finance"}]`: {{Scope: db.ScopeFinance, Changes: 3}},
	} {
		data, err := json.Marshal(toStatus(&collab.Status{Mode: "member", Unsent: list}))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), want) {
			t.Errorf("status %s, want %s", data, want)
		}
	}
}
