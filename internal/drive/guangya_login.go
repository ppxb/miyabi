package drive

import (
	"context"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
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
	if d.providers[ProviderGuangya] == nil {
		return GuangyaLoginSession{}, domain.E(domain.KindInvalid, "光鸭登录未配置", nil)
	}
	login, err := d.beginLogin(ctx, ProviderGuangya)
	if err != nil {
		return GuangyaLoginSession{}, err
	}
	return GuangyaLoginSession{ID: login.ID, QRCodeURL: login.QRCode}, nil
}

// GuangyaLoginStatus polls the device authorization once and stores the account
// after the user confirms on the phone.
func (d *Drive) GuangyaLoginStatus(ctx context.Context, id string) (LoginStatus, error) {
	if d.providers[ProviderGuangya] == nil {
		return LoginStatus{}, domain.E(domain.KindInvalid, "光鸭登录未配置", nil)
	}
	return d.loginStatus(ctx, ProviderGuangya, id)
}

func newGuangyaProvider(client deviceLoginClient) *storageProvider {
	return newDeviceProvider(client, "光鸭", guangyaLoginLifetime, false)
}
