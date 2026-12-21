// Package guangya implements the private Guangya (光鸭云盘) client used by the
// storage provider. It intentionally mirrors the web client: login is SMS based
// and business requests use a browser device identity.
package guangya

import (
	"bytes"
	"container/list"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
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
	accountBase = "https://account.guangyapan.com"
	apiBase     = "https://api.guangyapan.com"
	clientID    = "aMe-8VSlkrbQXpUR"
	userAgent   = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) " +
		"AppleWebKit/537.36 (KHTML, like Gecko) Chrome/147.0.0.0 Safari/537.36"
)

// Client implements drive.Client for Guangya. PickCode is used as an opaque
// file handle: Guangya sets it to the file id because its APIs are id-based.
type Client struct {
	http        *http.Client
	media       *http.Client
	did         string
	accountBase string
	apiBase     string

	mu        sync.Mutex
	names     map[string]*list.Element
	nameOrder *list.List
	gcids     map[string]*list.Element
	gcidOrder *list.List
	lookups   singleflight.Group
}

const (
	nameCacheLimit = 1024
	nameCacheTTL   = 5 * time.Minute

	gcidCacheLimit = 1024
	gcidCacheTTL   = 24 * time.Hour
)

type nameCacheEntry struct {
	key          string
	name         string
	parents      string
	parentsKnown bool
	directory    bool
	expiresAt    time.Time
}

type gcidCacheEntry struct {
	key       string
	gcid      string
	expiresAt time.Time
}

// IDs are local to an account. Use a fixed-size prefix so neither the cache
// nor the in-flight lookup group retains credentials.
func directoryScope(accessToken string) string {
	digest := sha256.Sum256([]byte(accessToken))
	return string(digest[:])
}

// New creates the production Guangya client. Both HTTP clients connect
// directly, ignoring the upstream proxy setting, like 115.
func New() *Client { return NewWithBases(accountBase, apiBase) }

// NewWithBases allows tests to point the client at a local server.
func NewWithBases(accountURL, apiURL string) *Client {
	api, media := pan.NewHTTPClients(nil)
	return &Client{
		http:        api,
		media:       media,
		did:         pan.NewDeviceID(),
		accountBase: accountURL,
		apiBase:     apiURL,
		names:       make(map[string]*list.Element),
		nameOrder:   list.New(),
		gcids:       make(map[string]*list.Element),
		gcidOrder:   list.New(),
	}
}

func (c *Client) Close() {
	c.http.CloseIdleConnections()
	c.media.CloseIdleConnections()
}

type envelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

type apiError struct {
	code int
	msg  string
}

func (e *apiError) Error() string { return fmt.Sprintf("guangya error %d: %s", e.code, e.msg) }

func (e *apiError) PublicMessage() string { return e.msg }

func (e *apiError) Retryable() bool { return pan.IsRateLimitMessage(e.msg) }

func (e *apiError) RetryWait() time.Duration {
	return pan.RateLimitWait(e.msg)
}

func (e *apiError) DomainKind() domain.Kind { return pan.APIErrorKind(e) }

func (e *apiError) Is(target error) bool {
	switch target {
	case pan.ErrUnauthorized:
		return e.code == 117 || e.code == 401
	case pan.ErrNotFound:
		return e.code == 146 || e.code == 149
	case pan.ErrDownloadUnavailable:
		return e.code == 254
	case pan.ErrOfflineExists:
		msg := strings.ToLower(e.msg)
		return e.code == 10008 || strings.Contains(msg, "已存在") ||
			strings.Contains(msg, "exist") || strings.Contains(msg, "duplicate")
	default:
		return false
	}
}

func (e *envelope) err() error {
	if e == nil || e.Code == 0 {
		return nil
	}
	if pan.IsRateLimitMessage(e.Msg) {
		return pan.NewRateLimitError(e.Msg)
	}
	return &apiError{code: e.Code, msg: e.Msg}
}

// statusError keeps the upstream response message while exposing retry
// metadata, so a long Retry-After can be scheduled instead of waited inline.
type statusError struct {
	message       string
	publicMessage string
	status        int
	retryAfter    time.Duration
}

func (e *statusError) Error() string { return e.message }
func (e *statusError) PublicMessage() string {
	if e.publicMessage != "" {
		return e.publicMessage
	}
	return e.message
}
func (e *statusError) DomainKind() domain.Kind { return domain.KindUpstream }
func (e *statusError) Retryable() bool {
	return e.status == http.StatusRequestTimeout || e.status == http.StatusTooManyRequests ||
		e.status >= 500 && e.status < 600
}
func (e *statusError) RetryWait() time.Duration {
	if e.status == http.StatusTooManyRequests && e.retryAfter <= 0 {
		return pan.RateLimitCooldown
	}
	return e.retryAfter
}

func (c *Client) do(ctx context.Context, method, address string, headers map[string]string, body any) (int, []byte, time.Duration, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, nil, 0, err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, reader)
	if err != nil {
		return 0, nil, 0, err
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	if body != nil {
		req.Header.Set("content-type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, 0, domain.E(domain.KindUpstream, "光鸭请求失败", err)
	}
	defer resp.Body.Close()
	raw, err := pan.ReadBody(resp.Body)
	if err != nil {
		return 0, nil, 0, domain.E(domain.KindUpstream, "读取光鸭响应失败", err)
	}
	return resp.StatusCode, raw, domain.ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now()), nil
}

func (c *Client) call(ctx context.Context, method, address string, headers map[string]string, body any, out any) error {
	status, raw, retryAfter, err := c.do(ctx, method, address, headers, body)
	if err != nil {
		return err
	}
	if pan.IsAuthRejection(status, raw) {
		return pan.ErrUnauthorized
	}
	if status < 200 || status >= 300 {
		return &statusError{
			message:       fmt.Sprintf("光鸭返回 HTTP %d%s", status, pan.UpstreamDetail(raw)),
			publicMessage: fmt.Sprintf("光鸭返回了异常状态（HTTP %d），请稍后重试", status),
			status:        status,
			retryAfter:    retryAfter,
		}
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return domain.E(domain.KindUpstream, "解析光鸭响应失败", err)
		}
	}
	return nil
}

func (c *Client) callAPI(ctx context.Context, token, path string, body any, out any) error {
	var env envelope
	if err := c.call(ctx, http.MethodPost, c.apiBase+path, c.businessHeaders(token), body, &env); err != nil {
		return err
	}
	if err := env.err(); err != nil {
		return err
	}
	if out != nil && len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return domain.E(domain.KindUpstream, "解析光鸭业务数据失败", err)
		}
	}
	return nil
}

func (c *Client) accountCall(ctx context.Context, method, token, path string, body any, extra map[string]string) (int, []byte, time.Duration, error) {
	headers := c.accountHeaders()
	if token != "" {
		headers["authorization"] = "Bearer " + token
	}
	for key, value := range extra {
		headers[key] = value
	}
	return c.do(ctx, method, c.accountBase+path, headers, body)
}

func (c *Client) callAccount(ctx context.Context, method, token, path string, body any, out any, extra map[string]string) error {
	status, raw, retryAfter, err := c.accountCall(ctx, method, token, path, body, extra)
	if err != nil {
		return err
	}
	if pan.IsAuthRejection(status, raw) {
		return pan.ErrUnauthorized
	}
	if status < 200 || status >= 300 {
		return &statusError{
			message:       fmt.Sprintf("光鸭返回 HTTP %d%s", status, pan.UpstreamDetail(raw)),
			publicMessage: fmt.Sprintf("光鸭返回了异常状态（HTTP %d），请稍后重试", status),
			status:        status,
			retryAfter:    retryAfter,
		}
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return domain.E(domain.KindUpstream, "解析光鸭响应失败", err)
		}
	}
	return nil
}

func (c *Client) accountHeaders() map[string]string {
	return map[string]string{
		"accept":             "*/*",
		"content-type":       "application/json",
		"origin":             "https://www.guangyapan.com",
		"referer":            "https://www.guangyapan.com/",
		"user-agent":         userAgent,
		"x-client-id":        clientID,
		"x-client-version":   "0.0.1",
		"x-device-id":        c.did,
		"x-device-model":     "chrome%2F147.0.0.0",
		"x-device-name":      "PC-Chrome",
		"x-device-sign":      "wdi10." + c.did + randomHex(16),
		"x-net-work-type":    "NONE",
		"x-os-version":       "MacIntel",
		"x-platform-version": "1",
		"x-protocol-version": "301",
		"x-provider-name":    "NONE",
		"x-sdk-version":      "9.0.2",
	}
}

func (c *Client) businessHeaders(token string) map[string]string {
	return map[string]string{
		"accept":        "application/json, text/plain, */*",
		"authorization": "Bearer " + token,
		"did":           c.did,
		"dt":            "4",
		"origin":        "https://www.guangyapan.com",
		"referer":       "https://www.guangyapan.com/",
		"user-agent":    userAgent,
		"traceparent":   traceparent(),
	}
}

func randomHex(size int) string {
	raw := make([]byte, size)
	if _, err := rand.Read(raw); err != nil {
		return strings.Repeat("0", size*2)
	}
	return hex.EncodeToString(raw)
}

func traceparent() string {
	return "00-" + randomHex(16) + "-" + randomHex(8) + "-01"
}

// Account returns the signed-in profile and storage usage.
func (c *Client) Account(ctx context.Context, accessToken string) (pan.Account, error) {
	var me struct {
		Sub  string `json:"sub"`
		Name string `json:"name"`
	}
	if err := c.callAccount(ctx, http.MethodGet, accessToken, "/v1/user/me", nil, &me, nil); err != nil {
		return pan.Account{}, err
	}
	if me.Sub == "" {
		return pan.Account{}, domain.E(domain.KindUpstream, "光鸭账号响应缺少用户 ID", nil)
	}
	name := me.Name
	if name == "" {
		name = me.Sub
	}
	account := pan.Account{ID: me.Sub, Name: name}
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
	var data struct {
		Total json.Number `json:"totalSpaceSize"`
		Used  json.Number `json:"usedSpaceSize"`
	}
	if err := c.callAPI(ctx, accessToken, "/nd.bizassets.s/v1/get_assets", map[string]any{}, &data); err != nil {
		return pan.AccountSpace{}, err
	}
	return pan.NewAccountSpace(numberInt64(data.Total), numberInt64(data.Used)), nil
}

func numberInt64(value json.Number) int64 {
	number, err := value.Int64()
	if err != nil {
		return 0
	}
	return number
}

func (c *Client) RefreshToken(ctx context.Context, refreshToken string) (pan.Tokens, error) {
	var result pan.RefreshResponse
	err := c.callAccount(ctx, http.MethodPost, "", "/v1/auth/token", map[string]string{
		"client_id":     clientID,
		"grant_type":    "refresh_token",
		"refresh_token": refreshToken,
	}, &result, map[string]string{"x-action": "401"})
	if err != nil {
		return pan.Tokens{}, err
	}
	return result.Tokens("光鸭", refreshToken)
}

type DeviceLogin = pan.DeviceLogin

// BeginDeviceLogin starts the same device authorization flow the website uses
// for QR login.
func (c *Client) BeginDeviceLogin(ctx context.Context) (DeviceLogin, error) {
	var result DeviceLogin
	err := c.callAccount(ctx, http.MethodPost, "", "/v1/auth/device/code", map[string]string{
		"scope":     "user",
		"client_id": clientID,
	}, &result, nil)
	if err != nil {
		if errors.Is(err, pan.ErrUnauthorized) {
			return DeviceLogin{}, domain.E(domain.KindUpstream, "光鸭登录请求被拒绝", nil)
		}
		return DeviceLogin{}, err
	}
	if result.DeviceCode == "" || result.VerificationURIComplete == "" {
		return DeviceLogin{}, domain.E(domain.KindUpstream, "光鸭未返回扫码登录信息", nil)
	}
	return result, nil
}

// PollDeviceLogin performs one device authorization check. OAuth pending and
// slow_down responses are waiting states, not errors.
func (c *Client) PollDeviceLogin(ctx context.Context, deviceCode string) (pan.Tokens, pan.LoginState, error) {
	status, raw, _, err := c.accountCall(ctx, http.MethodPost, "", "/v1/auth/token", map[string]string{
		"grant_type":  "urn:ietf:params:oauth:grant-type:device_code",
		"device_code": deviceCode,
		"client_id":   clientID,
	}, nil)
	if err != nil {
		return pan.Tokens{}, pan.LoginWaiting, err
	}
	result, err := pan.DecodeDevicePoll(status, raw)
	if err != nil {
		return pan.Tokens{}, pan.LoginWaiting, domain.E(domain.KindUpstream, "解析光鸭登录响应失败", err)
	}
	return result.Result(status, "光鸭")
}

type fileItem struct {
	FileID       string      `json:"fileId"`
	ParentID     string      `json:"parentId"`
	Name         string      `json:"fileName"`
	Size         json.Number `json:"fileSize"`
	ResType      int         `json:"resType"`
	FileType     int         `json:"fileType"`
	Ext          string      `json:"ext"`
	CTime        int64       `json:"ctime"`
	UTime        int64       `json:"utime"`
	GCID         string      `json:"gcid"`
	FullParentID string      `json:"fullParentIds"`
}

func (item fileItem) size() int64 {
	value, err := item.Size.Int64()
	if err != nil {
		return 0
	}
	return value
}

func (item fileItem) directory() bool { return item.ResType == 2 }

func (item fileItem) file() pan.File {
	return pan.File{
		ID:          item.FileID,
		ParentID:    item.ParentID,
		Name:        item.Name,
		IsDirectory: item.directory(),
		Size:        item.size(),
		PickCode:    item.FileID,
		GCID:        item.GCID,
		UploadTime:  item.CTime,
	}
}

func (c *Client) List(ctx context.Context, accessToken, directoryID string, offset, limit int) (pan.FilePage, error) {
	if directoryID == "0" {
		directoryID = ""
	}
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	page := offset / limit
	var data struct {
		List  []fileItem `json:"list"`
		Total int        `json:"total"`
	}
	err := c.callAPI(ctx, accessToken, "/userres/v1/file/get_file_list", map[string]any{
		"parentId": directoryID,
		"page":     page,
		"pageSize": limit,
		"orderBy":  0,
		"sortType": 0,
	}, &data)
	if err != nil {
		return pan.FilePage{}, err
	}
	result := pan.FilePage{
		Files:      make([]pan.File, len(data.List)),
		Total:      data.Total,
		NextOffset: (page + 1) * limit,
	}
	scope := directoryScope(accessToken)
	for i, item := range data.List {
		if item.directory() {
			c.rememberDirectory(scope, item, directoryID == "" || item.FullParentID != "")
		}
		result.Files[i] = item.file()
	}
	result.Path, err = c.pathFor(ctx, accessToken, scope, directoryID, data.List)
	if err != nil {
		return pan.FilePage{}, err
	}
	return result, nil
}

// ResolveDirectory returns a directory's name and path. Cached metadata answers
// repeated mounts without upstream requests; otherwise only the target detail
// and any missing ancestors are fetched, concurrently.
func (c *Client) ResolveDirectory(ctx context.Context, accessToken, directoryID string) (pan.DirectoryInfo, error) {
	if directoryID == "" || directoryID == "0" {
		return pan.DirectoryInfo{
			Name: "光鸭根目录",
			Path: []pan.Directory{{ID: "0", Name: "光鸭根目录"}},
		}, nil
	}
	scope := directoryScope(accessToken)
	if info, ok := c.cachedPath(scope, directoryID); ok {
		return info, nil
	}
	entry, err := c.lookupDirectory(ctx, accessToken, scope, directoryID, true)
	if err != nil {
		return pan.DirectoryInfo{}, err
	}
	if !entry.directory {
		return pan.DirectoryInfo{}, domain.E(domain.KindInvalid, "目标不是目录", nil)
	}
	path, err := c.strictPathFromIDs(ctx, accessToken, scope, withDirectoryID(splitIDs(entry.parents), directoryID))
	if err != nil {
		return pan.DirectoryInfo{}, err
	}
	name := entry.name
	if last := path[len(path)-1]; last.ID == directoryID && last.Name != "" {
		name = last.Name
	}
	return pan.DirectoryInfo{Name: name, Path: path}, nil
}

// cachedPath assembles a directory path from cached metadata without any
// upstream request.
func (c *Client) cachedPath(scope, directoryID string) (pan.DirectoryInfo, bool) {
	entry := c.cachedDirectory(scope + directoryID)
	if !entry.directory || entry.name == "" || !entry.parentsKnown {
		return pan.DirectoryInfo{}, false
	}
	ids := withDirectoryID(splitIDs(entry.parents), directoryID)
	path := make([]pan.Directory, 0, len(ids))
	for _, id := range ids {
		name := entry.name
		if id != directoryID {
			name = c.cachedDirectory(scope + id).name
		}
		if name == "" {
			return pan.DirectoryInfo{}, false
		}
		path = append(path, pan.Directory{ID: id, Name: name})
	}
	return pan.DirectoryInfo{Name: entry.name, Path: path}, true
}

func (c *Client) Info(ctx context.Context, accessToken, fileID string) (pan.FileInfo, error) {
	item, err := c.detail(ctx, accessToken, fileID)
	if err != nil {
		return pan.FileInfo{}, err
	}
	scope := directoryScope(accessToken)
	if item.directory() {
		c.rememberDirectory(scope, item, true)
	}
	file := item.file()
	file.PickCode = fileID
	path, err := c.pathFromIDs(ctx, accessToken, scope, splitIDs(item.FullParentID))
	if err != nil {
		return pan.FileInfo{}, err
	}
	return pan.FileInfo{
		File: file,
		Path: path,
	}, nil
}

type videoResource struct {
	GCID              string            `json:"gcid"`
	MediaID           string            `json:"media_id"`
	DefaultResolution bool              `json:"defaultResolution"`
	Info              videoResourceInfo `json:"info"`
}

type videoResourceInfo struct {
	Source            json.Number `json:"source"`
	DefaultResolution bool        `json:"defaultResolution"`
	Resolution        *struct {
		Width  int `json:"width"`
		Height int `json:"height"`
	} `json:"resolution"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

func (resource videoResource) id() string {
	if resource.GCID != "" {
		return resource.GCID
	}
	return resource.MediaID
}

func (resource videoResource) source() int {
	value, err := resource.Info.Source.Int64()
	if err != nil {
		return 0
	}
	return int(value)
}

func (resource videoResource) defaultResolution() bool {
	return resource.DefaultResolution || resource.Info.DefaultResolution
}

func (resource videoResource) pixels() int {
	if resolution := resource.Info.Resolution; resolution != nil && resolution.Width > 0 && resolution.Height > 0 {
		return resolution.Width * resolution.Height
	}
	if resource.Info.Width > 0 && resource.Info.Height > 0 {
		return resource.Info.Width * resource.Info.Height
	}
	return int(^uint(0) >> 1)
}

// selectVideoGCID mirrors the web player: prefer a default source 1 resource,
// then a default source 0 resource, then the smallest resolution.
func selectVideoGCID(resources []videoResource) string {
	candidates := make([]videoResource, 0, len(resources))
	for _, resource := range resources {
		if (resource.source() == 0 || resource.source() == 1) && resource.id() != "" {
			candidates = append(candidates, resource)
		}
	}
	if len(candidates) == 0 {
		if len(resources) > 0 && resources[0].id() != "" {
			return resources[0].id()
		}
		return ""
	}
	for _, source := range []int{1, 0} {
		for _, resource := range candidates {
			if resource.source() == source && resource.defaultResolution() {
				return resource.id()
			}
		}
	}
	best := candidates[0]
	for _, resource := range candidates[1:] {
		if resource.pixels() < best.pixels() {
			best = resource
		}
	}
	return best.id()
}

func (c *Client) detail(ctx context.Context, accessToken, fileID string) (fileItem, error) {
	var data struct {
		FileInfo      fileItem        `json:"fileInfo"`
		VideoResource []videoResource `json:"videoResource"`
	}
	err := c.callAPI(ctx, accessToken, "/nd.bizuserres.s/v1/file/get_file_detail",
		map[string]string{"fileId": fileID}, &data)
	if err != nil {
		return fileItem{}, err
	}
	if data.FileInfo.FileID == "" {
		return fileItem{}, pan.ErrNotFound
	}
	if data.FileInfo.GCID == "" {
		data.FileInfo.GCID = selectVideoGCID(data.VideoResource)
	}
	if data.FileInfo.GCID != "" {
		c.rememberGCID(directoryScope(accessToken), fileID, data.FileInfo.GCID)
	}
	return data.FileInfo, nil
}

func (c *Client) ReadMetadata(ctx context.Context, accessToken, pickCode string, limit int64) ([]byte, error) {
	address, err := c.downloadURL(ctx, accessToken, pickCode)
	if err != nil {
		return nil, err
	}
	return pan.ReadMetadataRange(ctx, c.media, address, limit, "读取光鸭文件", func(resp *http.Response) error {
		return &statusError{
			message:    fmt.Sprintf("读取光鸭文件返回 HTTP %d", resp.StatusCode),
			status:     resp.StatusCode,
			retryAfter: domain.ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now()),
		}
	})
}

// DownloadURL returns a direct media URL. Videos (identified by gcid) use the
// VOD endpoint directly; sidecar files use the ordinary download endpoint.
// A resolved GCID is cached per account so later lookups skip the detail call.
func (c *Client) DownloadURL(ctx context.Context, accessToken, pickCode, _ string) (string, error) {
	started := time.Now()
	scope := directoryScope(accessToken)
	gcid := c.cachedGCID(scope, pickCode)
	cached := gcid != ""
	var detailElapsed time.Duration
	if !cached {
		info, err := c.detail(ctx, accessToken, pickCode)
		if err != nil {
			slog.WarnContext(ctx, "guangya media URL resolve failed",
				"file_id", pickCode,
				"kind", "detail",
				"detail", time.Since(started),
				"total", time.Since(started),
				"error", err,
			)
			return "", err
		}
		detailElapsed = time.Since(started)
		gcid = info.GCID
	}
	fetchStarted := time.Now()
	kind := "download"
	var address string
	var err error
	if gcid != "" {
		kind = "vod"
		address, err = c.vodURL(ctx, accessToken, pickCode, gcid)
		if err != nil && fatalPathError(ctx, err) == nil {
			c.forgetGCID(scope, pickCode, gcid)
		}
	} else {
		address, err = c.downloadURL(ctx, accessToken, pickCode)
	}
	fetchElapsed := time.Since(fetchStarted)
	if err != nil {
		slog.WarnContext(ctx, "guangya media URL resolve failed",
			"file_id", pickCode,
			"kind", kind,
			"detail_cached", cached,
			"detail", detailElapsed,
			"fetch", fetchElapsed,
			"total", time.Since(started),
			"error", err,
		)
		return "", err
	}
	slog.InfoContext(ctx, "guangya media URL resolved",
		"file_id", pickCode,
		"kind", kind,
		"detail_cached", cached,
		"detail", detailElapsed,
		"fetch", fetchElapsed,
		"total", time.Since(started),
	)
	return address, nil
}

func (c *Client) downloadURL(ctx context.Context, accessToken, fileID string) (string, error) {
	var data struct {
		SignedURL string `json:"signedURL"`
	}
	err := c.callAPI(ctx, accessToken, "/nd.bizuserres.s/v1/get_res_download_url",
		map[string]string{"fileId": fileID}, &data)
	if err != nil {
		return "", err
	}
	if data.SignedURL == "" {
		return "", pan.ErrDownloadUnavailable
	}
	return directMediaURL(data.SignedURL), nil
}

func (c *Client) vodURL(ctx context.Context, accessToken, fileID, gcid string) (string, error) {
	var data struct {
		SignedURL string `json:"signedURL"`
	}
	body := map[string]string{"fileId": fileID, "gcid": gcid}
	// The web player uses the userres namespace. Keep the older OpenList
	// namespace as a fallback for accounts or deployments where it differs.
	primaryStarted := time.Now()
	err := c.callAPI(ctx, accessToken, "/userres/v1/file/get_vod_download_url", body, &data)
	if err != nil {
		if fatalPathError(ctx, err) != nil {
			return "", err
		}
		primaryElapsed := time.Since(primaryStarted)
		fallbackStarted := time.Now()
		if fallbackErr := c.callAPI(ctx, accessToken, "/nd.bizuserres.s/v1/file/get_vod_download_url", body, &data); fallbackErr != nil {
			return "", errors.Join(err, fallbackErr)
		}
		slog.InfoContext(ctx, "guangya vod URL fell back",
			"file_id", fileID,
			"primary", primaryElapsed,
			"fallback", time.Since(fallbackStarted),
			"primary_error", err,
		)
	}
	if data.SignedURL == "" {
		return "", pan.ErrDownloadUnavailable
	}
	return directMediaURL(data.SignedURL), nil
}

// directMediaURL unwraps Guangya's ts_downloader download page and returns the
// signed CDN URL it carries. Other URLs pass through unchanged.
func directMediaURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || !strings.HasSuffix(strings.ToLower(parsed.Hostname()), ".guangyacdn.com") ||
		strings.TrimSuffix(parsed.Path, "/") != "/ts_downloader" {
		return raw
	}
	inner := parsed.Query().Get("url")
	innerURL, err := url.Parse(inner)
	if err != nil || innerURL.Scheme != "https" || innerURL.Host == "" {
		return raw
	}
	return inner
}

// PlayURL would be treated as HLS by the playback layer. Guangya's VOD URL is
// a direct mp4, so DownloadURL carries it instead.
func (c *Client) PlayURL(context.Context, string, string, string) ([]pan.PlaySource, error) {
	return nil, pan.ErrTranscodeUnavailable
}

type cloudTask struct {
	TaskID   string      `json:"taskId"`
	Name     string      `json:"fileName"`
	Size     json.Number `json:"totalSize"`
	Status   int         `json:"status"`
	Progress json.Number `json:"progress"`
	FileID   string      `json:"fileId"`
	IsDir    bool        `json:"isDir"`
	Res      string      `json:"res"`
}

func (c *Client) AddOffline(ctx context.Context, accessToken, uri, directoryID string) (string, error) {
	hash, ok := pan.MagnetHash(uri)
	if !ok {
		return "", domain.E(domain.KindInvalid, "不是有效的磁力链", nil)
	}
	if directoryID == "0" {
		directoryID = ""
	}
	var resolved struct {
		URL string `json:"url"`
	}
	if err := c.callAPI(ctx, accessToken, "/nd.bizcloudcollection.s/v1/resolve_res", map[string]string{
		"url": uri,
	}, &resolved); err != nil {
		return "", err
	}
	var data struct {
		TaskID string `json:"taskId"`
	}
	err := c.callAPI(ctx, accessToken, "/nd.bizcloudcollection.s/v1/create_task", map[string]string{
		"url":      uri,
		"parentId": directoryID,
	}, &data)
	if err != nil {
		if errors.Is(err, pan.ErrOfflineExists) {
			return "", pan.ErrOfflineExists
		}
		return "", err
	}
	if data.TaskID == "" {
		return "", domain.E(domain.KindUpstream, "光鸭未返回下载任务 ID", nil)
	}
	return hash, nil
}

func (c *Client) RemoveOffline(ctx context.Context, accessToken, hash string) error {
	taskID := ""
	err := c.walkCloudTasks(ctx, accessToken, func(tasks []cloudTask) (bool, error) {
		for _, task := range tasks {
			if taskHash, ok := pan.MagnetHash(task.Res); ok && strings.EqualFold(taskHash, hash) {
				taskID = task.TaskID
				return false, nil
			}
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	if taskID == "" {
		return nil
	}
	var result struct{}
	return c.callAPI(ctx, accessToken, "/nd.bizcloudcollection.s/v2/delete_task",
		map[string]any{"taskIds": []string{taskID}}, &result)
}

func (c *Client) OfflineTasks(ctx context.Context, accessToken string, page int) (pan.OfflinePage, error) {
	if page > 1 {
		// cloudTasks aggregates every cursor page into page 1.
		return pan.OfflinePage{PageCount: 1}, nil
	}
	tasks, err := c.cloudTasks(ctx, accessToken)
	if err != nil {
		return pan.OfflinePage{}, err
	}
	result := pan.OfflinePage{PageCount: 1, Tasks: make([]pan.OfflineTask, 0, len(tasks)), OmitsTargetDirectory: true}
	for _, task := range tasks {
		hash, ok := pan.MagnetHash(task.Res)
		if !ok {
			continue
		}
		progress, hasProgress := numberFloat(task.Progress)
		progress = pan.ClampProgress(progress)
		status := pan.OfflineStatusWaiting
		switch task.Status {
		case 0:
			status = pan.OfflineStatusWaiting
		case 1:
			status = pan.OfflineStatusRunning
		case 2:
			status = pan.OfflineStatusDone
		case 3, 4, 5:
			status = pan.OfflineStatusFailed
		default:
			status = pan.OfflineStatusFailed
		}
		result.Tasks = append(result.Tasks, pan.OfflineTask{
			Hash:            hash,
			Status:          status,
			Progress:        int(progress),
			RawProgress:     progress,
			ProgressUnknown: !hasProgress,
			FileID:          task.FileID,
		})
	}
	return result, nil
}

func (c *Client) cloudTasks(ctx context.Context, accessToken string) ([]cloudTask, error) {
	var all []cloudTask
	err := c.walkCloudTasks(ctx, accessToken, func(page []cloudTask) (bool, error) {
		all = append(all, page...)
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	return all, nil
}

const maxCloudTaskPages = 1000

// walkCloudTasks pages through the upstream task list and stops when visit
// returns false.
func (c *Client) walkCloudTasks(ctx context.Context, accessToken string, visit func([]cloudTask) (bool, error)) error {
	cursor := ""
	seen := make(map[string]bool)
	for range maxCloudTaskPages {
		var data struct {
			List   []cloudTask `json:"list"`
			Cursor string      `json:"cursor"`
		}
		body := map[string]any{
			"status":   []int{0, 1, 2, 3, 4, 5},
			"cursor":   cursor,
			"pageSize": 50,
		}
		if err := c.callAPI(ctx, accessToken, "/nd.bizcloudcollection.s/v1/list_task", body, &data); err != nil {
			return err
		}
		more, err := visit(data.List)
		if err != nil {
			return err
		}
		if !more || data.Cursor == "" || len(data.List) == 0 {
			return nil
		}
		if seen[data.Cursor] {
			return domain.E(domain.KindUpstream, "光鸭离线任务列表返回重复的分页游标", nil)
		}
		seen[data.Cursor] = true
		cursor = data.Cursor
	}
	return domain.E(domain.KindUpstream, "光鸭离线任务列表超过分页上限", nil)
}

func (c *Client) OpenMedia(ctx context.Context, method, address string, headers http.Header) (*http.Response, error) {
	return pan.OpenMedia(ctx, c.media, method, address, headers, pan.MediaUserAgent)
}

func (c *Client) rememberDirectory(scope string, item fileItem, parentsKnown bool) nameCacheEntry {
	key := scope + item.FileID
	entry := nameCacheEntry{
		key: key, name: item.Name, parents: item.FullParentID,
		parentsKnown: parentsKnown, directory: item.directory(),
		expiresAt: time.Now().Add(nameCacheTTL),
	}
	if item.FileID == "" || item.Name == "" {
		return entry
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if element, ok := c.names[key]; ok {
		element.Value = entry
		c.nameOrder.MoveToFront(element)
		return entry
	}
	c.names[key] = c.nameOrder.PushFront(entry)
	if c.nameOrder.Len() > nameCacheLimit {
		oldest := c.nameOrder.Back()
		c.nameOrder.Remove(oldest)
		delete(c.names, oldest.Value.(nameCacheEntry).key)
	}
	return entry
}

func (c *Client) cachedDirectory(key string) nameCacheEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	element, ok := c.names[key]
	if !ok {
		return nameCacheEntry{}
	}
	entry := element.Value.(nameCacheEntry)
	if !time.Now().Before(entry.expiresAt) {
		c.nameOrder.Remove(element)
		delete(c.names, key)
		return nameCacheEntry{}
	}
	c.nameOrder.MoveToFront(element)
	return entry
}

func (c *Client) rememberGCID(scope, fileID, gcid string) {
	if fileID == "" || gcid == "" {
		return
	}
	key := scope + fileID
	entry := gcidCacheEntry{key: key, gcid: gcid, expiresAt: time.Now().Add(gcidCacheTTL)}
	c.mu.Lock()
	defer c.mu.Unlock()
	if element, ok := c.gcids[key]; ok {
		element.Value = entry
		c.gcidOrder.MoveToFront(element)
		return
	}
	c.gcids[key] = c.gcidOrder.PushFront(entry)
	if c.gcidOrder.Len() > gcidCacheLimit {
		oldest := c.gcidOrder.Back()
		c.gcidOrder.Remove(oldest)
		delete(c.gcids, oldest.Value.(gcidCacheEntry).key)
	}
}

func (c *Client) cachedGCID(scope, fileID string) string {
	key := scope + fileID
	c.mu.Lock()
	defer c.mu.Unlock()
	element, ok := c.gcids[key]
	if !ok {
		return ""
	}
	entry := element.Value.(gcidCacheEntry)
	if !time.Now().Before(entry.expiresAt) {
		c.gcidOrder.Remove(element)
		delete(c.gcids, key)
		return ""
	}
	c.gcidOrder.MoveToFront(element)
	return entry.gcid
}

func (c *Client) forgetGCID(scope, fileID, gcid string) {
	key := scope + fileID
	c.mu.Lock()
	defer c.mu.Unlock()
	element, ok := c.gcids[key]
	if !ok {
		return
	}
	if element.Value.(gcidCacheEntry).gcid != gcid {
		return
	}
	c.gcidOrder.Remove(element)
	delete(c.gcids, key)
}

// fatalPathError reports session, rate-limit and cancellation failures that
// path lookups must pass through instead of treating as best-effort misses.
func fatalPathError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, pan.ErrUnauthorized) ||
		domain.IsKind(err, domain.KindUnauthorized) ||
		domain.IsKind(err, domain.KindRateLimited) {
		return err
	}
	var status *statusError
	if errors.As(err, &status) && status.status == http.StatusTooManyRequests {
		return err
	}
	return nil
}

// Directory names are best effort, except session, rate-limit and cancellation
// failures which reach the caller. A failed ordinary lookup leaves the ID
// visible and can be retried by a later listing.
func (c *Client) directory(ctx context.Context, accessToken, scope, id string, needParents bool) (nameCacheEntry, error) {
	entry, err := c.lookupDirectory(ctx, accessToken, scope, id, needParents)
	if err != nil {
		if fatal := fatalPathError(ctx, err); fatal != nil {
			return entry, fatal
		}
		return entry, nil
	}
	return entry, nil
}

// lookupDirectory resolves one directory's metadata through the cache and
// singleflight detail lookup, reporting failures unchanged to strict callers.
func (c *Client) lookupDirectory(ctx context.Context, accessToken, scope, id string, needParents bool) (nameCacheEntry, error) {
	key := scope + id
	entry := c.cachedDirectory(key)
	if err := ctx.Err(); err != nil {
		return entry, err
	}
	if entry.name != "" && (!needParents || entry.parentsKnown) {
		return entry, nil
	}
	result := c.lookups.DoChan(key, func() (any, error) {
		if cached := c.cachedDirectory(key); cached.parentsKnown {
			return cached, nil
		}
		// Each waiter can leave independently while the shared request finishes.
		lookupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		item, err := c.detail(lookupCtx, accessToken, id)
		if err != nil {
			return nil, err
		}
		return c.rememberDirectory(scope, item, true), nil
	})
	select {
	case <-ctx.Done():
		return entry, ctx.Err()
	case lookup := <-result:
		if lookup.Err != nil {
			return entry, lookup.Err
		}
		return lookup.Val.(nameCacheEntry), nil
	}
}

func (c *Client) pathFor(ctx context.Context, accessToken, scope, directoryID string, entries []fileItem) ([]pan.Directory, error) {
	if directoryID == "" || directoryID == "0" {
		return []pan.Directory{{ID: "0", Name: "光鸭根目录"}}, nil
	}
	var ids []string
	for _, entry := range entries {
		if entry.FullParentID != "" {
			ids = splitIDs(entry.FullParentID)
			break
		}
	}
	if len(ids) == 0 {
		entry, err := c.directory(ctx, accessToken, scope, directoryID, true)
		if err != nil {
			return nil, err
		}
		parents, err := c.pathFromIDs(ctx, accessToken, scope, splitIDs(entry.parents))
		if err != nil {
			return nil, err
		}
		return append(parents, pan.Directory{ID: directoryID, Name: entry.name}), nil
	}
	if ids[len(ids)-1] != directoryID {
		ids = append(ids, directoryID)
	}
	return c.pathFromIDs(ctx, accessToken, scope, ids)
}

func (c *Client) pathFromIDs(ctx context.Context, accessToken, scope string, ids []string) ([]pan.Directory, error) {
	return c.resolvePathIDs(ctx, accessToken, scope, ids, false)
}

// strictPathFromIDs resolves every segment and fails when any name cannot be
// loaded, so a mount never stores a truncated path.
func (c *Client) strictPathFromIDs(ctx context.Context, accessToken, scope string, ids []string) ([]pan.Directory, error) {
	return c.resolvePathIDs(ctx, accessToken, scope, ids, true)
}

func (c *Client) resolvePathIDs(ctx context.Context, accessToken, scope string, ids []string, strict bool) ([]pan.Directory, error) {
	names := make([]string, len(ids))
	errs := make([]error, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		if id == "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			var entry nameCacheEntry
			var err error
			if strict {
				entry, err = c.lookupDirectory(ctx, accessToken, scope, id, false)
			} else {
				entry, err = c.directory(ctx, accessToken, scope, id, false)
			}
			names[i] = entry.name
			errs[i] = err
		}()
	}
	wg.Wait()
	result := make([]pan.Directory, 0, len(ids))
	for i, id := range ids {
		if errs[i] != nil {
			return nil, errs[i]
		}
		if id == "" {
			continue
		}
		if strict && names[i] == "" {
			return nil, domain.E(domain.KindUpstream, "光鸭目录路径解析失败", nil)
		}
		result = append(result, pan.Directory{ID: id, Name: names[i]})
	}
	return result, nil
}

func withDirectoryID(ids []string, directoryID string) []string {
	if len(ids) == 0 || ids[len(ids)-1] != directoryID {
		return append(ids, directoryID)
	}
	return ids
}

func splitIDs(value string) []string {
	parts := strings.Split(value, "/")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			result = append(result, part)
		}
	}
	return result
}

func numberFloat(value json.Number) (float64, bool) {
	if value == "" {
		return 0, false
	}
	number, err := strconv.ParseFloat(value.String(), 64)
	if err != nil {
		return 0, false
	}
	return number, true
}
