package drive

import (
	"context"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/pan"
)

const pikpakLoginLifetime = 5 * time.Minute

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
	id, qrCodeURL, err := d.pikpakLogin.begin(ctx, pikpakDeviceLogin{d}, pikpakLoginLifetime)
	if err != nil {
		return PikPakLoginSession{}, err
	}
	return PikPakLoginSession{ID: id, QRCodeURL: qrCodeURL}, nil
}

// PikPakLoginStatus polls the device authorization once and stores the account
// after the user confirms on the phone.
func (d *Drive) PikPakLoginStatus(ctx context.Context, id string) (LoginStatus, error) {
	if d.pikpak == nil {
		return LoginStatus{}, domain.E(domain.KindInvalid, "PikPak 登录未配置", nil)
	}
	return d.pikpakLogin.status(ctx, pikpakDeviceLogin{d}, id)
}

// pikpakDeviceLogin adapts the PikPak client to the shared device login flow.
type pikpakDeviceLogin struct{ drive *Drive }

func (p pikpakDeviceLogin) begin(ctx context.Context) (deviceLoginStart, error) {
	login, err := p.drive.pikpak.BeginDeviceLogin(ctx)
	if err != nil {
		return deviceLoginStart{}, err
	}
	qrCodeURL := login.VerificationURIComplete
	if login.ShortURIComplete != "" {
		qrCodeURL = login.ShortURIComplete
	}
	return deviceLoginStart{deviceCode: login.DeviceCode, qrCodeURL: qrCodeURL, expiresIn: login.ExpiresIn}, nil
}

func (p pikpakDeviceLogin) poll(ctx context.Context, deviceCode string) (pan.Tokens, pan.LoginState, error) {
	return p.drive.pikpak.PollDeviceLogin(ctx, deviceCode)
}

func (p pikpakDeviceLogin) account(ctx context.Context, accessToken string) (pan.Account, error) {
	return p.drive.pikpak.Account(ctx, accessToken)
}

func (pikpakDeviceLogin) providerID() string { return ProviderPikPak }

func (pikpakDeviceLogin) accountErrorMessage() string {
	return "PikPak 账号信息读取失败，请重新扫码"
}
