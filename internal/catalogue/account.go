package catalogue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/javdb"
)

// JavDBConfig returns the optional account used for authenticated category browsing.
func (service *Service) JavDBConfig(context.Context) (javdb.Config, error) {
	service.accountMu.RLock()
	defer service.accountMu.RUnlock()
	return service.javdbConfig, nil
}

// JavDBStatus reports whether a usable token is available. It triggers the
// saved account's automatic login when needed so the category tab is only
// shown after a successful login; failures stay visible to the caller.
func (service *Service) JavDBStatus(ctx context.Context) (javdb.Status, error) {
	service.accountMu.RLock()
	account := service.javdbAccount
	cfg := service.javdbConfig
	service.accountMu.RUnlock()
	status := javdb.Status{Configured: cfg.Configured()}
	if account == nil || !cfg.Configured() {
		return status, nil
	}
	if err := account.EnsureLogin(ctx); err != nil {
		slog.WarnContext(ctx, "JavDB login failed", "error", err)
		status.Error = javdbStatusError(err)
		return status, nil
	}
	status.Authenticated = account.TokenValid()
	return status, nil
}

func javdbStatusError(err error) string {
	var apiErr *javdb.APIError
	if errors.As(err, &apiErr) && apiErr.Message != "" {
		return apiErr.Message
	}
	return err.Error()
}

// UpdateJavDBConfig persists the account and applies it to the live client.
func (service *Service) UpdateJavDBConfig(ctx context.Context, cfg javdb.Config) error {
	if err := cfg.Normalize(); err != nil {
		return err
	}
	service.accountMu.Lock()
	defer service.accountMu.Unlock()
	previous := service.javdbConfig
	if err := database.SaveSetting(ctx, service.database, javdbAccountSetting, cfg); err != nil {
		return fmt.Errorf("save JavDB account: %w", err)
	}
	service.javdbConfig = cfg
	if service.javdbAccount != nil && (cfg.Username != previous.Username || cfg.Password != previous.Password) {
		service.javdbAccount.SetCredentials(cfg.Username, cfg.Password)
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
