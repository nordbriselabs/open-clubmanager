package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"golang.org/x/crypto/bcrypt"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/collab"
	"github.com/nordbriselabs/open-clubmanager/server/internal/logsafe"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// requireAdmin returns true when the request's JWT claims show the ADMIN role.
// It writes a 403 Forbidden response and returns false otherwise.
func requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	claims, ok := auth.ClaimsFromContext(r.Context())
	if !ok || claims.AppRole != openapi.ADMIN {
		writeJSON(w, http.StatusForbidden, openapi.ErrorResponse{Error: "admin role required"})
		return false
	}
	return true
}

// ListAppUsers returns all app users. Only admins may call this endpoint.
func (a *API) ListAppUsers(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}
	st, ok := a.requireStore(w)
	if !ok {
		return
	}
	users, err := st.ListUsers(r.Context())
	if err != nil {
		writeStoreError(w, err, "", "failed to query users")
		return
	}
	out := make([]openapi.AppUser, len(users))
	for i, u := range users {
		out[i] = toAPIUser(u)
	}
	writeJSON(w, http.StatusOK, out)
}

// CreateAppUser creates a new app user. Only admins may call this endpoint.
func (a *API) CreateAppUser(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}
	st, ok := a.requireStore(w)
	if !ok {
		return
	}

	var req openapi.CreateAppUserRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid request payload"})
		return
	}

	if string(req.Email) == "" || req.Password == "" {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "email and password are required"})
		return
	}

	if !req.AppRole.Valid() {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid appRole"})
		return
	}
	if !checkPasswordPolicy(w, req.Password, "password") {
		return
	}
	if !a.emailAvailable(w, r, st, string(req.Email), "") {
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to hash password"})
		return
	}

	u, err := st.CreateUser(r.Context(), string(req.Email), string(hash), string(req.AppRole))
	if errors.Is(err, store.ErrConflict) {
		writeEmailInUse(w)
		return
	}
	if err != nil {
		writeStoreError(w, err, "", "failed to create user")
		return
	}
	writeJSON(w, http.StatusCreated, toAPIUser(u))
}

// UpdateAppUser updates an app user's email or role. Only admins may call this endpoint.
func (a *API) UpdateAppUser(w http.ResponseWriter, r *http.Request, id string) {
	if !requireAdmin(w, r) {
		return
	}
	st, ok := a.requireStore(w)
	if !ok {
		return
	}

	var req openapi.UpdateAppUserRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid request payload"})
		return
	}

	if req.AppRole != nil && !req.AppRole.Valid() {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid appRole"})
		return
	}

	var email, role *string
	if req.Email != nil {
		e := string(*req.Email)
		if e == "" {
			writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "email must not be empty"})
			return
		}
		if !a.emailAvailable(w, r, st, e, id) {
			return
		}
		email = &e
	}
	if req.AppRole != nil {
		ar := string(*req.AppRole)
		role = &ar
	}

	u, err := st.UpdateUser(r.Context(), id, email, role)
	if errors.Is(err, store.ErrConflict) {
		writeEmailInUse(w)
		return
	}
	if err != nil {
		writeStoreError(w, err, "user not found", "failed to update user")
		return
	}
	writeJSON(w, http.StatusOK, toAPIUser(u))
}

// codeAccountOpensKeys refuses to delete an account whose password may be the
// only one that opens the device keys of the collaboration (collab.KeyLoss).
const codeAccountOpensKeys = "ACCOUNT_OPENS_DEVICE_KEYS"

// DeleteAppUser deletes an app user. Only admins may call this endpoint. If
// the device keys could stay locked for good, it asks first.
func (a *API) DeleteAppUser(w http.ResponseWriter, r *http.Request, id string, params openapi.DeleteAppUserParams) {
	if !requireAdmin(w, r) {
		return
	}
	st, ok := a.requireStore(w)
	if !ok {
		return
	}
	// Whose password protects the keys changes only under this lock: by a
	// login, a password change, taking over the keys or entering a club.
	a.passwordMu.Lock()
	defer a.passwordMu.Unlock()
	if _, err := st.GetUser(r.Context(), id); err != nil {
		writeStoreError(w, err, "user not found", "failed to delete user")
		return
	}
	if params.AcceptLockedKeys == nil || !*params.AcceptLockedKeys {
		loss, err := a.collab.KeyLoss(r.Context(), id, func(other string) bool { return a.accountEmail(r.Context(), other) != "" })
		if err != nil {
			collabError(w, err)
			return
		}
		if loss != nil {
			code := codeAccountOpensKeys
			writeJSON(w, http.StatusConflict, openapi.ErrorResponse{Code: &code,
				Error: "the password of this account may be the only one that opens the device keys of the collaboration; nothing was deleted",
				DeviceKeys: &openapi.AccountDeviceKeys{AccountKnown: loss.AccountKnown, Locked: loss.Locked, Mode: loss.Mode,
					UnsentChanges: loss.Unsent}})
			return
		}
	}
	if err := st.DeleteUser(r.Context(), id); err != nil {
		writeStoreError(w, err, "user not found", "failed to delete user")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ChangePassword lets the currently authenticated user change their own
// password. Everyone, administrators included, must supply the current
// password: a session alone (an unattended, unlocked app) must not be enough
// to take over the account. Wrong current passwords count towards the login
// lockout of the account and the source address.
func (a *API) ChangePassword(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.ClaimsFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, openapi.ErrorResponse{Error: "unauthorized"})
		return
	}
	email := claims.Email
	if wait := a.logins.retryAfter(email, r); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Round(time.Second).Seconds())))
		writeJSON(w, http.StatusTooManyRequests, openapi.ErrorResponse{Error: "too many failed attempts, try again later"})
		return
	}
	st, ok := a.requireStore(w)
	if !ok {
		return
	}

	var req openapi.ChangePasswordRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid request payload"})
		return
	}
	if req.NewPassword == "" {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "newPassword is required"})
		return
	}
	if req.CurrentPassword == "" {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "currentPassword is required"})
		return
	}
	current := req.CurrentPassword
	if !checkPasswordPolicy(w, req.NewPassword, "newPassword") {
		return
	}
	// One change at a time: a second change that checked the same current
	// password before the first one stored the new one would otherwise set
	// its password while the device keys stay on the first one's.
	a.passwordMu.Lock()
	defer a.passwordMu.Unlock()
	if !a.checkPassword(r, current) {
		a.logins.failure(email, r)
		code := "WRONG_PASSWORD"
		writeJSON(w, http.StatusForbidden, openapi.ErrorResponse{Code: &code, Error: "current password is incorrect"})
		return
	}
	a.logins.success(email)

	hash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to hash password"})
		return
	}

	// Key files of earlier entries of this computer in the club are prepared
	// here and replaced only once the new password is stored. A client that is
	// gone must not leave them behind.
	earlier := a.collab.PrepareEarlierKeys(context.WithoutCancel(r.Context()), current, req.NewPassword)

	// The device keys of collaboration mode are protected with the login
	// password of the user who set it up. Re-encrypt them first; if the new
	// password cannot be stored afterwards, they go back to the old one.
	rewrap := a.collab.ChangePassphrase
	if a.rewrapKeys != nil {
		rewrap = a.rewrapKeys
	}
	rewrapped, err := rewrap(a.withAccount(r.Context(), email), current, req.NewPassword)
	if errors.Is(err, collab.ErrKeysPassphraseUnknown) {
		log.Printf("change password: re-encrypt collaboration keys: %v; the login keeps the old password, "+
			"but the collaboration keys may now be protected with the new password", logsafe.ErrWithoutFiles(err))
		code := "KEYS_PASSWORD_MISMATCH"
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Code: &code,
			Error: "password not changed, but the collaboration keys may now be protected with the new password"})
		return
	}
	if err != nil {
		log.Printf("change password: re-encrypt collaboration keys: %v", logsafe.ErrWithoutFiles(err))
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to re-encrypt the collaboration keys"})
		return
	}
	// undoRewrap puts the device keys back on the old password after the new
	// one could not be stored. If that fails too, it answers with
	// KEYS_PASSWORD_MISMATCH and returns false: the login stays on the old
	// password, but the keys now need the new one to unlock.
	undoRewrap := func() bool {
		if !rewrapped {
			return true
		}
		if _, err := rewrap(context.WithoutCancel(r.Context()), req.NewPassword, current); err != nil {
			log.Printf("change password: restore collaboration keys: %v; the login keeps the old password, "+
				"but the collaboration keys are now protected with the new password", logsafe.ErrWithoutFiles(err))
			code := "KEYS_PASSWORD_MISMATCH"
			writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Code: &code,
				Error: "password not changed, but the collaboration keys are now protected with the new password"})
			return false
		}
		return true
	}

	if old := a.admin(); email == old.Email {
		changed := old
		changed.PasswordHash = string(hash)
		changed.TokensValidAfter = time.Now().Unix()
		a.setAdmin(changed)
		if err := saveConfig(a); err != nil {
			a.setAdmin(old)
			if undoRewrap() {
				writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to save new password"})
			}
			return
		}
		a.revokeAdminRefreshTokens(r.Context())
		writePasswordChanged(w, earlier)
		return
	}

	// SetUserPassword moves updated_at, which revokes older sessions.
	if err := st.SetUserPassword(r.Context(), email, string(hash)); err != nil {
		if undoRewrap() {
			writeStoreError(w, err, "user not found", "failed to update password")
		}
		return
	}
	writePasswordChanged(w, earlier)
}

// writePasswordChanged moves the key files of earlier entries of this computer
// in the club to the new password, which is stored by now, and answers. If one
// cannot be moved, the password is changed all the same, and the answer says
// that the old one may still open it. The caller holds passwordMu.
func writePasswordChanged(w http.ResponseWriter, earlier *collab.EarlierKeys) {
	out := openapi.ChangePasswordResponse{Success: true}
	if earlier.Replace() > 0 {
		failed := true
		out.EarlierKeysFailed = &failed
	}
	writeJSON(w, http.StatusOK, out)
}

// emailAvailable writes a 409 response and returns false when email already
// belongs to the administrator or to a user other than exceptID, ignoring
// case. A user with the administrator's address could never log in, since the
// login checks the administrator first.
func (a *API) emailAvailable(w http.ResponseWriter, r *http.Request, st *store.Store, email, exceptID string) bool {
	if a.isAdminEmail(email) {
		writeEmailInUse(w)
		return false
	}
	taken, err := st.UserEmailTaken(r.Context(), email, exceptID)
	if err != nil {
		writeStoreError(w, err, "", "failed to check email")
		return false
	}
	if taken {
		writeEmailInUse(w)
		return false
	}
	return true
}

func toAPIUser(u store.User) openapi.AppUser {
	return openapi.AppUser{
		Id: u.ID, Email: openapi_types.Email(u.Email), AppRole: openapi.AppRole(u.AppRole), CreatedAt: u.CreatedAt,
	}
}
