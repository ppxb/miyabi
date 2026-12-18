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
	kind string
}

func newEmbyClient() *embyClient { return newClientFor(TypeEmby) }

func newClientFor(kind string) *embyClient {
	return &embyClient{http: &http.Client{Timeout: 10 * time.Second}, kind: normalizeKind(kind)}
}

func (c *embyClient) request(ctx context.Context, cfg Config, method, endpoint string, body io.Reader, contentType string, result any) error {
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
	resp, err := c.http.Do(req)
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
