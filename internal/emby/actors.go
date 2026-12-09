package emby

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"
	"golang.org/x/time/rate"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/actor"
	"github.com/ppxb/miyabi/internal/ent/actoralias"
	"github.com/ppxb/miyabi/internal/ent/actorprofile"
	"github.com/ppxb/miyabi/internal/gfriends"
)

// AvatarResolver returns the avatar the app itself shows for an actor profile,
// so the media-server sync reuses one priority chain instead of its own.
type AvatarResolver interface {
	Avatar(ctx context.Context, profileID int) (domain.Media, bool, error)
}

// MediaFetcher downloads actor images through their metadata source.
type MediaFetcher interface {
	Image(context.Context, domain.ImageCandidate) (domain.Media, error)
}

type actorSync struct {
	db               *ent.Client
	client           *embyClient
	config           func() Config
	gfriends         *gfriends.Client
	media            MediaFetcher
	avatars          AvatarResolver
	ctx              context.Context
	cancel           context.CancelFunc
	mu               sync.Mutex
	timer            *time.Timer
	closed           bool
	running          bool
	runCancel        context.CancelFunc
	wg               sync.WaitGroup
	avatarNotFoundMu sync.Mutex
	avatarNotFound   map[string]time.Time
}

func newActorSync(db *ent.Client, client *embyClient, config func() Config, gfriends *gfriends.Client, media MediaFetcher, avatars AvatarResolver) *actorSync {
	ctx, cancel := context.WithCancel(context.Background())
	return &actorSync{db: db, client: client, config: config, gfriends: gfriends, media: media, avatars: avatars, ctx: ctx, cancel: cancel, avatarNotFound: make(map[string]time.Time)}
}

var errActorSyncBusy = errors.New("actor sync already running")

const (
	// avatarSyncWorkers bounds concurrent Emby requests and avatar uploads.
	avatarSyncWorkers = 4
	// avatarSyncInterval keeps avatar resolutions at the previous 200ms pace
	// while the pool overlaps their network latency.
	avatarSyncInterval = 200 * time.Millisecond
)

func (s *actorSync) schedule(delay time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if s.timer != nil {
		s.timer.Stop()
	}
	s.timer = time.AfterFunc(delay, func() {
		ctx, cancel := context.WithTimeout(s.ctx, 15*time.Minute)
		defer cancel()
		_, err := s.run(ctx)
		if errors.Is(err, errActorSyncBusy) {
			s.schedule(10 * time.Second)
		} else if err != nil && !errors.Is(err, context.Canceled) {
			slog.WarnContext(ctx, "emby actor avatar sync finished with error", "error", err)
		}
	})
}

func (s *actorSync) run(ctx context.Context) (int, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, context.Canceled
	}
	if s.running {
		s.mu.Unlock()
		return 0, errActorSyncBusy
	}
	s.running = true
	ctx, cancel := context.WithCancel(ctx)
	s.runCancel = cancel
	s.wg.Add(1)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.running = false
		s.runCancel = nil
		s.mu.Unlock()
		s.wg.Done()
	}()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	defer cancel()
	cfg := s.config()
	if !cfg.ready() || !cfg.IsSyncActors() {
		return 0, nil
	}
	return s.syncAvatars(ctx, cfg)
}

// Configuration changes stop pending and in-flight work before scheduling a new run.
func (s *actorSync) reconfigure() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.timer != nil {
		s.timer.Stop()
	}
	if s.runCancel != nil {
		s.runCancel()
	}
}

func (s *actorSync) close() {
	s.mu.Lock()
	s.closed = true
	if s.timer != nil {
		s.timer.Stop()
	}
	s.cancel()
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *actorSync) syncAvatars(ctx context.Context, cfg Config) (int, error) {
	g, media := s.gfriends, s.media
	people, err := s.client.persons(ctx, cfg)
	if err != nil {
		return 0, fmt.Errorf("list persons for avatar sync: %w", err)
	}

	if len(people) == 0 {
		return 0, nil
	}

	canCacheMiss := true
	if g != nil {
		if err := g.EnsureIndex(ctx); err != nil {
			// Skip GFriends for this run instead of re-downloading its index per actor.
			slog.WarnContext(ctx, "gfriends index unavailable; using source avatars only", "error", err)
			g = nil
			canCacheMiss = false
		}
	}

	catalog, err := s.loadCatalog(ctx)
	if err != nil {
		return 0, fmt.Errorf("load actors for avatar sync: %w", err)
	}

	slog.InfoContext(ctx, "emby actor avatar sync started", "person_count", len(people))
	var uploaded atomic.Int64
	limiter := rate.NewLimiter(rate.Every(avatarSyncInterval), 1)
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(avatarSyncWorkers)

	for _, person := range people {
		group.Go(func() error {
			if err := groupCtx.Err(); err != nil {
				return err
			}

			if s.isAvatarNotFound(person.Name) {
				return nil
			}
			valid, err := s.client.hasValidAvatar(groupCtx, cfg, person)
			if err != nil {
				if groupCtx.Err() != nil {
					return groupCtx.Err()
				}
				// An unavailable image-details endpoint does not prove the image is broken.
				slog.WarnContext(groupCtx, "failed to inspect actor avatar", "name", person.Name, "error", err)
				return nil
			}
			if valid {
				return nil
			}

			if err := limiter.Wait(groupCtx); err != nil {
				return err
			}
			avatar, found, lookupErr := s.findAvatar(groupCtx, g, media, person.Name, catalog)
			if found {
				if err := s.client.uploadAvatar(groupCtx, cfg, person.ID, avatar); err != nil {
					slog.WarnContext(groupCtx, "failed to upload avatar for actor", "name", person.Name, "error", err)
				} else {
					uploaded.Add(1)
					slog.DebugContext(groupCtx, "uploaded actor avatar to emby", "name", person.Name)
				}
			} else if lookupErr != nil {
				slog.WarnContext(groupCtx, "failed to resolve actor avatar", "name", person.Name, "error", lookupErr)
			} else if canCacheMiss {
				s.markAvatarNotFound(person.Name)
			}
			if err := groupCtx.Err(); err != nil {
				return err
			}
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return int(uploaded.Load()), err
	}

	total := int(uploaded.Load())
	slog.InfoContext(ctx, "emby actor avatar sync completed", "uploaded", total, "total_persons", len(people))
	return total, nil
}

const defaultAvatarNotFoundTTL = 24 * time.Hour

func (s *actorSync) isAvatarNotFound(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	s.avatarNotFoundMu.Lock()
	defer s.avatarNotFoundMu.Unlock()
	if s.avatarNotFound == nil {
		return false
	}
	expiresAt, ok := s.avatarNotFound[name]
	if !ok {
		return false
	}
	if time.Now().After(expiresAt) {
		delete(s.avatarNotFound, name)
		return false
	}
	return true
}

// actorCatalog snapshots the actor tables once per sync run. Emby lists a name
// for every person, while actor names are not indexed; turning those per-person
// scans into map reads is what keeps the run from issuing N full table scans.
type actorCatalog struct {
	profileByActorName map[string]int
	profileByName      map[string]int
	profileByKey       map[string]int
	avatarsByActorName map[string][]actorAvatar
}

type actorAvatar struct {
	provider string
	url      string
}

func (s *actorSync) loadCatalog(ctx context.Context) (*actorCatalog, error) {
	catalog := &actorCatalog{
		profileByActorName: make(map[string]int),
		profileByName:      make(map[string]int),
		profileByKey:       make(map[string]int),
		avatarsByActorName: make(map[string][]actorAvatar),
	}
	actors, err := s.db.Actor.Query().
		Select(actor.FieldName, actor.FieldProvider, actor.FieldAvatar).
		WithProfile(func(q *ent.ActorProfileQuery) { q.Select(actorprofile.FieldID) }).
		Order(ent.Asc(actor.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range actors {
		if row.Edges.Profile != nil {
			if _, ok := catalog.profileByActorName[row.Name]; !ok {
				catalog.profileByActorName[row.Name] = row.Edges.Profile.ID
			}
		}
		if row.Avatar != nil && *row.Avatar != "" {
			catalog.avatarsByActorName[row.Name] = append(catalog.avatarsByActorName[row.Name], actorAvatar{provider: row.Provider, url: *row.Avatar})
		}
	}
	profiles, err := s.db.ActorProfile.Query().
		Select(actorprofile.FieldID, actorprofile.FieldName, actorprofile.FieldMatchKey).
		WithAliases(func(q *ent.ActorAliasQuery) { q.Select(actoralias.FieldNormalized) }).
		Order(ent.Asc(actorprofile.FieldID)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	for _, profile := range profiles {
		catalog.rememberProfileName(profile.Name, profile.ID)
		catalog.rememberProfileKey(profile.MatchKey, profile.ID)
		for _, alias := range profile.Edges.Aliases {
			catalog.rememberProfileKey(alias.Normalized, profile.ID)
		}
	}
	return catalog, nil
}

func (c *actorCatalog) rememberProfileName(name string, profileID int) {
	if name == "" {
		return
	}
	if _, ok := c.profileByName[name]; !ok {
		c.profileByName[name] = profileID
	}
}

func (c *actorCatalog) rememberProfileKey(key string, profileID int) {
	if key == "" {
		return
	}
	if _, ok := c.profileByKey[key]; !ok {
		c.profileByKey[key] = profileID
	}
}

// profileOf returns the catalog profile a person name belongs to, or 0 when the
// app does not know this actor.
func (c *actorCatalog) profileOf(name string) int {
	if profileID, ok := c.profileByActorName[name]; ok {
		return profileID
	}
	// The exported NFO carries the profile's canonical name, which not every
	// actor row uses: a profile promoted to its Japanese name keeps its rows'
	// spellings, so match the directory's names and aliases too.
	normalized := domain.NormalizeActorName(name)
	if normalized == "" {
		return 0
	}
	if profileID, ok := c.profileByName[name]; ok {
		return profileID
	}
	return c.profileByKey[normalized]
}

func (s *actorSync) markAvatarNotFound(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	s.avatarNotFoundMu.Lock()
	defer s.avatarNotFoundMu.Unlock()
	if s.avatarNotFound == nil {
		s.avatarNotFound = make(map[string]time.Time)
	}
	s.avatarNotFound[name] = time.Now().Add(defaultAvatarNotFoundTTL)
}

// ClearAvatarNotFoundCache empties the negative cache for actor avatar resolution.
func (s *actorSync) clearCache() {
	s.avatarNotFoundMu.Lock()
	defer s.avatarNotFoundMu.Unlock()
	clear(s.avatarNotFound)
}

// findAvatar resolves a person's avatar. A known actor uses the app's own chain
// (every spelling of the profile, placeholder filtering, provider avatars), so
// Emby and the UI show the same portrait. People the catalog does not know fall
// back to GFriends by name, and the avatar scraped with the movie is the last
// resort.
func (s *actorSync) findAvatar(ctx context.Context, g *gfriends.Client, media MediaFetcher, name string, catalog *actorCatalog) (domain.Media, bool, error) {
	if s.isAvatarNotFound(name) {
		return domain.Media{}, false, nil
	}
	var upstreamErr error
	known := false
	if s.avatars != nil {
		pid := catalog.profileOf(name)
		if pid != 0 {
			known = true
			avatar, found, err := s.avatars.Avatar(ctx, pid)
			if err != nil {
				upstreamErr = err
			} else if found {
				return avatar, true, nil
			}
		}
	}
	// A known actor's chain already tried GFriends under every spelling; the
	// name-based lookup is only for people the catalog has no profile for.
	if !known && g != nil {
		data, err := g.FetchAvatar(ctx, name)
		if err == nil && len(data) > 0 {
			return domain.Media{ContentType: http.DetectContentType(data), Body: data}, true, nil
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			upstreamErr = err
		}
	}
	if media == nil {
		return domain.Media{}, false, upstreamErr
	}
	actors := catalog.avatarsByActorName[name]
	if len(actors) == 0 {
		return domain.Media{}, false, upstreamErr
	}
	var imageErr error
	for _, act := range actors {
		image, err := media.Image(ctx, domain.ImageCandidate{Provider: act.provider, URL: act.url, Role: "avatar"})
		if err == nil {
			return image, true, nil
		}
		imageErr = errors.Join(imageErr, err)
	}
	return domain.Media{}, false, errors.Join(upstreamErr, imageErr)
}
