package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/engine"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
)

// A refused role change reaches the UI as a code of its own, with the scopes
// in the message.
func TestCollabErrorRoleLosesWrite(t *testing.T) {
	rec := httptest.NewRecorder()
	collabError(rec, &club.WriteLossError{Scopes: []db.Scope{db.ScopeMembersBank, db.ScopeFinance}})
	var e openapi.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusConflict || e.Code == nil || *e.Code != "ROLE_LOSES_WRITE" ||
		!strings.Contains(e.Error, "members.bank") || !strings.Contains(e.Error, "finance") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

// An entry in the shared folder that stops a removal reaches the UI with its
// path in the club folder and nothing about this computer (issue #626).
func TestCollabErrorKeyEntry(t *testing.T) {
	system := errors.New("open /home/anna/club/keys: permission denied")
	for _, tc := range []struct {
		err   error
		code  string
		entry string
	}{
		// Of an entry that got in the way meanwhile, or of too many epochs.
		{&club.KeyEntryError{Kind: club.ErrKeyEntryBlocked, Entry: "keys/finance/3", Err: errors.Join(club.ErrKeyConflict, system)}, "KEY_ENTRY_BLOCKED", "keys/finance/3"},
		{&club.KeyEntryError{Kind: club.ErrKeyEntryDenied, Entry: "keys/finance", Err: system}, "KEY_ENTRY_DENIED", "keys/finance"},
	} {
		rec := httptest.NewRecorder()
		collabError(rec, fmt.Errorf("revoke: %w", tc.err))
		var e openapi.ErrorResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusConflict || e.Code == nil || *e.Code != tc.code || e.FolderEntry == nil || *e.FolderEntry != tc.entry ||
			!strings.Contains(e.Error, tc.entry) || strings.Contains(rec.Body.String(), "anna") {
			t.Errorf("%v: %d %s", tc.err, rec.Code, rec.Body)
		}
	}
}

// An area that is too large for a snapshot reaches the UI with its name, from setting up a
// club as well as from an approval (issue #533).
func TestCollabErrorSnapshotTooLarge(t *testing.T) {
	for _, err := range []error{
		fmt.Errorf("club: initial snapshot of %s: %w", db.ScopeFinance, &replica.SnapshotTooLargeError{Scope: db.ScopeFinance, Size: segment.ErrTooLarge}),
		&replica.SnapshotTooLargeError{Scope: db.ScopeFinance},
	} {
		rec := httptest.NewRecorder()
		collabError(rec, err)
		var e openapi.ErrorResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusConflict || e.Code == nil || *e.Code != "SNAPSHOT_TOO_LARGE" || e.TooLargeScope == nil || *e.TooLargeScope != "finance" ||
			!strings.Contains(e.Error, "finance") {
			t.Errorf("%d %s", rec.Code, rec.Body)
		}
	}
}

// Every reason an approval fails for reaches the UI as a stable code; the
// message of a reason in one scope names that scope.
func TestCollabErrorApproval(t *testing.T) {
	inScope := func(err error) error {
		return fmt.Errorf("approve: %w", &engine.ScopeNotReadyError{Scope: db.ScopeFinance, Err: err})
	}
	for _, tc := range []struct {
		err  error
		code string
		text string
	}{
		{club.ErrACLFork, "ACL_FORK", ""},
		{club.ErrUnknownBranch, "ACL_BRANCH_UNKNOWN", ""},
		{acl.ErrLostConcurrent, "ACL_CHANGE_LOST", ""},
		{club.ErrKeyConflict, "KEY_CONFLICT", ""},
		{club.ErrAlreadyListed, "ALREADY_LISTED", ""},
		{errors.Join(club.ErrCheckpointReplaced, errors.New("folder offline")), "CHECKPOINT_REPLACED", ""},
		{errors.Join(club.ErrCheckpointSuperseded), "CHECKPOINT_SUPERSEDED", ""},
		{club.ErrCodeExpired, "CODE_EXPIRED", ""},
		{fmt.Errorf("%w: %s epoch %d", club.ErrMissingKey, db.ScopeFinance, 1), "MISSING_KEY", "finance"},
		{inScope(club.ErrMissingKey), "MISSING_KEY", "finance"},
		{inScope(engine.ErrScopeNotStarted), "SCOPE_NOT_STARTED", "finance"},
		{inScope(engine.ErrSnapshotConflict), "SNAPSHOT_CONFLICT", "finance"},
		{inScope(engine.ErrSnapshotPurges), "SNAPSHOT_PURGES", "finance"},
		{inScope(engine.ErrSnapshotNewer), "SNAPSHOT_NEWER", "finance"},
		{inScope(engine.ErrSnapshotACLPending), "SNAPSHOT_ACL_PENDING", "finance"},
		{inScope(engine.ErrSnapshotSegment), "SNAPSHOT_SEGMENT_MISMATCH", "finance"},
		{inScope(engine.ErrSnapshotGap), "SNAPSHOT_GAP", "finance"},
		{inScope(engine.ErrFloorsOpen), "SCOPE_NOT_STARTED", "finance"},
		{inScope(engine.ErrScopeUnverified), "SCOPE_NOT_STARTED", "never verified"},
	} {
		rec := httptest.NewRecorder()
		collabError(rec, tc.err)
		var e openapi.ErrorResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusConflict || e.Code == nil || *e.Code != tc.code || !strings.Contains(e.Error, tc.text) {
			t.Errorf("%v: %d %s", tc.err, rec.Code, rec.Body)
		}
	}
}
