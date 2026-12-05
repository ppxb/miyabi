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
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/pan"
)

const (
	userBase  = "https://user.mypikpak.com"
	apiBase   = "https://api-drive.mypikpak.com"
	clientID  = "YUMx5nI8ZU8Ap8pm"
	clientVer = "1.0.0"
	userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) " +
		"AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"
	maxBody = 16 << 20
)

const listCacheTTL = 30 * time.Second

// Client implements drive.Client for PikPak. Login, account lookup, directory
// listing, and file lookup are implemented; other file operations are not wired
// yet.
type Client struct {
	http     *http.Client
	userBase string
	apiBase  string
	did      string

	mu         sync.Mutex
	lists      map[string]listCacheEntry
	dirNames   map[string]string
	dirParents map[string]string
}

type listCacheEntry struct {
	files     []pan.File
	fetchedAt time.Time
}

func New() *Client { return NewWithBases(userBase, apiBase) }

// NewWithBases allows tests to point the client at a local server.
func NewWithBases(userURL, apiURL string) *Client {
	return &Client{
		http:       &http.Client{Timeout: 35 * time.Second},
		userBase:   userURL,
		apiBase:    apiURL,
		did:        newDeviceID(),
		lists:      make(map[string]listCacheEntry),
		dirNames:   make(map[string]string),
		dirParents: make(map[string]string),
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
	req.Header.Set("x-client-id", clientID)
	req.Header.Set("x-client-version", clientVer)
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

func (c *Client) space(ctx context.Context, accessToken string) (pan.AccountSpace, error) {
	var about struct {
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
	if err := c.call(ctx, http.MethodGet, c.apiBase+"/drive/v1/about", accessToken, nil, &about); err != nil {
		return pan.AccountSpace{}, err
	}
	quota := about.Quota
	if quota.empty() {
		if !about.Data.Value.Quota.empty() {
			quota = about.Data.Value.Quota
		} else if !about.Value.Quota.empty() {
			quota = about.Value.Quota
		}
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

type fileWire struct {
	ID       string    `json:"id"`
	ParentID string    `json:"parent_id"`
	Name     string    `json:"name"`
	Kind     string    `json:"kind"`
	Size     flexInt64 `json:"size"`
	Hash     string    `json:"hash"`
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
	files, err := c.listFiles(ctx, accessToken, directoryID)
	if err != nil {
		return pan.FilePage{}, err
	}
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
		Path:    c.pathFor(directoryID),
		Total:   total,
		HasMore: end < total,
	}, nil
}

func (c *Client) Info(ctx context.Context, accessToken, fileID string) (pan.FileInfo, error) {
	var item fileWire
	if err := c.call(ctx, http.MethodGet, c.apiBase+"/drive/v1/files/"+url.PathEscape(fileID), accessToken, nil, &item); err != nil {
		return pan.FileInfo{}, err
	}
	if item.ID == "" {
		return pan.FileInfo{}, domain.E(domain.KindNotFound, "PikPak 文件不存在", nil)
	}
	if err := c.ensureDirectory(ctx, accessToken, item.ParentID); err != nil {
		return pan.FileInfo{}, err
	}
	file := item.panFile()
	return pan.FileInfo{File: file, Path: c.pathFor(file.ParentID)}, nil
}

func (c *Client) listFiles(ctx context.Context, accessToken, directoryID string) ([]pan.File, error) {
	if err := c.ensureDirectory(ctx, accessToken, directoryID); err != nil {
		return nil, err
	}
	key := accessToken + "|" + directoryID
	c.mu.Lock()
	entry, cached := c.lists[key]
	c.mu.Unlock()
	if cached && time.Since(entry.fetchedAt) < listCacheTTL {
		return entry.files, nil
	}

	parentID := directoryID
	if parentID == "0" || parentID == "root" {
		parentID = ""
	}
	files := make([]pan.File, 0)
	pageToken := ""
	completed := false
	for page := 0; page < 1000; page++ {
		params := url.Values{}
		if parentID != "" {
			params.Set("parent_id", parentID)
		}
		params.Set("limit", "500")
		params.Set("thumbnail_size", "SIZE_MEDIUM")
		params.Set("with_audit", "true")
		params.Set("filters", `{"phase":{"eq":"PHASE_TYPE_COMPLETE"},"trashed":{"eq":false}}`)
		if pageToken != "" {
			params.Set("page_token", pageToken)
		}
		var result fileListWire
		if err := c.call(ctx, http.MethodGet, c.apiBase+"/drive/v1/files?"+params.Encode(), accessToken, nil, &result); err != nil {
			return nil, err
		}
		for _, item := range result.Files {
			file := item.panFile()
			files = append(files, file)
			if file.IsDirectory {
				c.rememberDirectory(file.ID, file.ParentID, file.Name)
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

	c.mu.Lock()
	c.lists[key] = listCacheEntry{files: files, fetchedAt: time.Now()}
	c.mu.Unlock()
	return files, nil
}

func (c *Client) ensureDirectory(ctx context.Context, accessToken, directoryID string) error {
	if directoryID == "" || directoryID == "0" || directoryID == "root" {
		return nil
	}
	c.mu.Lock()
	_, nameKnown := c.dirNames[directoryID]
	_, parentKnown := c.dirParents[directoryID]
	c.mu.Unlock()
	if nameKnown && parentKnown {
		return nil
	}
	var item fileWire
	if err := c.call(ctx, http.MethodGet, c.apiBase+"/drive/v1/files/"+url.PathEscape(directoryID), accessToken, nil, &item); err != nil {
		return err
	}
	if item.ID == "" {
		return domain.E(domain.KindNotFound, "PikPak 目录不存在", nil)
	}
	if !strings.Contains(item.Kind, "folder") {
		return domain.E(domain.KindInvalid, "PikPak 目标不是目录", nil)
	}
	c.rememberDirectory(item.ID, item.ParentID, item.Name)
	return c.ensureDirectory(ctx, accessToken, item.ParentID)
}

func (c *Client) rememberDirectory(id, parentID, name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dirNames[id] = name
	c.dirParents[id] = parentID
}

func (c *Client) pathFor(directoryID string) []pan.Directory {
	root := pan.Directory{ID: "0", Name: "PikPak"}
	if directoryID == "" || directoryID == "0" || directoryID == "root" {
		return []pan.Directory{root}
	}
	chain := make([]pan.Directory, 0, 4)
	current := directoryID
	for depth := 0; depth < 32 && current != "" && current != "0" && current != "root"; depth++ {
		c.mu.Lock()
		name := c.dirNames[current]
		parent := c.dirParents[current]
		c.mu.Unlock()
		if name == "" {
			name = "PikPak"
		}
		chain = append([]pan.Directory{{ID: current, Name: name}}, chain...)
		current = parent
	}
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
