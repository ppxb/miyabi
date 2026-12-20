package emby

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
)

// embyClient owns HTTP details, while callers supply a configuration snapshot.
type embyClient struct {
	http *http.Client
	warm *http.Client
	kind string
}

func newEmbyClient() *embyClient { return newClientFor(TypeEmby) }

func newClientFor(kind string) *embyClient {
	return &embyClient{
		http: &http.Client{Timeout: 10 * time.Second},
		warm: &http.Client{Timeout: warmProbeTimeout},
		kind: normalizeKind(kind),
	}
}

func (c *embyClient) request(ctx context.Context, cfg Config, method, endpoint string, body io.Reader, contentType string, result any) error {
	return c.requestWith(ctx, c.http, cfg, method, endpoint, body, contentType, result)
}

func (c *embyClient) requestWith(ctx context.Context, client *http.Client, cfg Config, method, endpoint string, body io.Reader, contentType string, result any) error {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(cfg.ServerURL, "/")+endpoint, body)
	if err != nil {
		return domain.E(domain.KindInvalid, fmt.Sprintf("创建 %s 请求失败", serverLabel(c.kind)), err)
	}
	if normalizeKind(c.kind) == TypeJellyfin {
		req.Header.Set("Authorization", `MediaBrowser Token="`+cfg.APIKey+`"`)
	} else {
		req.Header.Set("X-Emby-Token", cfg.APIKey)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := client.Do(req)
	if err != nil {
		return domain.E(domain.KindUpstream, fmt.Sprintf("无法连接到 %s 服务器", serverLabel(c.kind)), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return domain.E(domain.KindUnauthorized, fmt.Sprintf("%s API Key 无效或权限不足", serverLabel(c.kind)), nil)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		cause := fmt.Errorf("%s 返回了异常状态（HTTP %d）: %s", serverLabel(c.kind), resp.StatusCode, strings.TrimSpace(string(message)))
		return domain.E(domain.KindUpstream, fmt.Sprintf("%s 服务器返回错误（HTTP %d）", serverLabel(c.kind), resp.StatusCode), cause)
	}
	if result != nil {
		if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
			return domain.E(domain.KindUpstream, fmt.Sprintf("解析 %s 响应失败", serverLabel(c.kind)), err)
		}
	}
	return nil
}

// ServerInfo is the application's response format, independent of Emby's wire format.
type ServerInfo struct {
	ServerName string `json:"server_name"`
	Version    string `json:"version"`
	ID         string `json:"id"`
}

func (c *embyClient) ping(ctx context.Context, cfg Config) (ServerInfo, error) {
	var raw struct {
		ServerName string `json:"ServerName"`
		Version    string `json:"Version"`
		ID         string `json:"Id"`
	}
	if err := c.request(ctx, cfg, http.MethodGet, "/System/Info", nil, "", &raw); err != nil {
		return ServerInfo{}, err
	}
	return ServerInfo{ServerName: raw.ServerName, Version: raw.Version, ID: raw.ID}, nil
}

type mediaUpdateItem struct {
	Path       string `json:"Path"`
	UpdateType string `json:"UpdateType"`
}
type mediaUpdateRequest struct {
	Updates []mediaUpdateItem `json:"Updates"`
}

func (c *embyClient) notify(ctx context.Context, cfg Config, updates []mediaUpdateItem) error {
	body, err := json.Marshal(mediaUpdateRequest{Updates: updates})
	if err != nil {
		return err
	}
	return c.request(ctx, cfg, http.MethodPost, "/Library/Media/Updated", bytes.NewReader(body), "application/json", nil)
}

type personItem struct {
	Name            string            `json:"Name"`
	ID              string            `json:"Id"`
	PrimaryImageTag string            `json:"PrimaryImageTag,omitempty"`
	ImageTags       map[string]string `json:"ImageTags,omitempty"`
}

func (c *embyClient) persons(ctx context.Context, cfg Config) ([]personItem, error) {
	var result struct {
		Items []personItem `json:"Items"`
	}
	if err := c.request(ctx, cfg, http.MethodGet, "/Persons", nil, "", &result); err != nil {
		return nil, err
	}
	var people []personItem
	for _, person := range result.Items {
		if person.ID != "" && strings.TrimSpace(person.Name) != "" {
			people = append(people, person)
		}
	}
	return people, nil
}

func (p personItem) primaryTag() string {
	if p.PrimaryImageTag != "" {
		return p.PrimaryImageTag
	}
	return p.ImageTags["Primary"]
}

func (c *embyClient) hasValidAvatar(ctx context.Context, cfg Config, person personItem) (bool, error) {
	if person.primaryTag() == "" {
		return false, nil
	}
	var images []struct {
		Type   string `json:"ImageType"`
		Width  int    `json:"Width"`
		Height int    `json:"Height"`
	}
	if err := c.request(ctx, cfg, http.MethodGet, "/Items/"+url.PathEscape(person.ID)+"/Images", nil, "", &images); err != nil {
		return false, err
	}
	for _, image := range images {
		if image.Type == "Primary" && image.Width > 0 && image.Height > 0 {
			return true, nil
		}
	}
	return false, nil
}

func (c *embyClient) uploadAvatar(ctx context.Context, cfg Config, personID string, image domain.Media) error {
	if personID == "" || len(image.Body) == 0 {
		return nil
	}
	// Emby's image upload API expects the image bytes as a Base64 string body.
	body := strings.NewReader(base64.StdEncoding.EncodeToString(image.Body))
	return c.request(ctx, cfg, http.MethodPost, "/Items/"+url.PathEscape(personID)+"/Images/Primary", body, image.ContentType, nil)
}

type serverUser struct {
	ID     string `json:"Id"`
	Policy struct {
		IsAdministrator bool `json:"IsAdministrator"`
	} `json:"Policy"`
}

func (c *embyClient) adminUserID(ctx context.Context, cfg Config) (string, error) {
	var users []serverUser
	if err := c.request(ctx, cfg, http.MethodGet, "/Users", nil, "", &users); err != nil {
		return "", err
	}
	for _, user := range users {
		if user.ID != "" && user.Policy.IsAdministrator {
			return user.ID, nil
		}
	}
	for _, user := range users {
		if user.ID != "" {
			return user.ID, nil
		}
	}
	return "", domain.E(domain.KindNotFound, fmt.Sprintf("%s 没有可用用户", serverLabel(c.kind)), nil)
}

type warmItem struct {
	ID           string            `json:"Id"`
	Path         string            `json:"Path"`
	MediaStreams []json.RawMessage `json:"MediaStreams"`
}

func (c *embyClient) warmItems(ctx context.Context, cfg Config, userID string) ([]warmItem, error) {
	const pageSize = 200
	var items []warmItem
	for start := 0; ; {
		endpoint := fmt.Sprintf("/Users/%s/Items?Recursive=true&IncludeItemTypes=Movie&Fields=Path,MediaStreams&ImageTypeLimit=0&Limit=%d&StartIndex=%d",
			url.PathEscape(userID), pageSize, start)
		var page struct {
			Items            []warmItem `json:"Items"`
			TotalRecordCount int        `json:"TotalRecordCount"`
		}
		if err := c.request(ctx, cfg, http.MethodGet, endpoint, nil, "", &page); err != nil {
			return nil, err
		}
		if len(page.Items) == 0 {
			break
		}
		items = append(items, page.Items...)
		start += len(page.Items)
		if page.TotalRecordCount > 0 {
			if start >= page.TotalRecordCount {
				break
			}
			continue
		}
		if len(page.Items) < pageSize {
			break
		}
	}
	return items, nil
}

func (c *embyClient) probeItem(ctx context.Context, cfg Config, userID, itemID string) error {
	query := url.Values{}
	query.Set("UserId", userID)
	query.Set("IsPlayback", "true")
	query.Set("AutoOpenLiveStream", "true")
	endpoint := "/Items/" + url.PathEscape(itemID) + "/PlaybackInfo?" + query.Encode()
	return c.requestWith(ctx, c.warm, cfg, http.MethodPost, endpoint, nil, "", nil)
}
