package handlers

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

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
}

type resolutionListJSON struct {
	EventID string `json:"eventId"`
	// PresentCount is the number of members entitled to vote recorded
	// present at the meeting on its day, counted as for the quorum
	// (presentOnRoll); null when no one is recorded present.
	PresentCount *int             `json:"presentCount"`
	Resolutions  []resolutionJSON `json:"resolutions"`
}

type resolutionRequest struct {
	Text         string `json:"text"`
	VotesYes     *int   `json:"votesYes"`
	VotesNo      *int   `json:"votesNo"`
	VotesAbstain *int   `json:"votesAbstain"`
	Outcome      string `json:"outcome"`
}

func toResolutionJSON(r store.Resolution, present *int) resolutionJSON {
	return resolutionJSON{ID: r.ID, AgendaItemID: r.AgendaItemID, Text: r.Text, VotesYes: r.VotesYes, VotesNo: r.VotesNo,
		VotesAbstain: r.VotesAbstain, Outcome: r.Outcome, SuggestedOutcome: store.SuggestOutcome(r.VotesYes, r.VotesNo),
		ExceedsPresent: present != nil && r.Votes() > *present}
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

func decodeResolution(w http.ResponseWriter, r *http.Request) (store.ResolutionInput, bool) {
	var req resolutionRequest
	if !decodeStrict(w, r, 1<<16, &req) {
		return store.ResolutionInput{}, false
	}
	in := store.ResolutionInput{Text: strings.TrimSpace(req.Text), Outcome: req.Outcome}
	// Limits count characters, as the UI does (maxLength), not bytes.
	if in.Text == "" || utf8.RuneCountInString(in.Text) > maxResolutionText {
		badRequest(w, "text is required (at most 5000 characters)")
		return in, false
	}
	if req.VotesYes == nil || req.VotesNo == nil || req.VotesAbstain == nil {
		badRequest(w, "votesYes, votesNo and votesAbstain are required")
		return in, false
	}
	in.VotesYes, in.VotesNo, in.VotesAbstain = *req.VotesYes, *req.VotesNo, *req.VotesAbstain
	for _, n := range []int{in.VotesYes, in.VotesNo, in.VotesAbstain} {
		if n < 0 || n > store.MaxVotes {
			badRequest(w, "votes must be between 0 and 1000000")
			return in, false
		}
	}
	if !store.ValidOutcome(in.Outcome) {
		badRequest(w, "outcome must be adopted or rejected")
		return in, false
	}
	return in, true
}

// writeResolutionError maps the resolution errors of the store and falls
// back to writeStoreError.
func writeResolutionError(w http.ResponseWriter, err error, notFound, failure string) {
	if errors.Is(err, store.ErrInvalidResolution) {
		badRequest(w, "invalid resolution")
		return
	}
	writeStoreError(w, err, notFound, failure)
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
	in, ok := decodeResolution(w, r)
	if !ok {
		return
	}
	res, err := st.CreateResolution(r.Context(), chi.URLParam(r, "eventId"), chi.URLParam(r, "itemId"), in)
	if err != nil {
		writeResolutionError(w, err, "agenda item not found", "failed to create resolution")
		return
	}
	st.Audit(r.Context(), "CREATE", "Resolution", res.ID, currentUserID(r))
	writeResolution(w, r, st, http.StatusCreated, res)
}

// UpdateResolution: PUT /api/v2/assemblies/{eventId}/resolutions/{resolutionId}.
func (a *API) UpdateResolution(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.assemblyAccess(w, r, true) {
		return
	}
	in, ok := decodeResolution(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "resolutionId")
	res, err := st.UpdateResolution(r.Context(), chi.URLParam(r, "eventId"), id, in)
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
