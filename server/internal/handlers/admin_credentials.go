package handlers

// adminCredentials is a snapshot of the config-file administrator's fields.
type adminCredentials struct {
	Email        string
	PasswordHash string
	// TokensValidAfter (Unix seconds) revokes access tokens issued earlier.
	TokensValidAfter int64
}

// admin returns a snapshot of the administrator's credentials. Requests read
// them only through this, because password changes, resets and the setup
// write them while other requests are validated.
func (a *API) admin() adminCredentials {
	a.adminMu.RLock()
	defer a.adminMu.RUnlock()
	return adminCredentials{
		Email:            a.cfg.AdminEmail,
		PasswordHash:     a.cfg.AdminPassword,
		TokensValidAfter: a.cfg.AdminTokensValidAfter,
	}
}

// setAdmin replaces the administrator's credentials in memory. Callers hold
// a.passwordMu, so the check before and the save after belong to one change.
func (a *API) setAdmin(c adminCredentials) {
	a.adminMu.Lock()
	defer a.adminMu.Unlock()
	a.cfg.AdminEmail = c.Email
	a.cfg.AdminPassword = c.PasswordHash
	a.cfg.AdminTokensValidAfter = c.TokensValidAfter
}
