package monitor

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"entgo.io/ent/dialect/sql"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/subscription"
	"github.com/ppxb/miyabi/internal/tasks"
)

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
	// Favorite marks feed works that match a favorited library movie.
	Favorite  bool      `json:"favorite,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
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

// ActressSource resolves an actress name to her FANZA id. The works themselves
// come from ActorFilmography, the same persisted list the actor page shows.
type ActressSource interface {
	ResolveActress(ctx context.Context, names []string) (string, error)
}

// ActorFilmography returns an actor's complete external works from the shared
// actor filmography, refreshing it when it was last synced at or before since.
// fanzaID is a source id resolved for the subscription; it is used as a lookup
// fallback when the actor profile has none.
type ActorFilmography func(ctx context.Context, key, fanzaID string, since time.Time) ([]domain.Movie, error)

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
// New works can be queued for automatic offline download.
type Service struct {
	database        *ent.Client
	discover        Discoverer
	fanza           ActressSource
	actors          ActorLookup
	filmography     ActorFilmography
	actorIDResolver ActorIDResolver
	tasks           *tasks.Service
	cleanupDone     atomic.Bool
}

func New(database *ent.Client, discover Discoverer, fanza ActressSource, actors ActorLookup, filmography ActorFilmography, taskSvc *tasks.Service) *Service {
	return &Service{database: database, discover: discover, fanza: fanza, actors: actors, filmography: filmography, tasks: taskSvc}
}

// SetActorIDResolver wires the optional JavDB account used to resolve an
// actor's JavDB id once. A nil resolver keeps JavDB disabled.
func (service *Service) SetActorIDResolver(resolver ActorIDResolver) {
	service.actorIDResolver = resolver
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

// ActorFeedPage lists one actor feed page with a total over the same filter.
// Works matching a favorited library movie are listed before the rest.
func (service *Service) ActorFeedPage(ctx context.Context, actorSubscriptionID, page, limit int) (ItemPage, error) {
	page = max(page, 1)
	query := service.database.Subscription.Query().
		Where(subscription.KindEQ(subscription.KindMovie))
	if actorSubscriptionID > 0 {
		query = query.Where(subscription.OriginIDEQ(actorSubscriptionID))
	} else {
		query = query.Where(subscription.OriginIDNotNil())
	}
	order := []subscription.OrderOption{ent.Desc(subscription.FieldReleaseDate), ent.Desc(subscription.FieldID)}
	keys, codes, err := service.favoriteFeedKeys(ctx)
	if err != nil {
		return ItemPage{}, err
	}
	if len(keys) > 0 {
		order = append([]subscription.OrderOption{favoriteFirstOrder(keys, codes)}, order...)
	}
	query = query.Order(order...)
	total, err := query.Clone().Count(ctx)
	if err != nil {
		return ItemPage{}, fmt.Errorf("count actor feed: %w", err)
	}
	records, err := query.Offset((page - 1) * limit).Limit(limit).All(ctx)
	if err != nil {
		return ItemPage{}, fmt.Errorf("list actor feed: %w", err)
	}
	result := items(records)
	markFavoriteFeedItems(records, result, keys, codes)
	return ItemPage{Items: result, Total: total, Page: page, Limit: limit}, nil
}

// markFavoriteFeedItems flags feed rows matching a favorited library movie,
// using the same keys as favoriteFirstOrder.
func markFavoriteFeedItems(records []*ent.Subscription, page []Item, keys, codes []string) {
	if len(keys) == 0 {
		return
	}
	keySet := make(map[string]bool, len(keys))
	for _, key := range keys {
		keySet[key] = true
	}
	codeSet := make(map[string]bool, len(codes))
	for _, code := range codes {
		codeSet[code] = true
	}
	for index, record := range records {
		if (record.WorkKey != nil && keySet[*record.WorkKey]) || codeSet[record.Code] {
			page[index].Favorite = true
		}
	}
}

// favoriteFeedKeys collects the catalogue keys and codes of favorited library
// movies so actor feeds can promote matching subscription rows.
func (service *Service) favoriteFeedKeys(ctx context.Context) (keys, codes []string, err error) {
	records, err := service.database.Movie.Query().
		Where(movie.FavoriteEQ(true)).
		Select(movie.FieldCode, movie.FieldManualCode).
		All(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("load favorite movies: %w", err)
	}
	seenKey := make(map[string]bool, len(records)*3)
	seenCode := make(map[string]bool, len(records)*2)
	addCode := func(code string) {
		code = strings.TrimSpace(code)
		if code == "" {
			return
		}
		if upper := strings.ToUpper(code); !seenCode[upper] {
			seenCode[upper] = true
			codes = append(codes, upper)
		}
		for _, key := range []string{codeid.Normalize(code), codeid.MatchKey(code)} {
			if key != "" && !seenKey[key] {
				seenKey[key] = true
				keys = append(keys, key)
			}
		}
	}
	for _, record := range records {
		addCode(record.Code)
		addCode(record.ManualCode)
	}
	return keys, codes, nil
}

// favoriteFirstOrder sorts subscription rows matching a favorited library
// movie ahead of the rest while preserving the order inside both groups.
func favoriteFirstOrder(keys, codes []string) subscription.OrderOption {
	keyArgs := make([]any, len(keys))
	for index, key := range keys {
		keyArgs[index] = key
	}
	codeArgs := make([]any, len(codes))
	for index, code := range codes {
		codeArgs[index] = code
	}
	return func(s *sql.Selector) {
		match := sql.Or(
			sql.In(s.C(subscription.FieldWorkKey), keyArgs...),
			sql.In(s.C(subscription.FieldCode), codeArgs...),
		)
		condition, args := match.Query()
		s.OrderExpr(sql.Expr("CASE WHEN "+condition+" THEN 0 ELSE 1 END", args...))
	}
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
