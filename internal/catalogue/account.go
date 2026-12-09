package catalogue

import (
	"context"
	"errors"
	"fmt"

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
