// Package metadata resolves movie metadata independently of discovery and ownership.
package metadata

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/metadatacache"
)

var (
	ErrNotFound       = errors.New("metadata not found")
	errAbandoned      = errors.New("metadata supplemental fetch abandoned")
	errSourceCooldown = errors.New("metadata source in cooldown")
)

const (
	authSlotCapacity     = 4
	suppSlotCapacity     = 6
	mediaSlotCapacity    = 8
	suppFailureThreshold = 3
	suppCooldownDuration = 2 * time.Minute
)

// Source returns confirmed identities, never the closest unverified search hit.
type Source interface {
	ID() string
	Supports(code string) bool
	Fetch(context.Context, domain.MovieRef) (domain.MovieMetadata, error)
	Media(context.Context, string) (domain.Media, error)
	Policy() SourcePolicy
}

// HeaderSource is implemented by sources that can stream an image's leading
// bytes for dimension checks before the full payload is downloaded.
type HeaderSource interface {
	MediaHeader(context.Context, string) (domain.Media, bool, error)
}

type inflightFetch struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	val     domain.MovieMetadata
	err     error
}

type sourceHealth struct {
	failures int
	until    time.Time
}

type Service struct {
	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup
	closed     bool
	db         *ent.Client
	sources    map[string]Source
	mu         sync.RWMutex
	settings   []domain.SourceToggle
	flights    map[string]*inflightFetch
	health     map[string]sourceHealth
	authSlots  chan struct{}
	suppSlots  chan struct{}
	mediaSlots chan struct{}
}

func New(ctx context.Context, db *ent.Client, sources ...Source) (*Service, error) {
	s := &Service{
		db:         db,
		sources:    make(map[string]Source),
		flights:    make(map[string]*inflightFetch),
		health:     make(map[string]sourceHealth),
		authSlots:  make(chan struct{}, authSlotCapacity),
		suppSlots:  make(chan struct{}, suppSlotCapacity),
		mediaSlots: make(chan struct{}, mediaSlotCapacity),
	}
	s.ctx, s.cancel = context.WithCancel(ctx)
	for _, source := range sources {
		if _, exists := s.sources[source.ID()]; exists {
			return nil, fmt.Errorf("duplicate metadata source %s", source.ID())
		}
		s.sources[source.ID()] = source
		s.settings = append(s.settings, domain.SourceToggle{ID: source.ID(), Enabled: true})
	}
	settings, found, err := database.LoadSetting[[]domain.SourceToggle](ctx, db, "metadata.sources")
	if err != nil {
		return nil, err
	}
	if found {
		s.settings = domain.MergeSourceToggles(settings, s.settings)
	}
	slices.SortStableFunc(s.settings, func(a, b domain.SourceToggle) int {
		return cmp.Compare(s.order(a.ID), s.order(b.ID))
	})
	if err := s.validate(s.settings); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Service) Settings() []domain.SourceToggle {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.settings)
}

func (s *Service) validate(settings []domain.SourceToggle) error {
	if err := domain.ValidateSourceToggles(settings, s.sources, "刮削来源"); err != nil {
		return err
	}
	for i, item := range settings {
		if i > 0 && s.order(settings[i-1].ID) > s.order(item.ID) {
			return domain.E(domain.KindInvalid, "FANZA 必须为首选来源", nil)
		}
	}
	return nil
}

func (s *Service) UpdateSettings(ctx context.Context, settings []domain.SourceToggle) error {
	if err := s.validate(settings); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := database.SaveSetting(ctx, s.db, "metadata.sources", settings); err != nil {
		return err
	}
	s.settings = slices.Clone(settings)
	return nil
}

// Resolve queries every enabled source for each identity layer concurrently and
// merges the collected results in source order. No source is privileged; a
// network failure never permits a weaker identity.
func (s *Service) Resolve(ctx context.Context, ref domain.MovieRef) (domain.MovieMetadata, error) {
	return s.resolve(ctx, ref)
}

func (s *Service) resolve(ctx context.Context, ref domain.MovieRef) (domain.MovieMetadata, error) {
	settings := s.Settings()
	var failures []error
	var failedSources []string
	var supplementalFailures []error
	var supplementalSources []string
	// Without an authoritative source nothing can confirm a title, so a
	// supplemental outage still leaves the scrape retryable.
	authoritative := false
	for _, setting := range settings {
		if setting.Enabled && s.authoritative(setting.ID) {
			authoritative = true
			break
		}
	}
	for _, layer := range codeid.Layers(ref.Code) {
		// Query every enabled source for this layer concurrently, then merge the
		// collected results in source order. Authoritative sources always finish;
		// best-effort supplemental sources are abandoned once the fields the
		// detail page needs are already present.
		prefetched := s.prefetchLayer(ctx, layer, ref.Refresh)
		type outcome struct {
			id     string
			result domain.MovieMetadata
			err    error
			used   bool
		}
		outcomes := make([]outcome, len(settings))
		finished := make([]bool, len(settings))
		completed := make(chan int, len(settings))
		workCtx, cancelWork := context.WithCancelCause(ctx)
		active := 0
		remainingAuthoritative := 0
		for i, setting := range settings {
			if !setting.Enabled {
				continue
			}
			source := s.sources[setting.ID]
			if source == nil {
				continue
			}
			active++
			if s.authoritative(setting.ID) {
				remainingAuthoritative++
			}
			outcomes[i] = outcome{id: setting.ID, used: true}
			go func(index int, source Source) {
				result, err := s.resolveLayer(workCtx, source, ref, layer, prefetched)
				outcomes[index].result = result
				outcomes[index].err = err
				completed <- index
			}(i, source)
		}
		collect := func() domain.MovieMetadata {
			var results []domain.MovieMetadata
			for index, item := range outcomes {
				if !finished[index] || !item.used || item.err != nil || item.result.Detail.Code == "" {
					continue
				}
				results = append(results, item.result)
			}
			if len(results) == 0 {
				return domain.MovieMetadata{}
			}
			return merge(results, s.plotFallback)
		}
		abandoned := false
		for finishedCount := 0; finishedCount < active; finishedCount++ {
			select {
			case <-ctx.Done():
				cancelWork(ctx.Err())
				return domain.MovieMetadata{}, ctx.Err()
			case index := <-completed:
				finished[index] = true
				justFinishedAuth := false
				if s.authoritative(outcomes[index].id) {
					remainingAuthoritative--
					justFinishedAuth = remainingAuthoritative == 0
				}
				hasNewData := justFinishedAuth || (outcomes[index].err == nil && outcomes[index].result.Detail.Code != "")
				if !abandoned && !ref.Refresh && authoritative && active > 0 && remainingAuthoritative == 0 &&
					hasNewData && metadataFieldsComplete(collect().Detail) {
					abandoned = true
					cancelWork(errAbandoned)
				}
			}
		}
		cancelWork(nil)
		var results []domain.MovieMetadata
		var confirmedCode string
		var femaleCast []string
		layerFailure := false
		for _, item := range outcomes {
			if !item.used {
				continue
			}
			if abandoned && !s.authoritative(item.id) && item.err != nil {
				// The source was cancelled after authoritative data was complete.
				continue
			}
			if item.err != nil {
				if errors.Is(item.err, ErrNotFound) {
					continue
				}
				if !s.authoritative(item.id) {
					// Supplemental sources are best effort: their outage must not
					// hide a title another source carries, block a weaker code layer,
					// or surface as a network failure the main sources did not have.
					if errors.Is(item.err, errSourceCooldown) {
						slog.DebugContext(ctx, "supplemental metadata source skipped during cooldown", "source", item.id)
					} else {
						slog.WarnContext(ctx, "supplemental metadata source failed", "source", item.id, "error", item.err)
					}
					supplementalFailures = append(supplementalFailures, fmt.Errorf("%s: %w", item.id, item.err))
					if !slices.Contains(supplementalSources, item.id) {
						supplementalSources = append(supplementalSources, item.id)
					}
					continue
				}
				failures = append(failures, fmt.Errorf("%s: %w", item.id, item.err))
				if !slices.Contains(failedSources, item.id) {
					failedSources = append(failedSources, item.id)
				}
				layerFailure = true
				continue
			}
			if code := item.result.Detail.Code; code != "" {
				if confirmedCode == "" {
					confirmedCode = code
				} else if !codeid.IsFormatEquivalent(confirmedCode, code) {
					return domain.MovieMetadata{}, domain.E(domain.KindConflict, "来源匹配到了不同影片，无法自动合并", nil)
				}
			}
			results = append(results, item.result)
			if item.id == "avwho" {
				// Keep the actress list even after actor names are deduplicated by merge.
				femaleCast = slices.Clone(item.result.FemaleCast)
			}
		}
		var merged domain.MovieMetadata
		if len(results) > 0 {
			merged = merge(results, s.plotFallback)
			merged.FemaleCast = femaleCast
			if len(femaleCast) > 0 {
				// avwho confirmed this cast: its actress list is authoritative, so
				// drop other sources' wrong or duplicate actors from this movie.
				merged.Detail.Actors = confirmedActors(merged.Detail.Actors, femaleCast)
			}
		}
		if err := ctx.Err(); err != nil {
			return domain.MovieMetadata{}, err
		}
		if merged.Detail.Code != "" {
			return attachSourceIdentity(merged), nil
		}
		if layerFailure {
			break
		}
	}
	if len(failures) > 0 {
		message := "刮削来源查询失败: " + strings.Join(failedSources, "、") + "，请检查网络和代理设置"
		return domain.MovieMetadata{}, domain.E(domain.KindUpstream, message, errors.Join(failures...))
	}
	if len(supplementalFailures) > 0 && !authoritative {
		message := "刮削来源查询失败: " + strings.Join(supplementalSources, "、") + "，请检查网络和代理设置"
		return domain.MovieMetadata{}, domain.E(domain.KindUpstream, message, errors.Join(supplementalFailures...))
	}
	return domain.MovieMetadata{}, domain.E(domain.KindNotFound, "已启用的来源未找到可确认的影片资料", ErrNotFound)
}

// metadataFieldsComplete reports whether the detail page's non-optional fields
// are present. Magnet links are owned by the independent magnet endpoint and
// are never cancelled by this fast path. Release date, duration, rating, maker,
// series, director and plot are desirable but must not hold a slow source open.
func metadataFieldsComplete(detail domain.MovieDetail) bool {
	return detail.Code != "" &&
		detail.Title != "" &&
		detail.Cover != "" &&
		len(detail.Actors) > 0 &&
		len(detail.Tags) > 0 &&
		len(detail.PreviewImages) > 0
}

// confirmedActors keeps only actors named in the confirmed avwho cast. Matching
// uses the same NormalizeActorName key as merge and the actor catalog, so the
// kept entry can still carry the ID or avatar supplied by another source for
// the same actress.
func confirmedActors(actors []domain.Actor, femaleCast []string) []domain.Actor {
	wanted := make(map[string]bool, len(femaleCast))
	for _, name := range femaleCast {
		if key := domain.NormalizeActorName(name); key != "" {
			wanted[key] = true
		}
	}
	kept := make([]domain.Actor, 0, len(actors))
	for _, actor := range actors {
		if wanted[domain.NormalizeActorName(actor.Name)] {
			kept = append(kept, actor)
		}
	}
	return kept
}

// prefetchLayer loads this layer's cache rows for every provider in one query,
// so each enabled source does not round-trip the database on its own. A
// refresh bypasses the cache; a failed prefetch falls back to the per-source
// lookup in fetch.
func (s *Service) prefetchLayer(ctx context.Context, codes []string, refresh bool) map[string]*ent.MetadataCache {
	if refresh || len(codes) == 0 {
		return nil
	}
	entries, err := s.db.MetadataCache.Query().Where(metadatacache.CodeIn(codes...)).All(ctx)
	if err != nil {
		return nil
	}
	prefetched := make(map[string]*ent.MetadataCache, len(entries))
	for _, entry := range entries {
		prefetched[entry.Provider+":"+entry.Code] = entry
	}
	return prefetched
}

func (s *Service) resolveLayer(ctx context.Context, source Source, ref domain.MovieRef, codes []string, prefetched map[string]*ent.MetadataCache) (domain.MovieMetadata, error) {
	var matched domain.MovieMetadata
	for _, code := range codes {
		if !source.Supports(code) {
			continue
		}
		candidate := ref
		candidate.Code = code
		candidate.SearchJavDB = ref.SearchJavDB && code == ref.Code
		result, err := s.fetch(ctx, source, candidate, prefetched)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return domain.MovieMetadata{}, err
		}
		if matched.Detail.Code != "" && !codeid.IsFormatEquivalent(matched.Detail.Code, result.Detail.Code) {
			return domain.MovieMetadata{}, domain.E(domain.KindConflict, "同层候选无法唯一匹配影片", nil)
		}
		matched = result
	}
	if matched.Detail.Code == "" {
		return matched, ErrNotFound
	}
	return matched, nil
}

// attachSourceIdentity surfaces the JavDB catalogue id when a JavDB source is
// present (some callers rely on it); otherwise the movie id stays empty. JavDB
// is optional: when absent, nothing breaks.
func attachSourceIdentity(result domain.MovieMetadata) domain.MovieMetadata {
	result.Detail.ID = ""
	for _, source := range result.Detail.Sources {
		if source.Provider == "javdb" {
			result.Detail.ID = source.ID
			break
		}
	}
	return result
}

// Fallback is used after independent artwork downloads fail. It checks only
// the confirmed code, never downgrading to another film to obtain an image.
func (s *Service) Fallback(ctx context.Context, ref domain.MovieRef) (domain.MovieMetadata, error) {
	source := s.fallbackSource()
	if source == nil {
		return domain.MovieMetadata{}, ErrNotFound
	}
	ref.Code = codeid.Normalize(ref.Code)
	result, err := s.fetch(ctx, source, ref, nil)
	if err != nil {
		return domain.MovieMetadata{}, err
	}
	return attachSourceIdentity(result), nil
}

func usableCacheEntry(entry *ent.MetadataCache, ref domain.MovieRef) bool {
	if entry == nil || !time.Now().Before(entry.ExpiresAt) {
		return false
	}
	if entry.Provider != "javdb" {
		return true
	}
	// Older JavDB misses include requests that had neither an ID nor access to search.
	return entry.Result != nil && (ref.JavdbID == "" || entry.Result.Detail.ID == ref.JavdbID)
}

func (s *Service) fetch(ctx context.Context, source Source, ref domain.MovieRef, prefetched map[string]*ent.MetadataCache) (domain.MovieMetadata, error) {
	code := codeid.Normalize(ref.Code)
	ref.Code = code
	key := source.ID() + ":" + code
	if ref.Refresh {
		key += ":refresh"
	} else if entry := prefetched[key]; usableCacheEntry(entry, ref) {
		// The layer prefetch already read this row; answer from it instead of
		// entering the shared request. Close still wins over a cached row, as it
		// does inside the shared request.
		s.mu.RLock()
		closed := s.closed
		s.mu.RUnlock()
		if closed {
			return domain.MovieMetadata{}, context.Canceled
		}
		if entry.Result == nil {
			return domain.MovieMetadata{}, ErrNotFound
		}
		return *entry.Result, nil
	}
	if source.ID() == "javdb" {
		// A concurrent anonymous lookup cannot answer a search or an explicit ID.
		key += fmt.Sprintf(":%s:%t", ref.JavdbID, ref.SearchJavDB)
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return domain.MovieMetadata{}, context.Canceled
	}
	if !ref.Refresh && s.inCooldownLocked(source.ID()) {
		s.mu.Unlock()
		return domain.MovieMetadata{}, errSourceCooldown
	}
	flight, joined := s.flights[key]
	if joined {
		flight.waiters++
		s.mu.Unlock()
	} else {
		reqCtx, cancel := context.WithCancel(s.ctx)
		flight = &inflightFetch{done: make(chan struct{}), cancel: cancel, waiters: 1}
		s.flights[key] = flight
		s.wg.Add(1)
		s.mu.Unlock()
		go s.runFetch(reqCtx, key, flight, source, ref, code, prefetched != nil)
	}

	select {
	case <-ctx.Done():
		s.mu.Lock()
		flight.waiters--
		if flight.waiters == 0 && errors.Is(context.Cause(ctx), errAbandoned) {
			if s.flights[key] == flight {
				delete(s.flights, key)
			}
			flight.cancel()
		}
		s.mu.Unlock()
		return domain.MovieMetadata{}, ctx.Err()
	case <-flight.done:
		s.mu.Lock()
		flight.waiters--
		s.mu.Unlock()
		if flight.err != nil {
			return domain.MovieMetadata{}, flight.err
		}
		return flight.val, nil
	}
}

func (s *Service) runFetch(
	reqCtx context.Context,
	key string,
	flight *inflightFetch,
	source Source,
	ref domain.MovieRef,
	code string,
	prefetchedReady bool,
) {
	defer s.wg.Done()
	defer func() {
		flight.cancel()
		s.mu.Lock()
		if s.flights[key] == flight {
			delete(s.flights, key)
		}
		s.mu.Unlock()
		close(flight.done)
	}()

	if !ref.Refresh && !prefetchedReady {
		entry, err := s.db.MetadataCache.Query().Where(metadatacache.ProviderEQ(source.ID()), metadatacache.CodeEQ(code)).Only(reqCtx)
		if err != nil && !ent.IsNotFound(err) {
			flight.err = err
			return
		}
		if usableCacheEntry(entry, ref) {
			if entry.Result == nil {
				flight.err = ErrNotFound
				return
			}
			flight.val = *entry.Result
			return
		}
	}

	slots := s.slotsFor(source)
	select {
	case slots <- struct{}{}:
	case <-reqCtx.Done():
		flight.err = reqCtx.Err()
		return
	}
	defer func() { <-slots }()

	// A queued request observes source disabling before starting network I/O.
	if !s.enabled(source.ID()) {
		flight.err = ErrNotFound
		return
	}

	// Start the per-source timeout after acquiring a slot so queueing behind
	// other requests never burns the upstream network budget.
	timeout := cmp.Or(source.Policy().Timeout, 25*time.Second)
	fetchCtx, cancelFetch := context.WithTimeout(reqCtx, timeout)
	defer cancelFetch()

	result, err := source.Fetch(fetchCtx, ref)
	if err != nil && !errors.Is(err, ErrNotFound) {
		if reqCtx.Err() == nil {
			s.recordFailure(source.ID(), err)
		}
		flight.err = err
		return
	}
	s.recordSuccess(source.ID())
	if err != nil && source.ID() == "javdb" {
		// SearchPage caches empty searches. A miss must never overwrite a
		// confirmed detail saved by a concurrent request with a known ID.
		flight.err = err
		return
	}

	// Successful source results are reused by later scrapes (e.g. after a
	// movie is added to the drive), so keep them for a week; negative results
	// expire quickly so a temporarily missing title is retried soon.
	ttl := 7 * 24 * time.Hour
	var cached *domain.MovieMetadata
	if err == nil {
		if !codeid.IsFormatEquivalent(result.Detail.Code, code) || result.Detail.Title == "" || len(result.Detail.Sources) == 0 {
			// A parse or identity mismatch is not a network outage: log it and
			// report a miss so the next source or code layer can be tried. It is
			// not cached either way, so a fixed parser takes effect immediately.
			slog.WarnContext(fetchCtx, "metadata source returned an incomplete identity",
				"source", source.ID(), "code", code, "returned", result.Detail.Code)
			flight.err = ErrNotFound
			return
		}
		cached = &result
	} else {
		ttl = 10 * time.Minute
	}
	dbCtx, cancelDB := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancelDB()
	if saveErr := s.db.MetadataCache.Create().SetProvider(source.ID()).SetCode(code).SetResult(cached).
		SetExpiresAt(time.Now().Add(ttl)).OnConflictColumns(metadatacache.FieldProvider, metadatacache.FieldCode).UpdateNewValues().Exec(dbCtx); saveErr != nil {
		flight.err = saveErr
		return
	}
	flight.val = result
	flight.err = err
}

func (s *Service) slotsFor(source Source) chan struct{} {
	if s.authoritative(source.ID()) {
		return s.authSlots
	}
	return s.suppSlots
}

func (s *Service) inCooldown(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.inCooldownLocked(id)
}

func (s *Service) inCooldownLocked(id string) bool {
	if s.authoritative(id) {
		return false
	}
	until := s.health[id].until
	return !until.IsZero() && time.Now().Before(until)
}

func (s *Service) recordSuccess(id string) {
	if s.authoritative(id) {
		return
	}
	s.mu.Lock()
	delete(s.health, id)
	s.mu.Unlock()
}

func (s *Service) recordFailure(id string, err error) {
	if s.authoritative(id) || errors.Is(err, context.Canceled) {
		return
	}
	s.mu.Lock()
	h := s.health[id]
	h.failures++
	if h.failures >= suppFailureThreshold {
		h.failures = 0
		h.until = time.Now().Add(suppCooldownDuration)
	}
	s.health[id] = h
	s.mu.Unlock()
}

func (s *Service) enabled(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, setting := range s.settings {
		if setting.ID == id {
			return setting.Enabled
		}
	}
	return false
}

// Image fetches a candidate through the adapter that owns its CDN and headers.
func (s *Service) Image(ctx context.Context, candidate domain.ImageCandidate) (domain.Media, error) {
	source := s.sources[candidate.Provider]
	if source == nil {
		return domain.Media{}, domain.E(domain.KindInvalid, "未知的图片来源", nil)
	}
	select {
	case s.mediaSlots <- struct{}{}:
	case <-ctx.Done():
		return domain.Media{}, ctx.Err()
	}
	defer func() { <-s.mediaSlots }()
	return source.Media(ctx, candidate.URL)
}

// ImageHeader returns a candidate's leading bytes through the adapter that
// owns its CDN. complete reports that media.Body is the whole image; adapters
// without prefix support return the full image instead.
func (s *Service) ImageHeader(ctx context.Context, candidate domain.ImageCandidate) (domain.Media, bool, error) {
	source := s.sources[candidate.Provider]
	if source == nil {
		return domain.Media{}, false, domain.E(domain.KindInvalid, "未知的图片来源", nil)
	}
	headerSource, ok := source.(HeaderSource)
	if !ok {
		media, err := s.Image(ctx, candidate)
		return media, true, err
	}
	media, complete, err := s.mediaHeader(ctx, headerSource, candidate.URL)
	if err == nil || errors.Is(err, ErrNotFound) || domain.IsKind(err, domain.KindInvalid) || ctx.Err() != nil {
		return media, complete, err
	}
	// A source may reject ranged requests where a plain download succeeds;
	// fall back instead of dropping a usable candidate.
	media, err = s.Image(ctx, candidate)
	return media, true, err
}

func (s *Service) mediaHeader(ctx context.Context, source HeaderSource, target string) (domain.Media, bool, error) {
	select {
	case s.mediaSlots <- struct{}{}:
	case <-ctx.Done():
		return domain.Media{}, false, ctx.Err()
	}
	defer func() { <-s.mediaSlots }()
	return source.MediaHeader(ctx, target)
}

func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	s.cancel()
	s.mu.Unlock()
	s.wg.Wait()
	for _, source := range s.sources {
		if closer, ok := source.(interface{ Close() }); ok {
			closer.Close()
		}
	}
}
