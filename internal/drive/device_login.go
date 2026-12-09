package drive

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/pan"
	"golang.org/x/sync/singleflight"
)

// deviceLogin owns the device authorization session used by QR login. The
// session lives only in memory.
type deviceLogin struct {
	drive   *Drive
	session *deviceLoginSession
}

type deviceLoginSession struct {
	id         string
	deviceCode string
	qrCodeURL  string
	expiresAt  time.Time
	state      pan.LoginState
	accountID  string
	tokens     *pan.Tokens
	work       singleflight.Group
}

type deviceLoginStart struct {
	deviceCode string
	qrCodeURL  string
	expiresIn  int64
}

// deviceLoginProvider adapts one provider client to the shared login flow.
type deviceLoginProvider interface {
	begin(context.Context) (deviceLoginStart, error)
	poll(context.Context, string) (pan.Tokens, pan.LoginState, error)
	account(context.Context, string) (pan.Account, error)
	providerID() string
	accountErrorMessage() string
}

func (l *deviceLogin) begin(ctx context.Context, provider deviceLoginProvider, lifetime time.Duration) (string, string, error) {
	requestContext, cancel := context.WithTimeout(ctx, upstreamTimeout)
	defer cancel()
	start, err := provider.begin(requestContext)
	if err != nil {
		return "", "", err
	}
	if start.expiresIn > 0 {
		lifetime = time.Duration(start.expiresIn) * time.Second
	}
	session := &deviceLoginSession{
		id:         uuid.NewString(),
		deviceCode: start.deviceCode,
		qrCodeURL:  start.qrCodeURL,
		expiresAt:  time.Now().Add(lifetime),
	}
	d := l.drive
	if err := d.commit.Lock(ctx); err != nil {
		return "", "", err
	}
	defer d.commit.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return "", "", context.Canceled
	}
	l.session = session
	return session.id, session.qrCodeURL, nil
}

// status polls the device authorization once and stores the account after the
// user confirms on the phone. Terminal states stay on the session so repeated
// polls return the same answer.
func (l *deviceLogin) status(ctx context.Context, provider deviceLoginProvider, id string) (LoginStatus, error) {
	d := l.drive
	d.mu.Lock()
	session := l.session
	if session == nil {
		d.mu.Unlock()
		return LoginStatus{State: pan.LoginExpired}, nil
	}
	if session.id != id {
		d.mu.Unlock()
		return LoginStatus{State: pan.LoginCanceled}, nil
	}
	if session.state != "" {
		status := LoginStatus{State: session.state, AccountID: session.accountID}
		d.mu.Unlock()
		return status, nil
	}
	if time.Now().After(session.expiresAt) {
		session.state = pan.LoginExpired
		d.mu.Unlock()
		return LoginStatus{State: pan.LoginExpired}, nil
	}
	d.mu.Unlock()

	result := session.work.DoChan("status", func() (any, error) {
		done, ok := d.StartWork()
		if !ok {
			return LoginStatus{}, context.Canceled
		}
		defer done()
		return l.poll(ctx, provider, session)
	})
	select {
	case <-ctx.Done():
		return LoginStatus{}, ctx.Err()
	case completed := <-result:
		if completed.Err != nil {
			return LoginStatus{}, completed.Err
		}
		return completed.Val.(LoginStatus), nil
	}
}

func (l *deviceLogin) poll(ctx context.Context, provider deviceLoginProvider, session *deviceLoginSession) (LoginStatus, error) {
	d := l.drive
	d.mu.Lock()
	if l.session != session {
		d.mu.Unlock()
		return LoginStatus{State: pan.LoginCanceled}, nil
	}
	deviceCode := session.deviceCode
	cachedTokens := session.tokens
	d.mu.Unlock()
	if cachedTokens != nil {
		return l.complete(ctx, provider, session, *cachedTokens)
	}

	// The token exchange and account write must outlive the browser request:
	// closing the dialog while the phone confirms would otherwise lose the
	// already-issued tokens.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), upstreamTimeout)
	defer cancel()
	tokens, state, err := provider.poll(ctx, deviceCode)
	if err != nil {
		return LoginStatus{}, err
	}
	switch state {
	case pan.LoginAuthorized:
		// Keep the issued token on the session: if the account lookup or write
		// fails, the next poll retries that step instead of exchanging again.
		d.mu.Lock()
		if l.session == session {
			issued := tokens
			session.tokens = &issued
		}
		d.mu.Unlock()
		return l.complete(ctx, provider, session, tokens)
	case pan.LoginExpired, pan.LoginCanceled:
		l.finish(session, state, "")
		return LoginStatus{State: state}, nil
	default:
		return LoginStatus{State: state}, nil
	}
}

func (l *deviceLogin) complete(ctx context.Context, provider deviceLoginProvider, session *deviceLoginSession, tokens pan.Tokens) (LoginStatus, error) {
	accountContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), upstreamTimeout)
	defer cancel()
	account, err := provider.account(accountContext, tokens.AccessToken)
	if err != nil {
		// A login endpoint must not surface as an expired existing account:
		// the frontend would refresh unrelated pan/library state.
		if errors.Is(err, pan.ErrUnauthorized) {
			return LoginStatus{}, domain.E(domain.KindUpstream, provider.accountErrorMessage(), nil)
		}
		return LoginStatus{}, err
	}
	return l.accept(accountContext, provider, session, account, tokens)
}

func (l *deviceLogin) accept(ctx context.Context, provider deviceLoginProvider, session *deviceLoginSession, account pan.Account, tokens pan.Tokens) (LoginStatus, error) {
	d := l.drive
	if err := d.commit.Lock(ctx); err != nil {
		return LoginStatus{}, err
	}
	defer d.commit.Unlock()
	if d.closedState() {
		return LoginStatus{}, context.Canceled
	}
	d.mu.Lock()
	current := l.session == session
	d.mu.Unlock()
	if !current {
		return LoginStatus{State: pan.LoginCanceled}, nil
	}
	if err := d.saveAccountTokens(ctx, account.ID, tokens, provider.providerID()); err != nil {
		return LoginStatus{}, err
	}
	d.bumpAccountCredential(account.ID)
	d.bumpAccountAuthorization(account.ID)
	l.finish(session, pan.LoginAuthorized, account.ID)
	return LoginStatus{State: pan.LoginAuthorized, AccountID: account.ID}, nil
}

func (l *deviceLogin) finish(session *deviceLoginSession, state pan.LoginState, accountID string) {
	l.drive.mu.Lock()
	defer l.drive.mu.Unlock()
	if l.session != session {
		return
	}
	session.state = state
	session.accountID = accountID
}
