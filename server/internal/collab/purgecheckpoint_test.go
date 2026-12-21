package collab

import (
	"errors"
	"fmt"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/engine"
)

// After a sync that may have applied a received purge the WAL is
// checkpointed (ADR 0004 section 2.2); a sync that applied nothing is not.
func TestMayHaveAppliedPurges(t *testing.T) {
	for _, tc := range []struct {
		name string
		rep  *engine.Report
		err  error
		want bool
	}{
		{"nothing applied", &engine.Report{Written: 2, Uploaded: 2}, nil, false},
		{"no report", nil, nil, false},
		{"segments applied", &engine.Report{Applied: 1}, nil, true},
		{"snapshot loaded", &engine.Report{Loaded: []db.Scope{db.ScopeMembersCore}}, nil, true},
		{"scope rebuilt", &engine.Report{Rebuilt: []db.Scope{db.ScopeMembersCore}}, nil, true},
		{"failed after applying", nil, errors.New("engine: pull: disk full"), true},
		{"blocked", nil, fmt.Errorf("sync: %w", club.ErrSyncBlocked), false},
	} {
		if got := mayHaveAppliedPurges(tc.rep, tc.err); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
