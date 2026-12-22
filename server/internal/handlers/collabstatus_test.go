package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/collab"
	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

// The branches of an access list fork reach the client in the status and,
// for a device without a club, in the error of the recovery.
func TestAccessListForkInStatusAndError(t *testing.T) {
	version := func(n uint64, author string) *acl.Version {
		return &acl.Version{ACL: &acl.ACL{Version: n, Author: author, CreatedHLC: "0000019a1b2c-0005", Devices: []acl.Device{
			{DeviceID: "dev-a", Person: "Petra", DeviceName: "Laptop", Role: acl.RoleBoard, Status: acl.StatusActive},
			{DeviceID: "dev-c", Person: "Max", Role: acl.RoleBoard, Status: acl.StatusRevoked},
		}}, Sum: [32]byte{byte(n)}}
	}
	first, last := version(4, "dev-a"), version(5, acl.AuthorRoot)
	fork := &acl.Fork{Version: 4, Tips: []*acl.Tip{{Version: last, Accepted: true, Branch: []*acl.Version{first, last}}}}

	rec := httptest.NewRecorder()
	collabError(rec, fmt.Errorf("recover: %w", &club.ForkError{Fork: fork}))
	var e openapi.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusConflict || e.Code == nil || *e.Code != "ACL_FORK" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	left := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	st := toStatus(&collab.Status{Mode: "member", Fork: collab.NewForkInfo(fork, "dev-a"), BranchLeftAt: &left})
	if st.AclBranchLeftAt == nil || !st.AclBranchLeftAt.Equal(left) {
		t.Errorf("left at %v", st.AclBranchLeftAt)
	}
	for name, f := range map[string]*openapi.AccessListFork{"error": e.AclFork, "status": st.AclFork} {
		if f == nil || f.Version != 4 || len(f.Branches) != 1 {
			t.Fatalf("%s: fork %+v", name, f)
		}
		b := f.Branches[0]
		if b.Id != last.Hash() || b.Version != 5 || !b.Own || b.AuthorDeviceId != "dev-a" || b.Author == nil || *b.Author != "Petra" ||
			b.CreatedAt.IsZero() || len(b.Devices) != 2 || !b.Devices[0].Active || b.Devices[1].Active || b.Devices[0].Me != (name == "status") {
			t.Errorf("%s: branch %+v", name, b)
		}
	}
	if st := toStatus(&collab.Status{Mode: "member"}); st.AclFork != nil || st.AclBranchLeftAt != nil {
		t.Error("fork without one")
	}
}

// What a branch changed reaches the client in the status and in the error, the
// keys themselves do not.
func TestAccessListForkChangesInStatusAndError(t *testing.T) {
	version := func(n uint64, author string, edit func(*acl.ACL)) *acl.Version {
		a := &acl.ACL{Version: n, Author: author, CreatedHLC: "0000019a1b2c-0005", Roles: acl.DefaultRoles(), Devices: []acl.Device{
			{DeviceID: "dev-a", SignPub: "sign-a", AgeRecipient: "age-a", Person: "Petra", DeviceName: "Laptop", Role: acl.RoleBoard, Status: acl.StatusActive, AddedIn: 1},
		}}
		edit(a)
		return &acl.Version{ACL: a, Sum: [32]byte{byte(n), byte(len(a.Devices)), byte(len(a.Roles))}}
	}
	add := func(a *acl.ACL, recipient string) {
		a.Devices = append(a.Devices, acl.Device{DeviceID: "dev-n", SignPub: "sign-n", AgeRecipient: recipient, Person: "Max", Role: acl.RoleCoach, Status: acl.StatusActive, AddedIn: 4})
	}
	base := version(3, "dev-a", func(*acl.ACL) {})
	changed := version(4, "dev-a", func(a *acl.ACL) {
		a.Devices[0].Person, a.Devices[0].DeviceName = "Erika", ""
		add(a, "age-n")
		a.Roles[acl.RoleCoach][db.ScopeMembersBank] = acl.ReadWrite
		a.Roles["helper"] = acl.Role{}
		delete(a.Roles, acl.RoleTreasurer)
	})
	plain := version(4, "dev-a", func(a *acl.ACL) { add(a, "age-other") })
	fork := &acl.Fork{Version: 4, Base: base, Tips: []*acl.Tip{
		{Version: changed, Branch: []*acl.Version{changed}}, {Version: plain, Branch: []*acl.Version{plain}},
	}}

	answer := func(fork *acl.Fork) (fromError, fromStatus *openapi.AccessListFork) {
		t.Helper()
		rec := httptest.NewRecorder()
		collabError(rec, &club.ForkError{Fork: fork})
		for _, key := range []string{"sign-a", "sign-n", "age-a", "age-n", "age-other"} {
			if strings.Contains(rec.Body.String(), key) {
				t.Errorf("the answer holds the key %s", key)
			}
		}
		var e openapi.ErrorResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		return e.AclFork, toStatus(&collab.Status{Mode: "member", Fork: collab.NewForkInfo(fork, "")}).AclFork
	}
	e, st := answer(fork)
	if !reflect.DeepEqual(e, st) {
		t.Errorf("error %+v, status %+v", e, st)
	}
	if !e.CommonState || len(e.Branches) != 2 {
		t.Fatalf("fork %+v", e)
	}
	b := e.Branches[0]
	if *b.Author != "Petra" || len(b.Authors) != 1 || b.Authors[0].DeviceId != "dev-a" || *b.Authors[0].Person != "Petra" || *b.Authors[0].DeviceName != "Laptop" || b.Authors[0].New || b.AuthorsTruncated {
		t.Errorf("authors %+v", b.Authors)
	}
	if len(b.Devices) != 2 {
		t.Fatalf("devices %+v", b.Devices)
	}
	added, old := b.Devices[0], b.Devices[1]
	if old.Person != "Petra" || *old.DeviceName != "Laptop" || old.Renamed == nil || old.Renamed.Person != "Erika" || old.Renamed.DeviceName != nil || old.New || old.AddedBy != nil || old.KeysDiffer {
		t.Errorf("renamed device %+v", old)
	}
	if added.DeviceId != "dev-n" || !added.New || added.AddedBy == nil || *added.AddedBy != "dev-a" || added.Renamed != nil || !added.KeysDiffer {
		t.Errorf("new device %+v", added)
	}
	if b.RoleChanges == nil || len(*b.RoleChanges) != 3 || !reflect.DeepEqual(*b.RoleChanges, b.NonDefaultRoles) {
		t.Fatalf("roles %+v", b.RoleChanges)
	}
	coach, helper, treasurer := (*b.RoleChanges)[0], (*b.RoleChanges)[1], (*b.RoleChanges)[2]
	if coach.Id != acl.RoleCoach || coach.Before.MembersBank != openapi.AreaPermissionNone || coach.After.MembersBank != openapi.AreaPermissionWrite || coach.After.MembersCore != openapi.AreaPermissionRead {
		t.Errorf("coach %+v", coach)
	}
	if helper.Id != "helper" || helper.Before != nil || helper.After == nil || treasurer.Id != acl.RoleTreasurer || treasurer.Before == nil || treasurer.After != nil {
		t.Errorf("helper %+v, treasurer %+v", helper, treasurer)
	}
	if p := e.Branches[1]; p.RoleChanges == nil || len(*p.RoleChanges) != 0 || p.NonDefaultRoles == nil || len(p.NonDefaultRoles) != 0 {
		t.Errorf("branch without changed roles %+v", p)
	}

	// Nothing to compare with is not the same as no changes.
	fork.Base = nil
	if e, _ := answer(fork); e.CommonState || e.Branches[1].RoleChanges != nil {
		t.Errorf("without a common state: %+v", e)
	}
}

// The status names only join failures its schema lists: the reasons of the
// safety code exchange (ADR 0006). A join that failed at the enrollment
// checkpoint (ADR 0005) has no reason in the API yet.
func TestStatusJoinFailedStaysInTheSchema(t *testing.T) {
	for reason, want := range map[string]bool{
		collab.JoinFailedForeignChallenge: true,
		collab.JoinFailedRestored:         true,
		club.JoinFailedWrongCode:          false,
		club.JoinFailedSwapped:            false,
		"":                                false,
	} {
		out := toStatus(&collab.Status{Mode: "local", JoinFailed: reason})
		if got := out.JoinFailed != nil; got != want {
			t.Errorf("reason %q: joinFailed set %v, want %v", reason, got, want)
		}
		if want && string(*out.JoinFailed) != reason {
			t.Errorf("reason %q reads as %q", reason, *out.JoinFailed)
		}
	}
}
