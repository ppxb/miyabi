package drive

import (
	"context"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/pan"
)

const (
	// upstreamTimeout bounds shared upstream work that outlives an individual caller.
	upstreamTimeout = 45 * time.Second
)

// AccountStatus describes one cloud account and its mounted library directory.
type AccountStatus struct {
	AccountID string                   `json:"account_id,omitempty"`
	Provider  string                   `json:"provider,omitempty"`
	Connected bool                     `json:"connected"`
	Account   *pan.Account             `json:"account,omitempty"`
	Directory *domain.LibraryDirectory `json:"directory,omitempty"`
}

func (d *Drive) acceptLogin(ctx context.Context, providerID string, session *loginSession, accountID string) (LoginStatus, error) {
	if err := d.commit.Lock(ctx); err != nil {
		return LoginStatus{}, err
	}
	defer d.commit.Unlock()
	d.mu.Lock()
	closed, current := d.closed, d.providers[providerID].session == session
	d.mu.Unlock()
	if closed {
		return LoginStatus{}, context.Canceled
	}
	if !current {
		return LoginStatus{State: pan.LoginCanceled}, nil
	}
	if err := d.saveAccountTokens(ctx, accountID, *session.tokens, providerID); err != nil {
		return LoginStatus{}, err
	}
	d.bumpAccountCredential(accountID)
	d.bumpAccountAuthorization(accountID)
	return session.finish(pan.LoginAuthorized, accountID), nil
}
