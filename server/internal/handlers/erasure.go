package handlers

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/collab"
	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/engine"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
)

// EraseMember erases the personal data of a member who has left the club
// (GDPR Art. 17, ADR 0004 sections 1 to 3): POST /members/{id}/erasure.
//
// Only the app role ADMIN on a device that may write the admin scope may
// erase. In a club the erasure writes purge ops; while this app version does
// not apply received purges (engine.PurgesApplied), other devices would stop
// at them, so the erasure is refused there. The erasure is written to the
// audit log by the member's id only.
func (a *API) EraseMember(w http.ResponseWriter, r *http.Request, id string) {
	st, ok := a.requireStore(w)
	if !ok {
		return
	}
	forbidden := func(code, msg string) {
		writeJSON(w, http.StatusForbidden, openapi.ErrorResponse{Code: &code, Error: msg})
	}
	conflict := func(code, msg string) {
		writeJSON(w, http.StatusConflict, openapi.ErrorResponse{Code: &code, Error: msg})
	}
	claims, ok := auth.ClaimsFromContext(r.Context())
	if !ok || claims.AppRole != openapi.ADMIN {
		forbidden("FORBIDDEN", "only an administrator may erase a member")
		return
	}
	status, err := a.collab.Status(r.Context())
	if err != nil {
		log.Printf("%s %s: collaboration status: %v", r.Method, r.URL.Path, err)
		code := "COLLAB_STATUS_UNAVAILABLE"
		writeJSON(w, http.StatusServiceUnavailable, openapi.ErrorResponse{Code: &code,
			Error: "the permissions of this device could not be determined; nothing was changed"})
		return
	}
	if httpStatus, code, msg := erasureRefusal(status, engine.PurgesApplied()); httpStatus != 0 {
		writeJSON(w, httpStatus, openapi.ErrorResponse{Code: &code, Error: msg})
		return
	}
	writable := func(sc db.Scope) bool { return status.Permissions[sc] == collab.PermWrite }

	var req openapi.MemberErasureRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid request payload"})
		return
	}

	res, err := st.EraseMember(r.Context(), id, store.EraseInput{ConfirmLastName: req.ConfirmLastName, Today: time.Now()},
		writable, replica.PurgeOwn)
	var denied *store.ScopesNotWritableError
	switch {
	case err == nil:
	case errors.Is(err, store.ErrErasureConfirmation):
		code := "ERASURE_NOT_CONFIRMED"
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Code: &code,
			Error: "the confirmation does not match the member's last name (or its id, if the last name is empty); nothing was changed"})
		return
	case errors.Is(err, store.ErrMemberNotLeft):
		conflict("MEMBER_NOT_LEFT", "only a member with an exit date on or before today, or a deleted member, can be erased")
		return
	case errors.Is(err, store.ErrAlreadyErased):
		conflict("MEMBER_ALREADY_ERASED", "the member was already erased")
		return
	case errors.As(err, &denied):
		forbidden("READ_ONLY_AREA", "this device may not change all data of the member; nothing was changed: "+denied.Error())
		return
	default:
		writeStoreError(w, err, "member not found", "failed to erase member")
		return
	}
	st.Audit(r.Context(), "DELETE", "MemberErasure", id, currentUserID(r))
	out := openapi.MemberErasureResult{Rows: res.Rows, Scopes: make([]string, 0, len(res.Scopes))}
	for _, sc := range res.Scopes {
		out.Scopes = append(out.Scopes, string(sc))
	}
	writeJSON(w, http.StatusOK, out)
}

// erasureRefusal says why this device may not erase members at all, or
// returns status 0: the device must be able to write the admin scope (in
// local mode every scope is writable), and in a club purge ops may only be
// written once this app applies received ones (purgesApplied).
func erasureRefusal(status *collab.Status, purgesApplied bool) (httpStatus int, code, msg string) {
	if status.Permissions[db.ScopeAdmin] != collab.PermWrite {
		return http.StatusForbidden, "FORBIDDEN", "only a device with write access to the administration may erase a member"
	}
	if status.Mode != "local" && !purgesApplied {
		return http.StatusConflict, "ERASURE_NOT_AVAILABLE",
			"this app version cannot erase members in a club yet: other devices could not apply the erasure; nothing was changed"
	}
	return 0, "", ""
}
