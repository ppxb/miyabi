package drive

import (
	"context"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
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
	if d.providers[ProviderPikPak] == nil {
		return PikPakLoginSession{}, domain.E(domain.KindInvalid, "PikPak 登录未配置", nil)
	}
	login, err := d.beginLogin(ctx, ProviderPikPak)
	if err != nil {
		return PikPakLoginSession{}, err
	}
	return PikPakLoginSession{ID: login.ID, QRCodeURL: login.QRCode}, nil
}

// PikPakLoginStatus polls the device authorization once and stores the account
// after the user confirms on the phone.
func (d *Drive) PikPakLoginStatus(ctx context.Context, id string) (LoginStatus, error) {
	if d.providers[ProviderPikPak] == nil {
		return LoginStatus{}, domain.E(domain.KindInvalid, "PikPak 登录未配置", nil)
	}
	return d.loginStatus(ctx, ProviderPikPak, id)
}

func newPikPakProvider(client deviceLoginClient) *storageProvider {
	return newDeviceProvider(client, "PikPak", pikpakLoginLifetime, true)
}
