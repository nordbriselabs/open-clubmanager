package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

type qualificationRuleGroupJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type qualificationRuleJSON struct {
	ID    string                     `json:"id"`
	Group qualificationRuleGroupJSON `json:"group"`
	Type  qualificationTypeJSON      `json:"type"`
	// Status is met, expired or missing.
	Status  string `json:"status"`
	Holders int    `json:"holders"`
}

type qualificationRuleRequest struct {
	GroupID string `json:"groupId"`
	TypeID  string `json:"typeId"`
}

func toQualRuleJSON(r store.QualificationRule) qualificationRuleJSON {
	return qualificationRuleJSON{ID: r.ID, Group: qualificationRuleGroupJSON{ID: r.Group.ID, Name: r.Group.Name},
		Type: toQualTypeJSON(r.Type), Status: r.Status, Holders: r.Holders}
}

// ListQualificationRules returns the minimum qualification rules of groups
// with their status as of today: GET /api/v2/qualification-rules.
func (a *API) ListQualificationRules(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.qualificationAccess(w, r, false) {
		return
	}
	list, err := st.QualificationRules(r.Context(), time.Now())
	if err != nil {
		writeStoreError(w, err, "", "failed to list qualification rules")
		return
	}
	out := make([]qualificationRuleJSON, 0, len(list))
	for _, rule := range list {
		out = append(out, toQualRuleJSON(rule))
	}
	writeJSON(w, http.StatusOK, out)
}

// CreateQualificationRule: POST /api/v2/qualification-rules. A group has at
// most one rule per qualification type.
func (a *API) CreateQualificationRule(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.qualificationAccess(w, r, true) {
		return
	}
	var req qualificationRuleRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		badRequest(w, "invalid request body")
		return
	}
	groupID, typeID := strings.TrimSpace(req.GroupID), strings.TrimSpace(req.TypeID)
	if groupID == "" || typeID == "" {
		badRequest(w, "groupId and typeId are required")
		return
	}
	id, err := st.CreateQualificationRule(r.Context(), groupID, typeID)
	if err != nil {
		writeStoreError(w, err, "", "failed to create qualification rule")
		return
	}
	st.Audit(r.Context(), "CREATE", "QualificationRule", id, currentUserID(r))
	rule, err := st.QualificationRule(r.Context(), id, time.Now())
	if errors.Is(err, store.ErrNotFound) {
		// The group or type was deleted in between, which also deleted the
		// rule: answer as if it had been deleted before (400, see openapi.yaml).
		err = store.ErrInvalidReference
	}
	if err != nil {
		writeStoreError(w, err, "", "failed to load qualification rule")
		return
	}
	writeJSON(w, http.StatusCreated, toQualRuleJSON(rule))
}

// DeleteQualificationRule: DELETE /api/v2/qualification-rules/{id}.
func (a *API) DeleteQualificationRule(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.qualificationAccess(w, r, true) {
		return
	}
	id := chi.URLParam(r, "id")
	if err := st.DeleteQualificationRule(r.Context(), id); err != nil {
		writeStoreError(w, err, "qualification rule not found", "failed to delete qualification rule")
		return
	}
	st.Audit(r.Context(), "DELETE", "QualificationRule", id, currentUserID(r))
	w.WriteHeader(http.StatusNoContent)
}
