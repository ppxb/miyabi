// Package pikpak implements the PikPak client used by the storage provider.
// Login mirrors the official web client: the browser shows the URL returned by
// the OAuth device authorization endpoint as a QR code.
package pikpak

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/pan"
)

const (
	userBase  = "https://user.mypikpak.com"
	apiBase   = "https://api-drive.mypikpak.com"
	clientID  = "YUMx5nI8ZU8Ap8pm"
	userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) " +
		"AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"
	maxBody = 16 << 20
)

// Client implements drive.Client for PikPak. File operations are not wired yet;
// only the account and QR login paths are implemented in this change.
type Client struct {
	http     *http.Client
	userBase string
	apiBase  string
	did      string
}

func New() *Client { return NewWithBases(userBase, apiBase) }

// NewWithBases allows tests to point the client at a local server.
func NewWithBases(userURL, apiURL string) *Client {
	return &Client{
		http:     &http.Client{Timeout: 35 * time.Second},
		userBase: userURL,
		apiBase:  apiURL,
		did:      newDeviceID(),
	}
}

func (c *Client) Close() {
	c.http.CloseIdleConnections()
}

func newDeviceID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return strings.Repeat("0", 32)
	}
	sum := md5.Sum(raw[:])
	return hex.EncodeToString(sum[:])
}

func (c *Client) request(ctx context.Context, method, address, token string, body any) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, reader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("accept", "*/*")
	req.Header.Set("content-type", "application/json")
	req.Header.Set("origin", "https://mypikpak.com")
	req.Header.Set("referer", "https://mypikpak.com/")
	req.Header.Set("user-agent", userAgent)
	req.Header.Set("x-device-id", c.did)
	if token != "" {
		req.Header.Set("authorization", "Bearer "+token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, domain.E(domain.KindUpstream, "PikPak 请求失败", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return 0, nil, domain.E(domain.KindUpstream, "读取 PikPak 响应失败", err)
	}
	return resp.StatusCode, raw, nil
}

func (c *Client) call(ctx context.Context, method, address, token string, body, out any) error {
	status, raw, err := c.request(ctx, method, address, token, body)
	if err != nil {
		return err
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return pan.ErrUnauthorized
	}
	if status < 200 || status >= 300 {
		return domain.E(domain.KindUpstream, fmt.Sprintf("PikPak 返回 HTTP %d%s", status, upstreamDetail(raw)), nil)
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return domain.E(domain.KindUpstream, "解析 PikPak 响应失败", err)
		}
	}
	return nil
}

func upstreamDetail(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var payload struct {
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
		Message          string `json:"message"`
	}
	if json.Unmarshal(raw, &payload) == nil {
		for _, value := range []string{payload.ErrorDescription, payload.Error, payload.Message} {
			if value = strings.TrimSpace(value); value != "" {
				return ": " + value
			}
		}
	}
	return ""
}

// DeviceLogin is the device authorization response behind the website's QR
// login. VerificationURIComplete is the URL the web client renders as a QR code.
type DeviceLogin struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	ExpiresIn               int64  `json:"expires_in"`
	Interval                int64  `json:"interval"`
	VerificationURI         string `json:"verification_url"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ShortURIComplete        string `json:"short_uri_complete"`
}

// BeginDeviceLogin starts the same device authorization flow as the official
// website.
func (c *Client) BeginDeviceLogin(ctx context.Context) (DeviceLogin, error) {
	var result DeviceLogin
	if err := c.call(ctx, http.MethodPost, c.userBase+"/v1/auth/device/code", "", map[string]string{
		"client_id": clientID,
		"scope":     "user",
	}, &result); err != nil {
		if errors.Is(err, pan.ErrUnauthorized) {
			return DeviceLogin{}, domain.E(domain.KindUpstream, "PikPak 登录请求被拒绝", nil)
		}
		return DeviceLogin{}, err
	}
	if result.DeviceCode == "" || result.VerificationURIComplete == "" && result.ShortURIComplete == "" {
		return DeviceLogin{}, domain.E(domain.KindUpstream, "PikPak 未返回扫码登录信息", nil)
	}
	return result, nil
}

// PollDeviceLogin performs one device authorization check. OAuth pending and
// slow_down responses are waiting states, not errors.
func (c *Client) PollDeviceLogin(ctx context.Context, deviceCode string) (pan.Tokens, pan.LoginState, error) {
	status, raw, err := c.request(ctx, http.MethodPost, c.userBase+"/v1/auth/token", "", map[string]string{
		"grant_type":  "urn:ietf:params:oauth:grant-type:device_code",
		"device_code": deviceCode,
		"client_id":   clientID,
	})
	if err != nil {
		return pan.Tokens{}, pan.LoginWaiting, err
	}
	var result struct {
		AccessToken      string `json:"access_token"`
		RefreshToken     string `json:"refresh_token"`
		ExpiresIn        int64  `json:"expires_in"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &result); err != nil && status >= 200 && status < 300 {
			return pan.Tokens{}, pan.LoginWaiting,
				domain.E(domain.KindUpstream, "解析 PikPak 登录响应失败", err)
		}
	}
	switch result.Error {
	case "authorization_pending", "slow_down":
		return pan.Tokens{}, pan.LoginWaiting, nil
	case "waiting_consent":
		return pan.Tokens{}, pan.LoginScanned, nil
	case "access_denied":
		return pan.Tokens{}, pan.LoginCanceled, nil
	case "expired_token", "invalid_grant":
		return pan.Tokens{}, pan.LoginExpired, nil
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return pan.Tokens{}, pan.LoginWaiting,
			domain.E(domain.KindUpstream, "PikPak 登录请求被拒绝", nil)
	}
	if status == http.StatusTooManyRequests {
		return pan.Tokens{}, pan.LoginWaiting,
			domain.E(domain.KindRateLimited, "PikPak 登录请求过于频繁，请稍后再试", nil)
	}
	if status < 200 || status >= 300 {
		detail := strings.TrimSpace(result.ErrorDescription)
		if detail == "" {
			detail = strings.TrimSpace(result.Error)
		}
		message := "PikPak 登录失败"
		if detail != "" {
			message += ": " + detail
		}
		return pan.Tokens{}, pan.LoginWaiting, domain.E(domain.KindUpstream, message, nil)
	}
	if result.AccessToken == "" {
		return pan.Tokens{}, pan.LoginWaiting,
			domain.E(domain.KindUpstream, "PikPak 登录未返回令牌", nil)
	}
	if result.RefreshToken == "" {
		return pan.Tokens{}, pan.LoginWaiting,
			domain.E(domain.KindUpstream, "PikPak 登录未返回刷新令牌", nil)
	}
	return tokensOf(result.AccessToken, result.RefreshToken, result.ExpiresIn), pan.LoginAuthorized, nil
}

// Account returns the signed-in profile and storage usage.
func (c *Client) Account(ctx context.Context, accessToken string) (pan.Account, error) {
	var me struct {
		Sub      string `json:"sub"`
		Name     string `json:"name"`
		Nickname string `json:"nickname"`
		Email    string `json:"email"`
		Picture  string `json:"picture"`
		Avatar   string `json:"avatar"`
	}
	if err := c.call(ctx, http.MethodGet, c.userBase+"/v1/user/me", accessToken, nil, &me); err != nil {
		return pan.Account{}, err
	}
	name := firstNonEmpty(me.Name, me.Nickname, me.Sub, me.Email)
	if me.Sub == "" {
		if me.Email == "" {
			return pan.Account{}, domain.E(domain.KindUpstream, "PikPak 账号响应缺少用户 ID", nil)
		}
		me.Sub = me.Email
	}
	account := pan.Account{
		ID:     me.Sub,
		Name:   name,
		Avatar: firstNonEmpty(me.Picture, me.Avatar),
	}
	space, err := c.space(ctx, accessToken)
	if err != nil {
		if errors.Is(err, pan.ErrUnauthorized) {
			return pan.Account{}, err
		}
		return account, nil
	}
	account.Space = space
	return account, nil
}

func (c *Client) space(ctx context.Context, accessToken string) (pan.AccountSpace, error) {
	var about struct {
		Quota struct {
			Limit flexInt64 `json:"limit"`
			Usage flexInt64 `json:"usage"`
		} `json:"quota"`
	}
	if err := c.call(ctx, http.MethodGet, c.apiBase+"/drive/v1/about?with_quotas=true", accessToken, nil, &about); err != nil {
		return pan.AccountSpace{}, err
	}
	total := int64(about.Quota.Limit)
	used := int64(about.Quota.Usage)
	if total < 0 {
		total = 0
	}
	if used < 0 {
		used = 0
	}
	remaining := total - used
	if remaining < 0 {
		remaining = 0
	}
	return pan.AccountSpace{
		Total:     pan.SpaceAmount{Bytes: total, Formatted: formatBytes(total)},
		Used:      pan.SpaceAmount{Bytes: used, Formatted: formatBytes(used)},
		Remaining: pan.SpaceAmount{Bytes: remaining, Formatted: formatBytes(remaining)},
	}, nil
}

// RefreshToken refreshes an expired access token.
func (c *Client) RefreshToken(ctx context.Context, refreshToken string) (pan.Tokens, error) {
	status, raw, err := c.request(ctx, http.MethodPost, c.userBase+"/v1/auth/token", "", map[string]string{
		"client_id":     clientID,
		"grant_type":    "refresh_token",
		"refresh_token": refreshToken,
	})
	if err != nil {
		return pan.Tokens{}, err
	}
	var result struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		Error        string `json:"error"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &result); err != nil {
			return pan.Tokens{}, domain.E(domain.KindUpstream, "解析 PikPak 刷新令牌响应失败", err)
		}
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden ||
		result.Error == "invalid_grant" || result.Error == "invalid_token" {
		return pan.Tokens{}, pan.ErrUnauthorized
	}
	if status < 200 || status >= 300 {
		return pan.Tokens{}, domain.E(domain.KindUpstream,
			fmt.Sprintf("PikPak 刷新令牌失败%s", upstreamDetail(raw)), nil)
	}
	if result.AccessToken == "" {
		return pan.Tokens{}, domain.E(domain.KindUpstream, "PikPak 刷新令牌未返回访问令牌", nil)
	}
	nextRefreshToken := result.RefreshToken
	if nextRefreshToken == "" {
		nextRefreshToken = refreshToken
	}
	return tokensOf(result.AccessToken, nextRefreshToken, result.ExpiresIn), nil
}

func tokensOf(accessToken, refreshToken string, expiresIn int64) pan.Tokens {
	tokens := pan.Tokens{AccessToken: accessToken, RefreshToken: refreshToken}
	if expiresIn > 0 {
		tokens.ExpiresAt = time.Now().Add(time.Duration(expiresIn) * time.Second)
	}
	return tokens
}

type flexInt64 int64

func (value *flexInt64) UnmarshalJSON(data []byte) error {
	text := strings.Trim(string(data), `"`)
	if text == "" || text == "null" {
		*value = 0
		return nil
	}
	number, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return err
	}
	*value = flexInt64(number)
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}

func formatBytes(bytes int64) string {
	if bytes <= 0 {
		return "0 B"
	}
	units := []string{"B", "KB", "MB", "GB", "TB", "PB"}
	value := float64(bytes)
	index := 0
	for value >= 1024 && index < len(units)-1 {
		value /= 1024
		index++
	}
	if index == 0 {
		return fmt.Sprintf("%d %s", bytes, units[index])
	}
	return fmt.Sprintf("%.1f %s", value, units[index])
}

// The remaining methods complete drive.Client. PikPak file operations are a
// later change; login and account binding deliberately stop here for now.

func (c *Client) BeginLogin(context.Context) (*pan.Login, error) {
	return nil, domain.E(domain.KindInvalid, "PikPak 使用扫码登录", nil)
}

func (c *Client) LoginStatus(context.Context, *pan.Login) (pan.LoginState, error) {
	return pan.LoginExpired, domain.E(domain.KindInvalid, "PikPak 使用扫码登录", nil)
}

func (c *Client) ExchangeToken(context.Context, *pan.Login) (pan.Tokens, error) {
	return pan.Tokens{}, domain.E(domain.KindInvalid, "PikPak 使用扫码登录", nil)
}

func (c *Client) List(context.Context, string, string, int, int) (pan.FilePage, error) {
	return pan.FilePage{}, domain.E(domain.KindInvalid, "PikPak 文件接口尚未接入", nil)
}

func (c *Client) Info(context.Context, string, string) (pan.FileInfo, error) {
	return pan.FileInfo{}, domain.E(domain.KindInvalid, "PikPak 文件接口尚未接入", nil)
}

func (c *Client) ReadMetadata(context.Context, string, string, int64) ([]byte, error) {
	return nil, domain.E(domain.KindInvalid, "PikPak 文件接口尚未接入", nil)
}

func (c *Client) AddOffline(context.Context, string, string, string) (string, error) {
	return "", domain.E(domain.KindInvalid, "PikPak 文件接口尚未接入", nil)
}

func (c *Client) RemoveOffline(context.Context, string, string) error {
	return domain.E(domain.KindInvalid, "PikPak 文件接口尚未接入", nil)
}

func (c *Client) OfflineTasks(context.Context, string, int) (pan.OfflinePage, error) {
	return pan.OfflinePage{}, domain.E(domain.KindInvalid, "PikPak 文件接口尚未接入", nil)
}

func (c *Client) PlayURL(context.Context, string, string, string) ([]pan.PlaySource, error) {
	return nil, domain.E(domain.KindInvalid, "PikPak 文件接口尚未接入", nil)
}

func (c *Client) DownloadURL(context.Context, string, string, string) (string, error) {
	return "", domain.E(domain.KindInvalid, "PikPak 文件接口尚未接入", nil)
}

func (c *Client) OpenMedia(context.Context, string, string, http.Header) (*http.Response, error) {
	return nil, domain.E(domain.KindInvalid, "PikPak 文件接口尚未接入", nil)
}
