package javdb

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	httpclient "github.com/bogdanfinn/fhttp"
	"github.com/ppxb/miyabi/internal/domain"
)

// AccountSettingKey stores the optional JavDB account used for category browsing.
const AccountSettingKey = "javdb.account"

// ErrLoginRequired is returned when category browsing needs an account.
var ErrLoginRequired = domain.E(domain.KindUnauthorized, "JavDB 分类浏览需要登录，请先在「设置 → JavDB 账号」登录", nil)

// ErrCaptchaRequired is returned when an account is configured but a fresh
// login is needed because the previous token is absent or expired.
var ErrCaptchaRequired = domain.E(domain.KindUnauthorized, "JavDB 登录需要验证码，请在设置中重新登录", nil)

// Config holds the optional JavDB account credentials.
type Config struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// Captcha is a disposable login challenge returned by the App API.
type Captcha struct {
	CaptchaKey string `json:"captcha_key"`
	Image      string `json:"image"`
	ExpiresIn  int    `json:"expires_in"`
}

// LoginRequest carries the credentials and captcha challenge for a login attempt.
type LoginRequest struct {
	Username   string `json:"username"`
	Password   string `json:"password"`
	CaptchaKey string `json:"captcha_key"`
	Captcha    string `json:"captcha"`
}

// Normalize trims inputs and requires both fields together.
func (c *Config) Normalize() error {
	c.Username = strings.TrimSpace(c.Username)
	c.Password = strings.TrimSpace(c.Password)
	if (c.Username == "") != (c.Password == "") {
		return domain.E(domain.KindInvalid, "JavDB 用户名和密码需同时填写", nil)
	}
	return nil
}

// Configured reports whether a username and password are available.
func (c Config) Configured() bool { return c.Username != "" && c.Password != "" }

// LoginInfo describes the authenticated account after a successful login.
type LoginInfo struct {
	UserID   string `json:"user_id,omitempty"`
	Username string `json:"username,omitempty"`
}

// Status reports the saved account and whether a usable token is currently held.
type Status struct {
	Configured    bool `json:"configured"`
	Authenticated bool `json:"authenticated"`
}

// SetCredentials updates the stored account and clears a token only when the
// credentials changed. Saving the same account right after login keeps it live.
func (c *Client) SetCredentials(username, password string) {
	username = strings.TrimSpace(username)
	password = strings.TrimSpace(password)
	c.authMu.Lock()
	changed := c.username != username || c.password != password
	cleared := ""
	if changed && c.token != "" {
		cleared = c.token
	}
	if changed {
		c.token = ""
		c.tokenExpiresAt = time.Time{}
	}
	c.username, c.password = username, password
	invalid := c.onSessionInvalid
	c.authMu.Unlock()
	if cleared != "" && invalid != nil {
		invalid(cleared)
	}
}

// Credentials returns the stored account.
func (c *Client) Credentials() (string, string) {
	c.authMu.RLock()
	defer c.authMu.RUnlock()
	return c.username, c.password
}

func (c *Client) accessToken() string {
	c.authMu.RLock()
	defer c.authMu.RUnlock()
	return c.token
}

// invalidateToken clears the cached token only when it still matches the
// rejected token, so a concurrent successful login is not discarded.
func (c *Client) invalidateToken(token string) {
	if token == "" {
		return
	}
	c.authMu.Lock()
	if c.token != token {
		c.authMu.Unlock()
		return
	}
	c.token = ""
	c.tokenExpiresAt = time.Time{}
	invalid := c.onSessionInvalid
	c.authMu.Unlock()
	if invalid != nil {
		invalid(token)
	}
}

// TokenValid reports whether the in-memory token exists and, when its JWT has
// an expiry claim, has not expired.
func (c *Client) TokenValid() bool {
	c.authMu.RLock()
	defer c.authMu.RUnlock()
	if c.token == "" {
		return false
	}
	return c.tokenExpiresAt.IsZero() || time.Now().Before(c.tokenExpiresAt)
}

// SessionSnapshot returns the account and bearer token together so callers can
// persist a consistent pair. It must never be logged or exposed through API
// responses.
func (c *Client) SessionSnapshot() (string, string, time.Time) {
	c.authMu.RLock()
	defer c.authMu.RUnlock()
	return c.username, c.token, c.tokenExpiresAt
}

// RestoreSession loads a persisted bearer token. An expired token is ignored.
func (c *Client) RestoreSession(token string, expiresAt time.Time) {
	if token == "" {
		return
	}
	if !expiresAt.IsZero() && !time.Now().Before(expiresAt) {
		return
	}
	c.authMu.Lock()
	defer c.authMu.Unlock()
	c.token = token
	c.tokenExpiresAt = expiresAt
}

// SetSessionInvalidator registers a callback invoked with the rejected token
// after JavDB clears it. It must be set once during startup.
func (c *Client) SetSessionInvalidator(invalid func(token string)) {
	c.authMu.Lock()
	defer c.authMu.Unlock()
	c.onSessionInvalid = invalid
}

// EnsureLogin reports whether a usable token is present. It never performs a
// silent login because the current App API requires a captcha; callers that
// need an account must complete the captcha login flow from settings first.
func (c *Client) EnsureLogin(ctx context.Context) error {
	if c.TokenValid() {
		return nil
	}
	c.loginMu.Lock()
	defer c.loginMu.Unlock()
	if c.TokenValid() {
		return nil
	}
	username, password := c.Credentials()
	if username == "" || password == "" {
		return ErrLoginRequired
	}
	return ErrCaptchaRequired
}

// FetchCaptcha fetches a one-time login captcha challenge from the App API.
func (c *Client) FetchCaptcha(ctx context.Context) (Captcha, error) {
	var data Captcha
	if err := c.postForm(ctx, "/api/v1/auth/captcha", nil, &data); err != nil {
		return Captcha{}, err
	}
	if data.CaptchaKey == "" || data.Image == "" {
		return Captcha{}, errors.New("JavDB captcha response missing captcha_key/image")
	}
	return data, nil
}

// postForm posts a form to the App API login host and decodes the envelope.
func (c *Client) postForm(ctx context.Context, path string, form url.Values, destination any) error {
	if c.fingerprint == nil {
		return errors.New("JavDB web client is unavailable")
	}
	if err := c.limiter.Wait(ctx); err != nil {
		return err
	}
	body := ""
	if form != nil {
		body = form.Encode()
	}
	endpoint := strings.TrimRight(webBaseURL, "/") + path + "?" + publicParams(c.deviceUUID).Encode()
	request, err := httpclient.NewRequestWithContext(ctx, httpclient.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return fmt.Errorf("create JavDB request: %w", err)
	}
	request.Header.Set("content-type", "application/x-www-form-urlencoded")
	request.Header.Set("accept-language", defaultLanguage)
	request.Header.Set("jdsignature", signature(time.Now().Unix()))
	request.Header.Set("user-agent", userAgent)

	response, err := c.fingerprint.Do(request)
	if err != nil {
		return &networkError{err: err}
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, _ = io.CopyN(io.Discard, response.Body, 4096)
		if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
			return domain.E(domain.KindUnauthorized, "JavDB 登录失败，请检查用户名和密码", nil)
		}
		return &HTTPError{StatusCode: response.StatusCode}
	}
	bodyBytes, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBodyBytes+1))
	if err != nil {
		return &networkError{err: fmt.Errorf("read JavDB response: %w", err)}
	}
	if int64(len(bodyBytes)) > maxResponseBodyBytes {
		return &networkError{err: fmt.Errorf("JavDB response exceeded %d bytes limit", maxResponseBodyBytes)}
	}
	return decodeEnvelope(bodyBytes, destination)
}

// LoginWithCaptcha authenticates with username/password plus a captcha
// challenge and stores the bearer token. The token expiry is read from the
// JWT exp claim when present.
func (c *Client) LoginWithCaptcha(ctx context.Context, username, password, captchaKey, captcha string) (LoginInfo, error) {
	username = strings.TrimSpace(username)
	password = strings.TrimSpace(password)
	if username == "" || password == "" {
		return LoginInfo{}, domain.E(domain.KindInvalid, "请填写 JavDB 用户名和密码", nil)
	}
	if captchaKey == "" || captcha == "" {
		return LoginInfo{}, domain.E(domain.KindInvalid, "请输入验证码", nil)
	}
	form := url.Values{"username": {username}, "password": {password}}
	form.Set("captcha_key", captchaKey)
	form.Set("captcha", captcha)
	var data struct {
		Token       string          `json:"token"`
		AccessToken string          `json:"access_token"`
		User        json.RawMessage `json:"user"`
	}
	if err := c.postForm(ctx, "/api/v1/sessions", form, &data); err != nil {
		return LoginInfo{}, err
	}
	token := data.Token
	if token == "" {
		token = data.AccessToken
	}
	if token == "" {
		return LoginInfo{}, errors.New("JavDB 登录响应缺少 token")
	}
	c.authMu.Lock()
	c.username, c.password, c.token = username, password, token
	c.tokenExpiresAt = tokenExpiry(token)
	c.authMu.Unlock()
	return loginInfo(username, data.User), nil
}

// getJSONWithAuth sends a request with the saved account token. A token
// rejected by JavDB is cleared and reported as needing a fresh captcha login;
// automatic login is never attempted. Without credentials it keeps the
// original anonymous behavior so callers can decide whether to require login.
// authTokenKey marks requests that may carry the account bearer token.
type authTokenKey struct{}

func withAuthToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, authTokenKey{}, token)
}

func (c *Client) getJSONWithAuth(ctx context.Context, path string, params url.Values, destination any) error {
	if err := c.EnsureLogin(ctx); err != nil && !errors.Is(err, ErrLoginRequired) {
		return err
	}
	token := c.accessToken()
	err := c.getJSON(withAuthToken(ctx, token), path, params, destination)
	if err == nil || !requiresWebFallback(err) {
		return err
	}
	c.invalidateToken(token)
	username, password := c.Credentials()
	if username == "" || password == "" {
		return ErrLoginRequired
	}
	return ErrCaptchaRequired
}

func tokenExpiry(token string) time.Time {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if json.Unmarshal(payload, &claims) != nil || claims.Exp == 0 {
		return time.Time{}
	}
	return time.Unix(claims.Exp, 0)
}

func requiresWebFallback(err error) bool {
	var api *APIError
	if errors.As(err, &api) {
		return isAuthAction(api.Action)
	}
	var response *HTTPError
	if errors.As(err, &response) {
		return response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden
	}
	return false
}

// isAuthAction recognizes the action names JavDB uses when a bearer token is
// missing, expired, revoked, or otherwise rejected.
func isAuthAction(action string) bool {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "jwtverificationerror", "jwtexpired", "jwtinvalid",
		"loginrequired", "unauthorized", "authrequired", "authenticationfailed",
		"tokenexpired", "tokeninvalid", "invalidtoken":
		return true
	default:
		return false
	}
}

func loginInfo(username string, raw json.RawMessage) LoginInfo {
	info := LoginInfo{Username: username}
	if len(raw) == 0 || string(raw) == "null" {
		return info
	}
	var user map[string]any
	if json.Unmarshal(raw, &user) != nil {
		return info
	}
	if id, ok := user["id"]; ok {
		switch value := id.(type) {
		case float64:
			info.UserID = strconv.FormatFloat(value, 'f', -1, 64)
		case string:
			info.UserID = value
		default:
			info.UserID = fmt.Sprint(value)
		}
	}
	for _, key := range []string{"name", "username", "nickname"} {
		if value, ok := user[key].(string); ok && value != "" {
			info.Username = value
			break
		}
	}
	return info
}
