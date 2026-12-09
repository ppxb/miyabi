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

// Config holds the optional JavDB account credentials.
type Config struct {
	Username string `json:"username"`
	Password string `json:"password"`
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
	Configured    bool   `json:"configured"`
	Authenticated bool   `json:"authenticated"`
	Error         string `json:"error,omitempty"`
}

// SetCredentials updates the stored account and clears a token only when the
// credentials changed. Saving the same account right after login keeps it live.
func (c *Client) SetCredentials(username, password string) {
	username = strings.TrimSpace(username)
	password = strings.TrimSpace(password)
	c.authMu.Lock()
	if c.username != username || c.password != password {
		c.token = ""
		c.tokenExpiresAt = time.Time{}
	}
	c.username, c.password = username, password
	c.authMu.Unlock()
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

// EnsureLogin logs in with the saved account when no usable token is present.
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
	_, err := c.Login(ctx, username, password)
	return err
}

// Login authenticates with the App API and stores the bearer token. Category
// browsing then uses the authenticated endpoints; detail pages remain web pages.
func (c *Client) Login(ctx context.Context, username, password string) (LoginInfo, error) {
	username = strings.TrimSpace(username)
	password = strings.TrimSpace(password)
	if username == "" || password == "" {
		return LoginInfo{}, domain.E(domain.KindInvalid, "请填写 JavDB 用户名和密码", nil)
	}
	if c.fingerprint == nil {
		return LoginInfo{}, errors.New("JavDB web client is unavailable")
	}
	if err := c.limiter.Wait(ctx); err != nil {
		return LoginInfo{}, err
	}
	form := url.Values{"username": {username}, "password": {password}}
	endpoint := webBaseURL + "/api/v1/sessions?" + publicParams(c.deviceUUID).Encode()
	request, err := httpclient.NewRequestWithContext(ctx, httpclient.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return LoginInfo{}, fmt.Errorf("create JavDB login request: %w", err)
	}
	request.Header.Set("content-type", "application/x-www-form-urlencoded")
	request.Header.Set("accept-language", defaultLanguage)
	request.Header.Set("jdsignature", signature(time.Now().Unix()))
	request.Header.Set("user-agent", userAgent)

	response, err := c.fingerprint.Do(request)
	if err != nil {
		return LoginInfo{}, &networkError{err: err}
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, _ = io.CopyN(io.Discard, response.Body, 4096)
		if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
			return LoginInfo{}, domain.E(domain.KindUnauthorized, "JavDB 登录失败，请检查用户名和密码", nil)
		}
		return LoginInfo{}, &HTTPError{StatusCode: response.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBodyBytes+1))
	if err != nil {
		return LoginInfo{}, &networkError{err: fmt.Errorf("read JavDB login response: %w", err)}
	}
	var data struct {
		Token       string          `json:"token"`
		AccessToken string          `json:"access_token"`
		User        json.RawMessage `json:"user"`
	}
	if err := decodeEnvelope(body, &data); err != nil {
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

// getJSONWithAuth ensures a configured account is logged in, then replays a
// gated request once after a token rejection. Without credentials it keeps the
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
	err := c.getJSON(withAuthToken(ctx, c.accessToken()), path, params, destination)
	if err == nil || !requiresWebFallback(err) {
		return err
	}
	username, password := c.Credentials()
	if username == "" || password == "" {
		return ErrLoginRequired
	}
	c.loginMu.Lock()
	_, loginErr := c.Login(ctx, username, password)
	c.loginMu.Unlock()
	if loginErr != nil {
		return loginErr
	}
	return c.getJSON(withAuthToken(ctx, c.accessToken()), path, params, destination)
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
		return strings.EqualFold(api.Action, "JWTVerificationError") ||
			strings.EqualFold(api.Action, "LoginRequired")
	}
	var response *HTTPError
	if errors.As(err, &response) {
		return response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden
	}
	return false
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
