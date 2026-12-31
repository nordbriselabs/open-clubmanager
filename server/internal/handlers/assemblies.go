package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/pdfdoc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/report"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

const (
	maxAgendaTitle       = 200
	maxAgendaDescription = 5000
	maxNoticeDays        = store.MaxNoticeDays
	maxVotingMinAge      = store.MaxVotingMinAge
)

// assemblyEditors may write assemblies: the event of category assembly, its
// details and its agenda (#318). The device must also be allowed to write
// members.core.
var assemblyEditors = []openapi.AppRole{openapi.ADMIN, openapi.SECRETARY}

type agendaItemJSON struct {
	ID          string  `json:"id"`
	Position    int     `json:"position"`
	Title       string  `json:"title"`
	Description *string `json:"description"`
}

type assemblyJSON struct {
	EventID      string    `json:"eventId"`
	Title        string    `json:"title"`
	Location     *string   `json:"location"`
	Start        time.Time `json:"start"`
	End          time.Time `json:"end"`
	AllDay       bool      `json:"allDay"`
	TimeZone     string    `json:"timeZone"`
	NoticeDays   int       `json:"noticeDays"`
	VotingMinAge int       `json:"votingMinAge"`
	QuorumKind   string    `json:"quorumKind"`
	QuorumValue  int       `json:"quorumValue"`
	// InvitationDeadline is the last local date (YYYY-MM-DD) on which the
	// invitation keeps the period of notice.
	InvitationDeadline string `json:"invitationDeadline"`
	// NoticeShort is true when, as of today, fewer than NoticeDays days are
	// left until the meeting day (store.Assembly.Notice).
	NoticeShort bool             `json:"noticeShort"`
	Agenda      []agendaItemJSON `json:"agenda"`
}

// agendaItemRequest creates or changes an agenda item: a missing field keeps
// the value the item has, null clears the description.
type agendaItemRequest struct {
	Title       optional[string] `json:"title"`
	Description optional[string] `json:"description"`
}

// apply changes the fields of the request in in and checks the result.
func (req agendaItemRequest) apply(in *store.AgendaItemInput) error {
	setText(&in.Title, req.Title)
	if req.Description.Set {
		in.Description = optionalTrimmed(req.Description.Value)
	}
	// Limits count characters, as the UI does (maxLength), not bytes.
	switch {
	case strings.TrimSpace(in.Title) == "" || utf8.RuneCountInString(in.Title) > maxAgendaTitle:
		return settingsError("title is required (at most 200 characters)")
	case in.Description != nil && utf8.RuneCountInString(*in.Description) > maxAgendaDescription:
		return settingsError("description is too long")
	}
	return nil
}

type assemblyRequest struct {
	NoticeDays   *int    `json:"noticeDays"`
	VotingMinAge *int    `json:"votingMinAge"`
	QuorumKind   *string `json:"quorumKind"`
	QuorumValue  *int    `json:"quorumValue"`
}

// quorum returns the quorum the request sets (nil for none) and whether it
// is valid: quorumValue needs quorumKind, and may be left out only for kind
// none.
func (req assemblyRequest) quorum() (*store.Quorum, bool) {
	if req.QuorumKind == nil {
		return nil, req.QuorumValue == nil
	}
	q := store.Quorum{Kind: *req.QuorumKind}
	if req.QuorumValue != nil {
		q.Value = *req.QuorumValue
	} else if q.Kind != store.QuorumNone {
		return nil, false
	}
	return &q, q.Valid()
}

type agendaOrderRequest struct {
	ItemIDs []string `json:"itemIds"`
}

func toAgendaItemJSON(it store.AgendaItem) agendaItemJSON {
	return agendaItemJSON{ID: it.ID, Position: it.Position, Title: it.Title, Description: it.Description}
}

func toAssemblyJSON(a store.Assembly) assemblyJSON {
	notice := a.Notice(time.Now())
	out := assemblyJSON{EventID: a.Event.ID, Title: a.Event.Title, Location: a.Event.Location, Start: a.Event.Start,
		End: a.Event.End, AllDay: a.Event.AllDay, TimeZone: a.Event.TimeZone, NoticeDays: a.NoticeDays,
		VotingMinAge: a.VotingMinAge, QuorumKind: a.Quorum.Kind, QuorumValue: a.Quorum.Value, InvitationDeadline: notice.Deadline, NoticeShort: notice.Short,
		Agenda: make([]agendaItemJSON, 0, len(a.Agenda))}
	for _, it := range a.Agenda {
		out.Agenda = append(out.Agenda, toAgendaItemJSON(it))
	}
	return out
}

// mayEditAssemblies reports whether the login behind r may write assemblies
// (app role only; the device scope is checked separately).
func mayEditAssemblies(r *http.Request) bool {
	claims, ok := auth.ClaimsFromContext(r.Context())
	return ok && slices.Contains(assemblyEditors, claims.AppRole)
}

// assemblyAccess checks access to assemblies: every login may read when the
// device may read members.core; writing needs an assembly editor and write
// permission on members.core.
func (a *API) assemblyAccess(w http.ResponseWriter, r *http.Request, write bool) bool {
	if !write {
		return a.scopeAccess(w, r, false, "assemblies", db.ScopeMembersCore)
	}
	if !mayEditAssemblies(r) {
		writeAssemblyForbidden(w)
		return false
	}
	return a.scopeAccess(w, r, true, "assemblies", db.ScopeMembersCore)
}

func writeAssemblyForbidden(w http.ResponseWriter) {
	code := "FORBIDDEN"
	writeJSON(w, http.StatusForbidden, openapi.ErrorResponse{Code: &code, Error: "your role may not change assemblies"})
}

// newAssemblyAccess refuses creating an event of category assembly unless
// the login may edit assemblies. Changes to stored events are checked by the
// store inside the write transaction (mayEditAssemblies, ErrAssemblyForbidden).
func newAssemblyAccess(w http.ResponseWriter, r *http.Request, category string) bool {
	if category == store.EventAssembly && !mayEditAssemblies(r) {
		writeAssemblyForbidden(w)
		return false
	}
	return true
}

// writeAssemblyError maps the assembly errors of the store and of
// agendaItemRequest.apply and falls back to writeStoreError.
func writeAssemblyError(w http.ResponseWriter, err error, notFound, failure string) {
	var invalid settingsError
	if errors.As(err, &invalid) {
		badRequest(w, invalid.Error())
		return
	}
	if errors.Is(err, store.ErrAssemblyForbidden) {
		writeAssemblyForbidden(w)
		return
	}
	if errors.Is(err, store.ErrAgendaChanged) {
		code := "AGENDA_CHANGED"
		writeJSON(w, http.StatusConflict, openapi.ErrorResponse{Code: &code,
			Error: "the agenda has changed; itemIds must list every agenda item once"})
		return
	}
	writeStoreError(w, err, notFound, failure)
}

// decodeStrict reads a JSON body of at most limit bytes and refuses unknown
// fields.
func decodeStrict(w http.ResponseWriter, r *http.Request, limit int64, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		badRequest(w, "invalid request body")
		return false
	}
	return true
}

// ListAssemblies: GET /api/v2/assemblies.
func (a *API) ListAssemblies(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.assemblyAccess(w, r, false) {
		return
	}
	list, err := st.ListAssemblies(r.Context())
	if err != nil {
		writeStoreError(w, err, "", "failed to list assemblies")
		return
	}
	out := make([]assemblyJSON, 0, len(list))
	for _, as := range list {
		out = append(out, toAssemblyJSON(as))
	}
	writeJSON(w, http.StatusOK, out)
}

// GetAssembly: GET /api/v2/assemblies/{eventId}.
func (a *API) GetAssembly(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.assemblyAccess(w, r, false) {
		return
	}
	as, err := st.GetAssembly(r.Context(), chi.URLParam(r, "eventId"))
	if err != nil {
		writeStoreError(w, err, "assembly not found", "failed to load assembly")
		return
	}
	writeJSON(w, http.StatusOK, toAssemblyJSON(as))
}

// AssemblyInvitation downloads the invitation to an assembly as PDF, in the
// language of Accept-Language and in the print template, headed by the club
// name for printouts:
// GET /api/v2/assemblies/{eventId}/invitation. It needs the same rights as
// reading the assembly. Without a club name for printouts it answers 409
// CLUB_NAME_MISSING, since an invitation must name the club.
func (a *API) AssemblyInvitation(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.assemblyAccess(w, r, false) {
		return
	}
	as, err := st.GetAssembly(r.Context(), chi.URLParam(r, "eventId"))
	if err != nil {
		writeStoreError(w, err, "assembly not found", "failed to load assembly")
		return
	}
	style, ok := a.clubStyle(w, r, st, "invitation")
	if !ok {
		return
	}
	name := "invitation-" + as.Day().Format(dateLayout)
	writeReport(w, name, "pdf", report.Invitation(as, report.Labels(requestLanguage(r)), style))
}

// clubStyle returns the print style of a document that must name the club,
// such as the invitation and the minutes of an assembly. Without a club name
// for printouts it answers 409 CLUB_NAME_MISSING and returns false.
func (a *API) clubStyle(w http.ResponseWriter, r *http.Request, st *store.Store, document string) (pdfdoc.Style, bool) {
	style, ok := a.pdfStyle(w, r, st, true)
	if !ok {
		return style, false
	}
	if style.Header == "" {
		code := "CLUB_NAME_MISSING"
		writeJSON(w, http.StatusConflict, openapi.ErrorResponse{Code: &code,
			Error: "set the club name for printouts before creating the " + document})
		return style, false
	}
	return style, true
}

// UpdateAssembly sets the details of an assembly that the request names
// (period of notice, minimum voting age, quorum):
// PUT /api/v2/assemblies/{eventId}.
func (a *API) UpdateAssembly(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.assemblyAccess(w, r, true) {
		return
	}
	var req assemblyRequest
	if !decodeStrict(w, r, 1<<12, &req) {
		return
	}
	if req.NoticeDays == nil && req.VotingMinAge == nil && req.QuorumKind == nil && req.QuorumValue == nil {
		badRequest(w, "noticeDays, votingMinAge or quorumKind is required")
		return
	}
	quorum, ok := req.quorum()
	if !ok {
		badRequest(w, fmt.Sprintf("quorumKind must be none (quorumValue 0 or left out), percent (quorumValue 1 to 100) "+
			"or count (quorumValue 1 to %d)", store.MaxQuorumCount))
		return
	}
	if req.NoticeDays != nil && (*req.NoticeDays < 0 || *req.NoticeDays > maxNoticeDays) {
		badRequest(w, "noticeDays must be between 0 and 365")
		return
	}
	if req.VotingMinAge != nil && (*req.VotingMinAge < 0 || *req.VotingMinAge > maxVotingMinAge) {
		badRequest(w, "votingMinAge must be between 0 and 100")
		return
	}
	id := chi.URLParam(r, "eventId")
	as, err := st.UpdateAssembly(r.Context(), id, store.AssemblyUpdate{NoticeDays: req.NoticeDays, VotingMinAge: req.VotingMinAge,
		Quorum: quorum})
	if err != nil {
		writeStoreError(w, err, "assembly not found", "failed to update assembly")
		return
	}
	st.Audit(r.Context(), "UPDATE", "Assembly", id, currentUserID(r))
	writeJSON(w, http.StatusOK, toAssemblyJSON(as))
}

// CreateAgendaItem adds an item at the end of the agenda:
// POST /api/v2/assemblies/{eventId}/agenda-items.
func (a *API) CreateAgendaItem(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.assemblyAccess(w, r, true) {
		return
	}
	var req agendaItemRequest
	if !decodeStrict(w, r, 1<<16, &req) {
		return
	}
	var in store.AgendaItemInput
	if err := req.apply(&in); err != nil {
		writeAssemblyError(w, err, "", "failed to create agenda item")
		return
	}
	it, err := st.CreateAgendaItem(r.Context(), chi.URLParam(r, "eventId"), in)
	if err != nil {
		writeStoreError(w, err, "assembly not found", "failed to create agenda item")
		return
	}
	st.Audit(r.Context(), "CREATE", "AgendaItem", it.ID, currentUserID(r))
	writeJSON(w, http.StatusCreated, toAgendaItemJSON(it))
}

// UpdateAgendaItem: PUT /api/v2/assemblies/{eventId}/agenda-items/{itemId}
// changes the fields of the request (agendaItemRequest).
func (a *API) UpdateAgendaItem(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.assemblyAccess(w, r, true) {
		return
	}
	var req agendaItemRequest
	if !decodeStrict(w, r, 1<<16, &req) {
		return
	}
	id := chi.URLParam(r, "itemId")
	it, err := st.UpdateAgendaItem(r.Context(), chi.URLParam(r, "eventId"), id, req.apply)
	if err != nil {
		writeAssemblyError(w, err, "agenda item not found", "failed to update agenda item")
		return
	}
	st.Audit(r.Context(), "UPDATE", "AgendaItem", id, currentUserID(r))
	writeJSON(w, http.StatusOK, toAgendaItemJSON(it))
}

// DeleteAgendaItem: DELETE /api/v2/assemblies/{eventId}/agenda-items/{itemId}.
func (a *API) DeleteAgendaItem(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.assemblyAccess(w, r, true) {
		return
	}
	id := chi.URLParam(r, "itemId")
	if err := st.DeleteAgendaItem(r.Context(), chi.URLParam(r, "eventId"), id); err != nil {
		writeStoreError(w, err, "agenda item not found", "failed to delete agenda item")
		return
	}
	st.Audit(r.Context(), "DELETE", "AgendaItem", id, currentUserID(r))
	w.WriteHeader(http.StatusNoContent)
}

// ReorderAgenda: PUT /api/v2/assemblies/{eventId}/agenda-order.
func (a *API) ReorderAgenda(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.assemblyAccess(w, r, true) {
		return
	}
	var req agendaOrderRequest
	if !decodeStrict(w, r, 1<<16, &req) {
		return
	}
	id := chi.URLParam(r, "eventId")
	as, err := st.ReorderAgenda(r.Context(), id, req.ItemIDs)
	if err != nil {
		writeAssemblyError(w, err, "assembly not found", "failed to reorder agenda")
		return
	}
	st.Audit(r.Context(), "UPDATE", "Assembly", id, currentUserID(r))
	writeJSON(w, http.StatusOK, toAssemblyJSON(as))
}
