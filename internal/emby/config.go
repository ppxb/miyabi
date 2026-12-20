package emby

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/ppxb/miyabi/internal/domain"
)

const (
	TypeEmby     = "emby"
	TypeJellyfin = "jellyfin"
)

const SettingKey = "emby.config"

func normalizeKind(kind string) string {
	if kind == TypeJellyfin {
		return TypeJellyfin
	}
	return TypeEmby
}

func SettingKeyFor(kind string) string {
	if normalizeKind(kind) == TypeJellyfin {
		return "jellyfin.config"
	}
	return SettingKey
}

func serverLabel(kind string) string {
	if normalizeKind(kind) == TypeJellyfin {
		return "Jellyfin"
	}
	return "Emby"
}

// Config represents Emby integration settings.
type Config struct {
	Enabled    bool   `json:"enabled"`
	ServerURL  string `json:"server_url"`
	APIKey     string `json:"api_key"`
	MediaPath  string `json:"media_path"`
	LocalDir   string `json:"local_dir"`
	SyncActors *bool  `json:"sync_actors,omitempty"`
	WarmMedia  bool   `json:"warm_media"`
}

// IsSyncActors returns whether actor avatar synchronization is enabled (defaults to true).
func (c *Config) IsSyncActors() bool {
	if c.SyncActors == nil {
		return true
	}
	return *c.SyncActors
}

// Normalize trims inputs and validates required fields when enabled.
func (c *Config) Normalize() error { return c.normalize(TypeEmby) }

func (c *Config) normalize(kind string) error {
	c.MediaPath = strings.TrimSpace(c.MediaPath)
	c.LocalDir = strings.TrimSpace(c.LocalDir)
	if c.SyncActors == nil {
		defaultSync := true
		c.SyncActors = &defaultSync
	}

	return c.normalizeConnection(kind, c.Enabled)
}

func (c *Config) normalizeConnection(kind string, required bool) error {
	c.ServerURL = strings.TrimRight(strings.TrimSpace(c.ServerURL), "/")
	c.APIKey = strings.TrimSpace(c.APIKey)
	if !required {
		return nil
	}
	label := serverLabel(kind)
	if c.ServerURL == "" {
		return domain.E(domain.KindInvalid, fmt.Sprintf("请填写 %s 服务器地址", label), nil)
	}
	server, err := url.Parse(c.ServerURL)
	if err != nil || (server.Scheme != "http" && server.Scheme != "https") || server.Hostname() == "" {
		return domain.E(domain.KindInvalid, fmt.Sprintf("%s 服务器地址格式不正确，需包含 http:// 或 https://", label), nil)
	}
	if c.APIKey == "" {
		return domain.E(domain.KindInvalid, fmt.Sprintf("请填写 %s API Key", label), nil)
	}
	return nil
}

func (c Config) ready() bool { return c.Enabled && c.ServerURL != "" && c.APIKey != "" }
