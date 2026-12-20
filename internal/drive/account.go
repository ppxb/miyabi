package drive

import (
	"context"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/pan"
)

const (
	// upstreamTimeout bounds shared upstream work that outlives an individual caller.
	upstreamTimeout = 45 * time.Second
)

// AccountStatus describes one cloud account and its mounted library directories.
type AccountStatus struct {
	AccountID   string                    `json:"account_id,omitempty"`
	Provider    string                    `json:"provider,omitempty"`
	Connected   bool                      `json:"connected"`
	Account     *pan.Account              `json:"account,omitempty"`
	Directories []domain.LibraryDirectory `json:"directories,omitempty"`
}

func (d *Drive) acceptLogin(ctx context.Context, providerID string, session *loginSession, accountID string) (LoginStatus, error) {
	provider := d.providers[providerID]
	accountID = strings.TrimSpace(accountID)
	if err := provider.sessionLock.Lock(ctx); err != nil {
		return LoginStatus{}, err
	}
	defer provider.sessionLock.Unlock()
	d.mu.Lock()
	closed, current := d.closed, provider.session == session
	d.mu.Unlock()
	if closed {
		return LoginStatus{}, context.Canceled
	}
	if !current {
		return LoginStatus{State: pan.LoginCanceled}, nil
	}
	if accountID == "" {
		// Never store an account without an id; finish the session so the
		// frontend reports the missing identity instead of polling again.
		return session.finish(pan.LoginAuthorized, ""), nil
	}
	if err := d.withAccountCommit(ctx, accountID, func() error {
		if err := d.saveAccountTokensLocked(ctx, accountID, *session.tokens, providerID); err != nil {
			return err
		}
		d.bumpAccountCredential(accountID)
		d.bumpAccountAuthorization(accountID)
		return nil
	}); err != nil {
		return LoginStatus{}, err
	}
	return session.finish(pan.LoginAuthorized, accountID), nil
}
