package catalogue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/javdb"
)

// JavDBConfig returns the optional account used for authenticated category browsing.
func (service *Service) JavDBConfig(context.Context) (javdb.Config, error) {
	service.accountMu.RLock()
	defer service.accountMu.RUnlock()
	return service.javdbConfig, nil
}

// JavDBStatus reports whether a usable token is available. It never performs a
// silent login because the current App API requires a captcha; the settings
// dialog must complete the captcha login flow first.
func (service *Service) JavDBStatus(context.Context) (javdb.Status, error) {
	service.accountMu.RLock()
	account := service.javdbAccount
	cfg := service.javdbConfig
	service.accountMu.RUnlock()
	status := javdb.Status{Configured: cfg.Configured()}
	if account == nil || !cfg.Configured() {
		return status, nil
	}
	status.Authenticated = account.TokenValid()
	return status, nil
}

// javdbSession persists the JavDB bearer token so a restart does not force a
// fresh captcha login. It is a token cache, not a credential: expired or
// rejected tokens are discarded and the user signs in again.
type javdbSession struct {
	Username  string    `json:"username"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// restoreJavDBSession loads the persisted token for the configured account,
// dropping it when it has expired or belongs to a different account.
func (service *Service) restoreJavDBSession(ctx context.Context, cfg javdb.Config, account *javdb.Client) error {
	session, found, err := database.LoadSetting[javdbSession](ctx, service.database, javdbSessionSetting)
	if err != nil {
		return err
	}
	if !found || session.Token == "" {
		return nil
	}
	if session.Username != cfg.Username ||
		(!session.ExpiresAt.IsZero() && !time.Now().Before(session.ExpiresAt)) {
		return service.clearJavDBSession(ctx)
	}
	account.RestoreSession(session.Token, session.ExpiresAt)
	return nil
}

// saveJavDBSession persists the token held after a successful captcha login.
func (service *Service) saveJavDBSession(ctx context.Context, account *javdb.Client) {
	service.sessionMu.Lock()
	defer service.sessionMu.Unlock()
	username, token, expiresAt := account.SessionSnapshot()
	if token == "" {
		return
	}
	session := javdbSession{Username: username, Token: token, ExpiresAt: expiresAt}
	if err := database.SaveSetting(ctx, service.database, javdbSessionSetting, session); err != nil {
		slog.WarnContext(ctx, "persist JavDB session", "error", err)
	}
}

// clearJavDBSession overwrites the persisted token with an empty session
// instead of deleting the row.
func (service *Service) clearJavDBSession(ctx context.Context) error {
	if err := database.SaveSetting(ctx, service.database, javdbSessionSetting, javdbSession{}); err != nil {
		return fmt.Errorf("clear JavDB session: %w", err)
	}
	return nil
}

// saveJavDBDevice persists newly registered App API device credentials.
func (service *Service) saveJavDBDevice(device javdb.DeviceCredentials) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := database.SaveSetting(ctx, service.database, javdbDeviceAuthSetting, device); err != nil {
		slog.WarnContext(ctx, "persist JavDB device credentials", "error", err)
	}
}

// invalidateJavDBSession clears the persisted token only when it still matches
// the token JavDB rejected, so a newer login is not discarded. It uses its own
// context because the triggering request may be canceled.
func (service *Service) invalidateJavDBSession(token string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	service.sessionMu.Lock()
	defer service.sessionMu.Unlock()
	session, found, err := database.LoadSetting[javdbSession](ctx, service.database, javdbSessionSetting)
	if err != nil {
		slog.WarnContext(ctx, "load JavDB session", "error", err)
		return
	}
	if !found || session.Token != token {
		return
	}
	if err := service.clearJavDBSession(ctx); err != nil {
		slog.WarnContext(ctx, "invalidate JavDB session", "error", err)
	}
}

// UpdateJavDBConfig persists the account and applies it to the live client.
func (service *Service) UpdateJavDBConfig(ctx context.Context, cfg javdb.Config) error {
	if err := cfg.Normalize(); err != nil {
		return err
	}
	service.accountMu.Lock()
	defer service.accountMu.Unlock()
	if err := database.SaveSetting(ctx, service.database, javdbAccountSetting, cfg); err != nil {
		return fmt.Errorf("save JavDB account: %w", err)
	}
	service.javdbConfig = cfg
	if service.javdbAccount != nil {
		currentUsername, currentPassword := service.javdbAccount.Credentials()
		if cfg.Username != currentUsername || cfg.Password != currentPassword {
			service.javdbAccount.SetCredentials(cfg.Username, cfg.Password)
		}
	}
	// Category lists and taxonomy may have been fetched anonymously before the
	// account was configured; drop them so the next request uses the new token.
	if service.lists != nil {
		service.lists.reset()
	}
	if service.tags != nil {
		service.tags.reset()
	}
	// Persist here so both a captcha login and a settings save keep the token
	// row consistent with the live client.
	if service.javdbAccount != nil {
		service.saveJavDBSession(ctx, service.javdbAccount)
	}
	return nil
}

// JavDBCaptcha fetches a captcha challenge for the JavDB login dialog.
func (service *Service) JavDBCaptcha(ctx context.Context) (javdb.Captcha, error) {
	service.accountMu.RLock()
	account := service.javdbAccount
	service.accountMu.RUnlock()
	if account == nil {
		return javdb.Captcha{}, errors.New("JavDB client is unavailable")
	}
	return account.FetchCaptcha(ctx)
}

// LoginJavDB logs in with a captcha, then persists the account after success.
func (service *Service) LoginJavDB(ctx context.Context, req javdb.LoginRequest) (javdb.Status, error) {
	service.accountMu.RLock()
	account := service.javdbAccount
	service.accountMu.RUnlock()
	if account == nil {
		return javdb.Status{}, errors.New("JavDB client is unavailable")
	}
	if _, err := account.LoginWithCaptcha(ctx, req.Username, req.Password, req.CaptchaKey, req.Captcha); err != nil {
		return javdb.Status{Configured: req.Username != "" && req.Password != ""}, err
	}
	if err := service.UpdateJavDBConfig(ctx, javdb.Config{Username: req.Username, Password: req.Password}); err != nil {
		return javdb.Status{Configured: true}, err
	}
	return javdb.Status{Configured: true, Authenticated: account.TokenValid()}, nil
}
