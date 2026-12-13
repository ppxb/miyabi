// Package pikpak implements the PikPak client used by the storage provider.
// Login mirrors the official web client: the browser shows the URL returned by
// the OAuth device authorization endpoint as a QR code.
package pikpak

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/pan"
	"golang.org/x/sync/singleflight"
)

const (
	userBase    = "https://user.mypikpak.com"
	apiBase     = "https://api-drive.mypikpak.com"
	clientID    = "YUMx5nI8ZU8Ap8pm"
	clientVer   = "2.0.0"
	packageName = "mypikpak.com"
	userAgent   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) " +
		"AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"
)

const (
	listCacheTTL        = 30 * time.Second
	dirMetaTTL          = 5 * time.Minute
	maxListCacheEntries = 64
	maxDirMetaEntries   = 2048
	maxCaptchaEntries   = 128
)

// Client implements drive.Client for PikPak. Login, account lookup, directory
// listing, and file lookup are implemented; other file operations are not wired
// yet.
type Client struct {
	http     *http.Client
	media    *http.Client
	userBase string
	apiBase  string
	did      string

	mu        sync.Mutex
	lists     map[string]listCacheEntry
	dirs      map[string]dirCacheEntry
	listGroup singleflight.Group

	captchaMu    sync.Mutex
	captchas     map[string]captchaEntry
	captchaGroup singleflight.Group
}

type listCacheEntry struct {
	files     []pan.File
	fetchedAt time.Time
}

type dirCacheEntry struct {
	name      string
	parentID  string
	expiresAt time.Time
}

type captchaEntry struct {
	token     string
	expiresAt time.Time
}

var captchaSalts = []string{
	"C9qPpZLN8ucRTaTiUMWYS9cQvWOE",
	"+r6CQVxjzJV6LCV",
	"F",
	"pFJRC",
	"9WXYIDGrwTCz2OiVlgZa90qpECPD6olt",
	"/750aCr4lm/Sly/c",
	"RB+DT/gZCrbV",
	"",
	"CyLsf7hdkIRxRm215hl",
	"7xHvLi2tOYP0Y92b",
	"ZGTXXxu8E/MIWaEDB+Sm/",
	"1UI3",
	"E7fP5Pfijd+7K+t6Tg/NhuLq0eEUVChpJSkrKxpO",
	"ihtqpG6FMt65+Xk+tWUH2",
	"NhXXU9rg4XXdzo7u5o",
}

func md5Hex(text string) string {
	sum := md5.Sum([]byte(text))
	return hex.EncodeToString(sum[:])
}

func jwtSubject(token string) string {
	first := strings.IndexByte(token, '.')
	if first <= 0 {
		return ""
	}
	rest := token[first+1:]
	second := strings.IndexByte(rest, '.')
	if second <= 0 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(rest[:second])
	if err != nil {
		return ""
	}
	var claims struct {
		Sub string `json:"sub"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return ""
	}
	return strings.TrimSpace(claims.Sub)
}

func accountCacheKey(accessToken string) string {
	if sub := jwtSubject(accessToken); sub != "" {
		return "sub:" + sub
	}
	sum := sha256.Sum256([]byte(accessToken))
	return "tok:" + hex.EncodeToString(sum[:16])
}

func captchaSign(deviceID string) (timestamp, sign string) {
	timestamp = strconv.FormatInt(time.Now().UnixMilli(), 10)
	text := clientID + clientVer + packageName + deviceID + timestamp
	for _, salt := range captchaSalts {
		text = md5Hex(text + salt)
	}
	return timestamp, "1." + text
}

func New() *Client { return NewWithBases(userBase, apiBase) }

// NewWithBases allows tests to point the client at a local server.
func NewWithBases(userURL, apiURL string) *Client {
	api, media := pan.NewHTTPClients()
	return &Client{
		http:     api,
		media:    media,
		userBase: userURL,
		apiBase:  apiURL,
		did:      pan.NewDeviceID(),
		lists:    make(map[string]listCacheEntry),
		dirs:     make(map[string]dirCacheEntry),
		captchas: make(map[string]captchaEntry),
	}
}

func (c *Client) Close() {
	c.http.CloseIdleConnections()
	c.media.CloseIdleConnections()
}

func (c *Client) request(ctx context.Context, method, address, token string, body any) (int, []byte, error) {
	return c.requestWithHeaders(ctx, method, address, token, body, nil)
}

func (c *Client) requestWithHeaders(ctx context.Context, method, address, token string, body any, extra map[string]string) (int, []byte, error) {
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
	req.Header.Set("x-client-id", clientID)
	req.Header.Set("x-client-version", clientVer)
	req.Header.Set("x-device-id", c.did)
	for key, value := range extra {
		req.Header.Set(key, value)
	}
	if token != "" {
		req.Header.Set("authorization", "Bearer "+token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, domain.E(domain.KindUpstream, "PikPak 请求失败", err)
	}
	defer resp.Body.Close()
	raw, err := pan.ReadBody(resp.Body)
	if err != nil {
		return 0, nil, domain.E(domain.KindUpstream, "读取 PikPak 响应失败", err)
	}
	return resp.StatusCode, raw, nil
}

func (c *Client) call(ctx context.Context, method, address, token string, body, out any) error {
	return c.callWithHeaders(ctx, method, address, token, body, out, nil)
}

func (c *Client) callWithHeaders(ctx context.Context, method, address, token string, body, out any, extra map[string]string) error {
	status, raw, err := c.requestWithHeaders(ctx, method, address, token, body, extra)
	if err != nil {
		return err
	}
	if pan.IsAuthRejection(status) {
		return pan.ErrUnauthorized
	}
	if status == http.StatusTooManyRequests || pan.IsRateLimitMessage(string(raw)) {
		return pan.NewRateLimitError("PikPak 请求过于频繁，请稍后再试")
	}
	if status < 200 || status >= 300 {
		return domain.E(domain.KindUpstream, fmt.Sprintf("PikPak 返回 HTTP %d%s", status, pan.UpstreamDetail(raw)), nil)
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return domain.E(domain.KindUpstream, "解析 PikPak 响应失败", err)
		}
	}
	return nil
}

// callAPI adds the captcha token required by PikPak's drive endpoints.
func (c *Client) callAPI(ctx context.Context, method, address, token string, body, out any) error {
	action := method + ":" + requestPath(address)
	captcha, err := c.captchaToken(ctx, token, action)
	if err != nil {
		return err
	}
	return c.callWithHeaders(ctx, method, address, token, body, out, map[string]string{
		"x-captcha-token": captcha,
	})
}

func requestPath(address string) string {
	parsed, err := url.Parse(address)
	if err != nil {
		return address
	}
	return parsed.Path
}

func (c *Client) cachedCaptcha(key string, now time.Time) (string, bool) {
	c.captchaMu.Lock()
	defer c.captchaMu.Unlock()
	if entry, ok := c.captchas[key]; ok && now.Before(entry.expiresAt) {
		return entry.token, true
	}
	return "", false
}

func (c *Client) storeCaptcha(key string, entry captchaEntry, now time.Time) {
	c.captchaMu.Lock()
	defer c.captchaMu.Unlock()
	if _, exists := c.captchas[key]; !exists && len(c.captchas) >= maxCaptchaEntries {
		for k, existing := range c.captchas {
			if !now.Before(existing.expiresAt) {
				delete(c.captchas, k)
			}
		}
		if len(c.captchas) >= maxCaptchaEntries {
			var oldestKey string
			var oldestExp time.Time
			for k, existing := range c.captchas {
				if oldestKey == "" || existing.expiresAt.Before(oldestExp) {
					oldestKey = k
					oldestExp = existing.expiresAt
				}
			}
			if oldestKey != "" {
				delete(c.captchas, oldestKey)
			}
		}
	}
	c.captchas[key] = entry
}

func (c *Client) captchaToken(ctx context.Context, accessToken, action string) (string, error) {
	key := accountCacheKey(accessToken) + "|" + action
	if token, ok := c.cachedCaptcha(key, time.Now()); ok {
		return token, nil
	}

	userID := jwtSubject(accessToken)
	ch := c.captchaGroup.DoChan(key, func() (any, error) {
		now := time.Now()
		if token, ok := c.cachedCaptcha(key, now); ok {
			return token, nil
		}
		timestamp, sign := captchaSign(c.did)
		meta := map[string]string{
			"captcha_sign":   sign,
			"client_version": clientVer,
			"package_name":   packageName,
			"timestamp":      timestamp,
		}
		if userID != "" {
			meta["user_id"] = userID
		}
		status, raw, err := c.request(context.WithoutCancel(ctx), http.MethodPost, c.userBase+"/v1/shield/captcha/init", "", map[string]any{
			"action":    action,
			"client_id": clientID,
			"device_id": c.did,
			"meta":      meta,
		})
		if err != nil {
			return "", err
		}
		if pan.IsAuthRejection(status) {
			return "", pan.ErrUnauthorized
		}
		if status < 200 || status >= 300 {
			return "", domain.E(domain.KindUpstream, fmt.Sprintf("PikPak captcha 初始化失败 HTTP %d%s", status, pan.UpstreamDetail(raw)), nil)
		}
		var result struct {
			CaptchaToken string `json:"captcha_token"`
			ExpiresIn    int64  `json:"expires_in"`
		}
		if err := json.Unmarshal(raw, &result); err != nil {
			return "", domain.E(domain.KindUpstream, "解析 PikPak captcha 响应失败", err)
		}
		if result.CaptchaToken == "" {
			return "", domain.E(domain.KindUpstream, "PikPak captcha 未返回 token", nil)
		}
		lifetime := time.Duration(result.ExpiresIn) * time.Second
		if lifetime <= 0 {
			lifetime = 5 * time.Minute
		}
		if lifetime > 10*time.Second {
			lifetime -= 10 * time.Second
		}
		storedAt := time.Now()
		c.storeCaptcha(key, captchaEntry{token: result.CaptchaToken, expiresAt: storedAt.Add(lifetime)}, storedAt)
		return result.CaptchaToken, nil
	})
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return "", res.Err
		}
		return res.Val.(string), nil
	}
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
		Sub              string `json:"sub"`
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
			pan.NewRateLimitError("PikPak 登录请求过于频繁，请稍后再试")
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
	return pan.NewTokens(result.AccessToken, result.RefreshToken, result.ExpiresIn), pan.LoginAuthorized, nil
}

// userWire is the profile shape returned by /v1/user/me. Some PikPak web
// responses wrap it under data.value.data; Account accepts both shapes.
type userWire struct {
	Sub      string `json:"sub"`
	Name     string `json:"name"`
	Nickname string `json:"nickname"`
	Email    string `json:"email"`
	Picture  string `json:"picture"`
	Avatar   string `json:"avatar"`
}

// Account returns the signed-in profile and storage usage.
func (c *Client) Account(ctx context.Context, accessToken string) (pan.Account, error) {
	var raw json.RawMessage
	if err := c.call(ctx, http.MethodGet, c.userBase+"/v1/user/me", accessToken, nil, &raw); err != nil {
		return pan.Account{}, err
	}
	var me userWire
	if err := json.Unmarshal(raw, &me); err != nil {
		return pan.Account{}, domain.E(domain.KindUpstream, "解析 PikPak 账号响应失败", err)
	}
	if me.Sub == "" {
		var wrapped struct {
			Data struct {
				Value struct {
					Data userWire `json:"data"`
				} `json:"value"`
			} `json:"data"`
			Value struct {
				Data userWire `json:"data"`
			} `json:"value"`
		}
		if err := json.Unmarshal(raw, &wrapped); err != nil {
			return pan.Account{}, domain.E(domain.KindUpstream, "解析 PikPak 账号响应失败", err)
		}
		if wrapped.Data.Value.Data.Sub != "" {
			me = wrapped.Data.Value.Data
		} else if wrapped.Value.Data.Sub != "" {
			me = wrapped.Value.Data
		}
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

type quotaWire struct {
	Limit flexInt64 `json:"limit"`
	Usage flexInt64 `json:"usage"`
}

func (q quotaWire) empty() bool {
	return q.Limit == 0 && q.Usage == 0
}

type aboutWire struct {
	Quota quotaWire `json:"quota"`
	Data  struct {
		Value struct {
			Quota quotaWire `json:"quota"`
		} `json:"value"`
	} `json:"data"`
	Value struct {
		Quota quotaWire `json:"quota"`
	} `json:"value"`
}

func (c *Client) readQuota(ctx context.Context, accessToken, address string) (quotaWire, error) {
	var about aboutWire
	if err := c.callAPI(ctx, http.MethodGet, address, accessToken, nil, &about); err != nil {
		return quotaWire{}, err
	}
	quota := about.Quota
	if quota.empty() {
		if !about.Data.Value.Quota.empty() {
			quota = about.Data.Value.Quota
		} else if !about.Value.Quota.empty() {
			quota = about.Value.Quota
		}
	}
	return quota, nil
}

func (c *Client) space(ctx context.Context, accessToken string) (pan.AccountSpace, error) {
	quota, err := c.readQuota(ctx, accessToken, c.apiBase+"/drive/v1/about?with_quotas=true")
	if err != nil || quota.empty() {
		fallback, fallbackErr := c.readQuota(ctx, accessToken, c.apiBase+"/drive/v1/about")
		if fallbackErr == nil && !fallback.empty() {
			quota, err = fallback, nil
		} else if err != nil {
			err = fallbackErr
		}
	}
	if err != nil {
		return pan.AccountSpace{}, err
	}
	total := int64(quota.Limit)
	used := int64(quota.Usage)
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
		Total:     pan.SpaceAmount{Bytes: total, Formatted: pan.FormatBytes(total)},
		Used:      pan.SpaceAmount{Bytes: used, Formatted: pan.FormatBytes(used)},
		Remaining: pan.SpaceAmount{Bytes: remaining, Formatted: pan.FormatBytes(remaining)},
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
		Sub          string `json:"sub"`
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
	if status == http.StatusTooManyRequests || pan.IsRateLimitMessage(string(raw)) {
		return pan.Tokens{}, pan.NewRateLimitError("PikPak 刷新令牌请求过于频繁，请稍后再试")
	}
	if status < 200 || status >= 300 {
		return pan.Tokens{}, domain.E(domain.KindUpstream,
			fmt.Sprintf("PikPak 刷新令牌失败%s", pan.UpstreamDetail(raw)), nil)
	}
	if result.AccessToken == "" {
		return pan.Tokens{}, domain.E(domain.KindUpstream, "PikPak 刷新令牌未返回访问令牌", nil)
	}
	nextRefreshToken := result.RefreshToken
	if nextRefreshToken == "" {
		nextRefreshToken = refreshToken
	}
	return pan.NewTokens(result.AccessToken, nextRefreshToken, result.ExpiresIn), nil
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

type fileWire struct {
	ID             string    `json:"id"`
	ParentID       string    `json:"parent_id"`
	Name           string    `json:"name"`
	Kind           string    `json:"kind"`
	Size           flexInt64 `json:"size"`
	Hash           string    `json:"hash"`
	WebContentLink string    `json:"web_content_link"`
	Links          struct {
		ApplicationOctetStream struct {
			URL string `json:"url"`
		} `json:"application/octet-stream"`
	} `json:"links"`
	Medias []struct {
		Link struct {
			URL string `json:"url"`
		} `json:"link"`
		Video struct {
			Height int `json:"height"`
		} `json:"video"`
		ResolutionName string `json:"resolution_name"`
		IsOrigin       bool   `json:"is_origin"`
	} `json:"medias"`
}

func (item fileWire) panFile() pan.File {
	isDirectory := strings.Contains(item.Kind, "folder")
	return pan.File{
		ID:          item.ID,
		ParentID:    item.ParentID,
		Name:        item.Name,
		IsDirectory: isDirectory,
		Size:        int64(item.Size),
		PickCode:    item.ID,
		SHA1:        item.Hash,
		GCID:        item.Hash,
	}
}

type fileListWire struct {
	Files         []fileWire `json:"files"`
	NextPageToken string     `json:"next_page_token"`
}

func (c *Client) List(ctx context.Context, accessToken, directoryID string, offset, limit int) (pan.FilePage, error) {
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = 100
	}
	acctKey := accountCacheKey(accessToken)
	if offset == 0 && limit == 1 {
		if files, ok := c.cachedList(acctKey, directoryID); ok {
			return c.slicePage(acctKey, directoryID, files, 0, 1), nil
		}
		return c.listFirstEntry(ctx, accessToken, acctKey, directoryID)
	}
	files, err := c.listFiles(ctx, accessToken, acctKey, directoryID)
	if err != nil {
		return pan.FilePage{}, err
	}
	return c.slicePage(acctKey, directoryID, files, offset, limit), nil
}

func (c *Client) slicePage(acctKey, directoryID string, files []pan.File, offset, limit int) pan.FilePage {
	total := len(files)
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	pageFiles := make([]pan.File, end-offset)
	copy(pageFiles, files[offset:end])
	return pan.FilePage{
		Files:   pageFiles,
		Path:    c.pathFor(acctKey, directoryID),
		Total:   total,
		HasMore: end < total,
	}
}

func (c *Client) listFirstEntry(ctx context.Context, accessToken, acctKey, directoryID string) (pan.FilePage, error) {
	if err := c.ensureDirectory(ctx, accessToken, acctKey, directoryID); err != nil {
		return pan.FilePage{}, err
	}
	parentID := normalizeParentID(directoryID)
	params := buildListParams(parentID, 1, "")
	var result fileListWire
	if err := c.callAPI(ctx, http.MethodGet, c.apiBase+"/drive/v1/files?"+params.Encode(), accessToken, nil, &result); err != nil {
		return pan.FilePage{}, err
	}
	files := make([]pan.File, 0, len(result.Files))
	for _, item := range result.Files {
		file := item.panFile()
		files = append(files, file)
		if file.IsDirectory {
			c.rememberDirectory(acctKey, file.ID, file.ParentID, file.Name)
		}
	}
	return pan.FilePage{
		Files:   files,
		Path:    c.pathFor(acctKey, directoryID),
		Total:   len(files),
		HasMore: result.NextPageToken != "",
	}, nil
}

// errFileNotFound classifies a missing PikPak file while remaining detectable
// as pan.ErrNotFound by cross-provider callers.
var errFileNotFound = domain.E(domain.KindNotFound, "PikPak 文件不存在", pan.ErrNotFound)

func (c *Client) getFile(ctx context.Context, accessToken, fileID string) (fileWire, error) {
	var item fileWire
	if err := c.callAPI(ctx, http.MethodGet, c.apiBase+"/drive/v1/files/"+url.PathEscape(fileID), accessToken, nil, &item); err != nil {
		return fileWire{}, err
	}
	if item.ID == "" {
		return fileWire{}, errFileNotFound
	}
	return item, nil
}

func (c *Client) Info(ctx context.Context, accessToken, fileID string) (pan.FileInfo, error) {
	item, err := c.getFile(ctx, accessToken, fileID)
	if err != nil {
		return pan.FileInfo{}, err
	}
	acctKey := accountCacheKey(accessToken)
	if err := c.ensureDirectory(ctx, accessToken, acctKey, item.ParentID); err != nil {
		return pan.FileInfo{}, err
	}
	file := item.panFile()
	return pan.FileInfo{File: file, Path: c.pathFor(acctKey, file.ParentID)}, nil
}

func normalizeParentID(directoryID string) string {
	if directoryID == "0" || directoryID == "root" {
		return ""
	}
	return directoryID
}

func buildListParams(parentID string, limit int, pageToken string) url.Values {
	params := url.Values{}
	if parentID != "" {
		params.Set("parent_id", parentID)
	}
	params.Set("limit", strconv.Itoa(limit))
	params.Set("thumbnail_size", "SIZE_MEDIUM")
	params.Set("with_audit", "true")
	params.Set("filters", `{"phase":{"eq":"PHASE_TYPE_COMPLETE"},"trashed":{"eq":false}}`)
	if pageToken != "" {
		params.Set("page_token", pageToken)
	}
	return params
}

func (c *Client) cachedList(acctKey, directoryID string) ([]pan.File, bool) {
	key := acctKey + "|" + directoryID
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.lists[key]
	if !ok || time.Since(entry.fetchedAt) >= listCacheTTL {
		return nil, false
	}
	return entry.files, true
}

func (c *Client) storeList(key string, files []pan.File, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.lists[key]; !exists && len(c.lists) >= maxListCacheEntries {
		for k, existing := range c.lists {
			if now.Sub(existing.fetchedAt) >= listCacheTTL {
				delete(c.lists, k)
			}
		}
		if len(c.lists) >= maxListCacheEntries {
			var oldestKey string
			var oldestFetched time.Time
			for k, existing := range c.lists {
				if oldestKey == "" || existing.fetchedAt.Before(oldestFetched) {
					oldestKey = k
					oldestFetched = existing.fetchedAt
				}
			}
			if oldestKey != "" {
				delete(c.lists, oldestKey)
			}
		}
	}
	c.lists[key] = listCacheEntry{files: files, fetchedAt: now}
}

func (c *Client) listFiles(ctx context.Context, accessToken, acctKey, directoryID string) ([]pan.File, error) {
	if err := c.ensureDirectory(ctx, accessToken, acctKey, directoryID); err != nil {
		return nil, err
	}
	if files, ok := c.cachedList(acctKey, directoryID); ok {
		return files, nil
	}
	key := acctKey + "|" + directoryID
	ch := c.listGroup.DoChan(key, func() (any, error) {
		if files, ok := c.cachedList(acctKey, directoryID); ok {
			return files, nil
		}
		bgCtx := context.WithoutCancel(ctx)
		parentID := normalizeParentID(directoryID)
		files := make([]pan.File, 0)
		pageToken := ""
		completed := false
		for page := 0; page < 1000; page++ {
			params := buildListParams(parentID, 500, pageToken)
			var result fileListWire
			if err := c.callAPI(bgCtx, http.MethodGet, c.apiBase+"/drive/v1/files?"+params.Encode(), accessToken, nil, &result); err != nil {
				return nil, err
			}
			for _, item := range result.Files {
				file := item.panFile()
				files = append(files, file)
				if file.IsDirectory {
					c.rememberDirectory(acctKey, file.ID, file.ParentID, file.Name)
				}
			}
			if result.NextPageToken == "" {
				completed = true
				break
			}
			if result.NextPageToken == pageToken {
				return nil, domain.E(domain.KindUpstream, "PikPak 文件列表分页异常", nil)
			}
			pageToken = result.NextPageToken
		}
		if !completed {
			return nil, domain.E(domain.KindUpstream, "PikPak 文件列表分页过多", nil)
		}
		c.storeList(key, files, time.Now())
		return files, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Val.([]pan.File), nil
	}
}

func (c *Client) ensureDirectory(ctx context.Context, accessToken, acctKey, directoryID string) error {
	if directoryID == "" || directoryID == "0" || directoryID == "root" {
		return nil
	}
	now := time.Now()
	c.mu.Lock()
	entry, ok := c.dirs[acctKey+"|"+directoryID]
	c.mu.Unlock()
	if ok && now.Before(entry.expiresAt) {
		if entry.parentID == directoryID {
			return nil
		}
		return c.ensureDirectory(ctx, accessToken, acctKey, entry.parentID)
	}
	var item fileWire
	if err := c.callAPI(ctx, http.MethodGet, c.apiBase+"/drive/v1/files/"+url.PathEscape(directoryID), accessToken, nil, &item); err != nil {
		return err
	}
	if item.ID == "" {
		return domain.E(domain.KindNotFound, "PikPak 目录不存在", nil)
	}
	if !strings.Contains(item.Kind, "folder") {
		return domain.E(domain.KindInvalid, "PikPak 目标不是目录", nil)
	}
	c.rememberDirectory(acctKey, item.ID, item.ParentID, item.Name)
	return c.ensureDirectory(ctx, accessToken, acctKey, item.ParentID)
}

func (c *Client) rememberDirectory(acctKey, id, parentID, name string) {
	now := time.Now()
	key := acctKey + "|" + id
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.dirs[key]; !exists && len(c.dirs) >= maxDirMetaEntries {
		for k, existing := range c.dirs {
			if !now.Before(existing.expiresAt) {
				delete(c.dirs, k)
			}
		}
		if len(c.dirs) >= maxDirMetaEntries {
			var oldestKey string
			var oldestExp time.Time
			for k, existing := range c.dirs {
				if oldestKey == "" || existing.expiresAt.Before(oldestExp) {
					oldestKey = k
					oldestExp = existing.expiresAt
				}
			}
			if oldestKey != "" {
				delete(c.dirs, oldestKey)
			}
		}
	}
	c.dirs[key] = dirCacheEntry{name: name, parentID: parentID, expiresAt: now.Add(dirMetaTTL)}
}

func (c *Client) pathFor(acctKey, directoryID string) []pan.Directory {
	root := pan.Directory{ID: "0", Name: "PikPak"}
	if directoryID == "" || directoryID == "0" || directoryID == "root" {
		return []pan.Directory{root}
	}
	chain := make([]pan.Directory, 0, 4)
	current := directoryID
	c.mu.Lock()
	for depth := 0; depth < 32 && current != "" && current != "0" && current != "root"; depth++ {
		entry := c.dirs[acctKey+"|"+current]
		name := entry.name
		if name == "" {
			name = "PikPak"
		}
		chain = append([]pan.Directory{{ID: current, Name: name}}, chain...)
		current = entry.parentID
	}
	c.mu.Unlock()
	return append([]pan.Directory{root}, chain...)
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

func (c *Client) ReadMetadata(ctx context.Context, accessToken, pickCode string, limit int64) ([]byte, error) {
	address, err := c.DownloadURL(ctx, accessToken, pickCode, "")
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 2 << 20
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("range", fmt.Sprintf("bytes=0-%d", limit-1))
	req.Header.Set("user-agent", pan.MediaUserAgent)
	resp, err := c.media.Do(req)
	if err != nil {
		return nil, domain.E(domain.KindUpstream, "读取 PikPak 文件失败", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return nil, domain.E(domain.KindUpstream, fmt.Sprintf("读取 PikPak 文件返回 HTTP %d", resp.StatusCode), nil)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, domain.E(domain.KindUpstream, "读取 PikPak 文件内容失败", err)
	}
	return body, nil
}

func (c *Client) AddOffline(ctx context.Context, accessToken, uri, directoryID string) (string, error) {
	hash, ok := pikpakMagnetHash(uri)
	if !ok {
		return "", domain.E(domain.KindInvalid, "不是有效的磁力链", nil)
	}
	if directoryID == "0" {
		directoryID = ""
	}
	body := map[string]any{
		"kind":        "drive#file",
		"name":        "",
		"parent_id":   directoryID,
		"upload_type": "UPLOAD_TYPE_URL",
		"url":         map[string]string{"url": uri},
		"folder_type": "DOWNLOAD",
	}
	if directoryID != "" {
		body["folder_type"] = ""
	}
	var result struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
		File struct {
			ID string `json:"id"`
		} `json:"file"`
	}
	if err := c.callAPI(ctx, http.MethodPost, c.apiBase+"/drive/v1/files", accessToken, body, &result); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "exist") {
			return "", pan.ErrOfflineExists
		}
		return "", err
	}
	if result.Task.ID == "" && result.File.ID == "" {
		return "", domain.E(domain.KindUpstream, "PikPak 未返回离线任务", nil)
	}
	return hash, nil
}

func (c *Client) RemoveOffline(ctx context.Context, accessToken, hash string) error {
	tasks, err := c.offlineTasks(ctx, accessToken)
	if err != nil {
		return err
	}
	for _, task := range tasks {
		if !strings.EqualFold(task.Hash, hash) {
			continue
		}
		params := url.Values{}
		params.Set("task_ids", task.ID)
		params.Set("delete_files", "false")
		return c.callAPI(ctx, http.MethodDelete, c.apiBase+"/drive/v1/tasks?"+params.Encode(), accessToken, nil, nil)
	}
	return nil
}

func (c *Client) OfflineTasks(ctx context.Context, accessToken string, page int) (pan.OfflinePage, error) {
	if page > 1 {
		return pan.OfflinePage{PageCount: 1}, nil
	}
	tasks, err := c.offlineTasks(ctx, accessToken)
	if err != nil {
		return pan.OfflinePage{}, err
	}
	result := pan.OfflinePage{PageCount: 1, Tasks: make([]pan.OfflineTask, 0, len(tasks))}
	for _, task := range tasks {
		if task.Hash == "" {
			continue
		}
		result.Tasks = append(result.Tasks, pan.OfflineTask{
			Hash:        task.Hash,
			Status:      task.Status,
			Progress:    task.Progress,
			RawProgress: float64(task.Progress),
			FileID:      task.FileID,
			DirectoryID: task.DirectoryID,
		})
	}
	return result, nil
}

type pikpakOfflineTask struct {
	ID          string
	Hash        string
	Status      int
	Progress    int
	FileID      string
	DirectoryID string
}

func (c *Client) offlineTasks(ctx context.Context, accessToken string) ([]pikpakOfflineTask, error) {
	var all []pikpakOfflineTask
	pageToken := ""
	for page := 0; page < 1000; page++ {
		params := url.Values{}
		params.Set("type", "offline")
		params.Set("limit", "100")
		params.Set("thumbnail_size", "SIZE_SMALL")
		params.Set("with", "reference_resource")
		params.Set("filters", `{"phase":{"in":"PHASE_TYPE_RUNNING,PHASE_TYPE_PENDING,PHASE_TYPE_COMPLETE,PHASE_TYPE_ERROR"}}`)
		if pageToken != "" {
			params.Set("page_token", pageToken)
		}
		var result struct {
			Tasks []struct {
				ID       string `json:"id"`
				Phase    string `json:"phase"`
				Progress int    `json:"progress"`
				FileID   string `json:"file_id"`
				Params   struct {
					URL string `json:"url"`
				} `json:"params"`
				ReferenceResource struct {
					ParentID string `json:"parent_id"`
				} `json:"reference_resource"`
			} `json:"tasks"`
			NextPageToken string `json:"next_page_token"`
		}
		if err := c.callAPI(ctx, http.MethodGet, c.apiBase+"/drive/v1/tasks?"+params.Encode(), accessToken, nil, &result); err != nil {
			return nil, err
		}
		for _, item := range result.Tasks {
			hash, _ := pikpakMagnetHash(item.Params.URL)
			all = append(all, pikpakOfflineTask{
				ID: item.ID, Hash: hash, Status: offlineStatus(item.Phase),
				Progress: clampPercent(item.Progress), FileID: item.FileID,
				DirectoryID: item.ReferenceResource.ParentID,
			})
		}
		if result.NextPageToken == "" {
			break
		}
		if result.NextPageToken == pageToken {
			return nil, domain.E(domain.KindUpstream, "PikPak 离线任务分页异常", nil)
		}
		pageToken = result.NextPageToken
	}
	return all, nil
}

func offlineStatus(phase string) int {
	switch phase {
	case "PHASE_TYPE_PENDING":
		return pan.OfflineStatusWaiting
	case "PHASE_TYPE_RUNNING":
		return pan.OfflineStatusRunning
	case "PHASE_TYPE_COMPLETE":
		return pan.OfflineStatusDone
	default:
		return pan.OfflineStatusFailed
	}
}

func clampPercent(progress int) int {
	if progress < 0 {
		return 0
	}
	if progress > 100 {
		return 100
	}
	return progress
}

func pikpakMagnetHash(raw string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(raw))
	index := strings.Index(lower, "btih:")
	if index < 0 {
		return "", false
	}
	hash := lower[index+len("btih:"):]
	if end := strings.IndexAny(hash, "&?#"); end >= 0 {
		hash = hash[:end]
	}
	if len(hash) != 40 {
		return "", false
	}
	for _, char := range hash {
		if char < '0' || char > '9' && char < 'a' || char > 'f' {
			return "", false
		}
	}
	return strings.ToUpper(hash), true
}

func (c *Client) PlayURL(ctx context.Context, accessToken, pickCode, _ string) ([]pan.PlaySource, error) {
	item, err := c.getFile(ctx, accessToken, pickCode)
	if err != nil {
		return nil, err
	}
	sources := make([]pan.PlaySource, 0, len(item.Medias))
	for _, media := range item.Medias {
		if media.Link.URL == "" || media.Video.Height <= 0 {
			continue
		}
		sources = append(sources, pan.PlaySource{
			URL:        media.Link.URL,
			Height:     media.Video.Height,
			Definition: media.Video.Height,
		})
	}
	if len(sources) == 0 {
		return nil, pan.ErrTranscodeUnavailable
	}
	return sources, nil
}

func (c *Client) DownloadURL(ctx context.Context, accessToken, pickCode, _ string) (string, error) {
	item, err := c.getFile(ctx, accessToken, pickCode)
	if err != nil {
		return "", err
	}
	address := item.WebContentLink
	if address == "" {
		address = item.Links.ApplicationOctetStream.URL
	}
	if address == "" {
		for _, media := range item.Medias {
			if media.Link.URL != "" {
				address = media.Link.URL
				break
			}
		}
	}
	if address == "" {
		return "", pan.ErrDownloadUnavailable
	}
	return address, nil
}

func (c *Client) OpenMedia(ctx context.Context, method, address string, headers http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, address, nil)
	if err != nil {
		return nil, err
	}
	for key, values := range headers {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	if req.Header.Get("user-agent") == "" {
		req.Header.Set("user-agent", pan.MediaUserAgent)
	}
	return c.media.Do(req)
}
