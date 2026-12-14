package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"sync/atomic"
	"time"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/domain/download"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/subscription"
	"github.com/ppxb/miyabi/internal/magnet"
	"github.com/ppxb/miyabi/internal/tasks"
)

const (
	subscriptionConfigSetting = "subscription.config"
	defaultCheckTime          = "00:00"
)

var checkTimePattern = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// Config is the download settings section: the magnet preferences and
// download options offline downloads apply, plus the daily time at which actor
// subscriptions are checked.
type Config struct {
	CheckTime   string             `json:"check_time"`
	Preferences magnet.Preferences `json:"preferences"`
	Download    download.Config    `json:"download"`
}

func DefaultConfig() Config {
	return Config{CheckTime: defaultCheckTime, Preferences: magnet.DefaultPreferences(), Download: download.DefaultConfig()}
}

func (c *Config) UnmarshalJSON(data []byte) error {
	type plain Config
	value := plain(DefaultConfig())
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*c = Config(value)
	return nil
}

func (c Config) normalized() Config {
	if c.CheckTime == "" {
		c.CheckTime = defaultCheckTime
	}
	c.Preferences = c.Preferences.Normalized()
	return c
}

func (c Config) validate() error {
	if !checkTimePattern.MatchString(c.CheckTime) {
		return domain.E(domain.KindInvalid, "检查时间格式应为 HH:MM", nil)
	}
	return c.Preferences.Validate()
}

// ItemPage is one page of subscription items plus the total over the same filter.
type ItemPage struct {
	Items []Item `json:"items"`
	Total int    `json:"total"`
	Page  int    `json:"page"`
	Limit int    `json:"limit"`
}

// Item is the API projection of one subscription.
type Item struct {
	ID            int                 `json:"id"`
	Kind          string              `json:"kind"`
	TargetID      string              `json:"target_id"`
	Code          string              `json:"code,omitempty"`
	Title         string              `json:"title"`
	Cover         string              `json:"cover"`
	ReleaseDate   string              `json:"release_date,omitempty"`
	OriginID      *int                `json:"origin_id,omitempty"`
	Status        subscription.Status `json:"status"`
	NextCheckAt   *time.Time          `json:"next_check_at,omitempty"`
	LastCheckedAt *time.Time          `json:"last_checked_at,omitempty"`
	Checks        int                 `json:"checks"`
	Error         *string             `json:"error,omitempty"`
	CreatedAt     time.Time           `json:"created_at"`
	UpdatedAt     time.Time           `json:"updated_at"`
}

// Discoverer reads an actor's works from JavDB's public web actor pages. The
// App API stays reserved for user-initiated catalogue calls.
type Discoverer interface {
	ActorWorksPage(ctx context.Context, actorID string, page int) ([]domain.Movie, bool, error)
}

// ActorIDResolver resolves a library actor's JavDB id. ResolveActorID reports
// false when no id was confirmed (the account is unavailable or the lookup was
// ambiguous or empty), so a later check can retry it.
type ActorIDResolver interface {
	JavdbAvailable(ctx context.Context) bool
	ResolveActorID(ctx context.Context, names []string) (string, bool, error)
}

// ActressSource lists an actress's works on FANZA, the primary source.
type ActressSource interface {
	ResolveActress(ctx context.Context, names []string) (string, error)
	ActressWorks(ctx context.Context, actressID string) ([]domain.Movie, error)
	// ActressWorksPage lists one page of an actress's works and reports
	// whether another page follows.
	ActressWorksPage(ctx context.Context, actressID string, offset int) ([]domain.Movie, bool, error)
}

// ActorIdentity is a library actor as following needs it.
type ActorIdentity struct {
	// Key is the canonical actor key subscriptions are stored under.
	Key, Name, Avatar string
	// Names holds every known spelling, the canonical name first.
	Names            []string
	FanzaID, JavdbID string
}

// ActorLookup reads a library actor by key; a missing actor is KindNotFound.
type ActorLookup func(ctx context.Context, key string) (ActorIdentity, error)

// Service manages actor subscriptions: it checks each actor's works on the
// daily schedule and records new ones as movie subscriptions for display.
// Downloading stays a manual action.
type Service struct {
	database        *ent.Client
	discover        Discoverer
	fanza           ActressSource
	actors          ActorLookup
	actorIDResolver ActorIDResolver
	tasks           *tasks.Service
	cleanupDone     atomic.Bool
}

func New(database *ent.Client, discover Discoverer, fanza ActressSource, actors ActorLookup, taskSvc *tasks.Service) *Service {
	return &Service{database: database, discover: discover, fanza: fanza, actors: actors, tasks: taskSvc}
}

// SetActorIDResolver wires the optional JavDB account used to resolve an
// actor's JavDB id once. A nil resolver keeps JavDB disabled.
func (service *Service) SetActorIDResolver(resolver ActorIDResolver) {
	service.actorIDResolver = resolver
}

func (service *Service) Config(ctx context.Context) (Config, error) {
	cfg, found, err := database.LoadSetting[Config](ctx, service.database, subscriptionConfigSetting)
	if err != nil {
		return DefaultConfig(), err
	}
	if !found {
		return DefaultConfig(), nil
	}
	return cfg, nil
}

// config serves background paths, which fall back to defaults when the row is unreadable.
func (service *Service) config(ctx context.Context) Config {
	cfg, err := service.Config(ctx)
	if err != nil {
		slog.WarnContext(ctx, "subscription settings unreadable; using defaults", "error", err)
	}
	return cfg
}

func (service *Service) UpdateConfig(ctx context.Context, cfg Config) (Config, error) {
	cfg = cfg.normalized()
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	if err := database.SaveSetting(ctx, service.database, subscriptionConfigSetting, cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// TargetItem is a lightweight projection used to check subscription status.
type TargetItem struct {
	ID       int                 `json:"id"`
	Kind     string              `json:"kind"`
	TargetID string              `json:"target_id"`
	Title    string              `json:"title,omitempty"`
	Cover    string              `json:"cover,omitempty"`
	OriginID *int                `json:"origin_id,omitempty"`
	Status   subscription.Status `json:"status"`
}

func (service *Service) Targets(ctx context.Context, kind string) ([]TargetItem, error) {
	query := service.database.Subscription.Query()
	if kind != "" {
		query = query.Where(subscription.KindEQ(subscription.Kind(kind)))
	}
	fields := []string{
		subscription.FieldID,
		subscription.FieldKind,
		subscription.FieldTargetID,
		subscription.FieldOriginID,
		subscription.FieldStatus,
	}
	if kind == string(subscription.KindActor) {
		fields = append(fields, subscription.FieldTitle, subscription.FieldCover)
		query = query.Order(ent.Desc(subscription.FieldID))
	}
	records, err := query.Select(fields...).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("list subscription targets: %w", err)
	}
	result := make([]TargetItem, len(records))
	for index, record := range records {
		result[index] = TargetItem{
			ID:       record.ID,
			Kind:     string(record.Kind),
			TargetID: record.TargetID,
			Title:    record.Title,
			Cover:    record.Cover,
			OriginID: record.OriginID,
			Status:   record.Status,
		}
	}
	return result, nil
}

func (service *Service) List(ctx context.Context, kind string, page, limit int) ([]Item, error) {
	page = max(page, 1)
	query := service.database.Subscription.Query()
	if kind != "" {
		query = query.Where(subscription.KindEQ(subscription.Kind(kind)))
	}
	query = query.Order(ent.Desc(subscription.FieldID)).Offset((page - 1) * limit).Limit(limit)
	records, err := query.All(ctx)
	if err != nil {
		return nil, fmt.Errorf("list subscriptions: %w", err)
	}
	return items(records), nil
}

// ActorFeed lists the movie subscriptions spawned by one actor subscription (or all actors if actorSubscriptionID <= 0).
func (service *Service) ActorFeed(ctx context.Context, actorSubscriptionID, page, limit int) ([]Item, error) {
	result, err := service.ActorFeedPage(ctx, actorSubscriptionID, page, limit)
	return result.Items, err
}

// ActorFeedPage lists one actor feed page with a total over the same filter.
func (service *Service) ActorFeedPage(ctx context.Context, actorSubscriptionID, page, limit int) (ItemPage, error) {
	page = max(page, 1)
	query := service.database.Subscription.Query().
		Where(subscription.KindEQ(subscription.KindMovie)).
		Order(ent.Desc(subscription.FieldReleaseDate), ent.Desc(subscription.FieldID))
	if actorSubscriptionID > 0 {
		query = query.Where(subscription.OriginIDEQ(actorSubscriptionID))
	} else {
		query = query.Where(subscription.OriginIDNotNil())
	}
	total, err := query.Clone().Count(ctx)
	if err != nil {
		return ItemPage{}, fmt.Errorf("count actor feed: %w", err)
	}
	records, err := query.Offset((page - 1) * limit).Limit(limit).All(ctx)
	if err != nil {
		return ItemPage{}, fmt.Errorf("list actor feed: %w", err)
	}
	return ItemPage{Items: items(records), Total: total, Page: page, Limit: limit}, nil
}

func items(records []*ent.Subscription) []Item {
	result := make([]Item, len(records))
	for index, record := range records {
		result[index] = subscriptionItem(record)
	}
	return result
}

func subscriptionItem(record *ent.Subscription) Item {
	return Item{
		ID: record.ID, Kind: string(record.Kind), TargetID: record.TargetID, Code: record.Code,
		Title: record.Title, Cover: record.Cover, ReleaseDate: record.ReleaseDate, OriginID: record.OriginID,
		Status: record.Status, NextCheckAt: record.NextCheckAt, LastCheckedAt: record.LastCheckedAt,
		Checks: record.Checks, Error: record.Error, CreatedAt: record.CreatedAt, UpdatedAt: record.UpdatedAt,
	}
}
