package drive

import (
	"context"
	"time"

	"github.com/ppxb/miyabi/internal/pan"
)

type deviceLoginClient interface {
	Client
	BeginDeviceLogin(context.Context) (pan.DeviceLogin, error)
	PollDeviceLogin(context.Context, string) (pan.Tokens, pan.LoginState, error)
}

func newDeviceProvider(client deviceLoginClient, name string, fallback time.Duration, preferShort bool) *storageProvider {
	begin := func(ctx context.Context) (loginStart, error) {
		login, err := client.BeginDeviceLogin(ctx)
		if err != nil {
			return loginStart{}, err
		}
		lifetime := fallback
		if login.ExpiresIn > 0 {
			lifetime = time.Duration(login.ExpiresIn) * time.Second
		}
		url := login.VerificationURIComplete
		if preferShort && login.ShortURIComplete != "" {
			url = login.ShortURIComplete
		}
		poll := func(ctx context.Context, _ func() bool) (pan.Tokens, pan.LoginState, error) {
			pollCtx, cancel := context.WithTimeout(ctx, upstreamTimeout)
			defer cancel()
			return client.PollDeviceLogin(pollCtx, login.DeviceCode)
		}
		return loginStart{qrCode: url, lifetime: lifetime, poll: poll}, nil
	}
	return &storageProvider{client: client, name: name, begin: begin}
}
