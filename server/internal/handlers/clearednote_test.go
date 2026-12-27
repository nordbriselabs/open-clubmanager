package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/collab"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

// A failure after the local data was cleared keeps its code and names the copy
// by its file name, never by its folder (issue #603).
func TestCollabErrorAfterClearing(t *testing.T) {
	const copy = "/home/anna/daten/clubmanager-vor-beitritt-20261227-101500.db"
	system := errors.New("open /home/anna/club/requests: not a directory")
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{system, http.StatusInternalServerError, "INTERNAL_ERROR"},
		{fmt.Errorf("recover: %w", club.ErrStateChanged), http.StatusConflict, "RECOVERY_STATE_CHANGED"},
	} {
		rec := httptest.NewRecorder()
		collabError(rec, fmt.Errorf("join: %w", &collab.LocalDataClearedError{Copy: copy, Err: tc.err}))
		var e openapi.ErrorResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		if rec.Code != tc.status || e.Code == nil || *e.Code != tc.code {
			t.Errorf("answer %d %s, want %d %s", rec.Code, rec.Body, tc.status, tc.code)
		}
		if e.LocalDataCopy == nil || *e.LocalDataCopy != "clubmanager-vor-beitritt-20261227-101500.db" {
			t.Errorf("copy %v in %s", e.LocalDataCopy, rec.Body)
		}
		if strings.Contains(rec.Body.String(), "anna") {
			t.Errorf("the answer names a folder: %s", rec.Body)
		}
	}

	// No copy without clearing.
	rec := httptest.NewRecorder()
	collabError(rec, system)
	if strings.Contains(rec.Body.String(), "localDataCopy") || strings.Contains(rec.Body.String(), "undoCopy") {
		t.Errorf("answer %s", rec.Body)
	}
}

// If it is not known whether an unfinished club was undone, the answer names the
// copy that stays, in a field of its own: no data was cleared (issue #603).
func TestCollabErrorAfterUnclearUndo(t *testing.T) {
	const copy = "/home/anna/daten/clubmanager-vor-neuanlegen-20261227-101500.db"
	rec := httptest.NewRecorder()
	collabError(rec, &collab.UndoCopyKeptError{Copy: copy, Err: errors.New("commit: disk I/O error")})
	var e openapi.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusInternalServerError || e.Code == nil || *e.Code != "INTERNAL_ERROR" {
		t.Errorf("answer %d %s", rec.Code, rec.Body)
	}
	if e.UndoCopy == nil || *e.UndoCopy != "clubmanager-vor-neuanlegen-20261227-101500.db" {
		t.Errorf("copy %v in %s", e.UndoCopy, rec.Body)
	}
	if e.LocalDataCopy != nil || strings.Contains(rec.Body.String(), "anna") {
		t.Errorf("answer %s", rec.Body)
	}
}
