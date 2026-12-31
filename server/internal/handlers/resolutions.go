package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

const maxResolutionText = 5000

// resolutionJSON is a resolution on an agenda item with its counted votes.
type resolutionJSON struct {
	ID           string `json:"id"`
	AgendaItemID string `json:"agendaItemId"`
	Text         string `json:"text"`
	VotesYes     int    `json:"votesYes"`
	VotesNo      int    `json:"votesNo"`
	VotesAbstain int    `json:"votesAbstain"`
	// Outcome is the result the user confirmed; SuggestedOutcome the one by
	// simple majority (store.SuggestOutcome).
	Outcome          string `json:"outcome"`
	SuggestedOutcome string `json:"suggestedOutcome"`
	// ExceedsPresent is true when more votes are recorded than members
	// entitled to vote are recorded present at the meeting. Never true
	// without attendance.
	ExceedsPresent bool `json:"exceedsPresent"`
	// Election is set when the resolution elects a member to a club office;
	// null otherwise.
	Election *electionJSON `json:"election"`
}

// electionJSON is the election of a resolution: club office (roles) and
// elected member. Names are empty and *Removed true when the role or member
// is deleted or not on this device.
type electionJSON struct {
	RoleID          string `json:"roleId"`
	RoleName        string `json:"roleName"`
	RoleRemoved     bool   `json:"roleRemoved"`
	MemberID        string `json:"memberId"`
	MemberFirstName string `json:"memberFirstName"`
	MemberLastName  string `json:"memberLastName"`
	MemberRemoved   bool   `json:"memberRemoved"`
	// Held reports whether the member currently holds the office.
	Held bool `json:"held"`
}

type electionRequest struct {
	RoleID   string `json:"roleId"`
	MemberID string `json:"memberId"`
}

type resolutionListJSON struct {
	EventID string `json:"eventId"`
	// PresentCount is the number of members entitled to vote recorded
	// present at the meeting on its day, counted as for the quorum
	// (presentOnRoll); null when no one is recorded present.
	PresentCount *int             `json:"presentCount"`
	Resolutions  []resolutionJSON `json:"resolutions"`
}

// resolutionRequest creates or changes a resolution: a missing field keeps the
// value the resolution has.
type resolutionRequest struct {
	Text         optional[string] `json:"text"`
	VotesYes     optional[int]    `json:"votesYes"`
	VotesNo      optional[int]    `json:"votesNo"`
	VotesAbstain optional[int]    `json:"votesAbstain"`
	Outcome      optional[string] `json:"outcome"`
	// Election is absent to keep the stored election (on create: none),
	// null to clear it, or an object to set it.
	Election json.RawMessage `json:"election"`
}

func toResolutionJSON(r store.Resolution, present *int) resolutionJSON {
	out := resolutionJSON{ID: r.ID, AgendaItemID: r.AgendaItemID, Text: r.Text, VotesYes: r.VotesYes, VotesNo: r.VotesNo,
		VotesAbstain: r.VotesAbstain, Outcome: r.Outcome, SuggestedOutcome: store.SuggestOutcome(r.VotesYes, r.VotesNo),
		ExceedsPresent: present != nil && r.Votes() > *present}
	if e := r.Election; e != nil {
		out.Election = &electionJSON{RoleID: e.RoleID, RoleName: e.RoleName, RoleRemoved: e.RoleRemoved, MemberID: e.MemberID,
			MemberFirstName: e.MemberFirstName, MemberLastName: e.MemberLastName, MemberRemoved: e.MemberRemoved, Held: e.Held}
	}
	return out
}

// decodeElection reads the election field of a resolution request into u.
func decodeElection(raw json.RawMessage, u *store.ResolutionUpdate) bool {
	u.SetElection = len(raw) > 0
	if !u.SetElection || string(raw) == "null" {
		return true
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var e electionRequest
	if err := dec.Decode(&e); err != nil {
		return false
	}
	u.Election = &store.Election{RoleID: strings.TrimSpace(e.RoleID), MemberID: strings.TrimSpace(e.MemberID)}
	return u.Election.RoleID != "" && u.Election.MemberID != ""
}

// presentVoters returns the number of members entitled to vote recorded
// present at a loaded assembly, counted as for the quorum (presentOnRoll),
// or nil when no one at all is recorded present (attendance not recorded).
// Present members without a vote or without birthday do not count.
func presentVoters(ctx context.Context, st *store.Store, as store.Assembly) (*int, error) {
	roll, err := votingRollOf(ctx, st, as)
	if err != nil {
		return nil, err
	}
	q, err := presentOnRoll(ctx, st, as, roll)
	if err != nil || q.PresentEligible+q.PresentWithoutBirthday+q.PresentWithoutVote == 0 {
		return nil, err
	}
	n := q.PresentEligible
	return &n, nil
}

// decodeResolution reads the fields to set from the request and checks each of
// them. A new resolution needs all but the election: a missing one is refused
// like null.
func decodeResolution(w http.ResponseWriter, r *http.Request, create bool) (store.ResolutionUpdate, bool) {
	var req resolutionRequest
	var u store.ResolutionUpdate
	if !decodeStrict(w, r, 1<<16, &req) {
		return u, false
	}
	if create {
		req.Text.Set, req.Outcome.Set = true, true
		req.VotesYes.Set, req.VotesNo.Set, req.VotesAbstain.Set = true, true, true
	}
	if req.Text.Set {
		text := trimText(req.Text.Value)
		// Limits count characters, as the UI does (maxLength), not bytes.
		if text == "" || utf8.RuneCountInString(text) > maxResolutionText {
			badRequest(w, "text is required (at most 5000 characters)")
			return u, false
		}
		u.Text = &text
	}
	for _, votes := range []optional[int]{req.VotesYes, req.VotesNo, req.VotesAbstain} {
		if votes.Set && votes.Value == nil {
			badRequest(w, "votesYes, votesNo and votesAbstain are required")
			return u, false
		}
		if votes.Set && (*votes.Value < 0 || *votes.Value > store.MaxVotes) {
			badRequest(w, "votes must be between 0 and 1000000")
			return u, false
		}
	}
	u.VotesYes, u.VotesNo, u.VotesAbstain = req.VotesYes.Value, req.VotesNo.Value, req.VotesAbstain.Value
	if req.Outcome.Set && (req.Outcome.Value == nil || !store.ValidOutcome(*req.Outcome.Value)) {
		badRequest(w, "outcome must be adopted or rejected")
		return u, false
	}
	u.Outcome = req.Outcome.Value
	if !decodeElection(req.Election, &u) {
		badRequest(w, "election must be null or name roleId and memberId")
		return u, false
	}
	return u, true
}

// writeResolutionError maps the resolution and election errors of the store
// and falls back to writeStoreError.
func writeResolutionError(w http.ResponseWriter, err error, notFound, failure string) {
	conflict := func(code, msg string) {
		writeJSON(w, http.StatusConflict, openapi.ErrorResponse{Code: &code, Error: msg})
	}
	switch {
	case errors.Is(err, store.ErrInvalidResolution):
		badRequest(w, "invalid resolution")
	case errors.Is(err, store.ErrInvalidElection):
		badRequest(w, "the election must name a live role and a live member")
	case errors.Is(err, store.ErrElectionNotConfirmed):
		code := "CONFIRMATION_REQUIRED"
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Code: &code, Error: "taking over an election needs confirm: true"})
	case errors.Is(err, store.ErrNotAnElection):
		conflict("NOT_AN_ELECTION", "the resolution is no election")
	case errors.Is(err, store.ErrElectionNotAdopted):
		conflict("ELECTION_NOT_ADOPTED", "only an adopted election can be taken over")
	case errors.Is(err, store.ErrElectionTargetGone):
		conflict("ELECTION_TARGET_GONE", "the role or the member of the election is deleted")
	default:
		writeStoreError(w, err, notFound, failure)
	}
}

// ListResolutions: GET /api/v2/assemblies/{eventId}/resolutions.
func (a *API) ListResolutions(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.assemblyAccess(w, r, false) {
		return
	}
	id := chi.URLParam(r, "eventId")
	as, err := st.GetAssembly(r.Context(), id)
	if err != nil {
		writeStoreError(w, err, "assembly not found", "failed to load assembly")
		return
	}
	list, err := st.AssemblyResolutions(r.Context(), as)
	if err != nil {
		writeStoreError(w, err, "", "failed to list resolutions")
		return
	}
	present, err := presentVoters(r.Context(), st, as)
	if err != nil {
		writeStoreError(w, err, "", "failed to load attendance")
		return
	}
	out := resolutionListJSON{EventID: id, PresentCount: present, Resolutions: make([]resolutionJSON, 0, len(list))}
	for _, res := range list {
		out.Resolutions = append(out.Resolutions, toResolutionJSON(res, present))
	}
	writeJSON(w, http.StatusOK, out)
}

// writeResolution answers a written resolution with its warning.
func writeResolution(w http.ResponseWriter, r *http.Request, st *store.Store, status int, res store.Resolution) {
	as, err := st.GetAssembly(r.Context(), chi.URLParam(r, "eventId"))
	if err != nil {
		writeStoreError(w, err, "assembly not found", "failed to load assembly")
		return
	}
	present, err := presentVoters(r.Context(), st, as)
	if err != nil {
		writeStoreError(w, err, "", "failed to load attendance")
		return
	}
	writeJSON(w, status, toResolutionJSON(res, present))
}

// CreateResolution records a resolution on an agenda item:
// POST /api/v2/assemblies/{eventId}/agenda-items/{itemId}/resolutions.
func (a *API) CreateResolution(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.assemblyAccess(w, r, true) {
		return
	}
	u, ok := decodeResolution(w, r, true)
	if !ok {
		return
	}
	res, err := st.CreateResolution(r.Context(), chi.URLParam(r, "eventId"), chi.URLParam(r, "itemId"),
		store.ResolutionInput{Text: *u.Text, VotesYes: *u.VotesYes, VotesNo: *u.VotesNo, VotesAbstain: *u.VotesAbstain,
			Outcome: *u.Outcome, Election: u.Election})
	if err != nil {
		writeResolutionError(w, err, "agenda item not found", "failed to create resolution")
		return
	}
	st.Audit(r.Context(), "CREATE", "Resolution", res.ID, currentUserID(r))
	writeResolution(w, r, st, http.StatusCreated, res)
}

// UpdateResolution: PUT /api/v2/assemblies/{eventId}/resolutions/{resolutionId}
// changes the fields of the request (resolutionRequest).
func (a *API) UpdateResolution(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.assemblyAccess(w, r, true) {
		return
	}
	u, ok := decodeResolution(w, r, false)
	if !ok {
		return
	}
	id := chi.URLParam(r, "resolutionId")
	res, err := st.UpdateResolution(r.Context(), chi.URLParam(r, "eventId"), id, u)
	if err != nil {
		writeResolutionError(w, err, "resolution not found", "failed to update resolution")
		return
	}
	st.Audit(r.Context(), "UPDATE", "Resolution", id, currentUserID(r))
	writeResolution(w, r, st, http.StatusOK, res)
}

// DeleteResolution: DELETE /api/v2/assemblies/{eventId}/resolutions/{resolutionId}.
func (a *API) DeleteResolution(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.assemblyAccess(w, r, true) {
		return
	}
	id := chi.URLParam(r, "resolutionId")
	if err := st.DeleteResolution(r.Context(), chi.URLParam(r, "eventId"), id); err != nil {
		writeStoreError(w, err, "resolution not found", "failed to delete resolution")
		return
	}
	st.Audit(r.Context(), "DELETE", "Resolution", id, currentUserID(r))
	w.WriteHeader(http.StatusNoContent)
}

type applyElectionRequest struct {
	Confirm               bool `json:"confirm"`
	RemovePreviousHolders bool `json:"removePreviousHolders"`
}

type electionResultJSON struct {
	RoleID           string   `json:"roleId"`
	MemberID         string   `json:"memberId"`
	AlreadyHeld      bool     `json:"alreadyHeld"`
	RemovedMemberIDs []string `json:"removedMemberIds"`
}

// ApplyElection takes an adopted election over as a club office:
// POST /api/v2/assemblies/{eventId}/resolutions/{resolutionId}/apply-election.
// It sets member_roles only, never user accounts, app roles or the sync ACL.
func (a *API) ApplyElection(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.assemblyAccess(w, r, true) {
		return
	}
	var req applyElectionRequest
	if !decodeStrict(w, r, 1<<10, &req) {
		return
	}
	id := chi.URLParam(r, "resolutionId")
	res, err := st.ApplyElection(r.Context(), chi.URLParam(r, "eventId"), id,
		store.ApplyElectionInput{Confirm: req.Confirm, RemovePreviousHolders: req.RemovePreviousHolders})
	if err != nil {
		writeResolutionError(w, err, "resolution not found", "failed to take over the election")
		return
	}
	st.Audit(r.Context(), "UPDATE", "Role", res.RoleID, currentUserID(r))
	writeJSON(w, http.StatusOK, electionResultJSON{RoleID: res.RoleID, MemberID: res.MemberID,
		AlreadyHeld: res.AlreadyHeld, RemovedMemberIDs: res.RemovedMemberIDs})
}
