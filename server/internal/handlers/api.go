package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"golang.org/x/crypto/bcrypt"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/collab"
	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/logsafe"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

type API struct {
	openapi.Unimplemented
	cfg         *config.Config
	cfgFilePath string

	// Lock order of the whole API (#304): setupMu, then passwordMu, then the
	// pause of the collaboration service (collab.Pause), then dbMu; adminMu
	// last. Every step may be skipped, never reversed: a database switch
	// takes passwordMu, the pause, the only connection of the database (it
	// gives up after switchPauseTimeout), then dbMu; a restore takes the pause,
	// then dbMu; a sync run holds the service (the lock behind the pause) and
	// takes dbMu through the database getter; a login holds passwordMu and
	// takes the service lock to unlock the device keys.

	// dbMu guards conn, st and openErr. Writers (a database switch, a
	// restore) hold the pause of the collaboration service while they take
	// it, so no sync run uses a connection that is being replaced.
	dbMu sync.RWMutex
	conn *sql.DB
	st   *store.Store
	// openErr is why the configured database could not be opened at start;
	// it only matters while no database is open.
	openErr error
	// openCopies are the releases of dbpkg.KeepOpenDatabase, called once the
	// database is closed (swapInRestored); guarded by dbMu like conn.
	openCopies []func()

	// collab is the collaboration service. Its pause (collab.Pause) comes
	// after passwordMu and before dbMu in the lock order; it is never taken
	// while holding dbMu or adminMu.
	collab *collab.Service
	// rewrapKeys replaces collab.ChangePassphrase in tests; nil in the app.
	rewrapKeys func(ctx context.Context, oldPassphrase, newPassphrase string) (bool, error)
	// unlockKeys replaces collab.Unlock in tests; nil in the app.
	unlockKeys func(ctx context.Context, password string) error
	// takeOverKeys replaces collab.TakeOverKeys after a password reset in
	// tests; nil in the app.
	takeOverKeys func(ctx context.Context, password string) error
	// passwordMu serialises password changes, so the check of the current
	// password, the re-encryption of the device keys and the save happen
	// as one step. The login holds it from the password check until the
	// device keys are unlocked.
	passwordMu sync.Mutex
	// adminMu guards the admin fields of cfg (AdminEmail, AdminPassword,
	// AdminTokensValidAfter); use a.admin() and a.setAdmin(). It also guards
	// the AppPreferences map field, which is replaced, never changed in
	// place (a.appPreferences()), and DatabasePath (a.databasePath()).
	// Writers of these fields also hold passwordMu from the change until
	// saveConfig is done, so passwordMu serialises all config writes.
	// Lock order: setupMu, then passwordMu, then the collaboration pause and
	// dbMu, then adminMu; adminMu is never held while taking another lock.
	adminMu sync.RWMutex

	logins *loginLimiter

	// setupMu serialises the first-run setup so it can only create the admin
	// once.
	setupMu sync.Mutex
}

// New creates the API. conn may be nil when no database is configured yet.
func New(cfg *config.Config, conn *sql.DB) *API {
	cfgPath, _ := config.DefaultConfigFilePath()
	if envPath := os.Getenv("SERVER_CONFIG_FILE"); envPath != "" {
		cfgPath = envPath
	}
	a := &API{cfg: cfg, cfgFilePath: cfgPath, logins: newLoginLimiter()}
	if conn != nil {
		a.conn, a.st = conn, store.New(conn)
	}
	a.collab = newCollab(a)
	return a
}

// store returns the active store, or nil if no database is open.
func (a *API) store() *store.Store {
	a.dbMu.RLock()
	defer a.dbMu.RUnlock()
	return a.st
}

// SetDatabaseOpenError records why the configured database could not be
// opened at start, so that requests can tell the user (DATABASE_TOO_NEW).
func (a *API) SetDatabaseOpenError(err error) {
	a.dbMu.Lock()
	defer a.dbMu.Unlock()
	a.openErr = err
}

// codeDatabaseTooNew tells the client that the database was migrated by a
// newer app version and that the app needs an update.
const codeDatabaseTooNew = "DATABASE_TOO_NEW"

// writeDatabaseTooNew answers with the given status and DATABASE_TOO_NEW.
func writeDatabaseTooNew(w http.ResponseWriter, status int) {
	code := codeDatabaseTooNew
	writeJSON(w, status, openapi.ErrorResponse{Code: &code,
		Error: "the database was written by a newer version of the app; update the app to open it"})
}

// requireStore returns the active store, or writes a 503 error and returns
// false when no database is open. If the database is from a newer app
// version, the error carries the code DATABASE_TOO_NEW. If the setup is done
// and the file at the saved path is missing, without another known cause, it
// carries DATABASE_FILE_MISSING (missing.go).
func (a *API) requireStore(w http.ResponseWriter) (*store.Store, bool) {
	a.dbMu.RLock()
	st, openErr := a.st, a.openErr
	a.dbMu.RUnlock()
	if st == nil {
		if errors.Is(openErr, dbpkg.ErrSchemaTooNew) {
			writeDatabaseTooNew(w, http.StatusServiceUnavailable)
			return nil, false
		}
		if openErr == nil && a.savedDatabaseMissing() {
			writeDatabaseFileMissing(w, http.StatusServiceUnavailable,
				"database file not found at the saved path; is the drive it is on connected?")
			return nil, false
		}
		writeJSON(w, http.StatusServiceUnavailable, openapi.ErrorResponse{Error: "database not configured yet"})
		return nil, false
	}
	return st, true
}

// writeStoreError maps store errors to HTTP responses.
func writeStoreError(w http.ResponseWriter, err error, notFound, failure string) {
	var invalid *store.ValidationError
	var replaced *store.IBANReplacementError
	switch {
	case errors.As(err, &invalid):
		writeValidationError(w, invalid.Fields)
	case errors.As(err, &replaced):
		// The store refuses before that when the login or the device has no right
		// to bank details, so only somebody with it gets the names.
		code := "IBAN_REPLACEMENT_UNCONFIRMED"
		members := make([]openapi.MemberSummary, len(replaced.Members))
		for i, m := range replaced.Members {
			members[i] = toAPIMemberSummary(store.MemberSummary(m))
		}
		writeJSON(w, http.StatusConflict, openapi.ErrorResponse{Code: &code, ReplacedIbanMembers: &members,
			Error: "other members of the household have a different IBAN that would be replaced; nothing was saved"})
	case errors.Is(err, store.ErrNotFound):
		writeJSON(w, http.StatusNotFound, openapi.ErrorResponse{Error: notFound})
	case errors.Is(err, store.ErrMemberChanged):
		code := "MEMBER_CHANGED"
		writeJSON(w, http.StatusConflict, openapi.ErrorResponse{Code: &code, Error: "the member was changed in the meantime; nothing was saved"})
	case errors.Is(err, store.ErrConflict):
		code := "DUPLICATE_VALUE"
		writeJSON(w, http.StatusConflict, openapi.ErrorResponse{Code: &code, Error: "a record with the same unique value already exists"})
	case errors.Is(err, store.ErrInvalidReference):
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "referenced record does not exist"})
	case errors.Is(err, store.ErrReadOnlyScope):
		code := "READ_ONLY_AREA"
		writeJSON(w, http.StatusForbidden, openapi.ErrorResponse{Code: &code, Error: "your role may not change this data"})
	default:
		log.Printf("%s: %v", failure, err)
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: failure})
	}
}

// writeValidationError answers 400 VALIDATION_FAILED with the problem of
// each field, so clients can show them next to the fields.
func writeValidationError(w http.ResponseWriter, problems []store.FieldError) {
	code := "VALIDATION_FAILED"
	fields := make([]openapi.FieldError, len(problems))
	for i, p := range problems {
		fields[i] = openapi.FieldError{Field: p.Field, Code: p.Code}
		if p.Limit > 0 {
			limit := p.Limit
			fields[i].Limit = &limit
		}
	}
	writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Code: &code, Error: (&store.ValidationError{Fields: problems}).Error(), Fields: &fields})
}

// currentUserID extracts the authenticated user's e-mail from the JWT and uses
// it as the audit-log user identifier.
func currentUserID(r *http.Request) string {
	claims, ok := auth.ClaimsFromContext(r.Context())
	if !ok {
		return "unknown"
	}
	return claims.Email
}

func (a *API) GetSystemHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, openapi.HealthResponse{
		Status:  "ok",
		Service: "open-clubmanager-api-v2",
	})
}

func (a *API) GetSystemMeta(w http.ResponseWriter, _ *http.Request) {
	now := time.Now().UTC()
	writeJSON(w, http.StatusOK, openapi.MetaResponse{
		ApiVersion:            "v2",
		UsesLegacyJwtFallback: false,
		Now:                   now,
	})
}

func (a *API) GetSetupStatus(w http.ResponseWriter, _ *http.Request) {
	databaseConfigured := false
	if path := a.databasePath(); path != "" {
		there, err := DatabaseExists(path)
		databaseConfigured = err == nil && there
	}

	// Setup is done once the admin exists. A missing database is then fixed by
	// the admin in the settings, not by running the setup again.
	setupRequired := a.setupPending()

	writeJSON(w, http.StatusOK, openapi.SetupStatus{
		SetupRequired:      setupRequired,
		UserCount:          0,
		DatabaseConfigured: databaseConfigured,
		DatabaseMode:       openapi.SqliteLocal,
	})
}

// ConfigureSetupDatabase opens (creating and migrating) the SQLite database at
// the given path and persists the path on success.
// Once setup is complete only an admin may call it.
func (a *API) ConfigureSetupDatabase(w http.ResponseWriter, r *http.Request) {
	if !a.setupPending() && !requireAdmin(w, r) {
		return
	}
	var req openapi.ConfigureDatabaseRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid request payload"})
		return
	}
	if !req.Mode.Valid() {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "unsupported database mode"})
		return
	}

	path := defaultDatabasePath
	if req.DatabaseUrl != nil && *req.DatabaseUrl != "" {
		path = *req.DatabaseUrl
	}
	if !a.switchDatabase(w, r, path, req.ConfirmMissing != nil && *req.ConfirmMissing) {
		return
	}

	writeJSON(w, http.StatusOK, openapi.ConfigureDatabaseResponse{
		Mode:        openapi.SqliteLocal,
		DatabaseUrl: path,
	})
}

// codeDatabaseSwitchSyncBusy tells the client that a sync run did not end in
// time, so the database was not switched.
const codeDatabaseSwitchSyncBusy = "DATABASE_SWITCH_SYNC_BUSY"

// codeDatabaseSwitchSyncUnsafe tells the client that the sync state of the
// chosen database cannot be safely matched with the one in use, so the database
// was not switched and the chosen one was not blocked.
const codeDatabaseSwitchSyncUnsafe = "DATABASE_SWITCH_SYNC_UNSAFE"

// defaultDatabasePath is used when setup does not name a database file.
const defaultDatabasePath = "./clubmanager.db"

// switchDatabase opens the database at path, makes it active and persists the
// path (openDatabase). It writes an error response and returns false on
// failure; the database in use so far then stays active and saved.
//
// It holds passwordMu from the open until the config is saved, like every
// other config write, so a concurrent save (an app preference, a password
// change) can neither copy the old path and write it after the switch nor be
// overwritten by it. The open is inside the lock too, so two switches cannot
// leave one database active and the other one saved. Callers must not hold
// passwordMu or adminMu; setupMu is fine (lock order: setupMu, passwordMu,
// adminMu).
//
// Under passwordMu it also pauses the collaboration service before it
// touches a.dbMu, the order sync runs and RestoreDatabase use: no sync run
// may write to the old or the new connection across the switch, and a
// restore cannot interleave with it. If a sync, or then a request using the
// database, stays busy longer than switchPauseTimeout, it answers 503
// DATABASE_SWITCH_SYNC_BUSY and changes nothing. If the sync states of the two
// databases do not fit together (club.ErrSwitchUnsafe), it answers 409
// DATABASE_SWITCH_SYNC_UNSAFE and changes nothing either. The pause ends when
// the switch is done, whether it succeeded or not.
//
// After the setup, a database is created at the saved path, whose file is
// missing, only with confirmMissing; without it the answer is 409
// DATABASE_FILE_MISSING and nothing was created (missing.go). If a journal file
// lies at any chosen path without a database, the answer is 409
// DATABASE_EMPTY_WITH_JOURNAL, confirmed or not (journalWithoutDatabase).
func (a *API) switchDatabase(w http.ResponseWriter, r *http.Request, path string, confirmMissing bool) bool {
	a.passwordMu.Lock()
	defer a.passwordMu.Unlock()
	pauseCtx, cancel := context.WithTimeout(r.Context(), switchPauseTimeout)
	resume, err := a.collab.Pause(pauseCtx)
	cancel()
	if err != nil {
		log.Printf("switch database: collaboration still busy after %s, nothing was changed: %v", switchPauseTimeout, err)
		writeSwitchBusy(w)
		return false
	}
	defer resume()
	err = a.openDatabase(r.Context(), path, confirmMissing)
	if err == nil {
		return true
	}
	if errors.Is(err, errDatabaseFileMissing) {
		refuseMissing(w, "switch database")
		return false
	}
	// The answer below names the path, the log only the file: the directory
	// usually holds the user's name.
	log.Printf("switch database to %s: %v", logsafe.Path(dbpkg.CleanPath(path)), LogErr(err, path, a.databasePath()))
	switch {
	case isJournalWithoutDatabase(err) && !errors.Is(err, ErrPreviousDatabaseAside):
		writeJournalWithoutDatabase(w, err)
	case errors.Is(err, dbpkg.ErrSchemaTooNew):
		writeDatabaseTooNew(w, http.StatusConflict)
	case errors.Is(err, errSwitchBusy):
		writeSwitchBusy(w)
	case errors.Is(err, club.ErrSwitchUnsafe):
		code := codeDatabaseSwitchSyncUnsafe
		writeJSON(w, http.StatusConflict, openapi.ErrorResponse{Code: &code,
			Error: "the sync state of the chosen database cannot be safely matched with the current one; the database was not switched and the chosen one was not blocked"})
	case errors.Is(err, errSwitchNotSaved):
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to save configuration"})
	default:
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to open database: " + err.Error()})
	}
	return false
}

func writeSwitchBusy(w http.ResponseWriter) {
	code := codeDatabaseSwitchSyncBusy
	writeJSON(w, http.StatusServiceUnavailable, openapi.ErrorResponse{Code: &code,
		Error: "synchronisation or a request is still running, the database was not switched; try again later"})
}

// InitializeSetup hashes the admin password and saves the admin credentials to
// the config file, completing the first-run setup. It refuses once an admin
// exists, so the setup cannot be used to replace the admin credentials.
func (a *API) InitializeSetup(w http.ResponseWriter, r *http.Request) {
	a.setupMu.Lock()
	defer a.setupMu.Unlock()
	// Also under the lock of password changes, which may roll back the admin
	// password; lock order: setupMu, then passwordMu.
	a.passwordMu.Lock()
	defer a.passwordMu.Unlock()
	if a.admin().PasswordHash != "" {
		writeJSON(w, http.StatusConflict, openapi.ErrorResponse{Error: "setup has already been completed"})
		return
	}

	var req openapi.SetupInitializeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid request payload"})
		return
	}

	if string(req.Email) == "" || req.Password == "" {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "email and password are required"})
		return
	}
	if !checkPasswordPolicy(w, req.Password, "password") {
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to hash password"})
		return
	}

	// Revoke every admin token issued before the setup: a setup redone after
	// clearing the password by hand must not revive tokens of a former admin
	// or ones an earlier cutoff had revoked.
	a.setAdmin(adminCredentials{Email: string(req.Email), PasswordHash: string(hash),
		TokensValidAfter: time.Now().Unix()})

	if err := saveConfig(a); err != nil {
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to save configuration"})
		return
	}

	writeJSON(w, http.StatusCreated, openapi.SuccessResponse{Success: true})
}

func (a *API) Login(w http.ResponseWriter, r *http.Request) {
	if admin := a.admin(); admin.Email == "" || admin.PasswordHash == "" {
		writeJSON(w, http.StatusUnauthorized, openapi.ErrorResponse{Error: "admin credentials not configured"})
		return
	}

	var req openapi.LoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid request payload"})
		return
	}

	email := string(req.Email)
	if wait := a.logins.retryAfter(email, r); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Round(time.Second).Seconds())))
		writeJSON(w, http.StatusTooManyRequests, openapi.ErrorResponse{Error: "too many failed login attempts, try again later"})
		return
	}
	role, ok := a.checkLoginAndUnlock(r, email, req.Password)
	if !ok {
		a.logins.failure(email, r)
		writeJSON(w, http.StatusUnauthorized, openapi.ErrorResponse{Error: "invalid credentials"})
		return
	}
	a.logins.success(email)

	token, err := auth.NewToken(email, role, a.cfg.JWTSecret)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, openapi.ErrorResponse{Error: "failed to create access token"})
		return
	}

	resp := openapi.AccessTokenResponse{AccessToken: token}
	if refresh, err := a.issueRefreshToken(r.Context(), email, role); err != nil {
		// The login still works, it just ends with the access token.
		log.Printf("auth: issue refresh token: %v", err)
	} else if refresh != "" {
		deliverRefreshToken(w, r, &resp, refresh, req.RefreshTokenInBody != nil && *req.RefreshTokenInBody)
	}
	writeJSON(w, http.StatusOK, resp)
}

// checkLoginAndUnlock verifies the credentials and, when they are right,
// unlocks the device keys of collaboration mode, which are protected with the
// login password. It holds a.passwordMu throughout, so a concurrent password
// change cannot re-encrypt the keys between the check and the unlock. A
// failed unlock only leaves the keys locked.
func (a *API) checkLoginAndUnlock(r *http.Request, email, password string) (openapi.AppRole, bool) {
	a.passwordMu.Lock()
	defer a.passwordMu.Unlock()
	role, ok := a.checkLogin(r, email, password)
	if !ok || a.store() == nil {
		return role, ok
	}
	unlock := a.collab.Unlock
	if a.unlockKeys != nil {
		unlock = a.unlockKeys
	}
	if err := unlock(a.withAccount(r.Context(), email), password); err != nil {
		// Without the key file: its path holds the user's name and the device id.
		log.Printf("collaboration: unlock device keys: %v", logsafe.ErrWithoutFiles(err))
	}
	return role, ok
}

// checkLogin verifies the credentials and returns the account's role.
func (a *API) checkLogin(r *http.Request, email, password string) (openapi.AppRole, bool) {
	// Try the config-based admin first (backwards compatibility).
	if admin := a.admin(); email == admin.Email {
		return openapi.ADMIN, bcrypt.CompareHashAndPassword([]byte(admin.PasswordHash), []byte(password)) == nil
	}
	st := a.store()
	if st == nil {
		return "", false
	}
	// Fall back to database users.
	user, err := st.GetUserByEmail(r.Context(), email)
	if err != nil || bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)) != nil {
		return "", false
	}
	return openapi.AppRole(user.AppRole), true
}

func (a *API) GetProfile(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.ClaimsFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, openapi.ErrorResponse{Error: "unauthorized"})
		return
	}
	writeJSON(w, http.StatusOK, openapi.UserProfile{
		Email:   openapi_types.Email(claims.Email),
		AppRole: &claims.AppRole,
	})
}

func (a *API) GetDbPath(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"dbPath": a.databasePath()})
}

func (a *API) GetDatabaseSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, openapi.ConfigureDatabaseResponse{
		Mode:        openapi.SqliteLocal,
		DatabaseUrl: a.databasePath(),
	})
}

// UpdateDatabaseSettings switches to the SQLite database at the given path.
// Only admins may call it.
func (a *API) UpdateDatabaseSettings(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}
	var req openapi.DatabaseSettingsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid request payload"})
		return
	}
	if !req.Mode.Valid() || req.DatabaseUrl == "" {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "a database path is required"})
		return
	}
	if !a.switchDatabase(w, r, req.DatabaseUrl, req.ConfirmMissing != nil && *req.ConfirmMissing) {
		return
	}
	writeJSON(w, http.StatusOK, openapi.ConfigureDatabaseResponse{
		Mode:        openapi.SqliteLocal,
		DatabaseUrl: req.DatabaseUrl,
	})
}

// SetDbPath updates the SQLite database path. Only admins may call it.
func (a *API) SetDbPath(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}
	var req openapi.SetDbPathRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.DbPath == "" {
		writeJSON(w, http.StatusBadRequest, openapi.ErrorResponse{Error: "invalid request payload"})
		return
	}
	if !a.switchDatabase(w, r, req.DbPath, req.ConfirmMissing != nil && *req.ConfirmMissing) {
		return
	}
	dbPath := req.DbPath
	writeJSON(w, http.StatusOK, openapi.SetDbPathResponse{DbPath: &dbPath, Status: "ok"})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	// Encode into a buffer first so an encoding error becomes a 500 instead
	// of a 200 with an empty body.
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(payload); err != nil {
		log.Printf("writeJSON: encode response: %v", err)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"internal server error"}` + "\n"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// databasePath returns the configured path of the database file.
func (a *API) databasePath() string {
	a.adminMu.RLock()
	defer a.adminMu.RUnlock()
	return a.cfg.DatabasePath
}

// saveConfig is a convenience helper used by handlers that modify the config.
// It copies the config under adminMu, so a save does not race with a
// password change. Callers hold passwordMu from their change until it
// returns, so no other save can write an older copy after theirs.
func saveConfig(a *API) error {
	a.adminMu.RLock()
	cfg := *a.cfg
	a.adminMu.RUnlock()
	return config.Save(cfg, a.cfgFilePath)
}
