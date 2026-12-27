package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/logsafe"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// preferenceUserID is the user all preferences are stored under. The desktop
// deployment currently shares one set of preferences between all logins, so
// they are kept under the config-file admin's id.
const preferenceUserID = dbpkg.AdminUserID

// ── User Preferences ─────────────────────────────────────────────────────────

// ListPreferences returns all preferences stored for the current (admin) user.
func (a *API) ListPreferences(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok {
		return
	}
	prefs, err := st.ListPreferences(r.Context(), preferenceUserID)
	if err != nil {
		writeStoreError(w, err, "", "failed to list preferences")
		return
	}
	result := make([]openapi.UserPreferenceRecord, len(prefs))
	for i, p := range prefs {
		result[i] = openapi.UserPreferenceRecord{Id: p.ID, UserId: p.UserID, Key: p.Key, Value: p.Value, UpdatedAt: p.UpdatedAt}
	}
	writeJSON(w, http.StatusOK, result)
}

// UpsertPreference creates or updates a preference for the current user.
func (a *API) UpsertPreference(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok {
		return
	}
	var req openapi.UpsertUserPreferenceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid request payload"})
		return
	}

	valueStr, err := marshalPreferenceValue(req.Value)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "value must be JSON-serializable"})
		return
	}

	if err := st.SetPreference(r.Context(), preferenceUserID, req.Key, valueStr); err != nil {
		writeStoreError(w, err, "", "failed to upsert preference")
		return
	}
	writeJSON(w, http.StatusOK, openapi.SuccessResponse{Success: true})
}

// GetPreferenceByKey returns a single user preference by key.
func (a *API) GetPreferenceByKey(w http.ResponseWriter, r *http.Request, identifier string) {
	st, ok := a.requireStore(w)
	if !ok {
		return
	}
	p, err := st.GetPreference(r.Context(), preferenceUserID, identifier)
	if errors.Is(err, store.ErrNotFound) {
		// Nothing saved yet is the normal case; a 404 would show up as an
		// error in the browser console on every page load.
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		writeStoreError(w, err, "preference not found", "failed to load preference")
		return
	}

	var parsed interface{}
	if err := json.Unmarshal([]byte(p.Value), &parsed); err != nil {
		parsed = p.Value // fall back to raw string
	}

	writeJSON(w, http.StatusOK, openapi.UserPreferenceValueResponse{
		Key:       identifier,
		Value:     parsed,
		UpdatedAt: p.UpdatedAt,
	})
}

// UpdatePreferenceById updates a user preference by key (identifier).
func (a *API) UpdatePreferenceById(w http.ResponseWriter, r *http.Request, identifier string) {
	st, ok := a.requireStore(w)
	if !ok {
		return
	}
	var req openapi.UpdateUserPreferenceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid request payload"})
		return
	}

	if err := st.SetPreference(r.Context(), preferenceUserID, identifier, req.Value); err != nil {
		writeStoreError(w, err, "", "failed to update preference")
		return
	}
	writeJSON(w, http.StatusOK, openapi.SuccessResponse{Success: true})
}

// ── App Preferences ───────────────────────────────────────────────────────────
// App preferences are stored in the server config to avoid a DB dependency
// during early setup and for application-wide settings. They stay on this
// device: the config file is never part of the sync.

// PrintClubNameKey is the app preference with the club name that report PDFs
// print at the top of each page. Empty means no header.
const PrintClubNameKey = "printClubName"

// maxPrintClubNameLen limits the club name for printouts (in characters).
const maxPrintClubNameLen = 120

// appPreferences returns the app preferences. The map is never changed in
// place (UpdateAppPreferenceByKey replaces it), so callers may read it after
// the lock is released, but must not change it.
func (a *API) appPreferences() map[string]interface{} {
	a.adminMu.RLock()
	defer a.adminMu.RUnlock()
	return a.cfg.AppPreferences
}

// printClubName returns the club name for report PDFs, or "" if none is set.
// A value that is not text (e.g. from a hand-edited config file) counts as
// not set, so it cannot break the reports.
func (a *API) printClubName() string {
	name, _ := a.appPreferences()[PrintClubNameKey].(string)
	return strings.TrimSpace(name)
}

// appPreferenceCheck validates and normalises the value of one app
// preference. It returns the value to store, or an error message for the
// client.
type appPreferenceCheck func(value interface{}) (interface{}, string)

// appPreferenceKeys lists the app preferences that may be written, each with
// the check of its value. Keys come with the feature that uses them; nothing
// else reaches the config file. Keys already in a config file stay readable.
var appPreferenceKeys = map[string]appPreferenceCheck{
	PrintClubNameKey: checkPrintClubName,
}

// checkPrintClubName checks the club name for printouts: a single line of
// text with at most maxPrintClubNameLen characters, stored trimmed.
func checkPrintClubName(value interface{}) (interface{}, string) {
	name, ok := value.(string)
	if !ok {
		return nil, "the club name must be text"
	}
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > maxPrintClubNameLen {
		return nil, fmt.Sprintf("the club name may have at most %d characters", maxPrintClubNameLen)
	}
	if strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return nil, "the club name must be a single line"
	}
	return name, ""
}

// GetAppPreferences returns all app-level preferences.
func (a *API) GetAppPreferences(w http.ResponseWriter, _ *http.Request) {
	prefs := a.appPreferences()
	if prefs == nil {
		prefs = map[string]interface{}{}
	}
	writeJSON(w, http.StatusOK, prefs)
}

// GetAppPreferenceByKey returns a single app preference.
func (a *API) GetAppPreferenceByKey(w http.ResponseWriter, _ *http.Request, key string) {
	value, ok := a.appPreferences()[key]
	if !ok {
		writeJSON(w, http.StatusNotFound, openapi.ErrorResponse{Error: "preference not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{key: value})
}

// UpdateAppPreferenceByKey sets a single app preference and persists the
// config. Only ADMIN may write, since the settings apply to everyone who
// prints on this device, and only the keys in appPreferenceKeys are
// accepted. If the config cannot be saved, the old value stays in effect.
func (a *API) UpdateAppPreferenceByKey(w http.ResponseWriter, r *http.Request, key string) {
	claims, ok := auth.ClaimsFromContext(r.Context())
	if !ok || claims.AppRole != openapi.ADMIN {
		code := "FORBIDDEN"
		writeJSON(w, http.StatusForbidden, openapi.ErrorResponse{Code: &code, Error: "only administrators may change app settings"})
		return
	}
	check, known := appPreferenceKeys[key]
	if !known {
		code := "UNKNOWN_PREFERENCE"
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Code: &code, Error: "unknown app setting"})
		return
	}
	invalid := func(msg string) {
		code := "INVALID_PREFERENCE_VALUE"
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Code: &code, Error: msg})
	}
	var req openapi.UpdateAppPreferenceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		invalid("invalid request payload")
		return
	}
	value, msg := check(req.Value)
	if msg != "" {
		invalid(msg)
		return
	}

	// passwordMu serialises all config writes, so this save cannot
	// overwrite a password change with the old hash or the other way round.
	a.passwordMu.Lock()
	defer a.passwordMu.Unlock()
	a.adminMu.Lock()
	old := a.cfg.AppPreferences
	next := maps.Clone(old)
	if next == nil {
		next = map[string]interface{}{}
	}
	next[key] = value
	a.cfg.AppPreferences = next
	a.adminMu.Unlock()

	// Persist so that the preference survives a server restart.
	if err := saveConfig(a); err != nil {
		a.adminMu.Lock()
		a.cfg.AppPreferences = old
		a.adminMu.Unlock()
		log.Printf("save app preference %q: %v", key, logsafe.Err(err, a.cfgFilePath))
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to save the setting"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{key: value})
}

// ── helpers ───────────────────────────────────────────────────────────────────

func marshalPreferenceValue(v interface{}) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
