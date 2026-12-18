package library

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/library/scan"
	"github.com/ppxb/miyabi/internal/tasks"
)

const (
	embyLocalDirectoryName = "Emby 本地目录"
	localProgressInterval  = time.Second
)

// startLocalScan queues an import of the configured Emby directory.
func (s *Service) startLocalScan(ctx context.Context) (domain.TaskInfo, error) {
	root, err := s.localScanRoot()
	if err != nil {
		return domain.TaskInfo{}, err
	}
	return s.EnqueueScanMode(ctx, domain.LibrarySource{
		AccountID: domain.LocalAccountID,
		Directory: domain.LibraryDirectory{ID: root, Name: embyLocalDirectoryName, Path: root},
	}, true)
}

// ScheduleLocalScan also runs at startup, where a fresh install may not have
// created its export directory yet. No media needs importing in that case.
func (s *Service) ScheduleLocalScan(ctx context.Context) error {
	if s.exportMgr.Config().EmbyDir == "" {
		return nil
	}
	_, err := s.startLocalScan(ctx)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// StartLocalSourceScanMode queues a local scan that either auto-completes
// metadata or reads only local data.
func (s *Service) StartLocalSourceScanMode(ctx context.Context, root string, metadataOnly bool) (domain.TaskInfo, error) {
	return s.startLocalSourceScan(ctx, root, metadataOnly, false, false)
}

// StartLocalSourceScanModeIncremental only completes movies that still lack metadata.
func (s *Service) StartLocalSourceScanModeIncremental(ctx context.Context, root string, metadataOnly bool) (domain.TaskInfo, error) {
	return s.startLocalSourceScan(ctx, root, metadataOnly, true, false)
}

func (s *Service) startLocalSourceScan(ctx context.Context, root string, metadataOnly, incremental, rebuild bool) (domain.TaskInfo, error) {
	canonical, err := canonicalDirectory(root)
	if err != nil {
		return domain.TaskInfo{}, err
	}
	source := domain.LibrarySource{
		AccountID: domain.LocalAccountID,
		Directory: domain.LibraryDirectory{ID: canonical, Name: "本地目录", Path: canonical},
	}
	return s.enqueueScanMode(ctx, source, metadataOnly, incremental, rebuild)
}

func (s *Service) localScanRoot() (string, error) {
	dir := s.exportMgr.Config().EmbyDir
	if dir == "" {
		return "", domain.E(domain.KindInvalid, "未配置 Emby 本地目录", nil)
	}
	return canonicalDirectory(dir)
}

func canonicalDirectory(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(path)
}

func (s *Service) scanLocal(ctx context.Context, id int, payload domain.ScanPayload) error {
	root := payload.Source.Directory.ID
	if payload.Source.Directory.Name == embyLocalDirectoryName {
		current, err := s.localScanRoot()
		if err != nil {
			return err
		}
		if current != root {
			return domain.E(domain.KindConflict, "Emby 本地目录已变更，请扫描当前目录", nil)
		}
	}
	if root == "" {
		return domain.E(domain.KindInvalid, "本地扫描缺少目录", nil)
	}
	payload.Scan = domain.ScanProgress{Stage: "scanning", CurrentPath: root}
	if err := scan.ReportScan(ctx, s.database.Task, id, payload, s.tasks); err != nil {
		return err
	}
	// The local scanner writes without a task bus; publish the library change
	// for any committed batch, including a partial scan.
	defer s.tasks.NotifyLibraryChanged()
	lastReport := time.Now()
	lastCounts := scan.LocalScanProgress{}
	observe := func(ctx context.Context, progress scan.LocalScanProgress) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		payload.Scan.CurrentPath = progress.CurrentPath
		payload.Scan.FilesScanned = progress.FilesScanned
		payload.Scan.VideoFiles = progress.MediaFiles
		payload.Scan.MatchedFiles = progress.MediaFiles
		payload.Scan.Movies = progress.MoviesAdded
		if err := s.tasks.Checkpoint(ctx); err != nil {
			saveErr := scan.ReportScan(context.WithoutCancel(ctx), s.database.Task, id, payload, s.tasks)
			return errors.Join(err, saveErr)
		}
		// Always report ingest progress (media/movie counts); walk progress is
		// throttled by time because directory callbacks are frequent.
		changed := progress.MediaFiles != lastCounts.MediaFiles ||
			progress.MoviesAdded != lastCounts.MoviesAdded || progress.NFORead != lastCounts.NFORead
		if !changed && time.Since(lastReport) < localProgressInterval {
			return nil
		}
		lastCounts = progress
		lastReport = time.Now()
		return scan.ReportScan(ctx, s.database.Task, id, payload, s.tasks)
	}
	result, err := s.localScanner.ScanWithObserver(ctx, root, observe)
	if err != nil {
		return fmt.Errorf("scan local directory: %w", err)
	}
	if err := s.applyLocalMetadataMode(ctx, id, payload, result.PendingMovieIDs); err != nil {
		return err
	}
	payload.Scan.Stage = "done"
	payload.Scan.FilesScanned = result.FilesScanned
	payload.Scan.VideoFiles = result.MediaFiles
	payload.Scan.MatchedFiles = result.MediaFiles
	payload.Scan.Movies = result.MoviesAdded
	payload.Scan.RemovedFiles = result.RemovedFiles
	payload.Scan.RemovedMovies = result.RemovedMovies
	return scan.ReportScan(ctx, s.database.Task, id, payload, s.tasks)
}

// applyLocalMetadataMode either settles local-only movies or queues metadata
// completion for the movies a local scan discovered without local metadata.
func (s *Service) applyLocalMetadataMode(ctx context.Context, scanTaskID int, payload domain.ScanPayload, movieIDs []int) error {
	if !payload.Rebuild && len(movieIDs) == 0 {
		return nil
	}
	inSource := movie.HasFilesWith(database.LibraryFiles(payload.Source))
	if payload.MetadataOnly && !payload.Rebuild {
		_, err := s.database.Movie.Update().
			Where(inSource, movie.IDIn(movieIDs...), movie.ScrapeStatusEQ(movie.ScrapeStatusPending)).
			SetScrapeStatus(movie.ScrapeStatusDone).Save(ctx)
		return err
	}
	query := s.database.Movie.Query().Where(inSource)
	if !payload.Rebuild {
		query = query.Where(movie.IDIn(movieIDs...))
	}
	// A rebuild refreshes every movie matched by this source, like a cloud
	// catalog rebuild; an ordinary local scan only completes newly pending ones.
	records, err := query.
		Select(movie.FieldID, movie.FieldCode, movie.FieldManualCode).
		Order(ent.Asc(movie.FieldID)).
		All(ctx)
	if err != nil {
		return err
	}
	jobs := make([]scan.ScrapeJob, 0, len(records))
	for _, record := range records {
		jobs = append(jobs, scan.ScrapeJob{
			Rebuild: payload.Rebuild, Source: payload.Source, ScanTaskID: scanTaskID,
			OfflineTaskID: payload.OfflineTaskID,
			MovieID:       record.ID, Code: record.Code, ManualCode: record.ManualCode,
		})
	}
	if err := s.tasks.Queue().Lock(ctx); err != nil {
		return err
	}
	policy := scan.LocalScrapePolicy
	if payload.Rebuild {
		policy = scan.ScanScrapePolicy
	}
	err = func() error {
		defer s.tasks.Queue().Unlock()
		return ent.WithTx(ctx, s.database, func(tx *ent.Tx) error {
			plan, err := scan.PlanScrapes(ctx, tx, jobs, policy)
			if err != nil {
				return err
			}
			return scan.CreateScrapeTasks(ctx, tx, plan.Create)
		})
	}()
	if err != nil {
		return err
	}
	s.tasks.WakePool(tasks.KindScrape)
	return nil
}
