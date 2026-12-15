package settings

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
)

const serverSettingKey = "server.config"

// Server holds the externally reachable Miyabi address used by exported STRM
// files and external player links. An empty PublicURL selects the default LAN
// address derived from the listen address.
type Server struct {
	PublicURL string `json:"public_url"`
}

func (s *Server) Normalize() {
	s.PublicURL = strings.TrimRight(strings.TrimSpace(s.PublicURL), "/")
}

func (s Server) Validate() error {
	if s.PublicURL == "" {
		return nil
	}
	u, err := url.Parse(s.PublicURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return domain.E(domain.KindInvalid, "对外服务地址格式不正确，需包含 http:// 或 https://", nil)
	}
	return nil
}

// LoadServer returns the stored server settings; found is false when the user
// has not saved them yet.
func LoadServer(ctx context.Context, client *ent.Client) (Server, bool, error) {
	cfg, found, err := database.LoadSetting[Server](ctx, client, serverSettingKey)
	if err != nil || !found {
		return Server{}, found, err
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return Server{}, false, fmt.Errorf("validate setting %s: %w", serverSettingKey, err)
	}
	return cfg, true, nil
}

// SaveServer validates and persists the server settings.
func SaveServer(ctx context.Context, client *ent.Client, cfg Server) (Server, error) {
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return Server{}, err
	}
	if err := database.SaveSetting(ctx, client, serverSettingKey, cfg); err != nil {
		return Server{}, err
	}
	return cfg, nil
}
