package handlers

import (
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/collab"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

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
