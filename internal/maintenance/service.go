package maintenance

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"entgo.io/ent/dialect/sql"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/metadatacache"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/offlinedownload"
	"github.com/ppxb/miyabi/internal/ent/predicate"
	"github.com/ppxb/miyabi/internal/ent/task"
	mediaimage "github.com/ppxb/miyabi/internal/image"
	"github.com/ppxb/miyabi/internal/logging"
	"github.com/ppxb/miyabi/internal/tasks"
)

var ErrCacheBusy = domain.E(domain.KindBusy, "封面正在处理或缓存正在清理，请稍后重试", nil)

// retainedTTL bounds how stale the display-only "unused" cache stats may be.
// Pruning never uses this cache; ClearCache always recomputes references.
const retainedTTL = 30 * time.Minute

// statsTTL bounds how often Info rescans the image cache directory. The scan
// reads every cached file, and ClearCache always recomputes the counts.
const statsTTL = 30 * time.Second

// taskPruneBatchSize caps each delete so a large first prune does not hold the
// single SQLite writer for long.
const taskPruneBatchSize = 500

// metadataCachePruneBatchSize caps each cache delete for the same reason.
const metadataCachePruneBatchSize = 500

// artworkReferenceBatchSize caps each artwork reference query. References are
// accumulated into one retained set, so paging bounds the peak row slice, not
// the set itself.
const artworkReferenceBatchSize = 500

type Info struct {
	DataDirectory     string                `json:"data_directory"`
	DatabaseSizeBytes int64                 `json:"database_size_bytes"`
	Cache             mediaimage.CacheStats `json:"cache"`
	Storage           StorageUsage          `json:"storage"`
}

// LogInfo is the tail of the runtime log file and its rotation metadata.
type LogInfo struct {
	Path            string   `json:"path"`
	BackupPath      string   `json:"backup_path"`
	Lines           []string `json:"lines"`
	SizeBytes       int64    `json:"size_bytes"`
	BackupSizeBytes int64    `json:"backup_size_bytes"`
	MaxFileBytes    int64    `json:"max_file_bytes"`
	DroppedRecords  uint64   `json:"dropped_records"`
}

// LogMeta describes the runtime log file without reading its contents.
type LogMeta struct {
	Path            string
	BackupPath      string
	SizeBytes       int64
	BackupSizeBytes int64
	MaxFileBytes    int64
	DroppedRecords  uint64
	ModTime         time.Time
}

// LogMeta reads the runtime log file's size and modification time so callers
// can decide whether its contents need to be read at all.
func (service *Service) LogMeta(context.Context) (LogMeta, error) {
	meta, _, err := service.logMeta()
	return meta, err
}

func (service *Service) logMeta() (LogMeta, os.FileInfo, error) {
	path, info, err := service.logFile()
	meta := LogMeta{
		Path:           path,
		BackupPath:     path + logging.BackupSuffix,
		MaxFileBytes:   logging.MaxFileBytes,
		DroppedRecords: logging.DroppedRecords(),
	}
	if err != nil {
		return meta, nil, err
	}
	if info != nil {
		meta.SizeBytes = info.Size()
		meta.ModTime = info.ModTime()
	}
	if backup, err := os.Stat(meta.BackupPath); err == nil && backup.Mode().IsRegular() {
		meta.BackupSizeBytes = backup.Size()
	}
	return meta, info, nil
}

// Logs reads the newest lines of the runtime log without loading the whole file.
func (service *Service) Logs(ctx context.Context, limit int) (LogInfo, error) {
	meta, info, err := service.logMeta()
	result := LogInfo{
		Path:            meta.Path,
		BackupPath:      meta.BackupPath,
		Lines:           []string{},
		SizeBytes:       meta.SizeBytes,
		BackupSizeBytes: meta.BackupSizeBytes,
		MaxFileBytes:    meta.MaxFileBytes,
		DroppedRecords:  meta.DroppedRecords,
	}
	if err != nil {
		return result, err
	}
	if info == nil {
		return result, nil
	}
	if limit <= 0 {
		limit = 500
	}
	if limit > 2000 {
		limit = 2000
	}
	const readLimit = 256 << 10
	start := int64(0)
	if info.Size() > readLimit {
		start = info.Size() - readLimit
	}
	file, err := os.Open(meta.Path)
	if err != nil {
		return result, fmt.Errorf("open runtime log: %w", err)
	}
	defer file.Close()
	if start > 0 {
		if _, err := file.Seek(start, io.SeekStart); err != nil {
			return result, fmt.Errorf("seek runtime log: %w", err)
		}
	}
	data, err := io.ReadAll(io.LimitReader(file, readLimit+1))
	if err != nil {
		return result, fmt.Errorf("read runtime log: %w", err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\r\n"), "\n")
	// The first line is partial when starting in the middle of the file.
	if start > 0 && len(lines) > 0 {
		lines = lines[1:]
	}
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	if len(lines) == 1 && lines[0] == "" {
		lines = []string{}
	}
	result.Lines = lines
	return result, nil
}

// logFile stats the runtime log; a missing file returns a nil FileInfo.
func (service *Service) logFile() (string, os.FileInfo, error) {
	path := logging.Path(service.directory)
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return path, nil, nil
	}
	if err != nil {
		return path, nil, fmt.Errorf("stat runtime log: %w", err)
	}
	if !info.Mode().IsRegular() {
		return path, nil, errors.New("runtime log path is not a regular file")
	}
	return path, info, nil
}

// PruneTasks deletes finished scrape tasks and completed scans last updated
// before cutoff in small batches, so a large first prune does not hold the
// single SQLite writer for long. A task retried while a batch is being
// selected is kept because the delete repeats the status and cutoff checks.
// Completed scans are kept while an offline download or a metadata child still
// references them, including failed children that can be retried; both views
// load the scan workflow. Failed scans are kept for retry and pending export
// cleanup.
func (service *Service) PruneTasks(ctx context.Context, cutoff time.Time) (int, error) {
	scrapes, err := service.pruneTasks(ctx, cutoff, task.And(
		task.TypeEQ(tasks.KindScrape.String()),
		task.StatusIn(task.StatusDone, task.StatusFailed),
	))
	if err != nil {
		return scrapes, err
	}
	scans, err := service.pruneTasks(ctx, cutoff, task.And(
		task.TypeEQ(tasks.KindScan.String()),
		task.StatusEQ(task.StatusDone),
		func(selector *sql.Selector) {
			// Both subqueries are uncorrelated, so each batch computes them once
			// instead of scanning the reference tables for every candidate.
			// COALESCE keeps a payload without a scan ID from turning NOT IN
			// into an all-NULL filter.
			selector.Where(sql.ExprP(selector.C(task.FieldID)+" NOT IN (SELECT COALESCE("+
				tasks.JSONExtract("payload", "scan_task_id")+", 0) FROM "+task.Table+
				" WHERE type = ? AND status IN (?, ?, ?))",
				string(tasks.KindScrape), string(task.StatusQueued), string(task.StatusRunning), string(task.StatusFailed)))
			selector.Where(sql.ExprP(selector.C(task.FieldID) + " NOT IN (SELECT scan_task_id FROM " +
				offlinedownload.Table + " WHERE scan_task_id != 0)"))
		},
	))
	return scrapes + scans, err
}

// pruneTasks deletes rows matching scope in ID batches. The delete repeats the
// scope predicate so rows changed after selection survive.
func (service *Service) pruneTasks(ctx context.Context, cutoff time.Time, scope predicate.Task) (int, error) {
	removed := 0
	for {
		ids, err := service.db.Task.Query().
			Where(scope).
			Where(task.UpdatedAtLT(cutoff)).
			Order(ent.Asc(task.FieldID)).
			Limit(taskPruneBatchSize).
			IDs(ctx)
		if err != nil {
			return removed, fmt.Errorf("query finished tasks to prune: %w", err)
		}
		if len(ids) == 0 {
			return removed, nil
		}
		deleted, err := service.db.Task.Delete().
			Where(scope).
			Where(task.IDIn(ids...), task.UpdatedAtLT(cutoff)).
			Exec(ctx)
		if err != nil {
			return removed, fmt.Errorf("prune finished tasks: %w", err)
		}
		removed += deleted
		if len(ids) < taskPruneBatchSize {
			return removed, nil
		}
		if err := ctx.Err(); err != nil {
			return removed, err
		}
	}
}

// PruneExpiredMetadataCache deletes cache rows that can no longer be served.
// Each delete repeats the expiry check, so a row refreshed between selection
// and deletion survives.
func (service *Service) PruneExpiredMetadataCache(ctx context.Context, now time.Time) (int, error) {
	removed := 0
	for {
		ids, err := service.db.MetadataCache.Query().
			Where(metadatacache.ExpiresAtLT(now)).
			Order(ent.Asc(metadatacache.FieldExpiresAt)).
			Limit(metadataCachePruneBatchSize).
			IDs(ctx)
		if err != nil {
			return removed, fmt.Errorf("query expired metadata cache rows: %w", err)
		}
		if len(ids) == 0 {
			return removed, nil
		}
		deleted, err := service.db.MetadataCache.Delete().
			Where(metadatacache.IDIn(ids...), metadatacache.ExpiresAtLT(now)).
			Exec(ctx)
		if err != nil {
			return removed, fmt.Errorf("prune expired metadata cache rows: %w", err)
		}
		removed += deleted
		if len(ids) < metadataCachePruneBatchSize {
			return removed, nil
		}
		if err := ctx.Err(); err != nil {
			return removed, err
		}
	}
}

// ArtworkLocker excludes pruning while new images gain durable references.
type ArtworkLocker interface {
	TryLockArtwork() bool
	UnlockArtwork()
}

type Service struct {
	directory string
	db        *ent.Client
	images    *mediaimage.Cache
	scrape    ArtworkLocker

	mu         sync.Mutex
	retained   map[string]bool
	retainedAt time.Time
	// retainedGeneration invalidates a reference scan or stats write that was
	// already running when references were refreshed or cleaned up.
	retainedGeneration uint64
	stats              mediaimage.CacheStats
	storage            StorageUsage
	statsAt            time.Time
	// statsGeneration invalidates a Stats scan that was already running when
	// a cleanup changed the cache contents.
	statsGeneration uint64
	now             func() time.Time
}

func New(directory string, db *ent.Client, images *mediaimage.Cache, scrapeSvc ArtworkLocker) (*Service, error) {
	absolute, err := filepath.Abs(directory)
	if err != nil {
		return nil, fmt.Errorf("resolve data directory: %w", err)
	}
	return &Service{directory: absolute, db: db, images: images, scrape: scrapeSvc, now: time.Now}, nil
}

func (service *Service) Info(ctx context.Context) (Info, error) {
	retained, generation, err := service.cachedRetainedArtwork(ctx)
	if err != nil {
		return Info{}, err
	}
	return service.info(ctx, retained, generation)
}

// RefreshInfo recomputes the displayed statistics instead of reusing the
// short-lived reference and file-stat caches kept for repeated Info calls.
func (service *Service) RefreshInfo(ctx context.Context) (Info, error) {
	service.mu.Lock()
	service.retained = nil
	service.retainedAt = time.Time{}
	service.retainedGeneration++
	service.statsGeneration++
	service.statsAt = time.Time{}
	service.mu.Unlock()
	return service.Info(ctx)
}

// cachedRetainedArtwork reuses the last reference snapshot for a short window so
// repeatedly opening the settings page does not rescan the whole movie table.
func (service *Service) cachedRetainedArtwork(ctx context.Context) (map[string]bool, uint64, error) {
	for {
		service.mu.Lock()
		if service.retained != nil && service.now().Sub(service.retainedAt) < retainedTTL {
			cached, generation := service.retained, service.retainedGeneration
			service.mu.Unlock()
			return cached, generation, nil
		}
		generation := service.retainedGeneration
		service.mu.Unlock()
		retained, err := service.retainedArtwork(ctx)
		if err != nil {
			return nil, 0, err
		}
		service.mu.Lock()
		if service.retainedGeneration != generation {
			service.mu.Unlock()
			continue
		}
		service.retained = retained
		service.retainedAt = service.now()
		service.retainedGeneration++
		stored := service.retainedGeneration
		service.mu.Unlock()
		return retained, stored, nil
	}
}

func (service *Service) storeRetained(retained map[string]bool) uint64 {
	service.mu.Lock()
	service.retained = retained
	service.retainedAt = service.now()
	service.retainedGeneration++
	generation := service.retainedGeneration
	service.mu.Unlock()
	return generation
}

func (service *Service) cachedStats(ctx context.Context, retained map[string]bool, retainedGeneration uint64) (mediaimage.CacheStats, StorageUsage, error) {
	service.mu.Lock()
	if !service.statsAt.IsZero() && service.now().Sub(service.statsAt) < statsTTL {
		stats, storage := service.stats, service.storage
		service.mu.Unlock()
		return stats, storage, nil
	}
	generation := service.statsGeneration
	service.mu.Unlock()
	stats, err := service.images.Stats(ctx, retained)
	if err != nil {
		return mediaimage.CacheStats{}, StorageUsage{}, err
	}
	storage, err := service.scanStorage(ctx)
	if err != nil {
		return mediaimage.CacheStats{}, StorageUsage{}, err
	}
	service.mu.Lock()
	// A cleanup or reference refresh that finished during the scan must not be overwritten.
	if service.statsGeneration == generation && service.retainedGeneration == retainedGeneration {
		service.stats = stats
		service.storage = storage
		service.statsAt = service.now()
	}
	service.mu.Unlock()
	return stats, storage, nil
}

func (service *Service) invalidateStats() {
	service.mu.Lock()
	service.statsGeneration++
	service.statsAt = time.Time{}
	service.mu.Unlock()
}

func (service *Service) ClearCache(ctx context.Context) (Info, error) {
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	retained, generation, pruneErr := service.pruneArtwork(ctx)
	if errors.Is(pruneErr, ErrCacheBusy) {
		return Info{}, pruneErr
	}
	// Pruning may delete some files before failing; never return the counts
	// from before the cleanup in either case.
	service.invalidateStats()
	if pruneErr != nil {
		return Info{}, pruneErr
	}
	return service.info(ctx, retained, generation)
}

// pruneArtwork holds the artwork lock only for reference collection, pruning
// and publishing the reference snapshot; the following stats scan runs unlocked.
func (service *Service) pruneArtwork(ctx context.Context) (map[string]bool, uint64, error) {
	if !service.scrape.TryLockArtwork() {
		return nil, 0, ErrCacheBusy
	}
	defer service.scrape.UnlockArtwork()
	retained, err := service.retainedArtwork(ctx)
	if err != nil {
		return nil, 0, err
	}
	pruneErr := service.images.Prune(ctx, retained)
	var generation uint64
	if pruneErr == nil {
		generation = service.storeRetained(retained)
	}
	return retained, generation, pruneErr
}

// SweepThumbnails reclaims expired and oversized thumbnail cache entries. The
// app runs it periodically so image requests never scan the directory.
func (service *Service) SweepThumbnails(ctx context.Context) error {
	return service.images.SweepThumbnails(ctx)
}

func (service *Service) info(ctx context.Context, retained map[string]bool, retainedGeneration uint64) (Info, error) {
	result := Info{DataDirectory: service.directory}
	cache, storage, err := service.cachedStats(ctx, retained, retainedGeneration)
	if err != nil {
		return Info{}, err
	}
	result.Cache = cache
	result.Storage = storage
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		info, err := os.Stat(filepath.Join(service.directory, "miyabi.db"+suffix))
		if suffix != "" && os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return Info{}, fmt.Errorf("read database size: %w", err)
		}
		if !info.Mode().IsRegular() {
			return Info{}, errors.New("database path is not a regular file")
		}
		result.DatabaseSizeBytes += info.Size()
	}
	return result, nil
}

func (service *Service) retainedArtwork(ctx context.Context) (map[string]bool, error) {
	// Read unfinished tasks before movies: cover completion publishes movie
	// references before marking its task done. This order cannot miss both sides
	// of that handoff, even when completion happens between the two queries.
	// Every task page is read before the first movie page for the same reason.
	type pendingArtwork struct {
		ID        int
		Poster    string
		Fanart    string
		Thumbnail string
	}
	retained := make(map[string]bool)
	for lastID := 0; ; {
		var pending []pendingArtwork
		err := service.db.Task.Query().Where(
			task.TypeEQ(tasks.KindScrape.String()), task.StatusNEQ(task.StatusDone),
			task.IDGT(lastID),
			func(selector *sql.Selector) {
				selector.Select(
					task.FieldID,
					"coalesce("+tasks.JSONExtract(task.FieldPayload, "artwork", "poster")+", '') AS poster",
					"coalesce("+tasks.JSONExtract(task.FieldPayload, "artwork", "fanart")+", '') AS fanart",
					"coalesce("+tasks.JSONExtract(task.FieldPayload, "artwork", "thumbnail")+", '') AS thumbnail",
				)
			},
		).Order(ent.Asc(task.FieldID)).Limit(artworkReferenceBatchSize).
			Select(task.FieldID).Scan(ctx, &pending)
		if err != nil {
			return nil, fmt.Errorf("read pending artwork references: %w", err)
		}
		for _, artwork := range pending {
			retained[artwork.Poster] = true
			retained[artwork.Fanart] = true
			retained[artwork.Thumbnail] = true
		}
		if len(pending) < artworkReferenceBatchSize {
			break
		}
		lastID = pending[len(pending)-1].ID
	}
	// Include every account and directory, including films temporarily without
	// indexed files. Switching the active library must not make their covers disposable.
	for lastID := 0; ; {
		records, err := service.db.Movie.Query().
			Where(movie.IDGT(lastID)).
			Order(ent.Asc(movie.FieldID)).
			Limit(artworkReferenceBatchSize).
			Select(movie.FieldID, movie.FieldCover, movie.FieldPoster, movie.FieldFanarts).
			All(ctx)
		if err != nil {
			return nil, fmt.Errorf("read artwork references: %w", err)
		}
		for _, record := range records {
			retained[domain.ValueOrZero(record.Cover)] = true
			retained[domain.ValueOrZero(record.Poster)] = true
			for _, fanart := range record.Fanarts {
				retained[fanart] = true
			}
		}
		if len(records) < artworkReferenceBatchSize {
			break
		}
		lastID = records[len(records)-1].ID
	}
	return retained, nil
}
