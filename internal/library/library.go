package library

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/actor"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/predicate"
	"github.com/ppxb/miyabi/internal/ent/task"
	"github.com/ppxb/miyabi/internal/ent/watchhistory"
	"github.com/ppxb/miyabi/internal/export"
	mediaimage "github.com/ppxb/miyabi/internal/image"
	"github.com/ppxb/miyabi/internal/library/scan"
	"github.com/ppxb/miyabi/internal/movieflags"
	"github.com/ppxb/miyabi/internal/tasks"
)

type Entity struct {
	Provider string `json:"provider,omitempty"`
	ID       string `json:"id,omitempty"`
	Name     string `json:"name"`
}

type Tag struct {
	ID       int    `json:"id"`
	Provider string `json:"provider"`
	SourceID string `json:"source_id"`
	Name     string `json:"name"`
}

const (
	finishedProgressRatio = 0.95
	// listingCountTTL bounds staleness for changes outside the task system;
	// library revision changes (scan, scrape, local import, retry) invalidate
	// entries sooner.
	listingCountTTL        = time.Minute
	pendingCountTTL        = 30 * time.Second
	filterOptionsTTL       = 10 * time.Minute
	listingCountCacheLimit = 64
)

type listingCountEntry struct {
	total   int
	version uint64
	expires time.Time
}

type filterOptionsEntry struct {
	scope   string
	version uint64
	expires time.Time
	options FilterOptions
}

type Movie struct {
	ID           int                `json:"id"`
	Code         string             `json:"code"`
	Title        string             `json:"title"`
	Cover        *string            `json:"cover,omitempty"`
	Poster       *string            `json:"poster,omitempty"`
	Fanart       string             `json:"fanart,omitempty"`
	ReleaseDate  string             `json:"release_date,omitempty"`
	Duration     int                `json:"duration"`
	Rating       float64            `json:"rating"`
	Director     *Entity            `json:"director,omitempty"`
	Maker        *Entity            `json:"maker,omitempty"`
	Series       *Entity            `json:"series,omitempty"`
	Actors       []Entity           `json:"actors"`
	Tags         []Tag              `json:"tags"`
	ScrapeStatus movie.ScrapeStatus `json:"scrape_status"`
	// Source marks the primary cloud provider badge for compatibility.
	Source string `json:"source,omitempty"`
	// FileSources lists every mounted cloud provider that has a file for the movie.
	FileSources []string `json:"file_sources,omitempty"`
	// HasSubtitle marks movies whose file or indexed subtitle names indicate a
	// Chinese-subtitle release.
	HasSubtitle bool `json:"has_subtitle"`
	// HasUncensored marks movies whose file names indicate an uncensored release.
	HasUncensored bool `json:"has_uncensored,omitempty"`
	// HasCracked marks movies whose file names indicate a cracked/leaked release.
	HasCracked bool `json:"has_cracked,omitempty"`
	// Finished marks movies whose saved playback position reached the end.
	Finished bool `json:"finished,omitempty"`
}

type Page struct {
	Source *domain.LibrarySource `json:"source,omitempty"`
	Movies []Movie               `json:"movies"`
	Total  int                   `json:"total"`
	Page   int                   `json:"page"`
	Limit  int                   `json:"limit"`
}

// BrowseFilter controls a filtered, paginated library browse.
type BrowseFilter struct {
	Query        string
	Sort         string // "recent" (default), "rating", "release"
	Source       string // "" (all), "115", "guangya", "pikpak", "local"
	ScrapeStatus string // "" (all), "done", "pending", "failed"
	HighRated    bool
	ActorNames   []string
	MakerNames   []string
	SeriesNames  []string
	Page         int
	Limit        int
}

// FilterOption is one selectable value for a browse filter.
type FilterOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// FilterOptions lists the values available for browsing filters.
type FilterOptions struct {
	Actors []FilterOption `json:"actors"`
	Makers []FilterOption `json:"makers"`
	Series []FilterOption `json:"series"`
}

type Service struct {
	database     *ent.Client
	drive        *drive.Drive
	tasks        *tasks.Service
	scanner      *scan.Scanner
	localScanner *scan.LocalScanner
	exportMgr    *export.Manager
	sources      func(context.Context) ([]domain.LibrarySource, error)
	localSources func(context.Context) ([]domain.LocalScanTarget, error)
	countMu      sync.Mutex
	counts       map[string]listingCountEntry
	countGroup   singleflight.Group
	filterMu     sync.Mutex
	filterGroup  singleflight.Group
	filterCache  filterOptionsEntry
}

type Options struct {
	ExportManager *export.Manager
	// Sources supplies the enabled cloud sources to aggregate in the library.
	Sources func(context.Context) ([]domain.LibrarySource, error)
	// LocalSources supplies the enabled local source directories.
	LocalSources func(context.Context) ([]domain.LocalScanTarget, error)
	// Pacing optionally delays scan pages after a configured number of
	// directory requests; production uses it to keep 115 risk control cool.
	// Tests may provide a no-op.
	Pacing func(context.Context) error
}

func New(database *ent.Client, d *drive.Drive, tasks *tasks.Service, images *mediaimage.Cache, options Options) *Service {
	svc := &Service{
		database:     database,
		drive:        d,
		tasks:        tasks,
		scanner:      scan.New(d, database, images, tasks, options.ExportManager, options.Pacing),
		localScanner: scan.NewLocalScanner(database, images),
		exportMgr:    options.ExportManager,
		sources:      options.Sources,
		localSources: options.LocalSources,
	}
	if d != nil && tasks != nil {
		d.SetMountListener(func(ctx context.Context, event drive.MountEvent) error {
			if event.Source.Directory.ID != "" {
				if _, err := svc.EnqueueFreshScan(ctx, event.Source); err != nil {
					return err
				}
			}
			tasks.NotifyLibraryChanged()
			return nil
		})
	}
	return svc
}

// StartScan queues a cloud catalog scan: the root listing creates movie
// folders, while their file contents are resolved later.
func (s *Service) StartScan(ctx context.Context) (domain.TaskInfo, error) {
	info, queued, err := s.enqueueAllScans(ctx, false)
	if err != nil {
		return domain.TaskInfo{}, err
	}
	if !queued {
		return domain.TaskInfo{}, domain.E(domain.KindInvalid, "没有可扫描的存储源，请先在设置 → 源管理中添加", nil)
	}
	return info, nil
}

// StartRebuild scans the current source and refreshes every matched movie.
func (s *Service) StartRebuild(ctx context.Context) (domain.TaskInfo, error) {
	info, queued, err := s.enqueueAllScans(ctx, true)
	if err != nil {
		return domain.TaskInfo{}, err
	}
	if !queued {
		return domain.TaskInfo{}, domain.E(domain.KindInvalid, "没有可扫描的存储源，请先在设置 → 源管理中添加", nil)
	}
	return info, nil
}

// enqueueAllScans queues a scan (or rebuild) for every enabled source:
// configured local directories and enabled cloud sources. Cloud sources use the
// root-folder catalog mode; local sources keep their local scanner. It reports
// the first queued task and whether anything is configured, so callers can
// fall back to the single primary mount only when no sources exist. This keeps
// multi-account and local-only setups from needlessly requiring one specific
// 115 account to be logged in.
func (s *Service) enqueueAllScans(ctx context.Context, rebuild bool) (domain.TaskInfo, bool, error) {
	var first domain.TaskInfo
	queued := false
	record := func(info domain.TaskInfo, err error) error {
		if err != nil {
			return err
		}
		if !queued {
			first, queued = info, true
		}
		return nil
	}

	if s.localSources != nil {
		targets, err := s.localSources(ctx)
		if err != nil {
			return first, queued, err
		}
		for _, target := range targets {
			info, err := s.startLocalSourceScan(ctx, target.Path, target.MetadataOnly, false)
			if err := record(info, err); err != nil {
				return first, queued, err
			}
		}
	}

	var cloud []domain.LibrarySource
	if s.sources != nil {
		list, err := s.sources(ctx)
		if err != nil {
			return first, queued, err
		}
		cloud = list
	} else if s.drive != nil {
		// Only tests construct the service without a source provider; production
		// scans the enabled sources instead of every mounted account.
		mounts, err := s.drive.Mounts(ctx)
		if err != nil {
			return first, queued, err
		}
		cloud = mounts
	}
	for _, src := range cloud {
		var info domain.TaskInfo
		var err error
		if rebuild {
			info, err = s.EnqueueCatalogScan(ctx, src, true, task.StatusQueued, task.StatusRunning)
		} else {
			info, err = s.EnqueueCatalogScan(ctx, src, false, task.StatusQueued, task.StatusRunning)
		}
		if err := record(info, err); err != nil {
			return first, queued, err
		}
	}
	return first, queued, nil
}

// MatchingMovies queries local movies matching any of the given JavDB IDs or normalized codes
// that possess indexed files in the currently mounted library source or local library.
func (s *Service) MatchingMovies(ctx context.Context, codes []string) ([]domain.LocalMovie, error) {
	if len(codes) == 0 {
		return nil, nil
	}
	scope, err := s.scope(ctx)
	if err != nil {
		return nil, err
	}
	records, err := s.database.Movie.Query().Where(
		movie.CodeIn(codes...),
		movie.HasFilesWith(scope),
	).Select(movie.FieldID, movie.FieldCode).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("query matching movies: %w", err)
	}
	result := make([]domain.LocalMovie, len(records))
	for i, r := range records {
		result[i] = domain.LocalMovie{
			ID:   r.ID,
			Code: r.Code,
		}
	}
	return result, nil
}

// SetMediaNotifier binds the library/Emby cycle before task workers start.
func (s *Service) SetMediaNotifier(notifier export.MediaNotifier) {
	s.scanner.SetMediaNotifier(notifier)
	s.localScanner.SetMediaNotifier(notifier)
}

// Scan performs one library scan. The single-worker KindScan pool serializes
// scans, so callers must not invoke this concurrently.
func (s *Service) Scan(ctx context.Context, job tasks.Job) error {
	payload, err := tasks.DecodePayload[domain.ScanPayload](job.Payload)
	if err != nil {
		return err
	}
	if payload.Source.AccountID == domain.LocalAccountID {
		// Emby imports must not observe partially rewritten STRM or exported sidecars;
		// user-configured local sources are independent of the export directory.
		if payload.Source.Directory.Name == embyLocalDirectoryName {
			return s.exportMgr.WithConfig(func(export.Config) error {
				return s.scanLocal(ctx, job.ID, payload)
			})
		}
		return s.scanLocal(ctx, job.ID, payload)
	}
	return s.scanner.Run(ctx, job)
}

func (s *Service) Finished(_ context.Context, _ *ent.Tx, job tasks.Job, _ error) (tasks.Change, error) {
	payload, err := tasks.DecodePayload[domain.ScanPayload](job.Payload)
	if err == nil && payload.Source.AccountID == domain.LocalAccountID {
		return tasks.ChangeLibrary, nil
	}
	return tasks.ChangeOffline, nil
}

// EnqueueTargetedScan creates a targeted scan task inside the caller's transaction.
func (s *Service) EnqueueTargetedScan(ctx context.Context, tx *ent.Tx, source domain.LibrarySource, targetID string, offlineTaskID int, code string) (int, error) {
	encoded, err := tasks.EncodePayload(domain.ScanPayload{
		Source:        source,
		Scan:          domain.ScanProgress{Stage: "queued", CurrentPath: source.Directory.Path},
		TargetID:      targetID,
		OfflineTaskID: offlineTaskID,
		Code:          code,
	})
	if err != nil {
		return 0, err
	}
	taskRecord, err := tx.Task.Create().
		SetType(tasks.KindScan.String()).
		SetPayload(encoded).
		Save(ctx)
	if err != nil {
		return 0, err
	}
	tx.OnCommit(func(next ent.Committer) ent.Committer {
		return ent.CommitFunc(func(ctx context.Context, tx *ent.Tx) error {
			if err := next.Commit(ctx, tx); err != nil {
				return err
			}
			s.tasks.WakePool(tasks.KindScan)
			return nil
		})
	})
	return taskRecord.ID, nil
}

// StartIncrementalSync queues an incremental scan for every enabled source.
// A source that fails to queue does not stop the others; all failures are
// joined into the returned error.
func (s *Service) StartIncrementalSync(ctx context.Context) (int, error) {
	started := 0
	var errs []error
	if s.localSources != nil {
		targets, err := s.localSources(ctx)
		errs = append(errs, err)
		for _, target := range targets {
			if _, err := s.StartLocalSourceScanModeIncremental(ctx, target.Path, target.MetadataOnly); err != nil {
				errs = append(errs, fmt.Errorf("queue local source %s: %w", target.Path, err))
				continue
			}
			started++
		}
	}
	if s.sources != nil {
		list, err := s.sources(ctx)
		errs = append(errs, err)
		for _, source := range list {
			if _, err := s.EnqueueCatalogSync(ctx, source, task.StatusQueued, task.StatusRunning); err != nil {
				errs = append(errs, fmt.Errorf("queue cloud source %s: %w", source.AccountID, err))
				continue
			}
			started++
		}
	}
	return started, errors.Join(errs...)
}

// PendingCount reports movies across the aggregated sources still awaiting metadata.
func (s *Service) PendingCount(ctx context.Context) (int, error) {
	sources, err := s.cloudSources(ctx)
	if err != nil {
		return 0, err
	}
	scope := fileScope(sources)
	return s.cachedListingCount(ctx, "pending\x1d"+listingScopeKey(sources), pendingCountTTL, func(ctx context.Context) (int, error) {
		return s.database.Movie.Query().
			Where(movie.HasFilesWith(scope), movie.ScrapeStatusEQ(movie.ScrapeStatusPending)).
			Count(ctx)
	})
}

// scope aggregates files across the primary mount, configured cloud sources and
// the local library, so every enabled source shows up in the media library. A
// source lookup failure is returned instead of narrowing the scope, which would
// make cloud movies silently disappear from listings.
func (s *Service) scope(ctx context.Context) (predicate.File, error) {
	sources, err := s.cloudSources(ctx)
	if err != nil {
		return nil, err
	}
	return fileScope(sources), nil
}

// cloudSources aggregates every mounted 115 account plus configured sources so
// the library lists movies across all accounts, not just one primary mount.
func (s *Service) cloudSources(ctx context.Context) ([]domain.LibrarySource, error) {
	mounts, err := s.mountList(ctx)
	if err != nil {
		return nil, err
	}
	return s.mergeSources(ctx, mounts)
}

// mountList loads every mounted 115 account's library source once. The drive
// caches the list until a mount or account row changes.
func (s *Service) mountList(ctx context.Context) ([]domain.LibrarySource, error) {
	if s.drive == nil {
		return nil, nil
	}
	mounts, err := s.drive.Mounts(ctx)
	if err != nil {
		return nil, fmt.Errorf("load mounted sources: %w", err)
	}
	return mounts, nil
}

// mergeSources combines already-loaded mounted sources with configured sources,
// de-duplicated by account and directory.
func (s *Service) mergeSources(ctx context.Context, mounts []domain.LibrarySource) ([]domain.LibrarySource, error) {
	seen := make(map[string]bool)
	result := make([]domain.LibrarySource, 0, len(mounts))
	add := func(src domain.LibrarySource) {
		if src.Directory.ID == "" {
			return
		}
		key := src.AccountID + "\x00" + src.Directory.ID
		if seen[key] {
			return
		}
		seen[key] = true
		result = append(result, src)
	}
	for _, mount := range mounts {
		add(mount)
	}
	if s.sources != nil {
		list, err := s.sources(ctx)
		if err != nil {
			return nil, fmt.Errorf("load configured sources: %w", err)
		}
		for _, source := range list {
			add(source)
		}
	}
	return result, nil
}

// firstSource returns the first mounted source for display, or nil.
func firstSource(mounts []domain.LibrarySource) *domain.LibrarySource {
	if len(mounts) == 0 {
		return nil
	}
	return &mounts[0]
}

// Source returns one mounted library source (the first by account id) for
// display; request paths load mounts once via mountList. The signature has no
// error return, so a failed lookup degrades to nil here.
func (s *Service) Source(ctx context.Context) *domain.LibrarySource {
	mounts, err := s.mountList(ctx)
	if err != nil {
		slog.WarnContext(ctx, "load mounted sources", "error", err)
		return nil
	}
	return firstSource(mounts)
}

func fileScope(sources []domain.LibrarySource) predicate.File {
	scopes := []predicate.File{file.AccountIDEQ(domain.LocalAccountID)}
	for _, source := range sources {
		scopes = append(scopes, database.LibraryFiles(source))
	}
	return file.Or(scopes...)
}

func cloudFileScopeProvider(sources []domain.LibrarySource, provider string) predicate.File {
	preds := make([]predicate.File, 0, len(sources))
	for _, source := range sources {
		if source.AccountID == "" || source.AccountID == domain.LocalAccountID {
			continue
		}
		sourceProvider := source.Provider
		if sourceProvider == "" {
			sourceProvider = "115"
		}
		if provider != "" && sourceProvider != provider {
			continue
		}
		preds = append(preds, database.LibraryFiles(source))
	}
	if len(preds) == 0 {
		return nil
	}
	return file.Or(preds...)
}

// listingScopeKey identifies the sources a listing total was computed for.
func listingScopeKey(sources []domain.LibrarySource) string {
	parts := make([]string, len(sources))
	for i, source := range sources {
		parts[i] = source.AccountID + "\x00" + source.Directory.ID
	}
	return strings.Join(parts, "\x1e")
}

func browseCountKey(filter BrowseFilter, sources []domain.LibrarySource) string {
	return fmt.Sprintf("browse\x1d%q\x1d%q\x1d%q\x1d%t\x1d%q\x1d%q\x1d%q\x1d%s",
		filter.Query, filter.Source, filter.ScrapeStatus, filter.HighRated,
		filter.ActorNames, filter.MakerNames, filter.SeriesNames,
		listingScopeKey(sources))
}

// listingVersion changes only when committed library data changes, so task
// progress updates do not evict cached totals before the work is done.
func (s *Service) listingVersion() uint64 {
	if s.tasks == nil {
		return 0
	}
	return s.tasks.Revisions().Library
}

// cachedListingCount reuses a recently computed listing total. A library
// revision change invalidates entries immediately; the TTL bounds changes
// outside the task system. Concurrent misses for the same filter share one
// count query.
func (s *Service) cachedListingCount(ctx context.Context, key string, ttl time.Duration, count func(context.Context) (int, error)) (int, error) {
	version := s.listingVersion()
	if total, ok := s.cachedListingTotal(key, version); ok {
		return total, nil
	}
	flightKey := key + "\x1d" + strconv.FormatUint(version, 10)
	fetchCtx := context.WithoutCancel(ctx)
	value, err, _ := s.countGroup.Do(flightKey, func() (any, error) {
		// Another caller may have filled the cache while this one waited.
		if total, ok := s.cachedListingTotal(key, version); ok {
			return total, nil
		}
		total, err := count(fetchCtx)
		if err != nil {
			return 0, err
		}
		s.storeListingTotal(key, total, version, ttl)
		return total, nil
	})
	if err != nil {
		return 0, err
	}
	return value.(int), nil
}

func (s *Service) cachedListingTotal(key string, version uint64) (int, bool) {
	s.countMu.Lock()
	defer s.countMu.Unlock()
	entry, ok := s.counts[key]
	if !ok || entry.version != version || !time.Now().Before(entry.expires) {
		return 0, false
	}
	return entry.total, true
}

func (s *Service) storeListingTotal(key string, total int, version uint64, ttl time.Duration) {
	if s.listingVersion() != version {
		return
	}
	now := time.Now()
	s.countMu.Lock()
	defer s.countMu.Unlock()
	if _, exists := s.counts[key]; !exists && len(s.counts) >= listingCountCacheLimit {
		for existing, entry := range s.counts {
			if !now.Before(entry.expires) {
				delete(s.counts, existing)
			}
		}
		for len(s.counts) >= listingCountCacheLimit {
			var oldestKey string
			var oldest time.Time
			for existing, entry := range s.counts {
				if oldest.IsZero() || entry.expires.Before(oldest) {
					oldestKey, oldest = existing, entry.expires
				}
			}
			delete(s.counts, oldestKey)
		}
	}
	if s.counts == nil {
		s.counts = make(map[string]listingCountEntry)
	}
	s.counts[key] = listingCountEntry{total: total, version: version, expires: now.Add(ttl)}
}

// Movies lists library movies in the default browse order (newest addition
// first), with the page clamped to the available range like BrowseMovies.
func (s *Service) Movies(ctx context.Context, page, limit int) (Page, error) {
	return s.BrowseMovies(ctx, BrowseFilter{Page: page, Limit: limit})
}

func movieItem(record *ent.Movie) Movie {
	item := Movie{
		ID: record.ID, Code: record.Code, Title: record.Title,
		Cover: record.Cover, Poster: record.Poster,
		Duration: domain.ValueOrZero(record.Duration),
		Rating:   record.Rating10,
		Director: libraryEntity(record.DirectorID, record.DirectorName),
		Maker:    libraryEntity(record.MakerID, record.MakerName), Series: libraryEntity(record.SeriesID, record.SeriesName),
		Actors: make([]Entity, 0, len(record.Edges.Actors)),
		Tags:   make([]Tag, 0, len(record.Edges.Tags)), ScrapeStatus: record.ScrapeStatus,
	}
	if record.ReleaseDate != nil {
		item.ReleaseDate = record.ReleaseDate.Format(time.DateOnly)
	}
	if len(record.Fanarts) > 0 {
		item.Fanart = record.Fanarts[0]
	}
	for _, person := range record.Edges.Actors {
		item.Actors = append(item.Actors, Entity{Provider: person.Provider, ID: person.SourceID, Name: person.Name})
	}
	for _, label := range record.Edges.Tags {
		item.Tags = append(item.Tags, Tag{ID: label.ID, Provider: label.Provider, SourceID: label.SourceID, Name: label.Name})
	}
	return item
}

// TopRated lists the highest rated movies on a normalized 10-point scale.
func (s *Service) TopRated(ctx context.Context, limit int) ([]Movie, error) {
	if limit <= 0 {
		limit = 12
	}
	if limit > 50 {
		limit = 50
	}
	sources, err := s.cloudSources(ctx)
	if err != nil {
		return nil, err
	}
	scope := fileScope(sources)
	records, err := s.database.Movie.Query().
		Where(movie.HasFilesWith(scope), movie.RatingNotNil(), movie.RatingGT(0)).
		Select(browseScalarFields...).
		Order(ent.Desc(movie.FieldRating10), ent.Desc(movie.FieldID)).
		Limit(limit).
		WithActors(func(query *ent.ActorQuery) {
			query.Select(actor.FieldID, actor.FieldProvider, actor.FieldSourceID, actor.FieldName).Order(ent.Asc(actor.FieldName), ent.Asc(actor.FieldID))
		}).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("list top rated movies: %w", err)
	}
	items := make([]Movie, 0, len(records))
	for _, record := range records {
		items = append(items, movieItem(record))
	}
	if err := s.markFileFlags(ctx, items, sources); err != nil {
		return nil, err
	}
	if err := s.markWatchState(ctx, items); err != nil {
		return nil, err
	}
	return items, nil
}

// sourceProviders maps a cloud account to the badge its files show, preferring
// guangya when one account is mounted by both providers.
func sourceProviders(sources []domain.LibrarySource) map[string]string {
	result := make(map[string]string, len(sources))
	for _, source := range sources {
		if source.AccountID == "" || source.AccountID == domain.LocalAccountID {
			continue
		}
		provider := source.Provider
		if provider == "" {
			provider = "115"
		}
		if result[source.AccountID] != "guangya" {
			result[source.AccountID] = provider
		}
	}
	return result
}

// sourceBadgeMaps resolves the provider names and mounted account/directory
// pairs used to mark a movie's source badge.
func sourceBadgeMaps(sources []domain.LibrarySource) (map[string]string, map[[2]string]bool) {
	providers := sourceProviders(sources)
	mounted := make(map[[2]string]bool, len(sources))
	for _, source := range sources {
		if source.AccountID == "" || source.AccountID == domain.LocalAccountID {
			continue
		}
		mounted[[2]string{source.AccountID, source.Directory.ID}] = true
	}
	return providers, mounted
}

// markFileFlags derives the source badge and the file-name flags (subtitle,
// uncensored, cracked) for one page of movies from a single files query, then
// checks indexed sidecar subtitles. Keeping the badges batched per page keeps
// the query count constant regardless of the number of cards.
func (s *Service) markFileFlags(ctx context.Context, movies []Movie, sources []domain.LibrarySource) error {
	if len(movies) == 0 {
		return nil
	}
	providers, mounted := sourceBadgeMaps(sources)
	ids := make([]int, len(movies))
	for i := range movies {
		ids[i] = movies[i].ID
	}
	flags, err := movieflags.Load(ctx, s.database, ids, providers, mounted)
	if err != nil {
		return err
	}
	for i := range movies {
		if source, ok := flags.Source[movies[i].ID]; ok {
			movies[i].Source = source
		}
		if sources, ok := flags.Sources[movies[i].ID]; ok {
			movies[i].FileSources = sources
		}
		if flags.HasSubtitle[movies[i].ID] {
			movies[i].HasSubtitle = true
		}
		if flags.HasUncensored[movies[i].ID] {
			movies[i].HasUncensored = true
		}
		if flags.HasCracked[movies[i].ID] {
			movies[i].HasCracked = true
		}
	}
	return nil
}

// markWatchState flags movies whose saved playback position reached the end,
// matching the resume filter used by the "continue watching" shelf.
func (s *Service) markWatchState(ctx context.Context, movies []Movie) error {
	if len(movies) == 0 {
		return nil
	}
	ids := make([]int, len(movies))
	index := make(map[int]*Movie, len(movies))
	for i := range movies {
		ids[i] = movies[i].ID
		index[movies[i].ID] = &movies[i]
	}
	records, err := s.database.WatchHistory.Query().
		Where(watchhistory.MovieIDIn(ids...)).
		Select(watchhistory.FieldMovieID, watchhistory.FieldPosition, watchhistory.FieldDuration).All(ctx)
	if err != nil {
		return fmt.Errorf("read library watch history: %w", err)
	}
	for _, record := range records {
		if record.Duration > 0 && record.Position/record.Duration >= finishedProgressRatio {
			if item, ok := index[record.MovieID]; ok {
				item.Finished = true
			}
		}
	}
	return nil
}

func libraryEntity(id, name *string) *Entity {
	if name == nil || *name == "" {
		return nil
	}
	return &Entity{ID: domain.ValueOrZero(id), Name: *name}
}

// highRatedThreshold is the normalized (10-point) rating floor for "high rated".
const highRatedThreshold = 8.0

// browseScalarFields are the columns required to build a Movie without edges.
var browseScalarFields = []string{
	movie.FieldID, movie.FieldCode, movie.FieldTitle,
	movie.FieldCover, movie.FieldPoster, movie.FieldFanarts, movie.FieldReleaseDate,
	movie.FieldDuration, movie.FieldRating, movie.FieldRating10,
	movie.FieldDirectorID, movie.FieldDirectorName, movie.FieldMakerID, movie.FieldMakerName,
	movie.FieldSeriesID, movie.FieldSeriesName, movie.FieldScrapeStatus,
}

func normalizeSort(value string) string {
	switch value {
	case "rating", "release", "recent":
		return value
	default:
		return "recent"
	}
}

func normalizeSource(value string) string {
	switch value {
	case "115", "guangya", "pikpak", "local":
		return value
	default:
		return ""
	}
}

// BrowseMovies lists library movies filtered by keyword, source, rating, tags,
// actors and makers. The keyword matches a movie's code or title only; actor
// names are matched through the explicit actor filter. Filters, sorting and
// pagination are computed over the matching rows; only the current page's
// actors/tags are preloaded.
func (s *Service) BrowseMovies(ctx context.Context, filter BrowseFilter) (Page, error) {
	if filter.Page < 1 {
		filter.Page = 1
	}
	if filter.Limit < 1 {
		filter.Limit = 20
	}
	if filter.Limit > 100 {
		filter.Limit = 100
	}
	filter.Sort = normalizeSort(filter.Sort)
	filter.Source = normalizeSource(filter.Source)
	mounts, err := s.mountList(ctx)
	if err != nil {
		return Page{}, err
	}
	sources, err := s.mergeSources(ctx, mounts)
	if err != nil {
		return Page{}, err
	}
	result := Page{Movies: []Movie{}, Page: filter.Page, Limit: filter.Limit, Source: firstSource(mounts)}
	var scope predicate.File
	switch filter.Source {
	case "local":
		scope = file.AccountIDEQ(domain.LocalAccountID)
	case "115", "guangya", "pikpak":
		scope = cloudFileScopeProvider(sources, filter.Source)
		if scope == nil {
			return result, nil
		}
	default:
		scope = fileScope(sources)
	}

	preds := []predicate.Movie{movie.HasFilesWith(scope)}
	if q := strings.TrimSpace(filter.Query); q != "" {
		preds = append(preds, movie.Or(
			movie.CodeContainsFold(q),
			movie.TitleContainsFold(q),
		))
	}
	switch filter.ScrapeStatus {
	case "done":
		preds = append(preds, movie.ScrapeStatusEQ(movie.ScrapeStatusDone))
	case "pending":
		preds = append(preds, movie.ScrapeStatusEQ(movie.ScrapeStatusPending))
	case "failed":
		preds = append(preds, movie.ScrapeStatusEQ(movie.ScrapeStatusFailed))
	}
	if names := nonEmptyStrings(filter.ActorNames); len(names) > 0 {
		matched, err := s.database.Actor.Query().Where(actor.NameIn(names...)).Select(actor.FieldID).All(ctx)
		if err != nil {
			return result, fmt.Errorf("resolve actor filters: %w", err)
		}
		if len(matched) == 0 {
			return result, nil
		}
		ids := make([]int, len(matched))
		for i, item := range matched {
			ids[i] = item.ID
		}
		preds = append(preds, movie.HasActorsWith(actor.IDIn(ids...)))
	}
	if names := nonEmptyStrings(filter.MakerNames); len(names) > 0 {
		preds = append(preds, movie.MakerNameIn(names...))
	}
	if names := nonEmptyStrings(filter.SeriesNames); len(names) > 0 {
		preds = append(preds, movie.SeriesNameIn(names...))
	}

	if filter.HighRated {
		preds = append(preds, movie.Rating10GTE(highRatedThreshold))
	}

	total, err := s.cachedListingCount(ctx, browseCountKey(filter, sources), listingCountTTL, func(ctx context.Context) (int, error) {
		return s.database.Movie.Query().Where(preds...).Count(ctx)
	})
	if err != nil {
		return result, fmt.Errorf("count library movies: %w", err)
	}
	result.Total = total
	if total == 0 {
		result.Page = 1
		return result, nil
	}
	lastPage := (total + filter.Limit - 1) / filter.Limit
	if filter.Page > lastPage {
		filter.Page = lastPage
	}
	result.Page = filter.Page
	start := (filter.Page - 1) * filter.Limit

	query := s.database.Movie.Query().Where(preds...).
		Select(browseScalarFields...).
		WithActors(func(query *ent.ActorQuery) {
			query.Select(actor.FieldID, actor.FieldProvider, actor.FieldSourceID, actor.FieldName).Order(ent.Asc(actor.FieldName), ent.Asc(actor.FieldID))
		})
	switch filter.Sort {
	case "rating":
		query = query.Order(ent.Desc(movie.FieldRating10), ent.Desc(movie.FieldID))
	case "release":
		query = query.Order(ent.Desc(movie.FieldReleaseDate), ent.Desc(movie.FieldID))
	default:
		// Newest additions first, across every source: "recent" is when the
		// movie entered the library, not when its file was uploaded upstream.
		query = query.Order(ent.Desc(movie.FieldCreatedAt), ent.Desc(movie.FieldID))
	}
	records, err := query.Offset(start).Limit(filter.Limit).All(ctx)
	if err != nil {
		return result, fmt.Errorf("browse library movies: %w", err)
	}

	items := make([]Movie, 0, len(records))
	for _, record := range records {
		items = append(items, movieItem(record))
	}
	result.Movies = items
	if err := s.markFileFlags(ctx, result.Movies, sources); err != nil {
		return result, err
	}
	if err := s.markWatchState(ctx, result.Movies); err != nil {
		return result, err
	}
	return result, nil
}

// FilterOptions lists the actors, makers and series present in the library
// scope so the browse page can offer deduplicated filters. The result is
// cached and invalidated when the library revision changes, which task
// progress alone does not.
func (s *Service) FilterOptions(ctx context.Context) (FilterOptions, error) {
	result := FilterOptions{
		Actors: []FilterOption{},
		Makers: []FilterOption{},
		Series: []FilterOption{},
	}
	sources, err := s.cloudSources(ctx)
	if err != nil {
		return result, err
	}
	scope := listingScopeKey(sources)
	version := s.listingVersion()
	lookup := func() (FilterOptions, bool) {
		s.filterMu.Lock()
		defer s.filterMu.Unlock()
		cached := s.filterCache
		return cached.options, cached.scope == scope && cached.version == version && time.Now().Before(cached.expires)
	}
	if options, ok := lookup(); ok {
		return options, nil
	}
	key := scope + "\x1d" + strconv.FormatUint(version, 10)
	ready := s.filterGroup.DoChan(key, func() (any, error) {
		if options, ok := lookup(); ok {
			return options, nil
		}
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		options, err := s.loadFilterOptions(readCtx, sources)
		if err == nil && s.listingVersion() == version {
			s.filterMu.Lock()
			s.filterCache = filterOptionsEntry{
				scope: scope, version: version,
				expires: time.Now().Add(filterOptionsTTL), options: options,
			}
			s.filterMu.Unlock()
		}
		return options, err
	})
	select {
	case <-ctx.Done():
		return result, ctx.Err()
	case read := <-ready:
		return read.Val.(FilterOptions), read.Err
	}
}

func (s *Service) loadFilterOptions(ctx context.Context, sources []domain.LibrarySource) (FilterOptions, error) {
	result := FilterOptions{
		Actors: []FilterOption{},
		Makers: []FilterOption{},
		Series: []FilterOption{},
	}
	movieInScope := movie.HasFilesWith(fileScope(sources))

	actors, err := s.database.Actor.Query().
		Where(actor.HasMoviesWith(movieInScope)).
		Unique(true).
		Order(ent.Asc(actor.FieldName)).
		Select(actor.FieldName).
		Strings(ctx)
	if err != nil {
		return result, fmt.Errorf("list filter actors: %w", err)
	}
	result.Actors = namedOptions(actors)

	result.Makers, err = s.distinctMovieNames(ctx, movieInScope, movie.FieldMakerName, movie.MakerNameNotNil(), movie.MakerNameNEQ(""))
	if err != nil {
		return result, err
	}
	result.Series, err = s.distinctMovieNames(ctx, movieInScope, movie.FieldSeriesName, movie.SeriesNameNotNil(), movie.SeriesNameNEQ(""))
	if err != nil {
		return result, err
	}
	return result, nil
}

// distinctMovieNames collects the distinct non-empty values of a movie name
// column (maker/series) within the library scope, sorted for stable display.
func (s *Service) distinctMovieNames(ctx context.Context, scope predicate.Movie, field string, extra ...predicate.Movie) ([]FilterOption, error) {
	preds := append([]predicate.Movie{scope}, extra...)
	names, err := s.database.Movie.Query().
		Where(preds...).
		Unique(true).
		Order(ent.Asc(field)).
		Select(field).
		Strings(ctx)
	if err != nil {
		return nil, fmt.Errorf("list %s filter values: %w", field, err)
	}
	return namedOptions(names), nil
}

// namedOptions turns distinct names into filter options keyed by name. The
// result is never nil so empty groups encode as [] rather than null.
func namedOptions(names []string) []FilterOption {
	result := make([]FilterOption, len(names))
	for i, name := range names {
		result[i] = FilterOption{ID: name, Name: name}
	}
	return result
}

func nonEmptyStrings(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			result = append(result, value)
		}
	}
	return result
}
