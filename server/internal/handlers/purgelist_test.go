package handlers

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/collab"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/engine"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
)

// The sync status always carries the purge list, as an empty list when
// nothing was purged, and maps every field of an entry.
func TestStatusPurgeList(t *testing.T) {
	data, err := json.Marshal(toStatus(&collab.Status{Mode: "local"}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"purges":[]`) {
		t.Errorf("status without purges: %s", data)
	}

	at := time.Date(2027, 3, 1, 10, 0, 0, 0, time.UTC)
	out := toStatus(&collab.Status{Mode: "member", Purges: []engine.PurgeEntry{{
		PurgeEntry: replica.PurgeEntry{Source: replica.PurgeSourceSnapshot, Table: "member_guardians", PK: `{"id":"g"}`,
			Scope: dbpkg.ScopeMembersContact, Author: "dev-w", HLC: "01a28ed96b65-0001", PurgeDevice: "dev-x", Time: &at, RowKnown: true,
			Members: []replica.PurgeMember{{ID: "m1", Known: true}, {ID: "m2", Known: false}}, Suspicious: true},
		Warning: true,
	}}})
	want := openapi.PurgeListEntry{Source: openapi.Snapshot, Table: "member_guardians", Scope: openapi.MembersContact,
		AuthorDeviceId: "dev-w", Hlc: "01a28ed96b65-0001", PurgeDeviceId: "dev-x", PurgedAt: &at, RowKnown: true,
		Members: []openapi.PurgeListMember{{Id: "m1", Known: true}, {Id: "m2", Known: false}}, Warning: true}
	if len(out.Purges) != 1 {
		t.Fatalf("purges %+v", out.Purges)
	}
	got, _ := json.Marshal(out.Purges[0])
	exp, _ := json.Marshal(want)
	if string(got) != string(exp) {
		t.Errorf("entry %s, want %s", got, exp)
	}
	if !out.Purges[0].Source.Valid() || !out.Purges[0].Scope.Valid() {
		t.Errorf("source or scope outside the enum: %+v", out.Purges[0])
	}
	if !strings.Contains(string(got), `"notReceived":false`) || strings.Contains(string(got), "clockVsLastVerified") {
		t.Errorf("entry outside a rebuild: %s", got)
	}
}

// An entry of a snapshot taken over by a rebuild says that this device did
// not receive the purge and how its clock compares with the last verified
// state.
func TestStatusPurgeListRebuild(t *testing.T) {
	out := toStatus(&collab.Status{Mode: "member", Purges: []engine.PurgeEntry{{
		PurgeEntry: replica.PurgeEntry{Source: replica.PurgeSourceSnapshot, Table: "members", PK: `{"id":"m1"}`,
			Scope: dbpkg.ScopeMembersCore, Author: "dev-a", HLC: "01a28ed96b65-0001", PurgeDevice: "dev-x", RowKnown: true,
			Members: []replica.PurgeMember{{ID: "m1", Known: true}}, Suspicious: true, NotReceived: true, ClockVsVerified: replica.ClockOlder},
		Warning: true,
	}}})
	got, _ := json.Marshal(out.Purges[0])
	if !strings.Contains(string(got), `"notReceived":true`) || !strings.Contains(string(got), `"clockVsLastVerified":"older"`) ||
		!strings.Contains(string(got), `"authorDeviceId":"dev-a"`) || !strings.Contains(string(got), `"purgeDeviceId":"dev-x"`) {
		t.Errorf("rebuild entry %s", got)
	}
	// A held mark without a last verified state warns and says why.
	out = toStatus(&collab.Status{Mode: "member", Purges: []engine.PurgeEntry{{
		PurgeEntry: replica.PurgeEntry{Source: replica.PurgeSourceSnapshot, Table: "members", PK: `{"id":"m1"}`,
			Scope: dbpkg.ScopeMembersCore, Author: "dev-a", HLC: "01a28ed96b65-0001", PurgeDevice: "dev-x", RowKnown: true,
			Members: []replica.PurgeMember{{ID: "m1", Known: true}}, Suspicious: true, ClockVsVerified: replica.ClockUnknown},
		Warning: true,
	}}})
	got, _ = json.Marshal(out.Purges[0])
	if !strings.Contains(string(got), `"notReceived":false`) || !strings.Contains(string(got), `"clockVsLastVerified":"unknown"`) {
		t.Errorf("held entry without verified state %s", got)
	}
}
