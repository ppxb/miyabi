package drive

import (
	"context"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/pan"
)

const guangyaLoginLifetime = 2 * time.Minute

// GuangyaLoginSession is returned after a QR login starts.
type GuangyaLoginSession struct {
	ID        string `json:"id"`
	QRCodeURL string `json:"qr_code_url"`
}

// BeginGuangyaLogin starts the device authorization flow and returns the URL
// that the web client renders as a QR code.
func (d *Drive) BeginGuangyaLogin(ctx context.Context) (GuangyaLoginSession, error) {
	if d.guangya == nil {
		return GuangyaLoginSession{}, domain.E(domain.KindInvalid, "光鸭登录未配置", nil)
	}
	id, qrCodeURL, err := d.guangyaLogin.begin(ctx, guangyaDeviceLogin{d}, guangyaLoginLifetime)
	if err != nil {
		return GuangyaLoginSession{}, err
	}
	return GuangyaLoginSession{ID: id, QRCodeURL: qrCodeURL}, nil
}

// GuangyaLoginStatus polls the device authorization once and stores the account
// after the user confirms on the phone.
func (d *Drive) GuangyaLoginStatus(ctx context.Context, id string) (LoginStatus, error) {
	if d.guangya == nil {
		return LoginStatus{}, domain.E(domain.KindInvalid, "光鸭登录未配置", nil)
	}
	return d.guangyaLogin.status(ctx, guangyaDeviceLogin{d}, id)
}

// guangyaDeviceLogin adapts the Guangya client to the shared device login flow.
type guangyaDeviceLogin struct{ drive *Drive }

func (p guangyaDeviceLogin) begin(ctx context.Context) (deviceLoginStart, error) {
	login, err := p.drive.guangya.BeginDeviceLogin(ctx)
	if err != nil {
		return deviceLoginStart{}, err
	}
	return deviceLoginStart{deviceCode: login.DeviceCode, qrCodeURL: login.VerificationURIComplete, expiresIn: login.ExpiresIn}, nil
}

func (p guangyaDeviceLogin) poll(ctx context.Context, deviceCode string) (pan.Tokens, pan.LoginState, error) {
	return p.drive.guangya.PollDeviceLogin(ctx, deviceCode)
}

func (p guangyaDeviceLogin) account(ctx context.Context, accessToken string) (pan.Account, error) {
	return p.drive.guangya.Account(ctx, accessToken)
}

func (guangyaDeviceLogin) providerID() string { return ProviderGuangya }

func (guangyaDeviceLogin) accountErrorMessage() string {
	return "光鸭账号信息读取失败，请重新扫码"
}
