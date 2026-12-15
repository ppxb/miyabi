package pan

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/ppxb/miyabi/internal/domain"
)

// DeviceLogin is the device authorization response behind the website's QR
// login. VerificationURIComplete is the URL the web client renders as a QR code.
type DeviceLogin struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	ExpiresIn               int64  `json:"expires_in"`
	Interval                int64  `json:"interval"`
	VerificationURI         string `json:"verification_url"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ShortURIComplete        string `json:"short_uri_complete,omitempty"`
}

// DevicePoll is a single OAuth device authorization response.
type DevicePoll struct {
	RefreshResponse
	ErrorDescription string `json:"error_description"`
}

// DecodeDevicePoll tolerates non-JSON HTTP failures so callers can still map
// the response status. OAuth waiting states often arrive with HTTP 400.
func DecodeDevicePoll(status int, raw []byte) (DevicePoll, error) {
	var result DevicePoll
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &result); err != nil && status >= 200 && status < 300 {
			return DevicePoll{}, err
		}
	}
	return result, nil
}

// Result maps the shared OAuth states before applying HTTP error handling.
func (r DevicePoll) Result(status int, provider string) (Tokens, LoginState, error) {
	switch r.Error {
	case "authorization_pending", "slow_down":
		return Tokens{}, LoginWaiting, nil
	case "access_denied":
		return Tokens{}, LoginCanceled, nil
	case "expired_token", "invalid_grant":
		return Tokens{}, LoginExpired, nil
	}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return Tokens{}, LoginWaiting, domain.E(domain.KindUpstream, provider+"登录请求被拒绝", nil)
	case status == http.StatusTooManyRequests:
		return Tokens{}, LoginWaiting, domain.E(domain.KindRateLimited, provider+"登录请求过于频繁，请稍后再试", nil)
	case status < 200 || status >= 300:
		var cause error
		if detail := cmp.Or(strings.TrimSpace(r.ErrorDescription), strings.TrimSpace(r.Error)); detail != "" {
			cause = errors.New(detail)
		}
		return Tokens{}, LoginWaiting, domain.E(domain.KindUpstream, provider+"登录失败，请稍后重试", cause)
	case r.AccessToken == "":
		return Tokens{}, LoginWaiting, domain.E(domain.KindUpstream, provider+"登录未返回令牌", nil)
	}
	return NewTokens(r.AccessToken, r.RefreshToken, r.ExpiresIn), LoginAuthorized, nil
}
