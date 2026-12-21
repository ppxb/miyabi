// Package actors exposes the canonical actor read model: provider-scoped Actor
// rows are linked to one ActorProfile when they are written, and a background
// worker enriches profiles with provider biographies, avatars and galleries.
package actors

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/predicate"
	"github.com/ppxb/miyabi/internal/gfriends"
	"github.com/ppxb/miyabi/internal/netx"
)

// ErrNotFound is returned when no actor matches the requested key.
var ErrNotFound = domain.E(domain.KindNotFound, "演员不存在", nil)

// Source is one provider-scoped reference to the canonical actor.
type Source struct {
	Provider string `json:"provider"`
	SourceID string `json:"source_id"`
	Name     string `json:"name"`
	Avatar   string `json:"avatar,omitempty"`
}

// Summary is a catalog-row view of one canonical actor.
type Summary struct {
	Key        string   `json:"key"`
	Name       string   `json:"name"`
	Avatar     string   `json:"avatar,omitempty"`
	MovieCount int      `json:"movie_count"`
	Sources    []Source `json:"sources"`
}

// Detail adds aliases, biography fields and the image count for the actor page.
type Detail struct {
	Summary
	Aliases      []string `json:"aliases"`
	Names        []string `json:"names"`
	ImageCount   int      `json:"image_count"`
	SummaryText  string   `json:"summary,omitempty"`
	Birthday     string   `json:"birthday,omitempty"`
	Height       int      `json:"height,omitempty"`
	CupSize      string   `json:"cup_size,omitempty"`
	Measurements string   `json:"measurements,omitempty"`
	BloodType    string   `json:"blood_type,omitempty"`
	Nationality  string   `json:"nationality,omitempty"`
	Hobby        string   `json:"hobby,omitempty"`
	Skill        string   `json:"skill,omitempty"`
	DebutDate    string   `json:"debut_date,omitempty"`
	SourceURL    string   `json:"source_url,omitempty"`
	// Enriching reports that provider lookups were still running when the
	// request stopped waiting; the page can poll until they finish.
	Enriching bool `json:"enriching,omitempty"`
	// Enriched reports that every enabled actor provider was consulted and no
	// enrichment round is pending.
	Enriched bool `json:"enriched"`
	// SourceLinks are the provider pages that supplied the profile.
	SourceLinks []SourceLink `json:"source_links,omitempty"`
}

// SourceLink is one provider page that supplied a profile.
type SourceLink struct {
	Provider string `json:"provider"`
	URL      string `json:"url"`
}

// Page is one page of the actor catalog.
type Page struct {
	Actors []Summary `json:"actors"`
	Total  int       `json:"total"`
	Page   int       `json:"page"`
	Limit  int       `json:"limit"`
}

// Service builds canonical actor views from the ent actor rows and gfriends.
type Service struct {
	db        *ent.Client
	gfriends  *gfriends.Client
	dataDir   string
	imageHTTP *netx.Client
	providers []Provider
	// fileScope restricts the catalog, counts and details to movies that have
	// a file in the currently visible library sources.
	fileScope func(context.Context) (predicate.File, error)
	persistMu sync.Mutex
	// reconcileMu serializes profile identity merges, including the targeted
	// merge after enrichment and the cross-language merge after a scrape, so a
	// snapshot cannot be merged away mid-flight; mergeProfiles itself only
	// serializes one tx.
	reconcileMu sync.Mutex
	// queue keeps the cyclic position of the enrichment cursor: it cycles
	// followed profiles first, then the rest, so a permanently failing profile
	// cannot block every other profile.
	queue enrichQueue
	// enrichFlightMu guards enrichInFlight, the set of profiles currently being
	// enriched. It is held only for map bookkeeping, never across provider I/O,
	// so a slow lookup cannot block enrichment of other profiles.
	enrichFlightMu sync.Mutex
	enrichInFlight map[int]struct{}
	// settingsMu guards the cached actor source switches. They change only
	// through UpdateSettings in this process, so the cache refreshes there.
	settingsMu     sync.RWMutex
	settings       []domain.SourceToggle
	settingsLoaded bool
	// filmSyncMu guards filmSyncInFlight, filmSyncRetry, and filmSyncSlots. The
	// in-flight jobs deduplicate per-profile syncs and wake callers waiting for
	// one, the retry map backs off after failures, and the slot channel bounds
	// concurrent full syncs.
	filmSyncMu       sync.Mutex
	filmSyncInFlight map[int]*filmographyJob
	filmSyncRetry    map[int]time.Time
	filmSyncSlots    chan struct{}
	// background runs filmography sync jobs; tests replace it to control timing.
	background func(func())
}

func New(db *ent.Client, g *gfriends.Client, dataDir string, imageHTTP *netx.Client, providers ...Provider) *Service {
	return &Service{
		db:               db,
		gfriends:         g,
		dataDir:          dataDir,
		imageHTTP:        imageHTTP,
		providers:        providers,
		enrichInFlight:   make(map[int]struct{}),
		filmSyncInFlight: make(map[int]*filmographyJob),
		filmSyncRetry:    make(map[int]time.Time),
		filmSyncSlots:    make(chan struct{}, filmographySyncConcurrency),
		background:       func(fn func()) { go fn() },
	}
}

// SetFileScope binds the library file scope so actors without any visible
// movie are hidden and counts only include visible movies. Call during startup;
// nil disables scoping.
func (s *Service) SetFileScope(scope func(context.Context) (predicate.File, error)) {
	s.fileScope = scope
}

const (
	actorSourcesSetting       = "metadata.actor_sources"
	actorAliasBackfillSetting = "metadata.actor_alias_backfill"
)

var actorSourceIDs = map[string]bool{
	"avactress":  true,
	"minnano-av": true,
	"gfriends":   true,
}

func defaultActorSources() []domain.SourceToggle {
	return []domain.SourceToggle{
		{ID: "avactress", Enabled: true},
		{ID: "minnano-av", Enabled: true},
		{ID: "gfriends", Enabled: true},
	}
}

// Settings returns the actor data source switches (merged with defaults). The
// switches are read once and cached; avatar and enrichment hot paths call this
// for every profile, so they must not decode the setting on each call.
func (s *Service) Settings(ctx context.Context) ([]domain.SourceToggle, error) {
	s.settingsMu.RLock()
	if s.settingsLoaded {
		settings := slices.Clone(s.settings)
		s.settingsMu.RUnlock()
		return settings, nil
	}
	s.settingsMu.RUnlock()

	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if !s.settingsLoaded {
		stored, found, err := database.LoadSetting[[]domain.SourceToggle](ctx, s.db, actorSourcesSetting)
		if err != nil {
			return nil, err
		}
		if found {
			s.settings = domain.MergeSourceToggles(stored, defaultActorSources())
		} else {
			s.settings = defaultActorSources()
		}
		s.settingsLoaded = true
	}
	return slices.Clone(s.settings), nil
}

// UpdateSettings validates and persists the actor data source switches.
func (s *Service) UpdateSettings(ctx context.Context, settings []domain.SourceToggle) error {
	if err := domain.ValidateSourceToggles(settings, actorSourceIDs, "演员来源"); err != nil {
		return err
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if err := database.SaveSetting(ctx, s.db, actorSourcesSetting, settings); err != nil {
		return err
	}
	s.settings = domain.MergeSourceToggles(settings, defaultActorSources())
	s.settingsLoaded = true
	return nil
}

func (s *Service) sourceEnabled(ctx context.Context, id string) bool {
	settings, err := s.Settings(ctx)
	if err != nil {
		return true
	}
	for _, item := range settings {
		if item.ID == id {
			return item.Enabled
		}
	}
	return true
}

// translationOnlyProviders list actor sources whose names are third-party
// translations rather than identity. Their rows stay attached to the movie for
// display, join an existing profile only by an exact spelling, and never create
// a profile or add an alias.
var translationOnlyProviders = map[string]bool{"freejavbt": true}
