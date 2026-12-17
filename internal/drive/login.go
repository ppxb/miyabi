package drive

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/pan"
	"golang.org/x/sync/singleflight"
)

const loginLifetime = 10 * time.Minute

var loginPollWindow = 30 * time.Second

type qrLoginClient interface {
	BeginLogin(context.Context) (*pan.Login, error)
	LoginStatus(context.Context, *pan.Login) (pan.LoginState, error)
	ExchangeToken(context.Context, *pan.Login) (pan.Tokens, error)
}

type loginPoll func(context.Context, func() bool) (pan.Tokens, pan.LoginState, error)

type loginStart struct {
	qrCode   string
	lifetime time.Duration
	poll     loginPoll
}

// LoginSession represents an active QR code login attempt.
type LoginSession struct {
	ID     string `json:"id"`
	QRCode string `json:"qr_code"`
}

// LoginStatus represents the current state of a QR login session.
type LoginStatus struct {
	State     pan.LoginState `json:"state"`
	AccountID string         `json:"account_id,omitempty"`
}

type loginSession struct {
	id        string
	expiresAt time.Time
	status    LoginStatus
	poll      loginPoll
	tokens    *pan.Tokens
	work      singleflight.Group
}

func newQRProvider(client Client) *storageProvider {
	provider := &storageProvider{client: client, name: "115"}
	qr, ok := client.(qrLoginClient)
	if !ok {
		return provider
	}
	provider.begin = func(ctx context.Context) (loginStart, error) {
		login, err := qr.BeginLogin(ctx)
		if err != nil {
			return loginStart{}, fmt.Errorf("start 115 login: %w", err)
		}
		return loginStart{
			qrCode:   "data:image/png;base64," + base64.StdEncoding.EncodeToString(login.QRCode),
			lifetime: loginLifetime,
			poll: func(ctx context.Context, current func() bool) (pan.Tokens, pan.LoginState, error) {
				return pollQRLogin(ctx, qr, login, current)
			},
		}, nil
	}
	return provider
}

func pollQRLogin(ctx context.Context, client qrLoginClient, login *pan.Login, current func() bool) (pan.Tokens, pan.LoginState, error) {
	pollCtx, cancel := context.WithTimeout(ctx, loginPollWindow)
	state, err := client.LoginStatus(pollCtx, login)
	elapsed := errors.Is(pollCtx.Err(), context.DeadlineExceeded)
	cancel()
	if err != nil {
		if elapsed {
			return pan.Tokens{}, pan.LoginWaiting, nil
		}
		return pan.Tokens{}, "", fmt.Errorf("poll 115 login: %w", err)
	}
	if state != pan.LoginAuthorized {
		return pan.Tokens{}, state, nil
	}
	if !current() {
		return pan.Tokens{}, pan.LoginCanceled, nil
	}
	exchangeCtx, stop := context.WithTimeout(ctx, upstreamTimeout)
	defer stop()
	tokens, err := client.ExchangeToken(exchangeCtx, login)
	return tokens, state, err
}

func (d *Drive) BeginLogin(ctx context.Context) (LoginSession, error) {
	return d.beginLogin(ctx, Provider115)
}

func (d *Drive) LoginStatus(ctx context.Context, id string) (LoginStatus, error) {
	return d.loginStatus(ctx, Provider115, id)
}

func (d *Drive) beginLogin(ctx context.Context, providerID string) (LoginSession, error) {
	if err := ctx.Err(); err != nil {
		return LoginSession{}, err
	}
	provider := d.providers[providerID]
	if provider == nil || provider.begin == nil {
		return LoginSession{}, domain.E(domain.KindInvalid, "登录未配置", nil)
	}
	done, ok := d.StartWork()
	if !ok {
		return LoginSession{}, context.Canceled
	}
	defer done()
	d.mu.Lock()
	provider.generation++
	generation := provider.generation
	d.mu.Unlock()

	requestCtx, cancel := context.WithTimeout(ctx, upstreamTimeout)
	start, err := provider.begin(requestCtx)
	cancel()
	if err != nil {
		return LoginSession{}, err
	}
	session := &loginSession{
		id:        uuid.NewString(),
		expiresAt: time.Now().Add(start.lifetime),
		status:    LoginStatus{State: pan.LoginWaiting},
		poll:      start.poll,
	}
	if err := provider.sessionLock.Lock(ctx); err != nil {
		return LoginSession{}, err
	}
	defer provider.sessionLock.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return LoginSession{}, err
	}
	if d.closed {
		return LoginSession{}, context.Canceled
	}
	if provider.generation != generation {
		return LoginSession{}, domain.E(domain.KindConflict, provider.name+" 登录会话已变更，请重新扫码", nil)
	}
	provider.session = session
	return LoginSession{ID: session.id, QRCode: start.qrCode}, nil
}

func (d *Drive) loginStatus(ctx context.Context, providerID, id string) (LoginStatus, error) {
	if err := ctx.Err(); err != nil {
		return LoginStatus{}, err
	}
	provider := d.providers[providerID]
	if provider == nil || provider.begin == nil {
		return LoginStatus{}, domain.E(domain.KindInvalid, "登录未配置", nil)
	}
	d.mu.Lock()
	session := provider.session
	d.mu.Unlock()
	if session == nil {
		return LoginStatus{State: pan.LoginExpired}, nil
	}
	if session.id != id {
		return LoginStatus{State: pan.LoginCanceled}, nil
	}
	result := session.work.DoChan("status", func() (any, error) {
		done, ok := d.StartWork()
		if !ok {
			return LoginStatus{}, context.Canceled
		}
		defer done()
		return d.pollLogin(context.WithoutCancel(ctx), providerID, session)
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

func (d *Drive) pollLogin(ctx context.Context, providerID string, session *loginSession) (LoginStatus, error) {
	provider := d.providers[providerID]
	current := func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return !d.closed && provider.session == session
	}
	if !current() {
		return LoginStatus{State: pan.LoginCanceled}, nil
	}
	if session.poll == nil && session.tokens == nil {
		return session.status, nil
	}
	if !time.Now().Before(session.expiresAt) {
		return session.finish(pan.LoginExpired, ""), nil
	}
	if session.tokens == nil {
		tokens, state, err := session.poll(ctx, current)
		if !current() {
			return LoginStatus{State: pan.LoginCanceled}, nil
		}
		if err != nil {
			return LoginStatus{}, err
		}
		switch state {
		case pan.LoginWaiting:
			return session.status, nil
		case pan.LoginScanned:
			session.status.State = state
			return session.status, nil
		case pan.LoginAuthorized:
			session.tokens = &tokens
			session.poll = nil
		default:
			return session.finish(state, ""), nil
		}
	}
	accountCtx, cancel := context.WithTimeout(ctx, upstreamTimeout)
	defer cancel()
	account, err := provider.client.Account(accountCtx, session.tokens.AccessToken)
	if err != nil {
		if errors.Is(err, pan.ErrUnauthorized) {
			return LoginStatus{}, domain.E(domain.KindUpstream, provider.name+"账号信息读取失败，请重新扫码", nil)
		}
		return LoginStatus{}, err
	}
	return d.acceptLogin(accountCtx, providerID, session, account.ID)
}

func (session *loginSession) finish(state pan.LoginState, accountID string) LoginStatus {
	session.status = LoginStatus{State: state, AccountID: accountID}
	session.poll = nil
	session.tokens = nil
	return session.status
}
