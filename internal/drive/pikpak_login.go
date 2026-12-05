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

const pikpakLoginLifetime = 5 * time.Minute

// pikpakLogin owns the device authorization session used by QR login. The
// session lives only in memory.
type pikpakLogin struct {
	drive   *Drive
	session *pikpakLoginSession
}

type pikpakLoginSession struct {
	id         string
	deviceCode string
	qrCodeURL  string
	expiresAt  time.Time
	state      pan.LoginState
	accountID  string
	tokens     *pan.Tokens
	work       singleflight.Group
}

// PikPakLoginSession is returned after a QR login starts.
type PikPakLoginSession struct {
	ID        string `json:"id"`
	QRCodeURL string `json:"qr_code_url"`
}

// BeginPikPakLogin starts the device authorization flow and returns the URL
// that the web client renders as a QR code.
func (d *Drive) BeginPikPakLogin(ctx context.Context) (PikPakLoginSession, error) {
	if d.pikpak == nil {
		return PikPakLoginSession{}, domain.E(domain.KindInvalid, "PikPak 登录未配置", nil)
	}
	requestContext, cancel := context.WithTimeout(ctx, upstreamTimeout)
	defer cancel()
	login, err := d.pikpak.BeginDeviceLogin(requestContext)
	if err != nil {
		return PikPakLoginSession{}, err
	}
	lifetime := time.Duration(login.ExpiresIn) * time.Second
	if lifetime <= 0 {
		lifetime = pikpakLoginLifetime
	}
	if login.ShortURIComplete != "" {
		login.VerificationURIComplete = login.ShortURIComplete
	}
	session := &pikpakLoginSession{
		id:         uuid.NewString(),
		deviceCode: login.DeviceCode,
		qrCodeURL:  login.VerificationURIComplete,
		expiresAt:  time.Now().Add(lifetime),
	}
	if err := d.commit.Lock(ctx); err != nil {
		return PikPakLoginSession{}, err
	}
	defer d.commit.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return PikPakLoginSession{}, context.Canceled
	}
	d.pikpakLogin.session = session
	return PikPakLoginSession{ID: session.id, QRCodeURL: session.qrCodeURL}, nil
}

// PikPakLoginStatus polls the device authorization once and stores the account
// after the user confirms on the phone. Terminal states stay on the session so
// repeated polls return the same answer.
func (d *Drive) PikPakLoginStatus(ctx context.Context, id string) (LoginStatus, error) {
	if d.pikpak == nil {
		return LoginStatus{}, domain.E(domain.KindInvalid, "PikPak 登录未配置", nil)
	}
	d.mu.Lock()
	session := d.pikpakLogin.session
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
		return d.pollPikPakLogin(ctx, session)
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

func (d *Drive) pollPikPakLogin(ctx context.Context, session *pikpakLoginSession) (LoginStatus, error) {
	d.mu.Lock()
	if d.pikpakLogin.session != session {
		d.mu.Unlock()
		return LoginStatus{State: pan.LoginCanceled}, nil
	}
	deviceCode := session.deviceCode
	cachedTokens := session.tokens
	d.mu.Unlock()
	if cachedTokens != nil {
		return d.completePikPakLogin(ctx, session, *cachedTokens)
	}

	// The token exchange and account write must outlive the browser request:
	// closing the dialog while the phone confirms would otherwise lose the
	// already-issued tokens.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), upstreamTimeout)
	defer cancel()
	tokens, state, err := d.pikpak.PollDeviceLogin(ctx, deviceCode)
	if err != nil {
		return LoginStatus{}, err
	}
	switch state {
	case pan.LoginAuthorized:
		// Keep the issued token on the session: if the account lookup or write
		// fails, the next poll retries that step instead of exchanging again.
		d.mu.Lock()
		if d.pikpakLogin.session == session {
			issued := tokens
			session.tokens = &issued
		}
		d.mu.Unlock()
		return d.completePikPakLogin(ctx, session, tokens)
	case pan.LoginExpired, pan.LoginCanceled:
		d.finishPikPakLogin(session, state, "")
		return LoginStatus{State: state}, nil
	default:
		return LoginStatus{State: state}, nil
	}
}

func (d *Drive) completePikPakLogin(ctx context.Context, session *pikpakLoginSession, tokens pan.Tokens) (LoginStatus, error) {
	accountContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), upstreamTimeout)
	defer cancel()
	account, err := d.pikpak.Account(accountContext, tokens.AccessToken)
	if err != nil {
		// A login endpoint must not surface as an expired existing account:
		// the frontend would refresh unrelated pan/library state.
		if errors.Is(err, pan.ErrUnauthorized) {
			return LoginStatus{}, domain.E(domain.KindUpstream, "PikPak 账号信息读取失败，请重新扫码", nil)
		}
		return LoginStatus{}, err
	}
	return d.acceptPikPakLogin(accountContext, session, account, tokens)
}

func (d *Drive) acceptPikPakLogin(ctx context.Context, session *pikpakLoginSession, account pan.Account, tokens pan.Tokens) (LoginStatus, error) {
	if err := d.commit.Lock(ctx); err != nil {
		return LoginStatus{}, err
	}
	defer d.commit.Unlock()
	if d.closedState() {
		return LoginStatus{}, context.Canceled
	}
	d.mu.Lock()
	current := d.pikpakLogin.session == session
	d.mu.Unlock()
	if !current {
		return LoginStatus{State: pan.LoginCanceled}, nil
	}
	if err := d.saveAccountTokens(ctx, account.ID, tokens, ProviderPikPak); err != nil {
		return LoginStatus{}, err
	}
	d.bumpAccountCredential(account.ID)
	d.bumpAccountAuthorization(account.ID)
	d.finishPikPakLogin(session, pan.LoginAuthorized, account.ID)
	return LoginStatus{State: pan.LoginAuthorized, AccountID: account.ID}, nil
}

func (d *Drive) finishPikPakLogin(session *pikpakLoginSession, state pan.LoginState, accountID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.pikpakLogin.session != session {
		return
	}
	session.state = state
	session.accountID = accountID
}
