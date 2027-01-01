package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

const defaultQualificationWarnDays = 60

type qualificationTypeJSON struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	ValidityMonths *int   `json:"validityMonths,omitempty"`
	// ValidityInvalid: the stored validity is not usable and left out above.
	ValidityInvalid bool `json:"validityInvalid"`
	InspectionOnly  bool `json:"inspectionOnly"`
	// StoredNotes: the notes an inspection-only type still has, in the list of
	// types only.
	StoredNotes int `json:"storedNotes,omitempty"`
}

// qualificationNotesJSON are all notes of a type. Version stands for exactly
// these notes when they are removed (qualificationTypeRequest).
type qualificationNotesJSON struct {
	Version string                  `json:"version"`
	Notes   []qualificationNoteJSON `json:"notes"`
}

type qualificationNoteJSON struct {
	QualificationID string          `json:"qualificationId"`
	Member          honorMemberJSON `json:"member"`
	// IssuedDate is missing if the stored date cannot be read.
	IssuedDate *string `json:"issuedDate,omitempty"`
	Note       string  `json:"note"`
}

type qualificationJSON struct {
	ID         string                `json:"id"`
	Member     honorMemberJSON       `json:"member"`
	Type       qualificationTypeJSON `json:"type"`
	IssuedDate string                `json:"issuedDate"`
	ExpiryDate *string               `json:"expiryDate,omitempty"`
	Note       *string               `json:"note,omitempty"`
	Status     string                `json:"status"`
}

type qualificationRequest struct {
	TypeID     string  `json:"typeId"`
	IssuedDate string  `json:"issuedDate"`
	ExpiryDate *string `json:"expiryDate"`
	Note       *string `json:"note"`
}

func toQualTypeJSON(t store.QualificationType) qualificationTypeJSON {
	return qualificationTypeJSON{ID: t.ID, Name: t.Name, ValidityMonths: t.ValidityMonths,
		ValidityInvalid: t.ValidityInvalid, InspectionOnly: t.InspectionOnly, StoredNotes: t.StoredNotes}
}

// qualificationAccess limits qualification data to administrators and
// secretaries (and, for writes, to devices that may change member data).
func (a *API) qualificationAccess(w http.ResponseWriter, r *http.Request, write bool) bool {
	claims, ok := auth.ClaimsFromContext(r.Context())
	allowed := ok && (claims.AppRole == openapi.ADMIN || claims.AppRole == openapi.SECRETARY)
	if allowed {
		if write {
			allowed = a.collab.CanWrite(r.Context(), db.ScopeMembersCore)
		} else {
			allowed = a.collab.CanRead(r.Context(), db.ScopeMembersCore)
		}
	}
	if !allowed {
		code := "FORBIDDEN"
		writeJSON(w, http.StatusForbidden, openapi.ErrorResponse{Code: &code, Error: "your role may not access qualifications"})
	}
	return allowed
}

// ListQualificationTypes: GET /api/v2/qualification-types.
func (a *API) ListQualificationTypes(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.qualificationAccess(w, r, false) {
		return
	}
	list, err := st.ListQualificationTypes(r.Context())
	if err != nil {
		writeStoreError(w, err, "", "failed to list qualification types")
		return
	}
	out := make([]qualificationTypeJSON, 0, len(list))
	for _, t := range list {
		out = append(out, toQualTypeJSON(t))
	}
	writeJSON(w, http.StatusOK, out)
}

// qualificationTypeRequest creates or changes a type: a missing field keeps the
// value the type has, a validity of null means unlimited. null is refused for
// inspectionOnly, so that a faulty request cannot allow notes.
//
// existingNotes says what an update does with the notes of the type: "keep" or
// "remove". It is needed if the type has notes and becomes inspection-only.
// "remove" works later as well, and only if notesVersion, from
// ListQualificationNotes, still stands for the stored notes.
type qualificationTypeRequest struct {
	Name           optional[string] `json:"name"`
	ValidityMonths optional[int]    `json:"validityMonths"`
	InspectionOnly optional[bool]   `json:"inspectionOnly"`
	ExistingNotes  optional[string] `json:"existingNotes"`
	NotesVersion   string           `json:"notesVersion"`
}

// apply changes the fields of the request in the type. Only these are checked:
// a stored value of another device that would be refused here does not block
// changing the others.
func (req qualificationTypeRequest) apply(in *store.QualificationTypeInput) error {
	setText(&in.Name, req.Name)
	if req.Name.Set && (in.Name == "" || len(in.Name) > 100) {
		return settingsError("name is required (at most 100 characters)")
	}
	if req.ValidityMonths.Set {
		if m := req.ValidityMonths.Value; m != nil && (*m <= 0 || *m > store.MaxValidityMonths) {
			return settingsError("validityMonths must be between 1 and 1200")
		}
		in.ValidityMonths, in.KeepInvalidValidity = req.ValidityMonths.Value, false
	}
	if req.InspectionOnly.Set && req.InspectionOnly.Value == nil {
		return settingsError("inspectionOnly must be true or false")
	}
	setValue(&in.InspectionOnly, req.InspectionOnly)
	if !req.ExistingNotes.Set {
		return nil
	}
	if v := req.ExistingNotes.Value; v != nil {
		in.Notes = store.NotesDecision(*v)
	}
	switch in.Notes {
	case store.NotesKeep:
	case store.NotesRemove:
		if req.NotesVersion == "" {
			return settingsError("notesVersion is required to remove the notes")
		}
		if req.InspectionOnly.Set && !in.InspectionOnly {
			return settingsError("the notes are only removed from a type with inspectionOnly")
		}
		in.NotesVersion = req.NotesVersion
	default:
		return settingsError("existingNotes must be keep or remove")
	}
	return nil
}

func decodeQualType(w http.ResponseWriter, r *http.Request) (qualificationTypeRequest, bool) {
	var req qualificationTypeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		badRequest(w, "invalid request body")
		return req, false
	}
	return req, true
}

// CreateQualificationType: POST /api/v2/qualification-types.
func (a *API) CreateQualificationType(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.qualificationAccess(w, r, true) {
		return
	}
	req, ok := decodeQualType(w, r)
	if !ok {
		return
	}
	req.Name.Set = true // a new type needs one
	var in store.QualificationTypeInput
	if err := req.apply(&in); err != nil {
		writeSettingsError(w, err, "failed to create qualification type")
		return
	}
	t, err := st.CreateQualificationType(r.Context(), in)
	if err != nil {
		writeStoreError(w, err, "", "failed to create qualification type")
		return
	}
	st.Audit(r.Context(), "CREATE", "QualificationType", t.ID, currentUserID(r))
	writeJSON(w, http.StatusCreated, toQualTypeJSON(t))
}

// Codes of a refused change of a type because of its notes.
const (
	codeQualificationNotesUndecided = "QUALIFICATION_NOTES_UNDECIDED"
	codeQualificationNotesChanged   = "QUALIFICATION_NOTES_CHANGED"
)

func writeNotesConflict(w http.ResponseWriter, code, text string) {
	writeJSON(w, http.StatusConflict, openapi.ErrorResponse{Code: &code, Error: text})
}

// UpdateQualificationType: PUT /api/v2/qualification-types/{id} changes the
// fields of the request (qualificationTypeRequest) and answers the stored type.
// 409 if the notes of the type need a decision or are not the ones the decision
// was made for; nothing is saved then.
func (a *API) UpdateQualificationType(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.qualificationAccess(w, r, true) {
		return
	}
	req, ok := decodeQualType(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	t, err := st.UpdateQualificationType(r.Context(), id, req.apply)
	var invalid settingsError
	if errors.As(err, &invalid) {
		badRequest(w, invalid.Error())
		return
	}
	if errors.Is(err, store.ErrNotesUndecided) {
		writeNotesConflict(w, codeQualificationNotesUndecided, "the type has notes; nothing was saved because existingNotes does not say what happens to them")
		return
	}
	if errors.Is(err, store.ErrNotesChanged) {
		writeNotesConflict(w, codeQualificationNotesChanged, "the notes or their type were changed in the meantime; nothing was saved")
		return
	}
	if err != nil {
		writeStoreError(w, err, "qualification type not found", "failed to update qualification type")
		return
	}
	st.Audit(r.Context(), "UPDATE", "QualificationType", id, currentUserID(r))
	writeJSON(w, http.StatusOK, toQualTypeJSON(t))
}

// DeleteQualificationType: DELETE /api/v2/qualification-types/{id}.
func (a *API) DeleteQualificationType(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.qualificationAccess(w, r, true) {
		return
	}
	id := chi.URLParam(r, "id")
	if err := st.DeleteQualificationType(r.Context(), id); err != nil {
		writeStoreError(w, err, "qualification type not found", "failed to delete qualification type")
		return
	}
	st.Audit(r.Context(), "DELETE", "QualificationType", id, currentUserID(r))
	w.WriteHeader(http.StatusNoContent)
}

// ListQualificationNotes returns every note stored for a type, also those the
// list of qualifications leaves out (replaced ones, former members):
// GET /api/v2/qualification-types/{id}/notes.
func (a *API) ListQualificationNotes(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.qualificationAccess(w, r, false) {
		return
	}
	notes, version, err := st.QualificationNotes(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeStoreError(w, err, "qualification type not found", "failed to list the notes of a qualification type")
		return
	}
	out := qualificationNotesJSON{Version: version, Notes: make([]qualificationNoteJSON, 0, len(notes))}
	for _, n := range notes {
		j := qualificationNoteJSON{QualificationID: n.QualificationID, Member: memberRefJSON(n.Member), Note: n.Note}
		if n.IssuedDate != nil {
			d := n.IssuedDate.Format(dateLayout)
			j.IssuedDate = &d
		}
		out.Notes = append(out.Notes, j)
	}
	writeJSON(w, http.StatusOK, out)
}

// ListQualifications returns the current qualification per member and type
// with its traffic-light status: GET /api/v2/qualifications?warnDays=60.
func (a *API) ListQualifications(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.qualificationAccess(w, r, false) {
		return
	}
	warn := defaultQualificationWarnDays
	if v := r.URL.Query().Get("warnDays"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 3660 {
			badRequest(w, "warnDays must be a number between 0 and 3660")
			return
		}
		warn = n
	}
	list, err := st.Qualifications(r.Context(), time.Now(), warn)
	if err != nil {
		writeStoreError(w, err, "", "failed to list qualifications")
		return
	}
	out := make([]qualificationJSON, 0, len(list))
	for _, q := range list {
		j := qualificationJSON{ID: q.ID, Member: memberRefJSON(q.Member), Type: toQualTypeJSON(q.Type),
			IssuedDate: q.IssuedDate.Format(dateLayout), Note: q.Note, Status: q.Status}
		if q.ExpiryDate != nil {
			e := q.ExpiryDate.Format(dateLayout)
			j.ExpiryDate = &e
		}
		out = append(out, j)
	}
	writeJSON(w, http.StatusOK, out)
}

// CreateQualification: POST /api/v2/members/{id}/qualifications. A renewal is
// a new entry; the list shows the one valid longest.
func (a *API) CreateQualification(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.qualificationAccess(w, r, true) {
		return
	}
	var req qualificationRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		badRequest(w, "invalid request body")
		return
	}
	issued, err := time.Parse(dateLayout, req.IssuedDate)
	if err != nil {
		badRequest(w, "issuedDate must be a date (YYYY-MM-DD)")
		return
	}
	in := store.QualificationInput{TypeID: req.TypeID, IssuedDate: issued, Note: req.Note}
	if req.ExpiryDate != nil && *req.ExpiryDate != "" {
		exp, err := time.Parse(dateLayout, *req.ExpiryDate)
		if err != nil || exp.Before(issued) {
			badRequest(w, "expiryDate must be a date (YYYY-MM-DD) not before issuedDate")
			return
		}
		in.ExpiryDate = &exp
	}
	if in.Note != nil && len(*in.Note) > 500 {
		badRequest(w, "note is too long")
		return
	}
	id, err := st.CreateQualification(r.Context(), chi.URLParam(r, "id"), in)
	if errors.Is(err, store.ErrExpiryDateRequired) {
		badRequest(w, "expiryDate is required: the stored validity of the type is invalid")
		return
	}
	if err != nil {
		writeStoreError(w, err, "member not found", "failed to create qualification")
		return
	}
	st.Audit(r.Context(), "CREATE", "MemberQualification", id, currentUserID(r))
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

// DeleteQualification: DELETE /api/v2/qualifications/{id}.
func (a *API) DeleteQualification(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.qualificationAccess(w, r, true) {
		return
	}
	id := chi.URLParam(r, "id")
	if err := st.DeleteQualification(r.Context(), id); err != nil {
		writeStoreError(w, err, "qualification not found", "failed to delete qualification")
		return
	}
	st.Audit(r.Context(), "DELETE", "MemberQualification", id, currentUserID(r))
	w.WriteHeader(http.StatusNoContent)
}
