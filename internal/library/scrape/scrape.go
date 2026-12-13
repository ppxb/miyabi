package scrape

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/predicate"
	"github.com/ppxb/miyabi/internal/export"
	mediaimage "github.com/ppxb/miyabi/internal/image"
	"github.com/ppxb/miyabi/internal/nfo"
	"github.com/ppxb/miyabi/internal/pan"
	"github.com/ppxb/miyabi/internal/tasks"
	"golang.org/x/sync/errgroup"
)

// MetadataPayload describes the input for a movie scrape job.
type MetadataPayload struct {
	Rebuild    bool                 `json:"rebuild,omitempty"`
	Source     domain.LibrarySource `json:"source"`
	ScanTaskID int                  `json:"scan_task_id"`
	MovieID    int                  `json:"movie_id"`
	Code       string               `json:"code"`
	ManualCode string               `json:"manual_code,omitempty"`
	FemaleCast []string             `json:"female_cast,omitempty"`
}

// Payload holds the checkpoints of one movie scraping workflow.
type Payload struct {
	MetadataPayload
	MetadataReady bool                `json:"metadata_ready,omitempty"`
	Document      nfo.Movie           `json:"document"`
	Artwork       *mediaimage.Artwork `json:"artwork,omitempty"`
	PosterVersion int                 `json:"poster_version,omitempty"`
	Completed     bool                `json:"completed,omitempty"`
}

// MetadataSource resolves independent sources and downloads their image candidates.
type MetadataSource interface {
	Resolve(context.Context, domain.MovieRef) (domain.MovieMetadata, error)
	Fallback(context.Context, domain.MovieRef) (domain.MovieMetadata, error)
	Image(context.Context, domain.ImageCandidate) (domain.Media, error)
}

// Notifier checks for pauses and reports committed library updates and follow-up work.
// WakePool with no kinds wakes every worker.
type Notifier interface {
	Checkpoint(context.Context) error
	NotifyLibraryChanged()
	WakePool(...tasks.Kind)
}

// SubtitleExporter copies a movie's downloaded subtitles beside its exported .strm file.
type SubtitleExporter interface {
	SyncExport(ctx context.Context, movieID int) error
}

// ActorMerger merges same-person actor rows discovered during a movie scrape.
type ActorMerger interface {
	MergeMovieCrossLanguage(ctx context.Context, movieID int, femaleCast []string) (int, error)
}

const (
	defaultDirCacheTTL = 45 * time.Second
	maxDirCacheEntries = 128
	maxDirCacheFiles   = 20_000
	// directoryListWorkers bounds concurrent remote listings for one movie.
	directoryListWorkers = 4
)

type dirCacheEntry struct {
	files     []pan.File
	expiresAt time.Time
}

// Service manages movie metadata scraping and artwork caching.
type Service struct {
	db        *ent.Client
	drive     *drive.Drive
	metadata  MetadataSource
	images    *mediaimage.Cache
	notifier  Notifier
	subtitles SubtitleExporter
	merger    ActorMerger

	dirMu    sync.Mutex
	dirCache map[string]dirCacheEntry

	exportMgr     *export.Manager
	mediaNotifier export.MediaNotifier
}

func (service *Service) exportConfig() export.Config {
	if service.exportMgr != nil {
		return service.exportMgr.Config()
	}
	return export.Config{}
}

type Dependencies struct {
	ExportManager *export.Manager
	MediaNotifier export.MediaNotifier
	Subtitles     SubtitleExporter
	Merger        ActorMerger
}

// New installs the scrape dependencies.
func New(db *ent.Client, d *drive.Drive, metadata MetadataSource, images *mediaimage.Cache, notifier Notifier, deps Dependencies) *Service {
	service := &Service{
		db:            db,
		drive:         d,
		metadata:      metadata,
		images:        images,
		notifier:      notifier,
		dirCache:      make(map[string]dirCacheEntry),
		exportMgr:     deps.ExportManager,
		mediaNotifier: deps.MediaNotifier,
		subtitles:     deps.Subtitles,
		merger:        deps.Merger,
	}
	return service
}

// TryLockArtwork attempts to acquire the artwork lock for cache maintenance.
func (service *Service) TryLockArtwork() bool {
	return service.images.TryLockArtwork()
}

// UnlockArtwork releases the artwork lock.
func (service *Service) UnlockArtwork() {
	service.images.UnlockArtwork()
}

// Artwork reads cached artwork bytes by key.
func (service *Service) Artwork(key string) ([]byte, error) {
	return service.images.Read(key)
}

func (service *Service) begin(ctx context.Context, input MetadataPayload) (drive.Session, error) {
	if service.drive == nil {
		return nil, domain.E(domain.KindInvalid, "网盘服务未初始化", nil)
	}
	return service.drive.OpenSource(ctx, input.Source)
}

func (service *Service) checkpoint(ctx context.Context) error {
	if service.notifier != nil {
		return service.notifier.Checkpoint(ctx)
	}
	return tasks.Checkpoint(ctx, service.db)
}

// Scrape runs one recoverable movie workflow: metadata, artwork, then export.
func (service *Service) Scrape(ctx context.Context, job tasks.Job) error {
	input, err := tasks.DecodePayload[Payload](job.Payload)
	if err != nil {
		return err
	}
	if input.Completed {
		return nil
	}
	input.Code = codeid.Normalize(input.Code)
	// Local files are read from disk and need no 115 session.
	local := input.Source.AccountID == domain.LocalAccountID
	var sess drive.Session
	commit := func(fn func(*ent.Tx) error) error { return ent.WithTx(ctx, service.db, fn) }
	if !local {
		sess, err = service.begin(ctx, input.MetadataPayload)
		if err != nil {
			return err
		}
		commit = func(fn func(*ent.Tx) error) error { return sess.Commit(ctx, fn) }
	}
	current, err := service.db.Movie.Query().Where(movie.IDEQ(input.MovieID)).Select(movie.FieldID, movie.FieldManualCode).Only(ctx)
	if err != nil {
		return err
	}
	if current.ManualCode != input.ManualCode {
		return domain.E(domain.KindConflict, "影片番号已纠正，请使用新的刮削任务", nil)
	}
	if !input.MetadataReady {
		if err := service.prepareMetadata(ctx, commit, job.ID, &input); err != nil {
			return err
		}
	}
	if err := service.checkpoint(ctx); err != nil {
		return err
	}
	if err := service.prepareArtwork(ctx, job.ID, &input); err != nil {
		return err
	}
	if err := service.checkpoint(ctx); err != nil {
		return err
	}
	if local {
		err = service.publishLocal(ctx, job, input)
	} else {
		err = service.publishMovie(ctx, sess, job, input)
	}
	if err != nil {
		return err
	}
	// Subtitles are picked by the user; re-exporting only restores their copies.
	if service.subtitles != nil {
		if err := service.subtitles.SyncExport(ctx, input.MovieID); err != nil {
			slog.WarnContext(ctx, "export movie subtitles", "movie_id", input.MovieID, "error", err)
		}
	}
	return nil
}

func (service *Service) prepareMetadata(ctx context.Context, commit func(func(*ent.Tx) error) error, taskID int, input *Payload) error {
	record, err := service.db.Movie.Query().Where(movie.IDEQ(input.MovieID),
		movie.HasFilesWith(movieFiles(input.Source))).Only(ctx)
	if err != nil {
		return fmt.Errorf("load indexed movie for metadata: %w", err)
	}
	// A completed movie keeps its saved metadata and its done status, so a
	// failed re-export does not turn it into a pending or failed movie.
	reused := record.ScrapeStatus == movie.ScrapeStatusDone && !input.Rebuild
	if reused {
		input.Document, err = MovieNFO(record)
		if err != nil {
			return err
		}
		artwork := MovieArtwork(record)
		cached, err := service.images.Exists(artwork)
		if err != nil {
			return err
		}
		if cached {
			input.Artwork = &artwork
		}
		if record.MetadataSnapshot != nil {
			input.PosterVersion = record.MetadataSnapshot.PosterVersion
		}
	} else {
		if err := service.resolveMetadata(ctx, input); err != nil {
			return err
		}
	}
	input.Code = codeid.Normalize(input.Document.Code)
	input.Document.Code = input.Code
	input.MetadataReady = true
	encoded, err := tasks.EncodePayload(input)
	if err != nil {
		return err
	}
	if err := commit(func(tx *ent.Tx) error {
		if !reused {
			if err := SaveMovieMetadata(ctx, tx, input.MovieID, input.Document); err != nil {
				return err
			}
		}
		return tx.Task.UpdateOneID(taskID).SetPayload(encoded).Exec(ctx)
	}); err != nil {
		return fmt.Errorf("save movie metadata checkpoint: %w", err)
	}
	if reused {
		return nil
	}
	if service.notifier != nil {
		service.notifier.NotifyLibraryChanged()
	}
	if service.merger != nil {
		if _, err := service.merger.MergeMovieCrossLanguage(ctx, input.MovieID, input.FemaleCast); err != nil {
			slog.WarnContext(ctx, "merge cross-language actors failed", "movie_id", input.MovieID, "error", err)
		}
	}
	return nil
}

// Finished marks the movie scrape as failed inside the completion transaction
// when a scrape job fails. Failures change the library view; successes
// only advance the download workflow projection.
func (service *Service) Finished(ctx context.Context, tx *ent.Tx, job tasks.Job, result error) (tasks.Change, error) {
	if result == nil {
		return tasks.ChangeOffline, nil
	}
	input, err := tasks.DecodePayload[MetadataPayload](job.Payload)
	if err != nil {
		return 0, err
	}
	update := tx.Movie.Update().Where(
		movie.IDEQ(input.MovieID),
		movie.ManualCodeEQ(input.ManualCode),
		movie.HasFilesWith(movieFiles(input.Source)),
	)
	if !input.Rebuild {
		update.Where(movie.ScrapeStatusNEQ(movie.ScrapeStatusDone))
	}
	if err := update.SetScrapeStatus(movie.ScrapeStatusFailed).Exec(ctx); err != nil {
		return 0, err
	}
	return tasks.ChangeLibrary, nil
}

// movieFiles scopes a movie's indexed files to the job's source. Local scans
// index every directory under one shared root, unlike mounted 115 sources.
func movieFiles(source domain.LibrarySource) predicate.File {
	if source.AccountID == domain.LocalAccountID {
		return file.AccountIDEQ(domain.LocalAccountID)
	}
	return database.LibraryFiles(source)
}

// MovieDirectory groups a movie's indexed videos with the current directory listing.
type MovieDirectory struct {
	ID       string
	VideoIDs map[string]bool
	Files    []pan.File
}

// Directories returns all directories containing media files for the movie.
func (service *Service) Directories(ctx context.Context, sess drive.Session, input MetadataPayload) ([]MovieDirectory, error) {
	return service.movieDirectories(ctx, sess, input, false)
}

func (service *Service) movieDirectories(ctx context.Context, sess drive.Session, input MetadataPayload, verify bool) ([]MovieDirectory, error) {
	files, err := service.db.File.Query().Where(database.LibraryFiles(input.Source), file.MovieIDEQ(input.MovieID)).
		Order(ent.Asc(file.FieldParentID), ent.Asc(file.FieldFileID)).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("load movie file directories: %w", err)
	}
	hasFolder := false
	for _, entry := range files {
		if entry.IsFolder {
			hasFolder = true
			break
		}
	}
	resolvedDirs := make(map[string][]pan.File)
	if hasFolder {
		for _, entry := range files {
			if !entry.IsFolder {
				continue
			}
			resolved, err := drive.ResolveFolder(ctx, sess, input.Source, input.MovieID, entry.FileID, entry.Path)
			if err != nil {
				return nil, err
			}
			for _, f := range resolved {
				resolvedDirs[f.ParentID] = append(resolvedDirs[f.ParentID], pan.File{
					ID:         f.FileID,
					ParentID:   f.ParentID,
					Name:       f.Name,
					Size:       f.Size,
					PickCode:   f.PickCode,
					SHA1:       f.Sha1,
					UploadTime: f.UploadTime,
				})
			}
		}
		files, err = service.db.File.Query().
			Where(database.LibraryFiles(input.Source), file.MovieIDEQ(input.MovieID), file.IsFolderEQ(false)).
			Order(ent.Asc(file.FieldParentID), ent.Asc(file.FieldFileID)).All(ctx)
		if err != nil {
			return nil, fmt.Errorf("reload resolved movie files: %w", err)
		}
	}
	if len(files) == 0 {
		return nil, domain.E(domain.KindNotFound, "影片已没有媒体文件，请重新扫描", nil)
	}
	var result []MovieDirectory
	byID := make(map[string]int)
	for _, entry := range files {
		index, found := byID[entry.ParentID]
		if !found {
			index = len(result)
			byID[entry.ParentID] = index
			result = append(result, MovieDirectory{ID: entry.ParentID, VideoIDs: make(map[string]bool)})
		}
		result[index].VideoIDs[entry.FileID] = true
	}
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(directoryListWorkers)
	for i := range result {
		directory := &result[i]
		if resolved, ok := resolvedDirs[directory.ID]; ok && allVideosPresent(resolved, directory.VideoIDs) {
			directory.Files = resolved
			continue
		}
		group.Go(func() error {
			files, cached, err := service.loadDirectoryEntries(groupCtx, sess, directory.ID, false)
			if err != nil {
				return fmt.Errorf("read metadata directory: %w", err)
			}
			if cached && !allVideosPresent(files, directory.VideoIDs) {
				files, cached, err = service.loadDirectoryEntries(groupCtx, sess, directory.ID, true)
				if err != nil {
					return fmt.Errorf("read metadata directory: %w", err)
				}
			}
			if !allVideosPresent(files, directory.VideoIDs) {
				return domain.E(domain.KindNotFound, "视频文件已删除或移动，请重新扫描", nil)
			}
			if verify && cached {
				verified, err := service.verifyCachedVideos(groupCtx, sess, directory.ID, directory.VideoIDs, files)
				if err != nil {
					return err
				}
				files = verified
			}
			directory.Files = files
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	return result, nil
}

// verifyCachedVideos checks each target video's live remote position via O(1)
// SourceInfo instead of invalidating and re-listing a shared directory cache.
func (service *Service) verifyCachedVideos(ctx context.Context, sess drive.Session, dirID string, videoIDs map[string]bool, cachedFiles []pan.File) ([]pan.File, error) {
	live := make(map[string]pan.File, len(videoIDs))
	for id := range videoIDs {
		info, err := drive.SourceInfo(ctx, sess, id)
		if err != nil {
			if errors.Is(err, pan.ErrNotFound) || domain.IsKind(err, domain.KindNotFound) {
				service.invalidateDirCache(sess, dirID)
				return nil, domain.E(domain.KindNotFound, "视频文件已删除或移动，请重新扫描", err)
			}
			return nil, fmt.Errorf("verify video file: %w", err)
		}
		f := info.File
		if f.IsDirectory || f.ParentID != dirID || !domain.IsVideo(f.Name) || f.Size < domain.MinVideoSize {
			service.invalidateDirCache(sess, dirID)
			return nil, domain.E(domain.KindNotFound, "视频文件已删除或移动，请重新扫描", nil)
		}
		live[id] = f
	}
	for i := range cachedFiles {
		if updated, ok := live[cachedFiles[i].ID]; ok {
			cachedFiles[i] = updated
		}
	}
	return cachedFiles, nil
}

func (service *Service) invalidateDirCache(sess drive.Session, dirID string) {
	key := dirID
	if src := sess.Source(); src.AccountID != "" {
		key = src.AccountID + ":" + dirID
	}
	service.dirMu.Lock()
	delete(service.dirCache, key)
	service.dirMu.Unlock()
}

func allVideosPresent(files []pan.File, videoIDs map[string]bool) bool {
	if len(videoIDs) == 0 {
		return false
	}
	matched := make(map[string]bool, len(videoIDs))
	for _, entry := range files {
		if !entry.IsDirectory && domain.IsVideo(entry.Name) && entry.Size >= domain.MinVideoSize && videoIDs[entry.ID] {
			matched[entry.ID] = true
		}
	}
	return len(matched) == len(videoIDs)
}

// directoryEntries retrieves directory entries using a short-lived cache to avoid redundant pagination of large folders.
func (service *Service) directoryEntries(ctx context.Context, sess drive.Session, dirID string) ([]pan.File, error) {
	files, _, err := service.loadDirectoryEntries(ctx, sess, dirID, false)
	return files, err
}

func (service *Service) loadDirectoryEntries(ctx context.Context, sess drive.Session, dirID string, refresh bool) ([]pan.File, bool, error) {
	key := dirID
	if src := sess.Source(); src.AccountID != "" {
		key = src.AccountID + ":" + dirID
	}

	service.dirMu.Lock()
	service.pruneDirCache(time.Now())
	if refresh {
		delete(service.dirCache, key)
	} else if entry, ok := service.dirCache[key]; ok {
		service.dirMu.Unlock()
		return slices.Clone(entry.files), true, nil
	}
	service.dirMu.Unlock()

	files, err := drive.DirectoryEntries(ctx, sess, dirID)
	if err != nil {
		return nil, false, err
	}
	// Large directories are still read in full, but must not displace the entire cache.
	if len(files) > maxDirCacheFiles {
		return files, false, nil
	}

	service.dirMu.Lock()
	now := time.Now()
	if service.dirCache == nil {
		service.dirCache = make(map[string]dirCacheEntry)
	}
	service.dirCache[key] = dirCacheEntry{
		files:     files,
		expiresAt: now.Add(defaultDirCacheTTL),
	}
	service.pruneDirCache(now)
	service.dirMu.Unlock()

	return slices.Clone(files), false, nil
}

// pruneDirCache reclaims expired listings and evicts the oldest listings when over budget.
// The caller must hold dirMu. Idle caches remain bounded without a background worker.
func (service *Service) pruneDirCache(now time.Time) {
	fileCount := 0
	for key, entry := range service.dirCache {
		if !now.Before(entry.expiresAt) {
			delete(service.dirCache, key)
			continue
		}
		fileCount += len(entry.files)
	}
	for len(service.dirCache) > maxDirCacheEntries || fileCount > maxDirCacheFiles {
		var oldestKey string
		var oldestExpiry time.Time
		for key, entry := range service.dirCache {
			if oldestExpiry.IsZero() || entry.expiresAt.Before(oldestExpiry) {
				oldestKey, oldestExpiry = key, entry.expiresAt
			}
		}
		fileCount -= len(service.dirCache[oldestKey].files)
		delete(service.dirCache, oldestKey)
	}
}

func (service *Service) resolveMetadata(ctx context.Context, input *Payload) error {
	result, err := service.metadata.Resolve(ctx, domain.MovieRef{Code: input.Code, Refresh: input.Rebuild})
	if err != nil {
		return err
	}
	input.FemaleCast = result.FemaleCast
	input.Document = DetailNFO(result.Detail)
	input.Document.Images = result.Images
	input.Code = codeid.Normalize(input.Document.Code)
	input.Document.Code = input.Code
	return nil
}
