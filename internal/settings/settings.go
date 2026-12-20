package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/domain/download"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/magnet"
)

const (
	subscriptionConfigSetting = "subscription.config"
	DefaultCheckTime          = "00:00"
)

var checkTimePattern = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// AutoDownloadMode controls whether new works of followed actors are downloaded.
type AutoDownloadMode string

const (
	AutoDownloadOff AutoDownloadMode = "off"
	AutoDownloadNew AutoDownloadMode = "new"
	AutoDownloadAll AutoDownloadMode = "all"
)

// AutoDownload configures automatic downloads for works of followed actors.
// An empty DirectoryID targets the account's first mounted directory.
type AutoDownload struct {
	Mode        AutoDownloadMode `json:"mode"`
	AccountID   string           `json:"account_id"`
	DirectoryID string           `json:"directory_id"`
}

// Subscription is the shared settings section for actor subscriptions,
// magnet preferences, offline download behavior and automatic downloads.
type Subscription struct {
	CheckTime    string             `json:"check_time"`
	Preferences  magnet.Preferences `json:"preferences"`
	Download     download.Config    `json:"download"`
	AutoDownload AutoDownload       `json:"auto_download"`
}

func DefaultSubscription() Subscription {
	return Subscription{
		CheckTime:    DefaultCheckTime,
		Preferences:  magnet.DefaultPreferences(),
		Download:     download.DefaultConfig(),
		AutoDownload: AutoDownload{Mode: AutoDownloadOff},
	}
}

// ValidCheckTime reports whether value is a HH:MM clock time.
func ValidCheckTime(value string) bool {
	return checkTimePattern.MatchString(value)
}

func (s *Subscription) UnmarshalJSON(data []byte) error {
	type plain Subscription
	value := plain(DefaultSubscription())
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*s = Subscription(value)
	return nil
}

func (s Subscription) Normalized() Subscription {
	if s.CheckTime == "" {
		s.CheckTime = DefaultCheckTime
	}
	s.Preferences = s.Preferences.Normalized()
	if s.AutoDownload.Mode == "" {
		s.AutoDownload.Mode = AutoDownloadOff
	}
	s.AutoDownload.AccountID = strings.TrimSpace(s.AutoDownload.AccountID)
	s.AutoDownload.DirectoryID = strings.TrimSpace(s.AutoDownload.DirectoryID)
	return s
}

func (s Subscription) Validate() error {
	if !ValidCheckTime(s.CheckTime) {
		return domain.E(domain.KindInvalid, "检查时间格式应为 HH:MM", nil)
	}
	if err := s.Preferences.Validate(); err != nil {
		return err
	}
	switch s.AutoDownload.Mode {
	case AutoDownloadOff, AutoDownloadNew, AutoDownloadAll:
	default:
		return domain.E(domain.KindInvalid, "自动下载模式无效", nil)
	}
	if s.AutoDownload.Mode != AutoDownloadOff && s.AutoDownload.AccountID == "" {
		return domain.E(domain.KindInvalid, "请选择自动下载使用的网盘账号", nil)
	}
	return nil
}

func LoadSubscription(ctx context.Context, client *ent.Client) (Subscription, error) {
	cfg, found, err := database.LoadSetting[Subscription](ctx, client, subscriptionConfigSetting)
	if err != nil {
		return Subscription{}, err
	}
	if !found {
		return DefaultSubscription(), nil
	}
	cfg = cfg.Normalized()
	if err := cfg.Validate(); err != nil {
		return Subscription{}, fmt.Errorf("validate setting %s: %w", subscriptionConfigSetting, err)
	}
	return cfg, nil
}

func SaveSubscription(ctx context.Context, client *ent.Client, cfg Subscription) (Subscription, error) {
	cfg = cfg.Normalized()
	if err := cfg.Validate(); err != nil {
		return Subscription{}, err
	}
	if err := database.SaveSetting(ctx, client, subscriptionConfigSetting, cfg); err != nil {
		return Subscription{}, err
	}
	return cfg, nil
}

// Store exposes the shared subscription settings to the API layer.
type Store struct {
	database *ent.Client
}

func NewStore(database *ent.Client) *Store {
	return &Store{database: database}
}

func (s *Store) Subscription(ctx context.Context) (Subscription, error) {
	return LoadSubscription(ctx, s.database)
}

func (s *Store) UpdateSubscription(ctx context.Context, cfg Subscription) (Subscription, error) {
	return SaveSubscription(ctx, s.database, cfg)
}
