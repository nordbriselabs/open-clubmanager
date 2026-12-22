package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/collab"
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
