package handlers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/smtp"
	"regexp"
	"time"

	"encoding/json"
	"net/http"

	"golang.org/x/crypto/bcrypt"

	"github.com/nordbriselabs/open-clubmanager/server/internal/collab"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/logsafe"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

const resetTokenTTL = time.Hour

const forgotPasswordMessage = "If the address is registered, a reset link has been sent."

// ForgotPassword handles POST /auth/forgot-password. It works for the
// config-file admin and for the users of the database. Tokens are stored in
// the database (only their hash), so they survive a restart; a new request
// replaces an older token of the same account.
// It always returns HTTP 200 to prevent email enumeration.
func (a *API) ForgotPassword(w http.ResponseWriter, r *http.Request) {
	var req openapi.ForgotPasswordRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusOK, openapi.MessageResponse{Message: forgotPasswordMessage})
		return
	}
	st := a.store()
	email := string(req.Email)
	if email == "" || st == nil {
		// Always return 200 – do not reveal whether the email exists.
		writeJSON(w, http.StatusOK, openapi.MessageResponse{Message: forgotPasswordMessage})
		return
	}

	var userID, to string
	if a.isAdminEmail(email) {
		userID, to = dbpkg.AdminUserID, a.admin().Email
	} else if u, err := st.GetUserByEmail(r.Context(), email); err == nil {
		userID, to = u.ID, u.Email
	} else {
		if !errors.Is(err, store.ErrNotFound) {
			log.Printf("password reset: look up user: %v", err)
		}
		writeJSON(w, http.StatusOK, openapi.MessageResponse{Message: forgotPasswordMessage})
		return
	}

	token, err := generateToken()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to generate reset token"})
		return
	}
	if err := st.CreatePasswordResetToken(r.Context(), userID, token, time.Now().Add(resetTokenTTL)); err != nil {
		log.Printf("password reset: store token: %v", err)
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to store reset token"})
		return
	}

	if err := a.sendResetEmail(to, token); err != nil {
		// Log but do not expose the error to the caller. SMTP replies often
		// repeat the recipient, so the address and the token are masked.
		log.Printf("password reset: failed to send email: %s", redact(err.Error(), to, token))
	}

	writeJSON(w, http.StatusOK, openapi.MessageResponse{Message: forgotPasswordMessage})
}

// ResetPassword handles POST /auth/reset-password. A token works once and
// within resetTokenTTL. The new password ends all sessions of the account
// that started before the reset, as a password change does. Open device keys
// that the old password protected follow the new one.
func (a *API) ResetPassword(w http.ResponseWriter, r *http.Request) {
	var req openapi.ResetPasswordRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid request payload"})
		return
	}

	if req.Token == "" || req.NewPassword == "" {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "token and newPassword are required"})
		return
	}

	if !checkPasswordPolicy(w, req.NewPassword, "newPassword") {
		return
	}
	st, ok := a.requireStore(w)
	if !ok {
		return
	}

	// Under the lock of password changes, so a change that rolls back the
	// admin password cannot overwrite this reset.
	a.passwordMu.Lock()
	defer a.passwordMu.Unlock()

	// Redeeming deletes the token, so a request that fails afterwards needs
	// a new reset link.
	userID, err := st.ConsumePasswordResetToken(r.Context(), req.Token)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid or expired reset token"})
		return
	}
	if err != nil {
		writeStoreError(w, err, "", "failed to redeem reset token")
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to hash password"})
		return
	}

	if userID != dbpkg.AdminUserID {
		// SetUserPassword moves updated_at, which revokes older sessions.
		u, err := st.GetUser(r.Context(), userID)
		if err == nil {
			err = st.SetUserPassword(r.Context(), u.Email, string(hash))
		}
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid or expired reset token"})
			return
		}
		if err != nil {
			writeStoreError(w, err, "", "failed to save new password")
			return
		}
		log.Printf("password reset: password of user %s updated", userID)
		a.finishPasswordReset(w, r, userID, req.NewPassword)
		return
	}

	old := a.admin()
	if old.Email == "" {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid or expired reset token"})
		return
	}
	admin := old
	admin.PasswordHash = string(hash)
	admin.TokensValidAfter = time.Now().Unix()
	a.setAdmin(admin)
	if err := saveConfig(a); err != nil {
		// Otherwise the new password would be valid until the next start.
		a.setAdmin(old)
		log.Printf("password reset: failed to save config: %v", logsafe.Err(err, a.cfgFilePath))
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to save new password"})
		return
	}
	a.revokeAdminRefreshTokens(context.WithoutCancel(r.Context()))
	log.Printf("password reset: admin password updated")
	a.finishPasswordReset(w, r, userID, req.NewPassword)
}

// What the answer to a password reset says about the device keys of the
// collaboration (deviceKeys in openapi.yaml).
const (
	// resetKeysLocked: they are locked, and only the old password opens them.
	resetKeysLocked = "locked"
	// resetKeysFailed: they are open but could not be taken over, so after
	// the next start only the old password opens them.
	resetKeysFailed = "take_over_failed"
	// resetKeysUnsaved: they may be lost once the app is closed
	// (collab.ErrKeysPassphraseUnknown).
	resetKeysUnsaved = "unsaved"
	// resetKeysUnknown: it is not known whether the old password protects them.
	resetKeysUnknown = "unknown"
)

// finishPasswordReset lets the device keys follow the new password, which is
// stored already, and answers the request. Callers hold passwordMu.
func (a *API) finishPasswordReset(w http.ResponseWriter, r *http.Request, userID, password string) {
	out := openapi.ResetPasswordResponse{Message: "Password reset successful."}
	// The keys have to follow even if the page is closed meanwhile.
	if keys := a.resetDeviceKeys(context.WithoutCancel(r.Context()), userID, password); keys != "" {
		out.DeviceKeys = &keys
	}
	writeJSON(w, http.StatusOK, out)
}

// resetDeviceKeys protects the device keys with the new password of the
// account userID if they are open and its old password protected them. Whoever
// logs in could use the open keys anyway, and this account could open them
// before, so it gains nothing. It returns what the person has to know, or "".
func (a *API) resetDeviceKeys(ctx context.Context, userID, password string) string {
	loss, err := a.collab.KeyLoss(ctx, userID, func(id string) bool { return a.accountEmail(ctx, id) != "" })
	switch {
	case err != nil:
		log.Printf("password reset: check the device keys: %v", logsafe.ErrWithoutFiles(err))
		return resetKeysUnknown
	case loss == nil:
		return ""
	case !loss.AccountKnown:
		return resetKeysUnknown
	case loss.Locked:
		return resetKeysLocked
	}
	takeOver := a.collab.TakeOverKeys
	if a.takeOverKeys != nil {
		takeOver = a.takeOverKeys
	}
	err = takeOver(collab.WithAccount(ctx, userID), password)
	if err == nil || errors.Is(err, club.ErrNoClub) {
		return ""
	}
	log.Printf("password reset: %v", err)
	switch {
	case errors.Is(err, collab.ErrKeysPassphraseUnknown):
		return resetKeysUnsaved
	case errors.Is(err, collab.ErrLocked):
		return resetKeysLocked
	default:
		return resetKeysFailed
	}
}

// generateToken creates a cryptographically secure random hex token.
func generateToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// redact replaces every case-insensitive occurrence of the secrets in msg.
func redact(msg string, secrets ...string) string {
	for _, s := range secrets {
		if s == "" {
			continue
		}
		msg = regexp.MustCompile("(?i)"+regexp.QuoteMeta(s)).ReplaceAllLiteralString(msg, "[redacted]")
	}
	return msg
}

// sendResetEmail sends the password reset link via SMTP.
// If SMTP is not configured no email is sent. The link is never logged: it
// holds a valid token, and anyone reading the log could reset the password.
func (a *API) sendResetEmail(to, token string) error {
	smtpCfg := a.cfg.SMTP
	if smtpCfg.Host == "" {
		log.Printf("password reset: SMTP not configured, no reset email sent")
		return nil
	}

	baseURL := a.cfg.AppBaseURL
	if baseURL == "" {
		baseURL = "http://localhost:1420"
	}
	resetURL := fmt.Sprintf("%s/reset-password?token=%s", baseURL, token)

	from := smtpCfg.From
	if from == "" {
		from = smtpCfg.User
	}

	subject := "Password Reset – Open ClubManager"
	body := fmt.Sprintf("To reset your password, click the link below (valid for 1 hour):\n\n%s\n\nIf you did not request a reset, ignore this email.", resetURL)
	msg := []byte(fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\n\r\n%s", from, to, subject, body))

	addr := fmt.Sprintf("%s:%d", smtpCfg.Host, smtpCfg.Port)
	var auth smtp.Auth
	if smtpCfg.User != "" {
		auth = smtp.PlainAuth("", smtpCfg.User, smtpCfg.Password, smtpCfg.Host)
	}
	return smtp.SendMail(addr, auth, from, []string{to}, msg)
}
