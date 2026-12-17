package scan

import (
	"context"
	"fmt"
	"maps"
	"path"
	"slices"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	subtitlemeta "github.com/ppxb/miyabi/internal/domain/subtitle"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/subtitle"
	"github.com/ppxb/miyabi/internal/nfo"
	"github.com/ppxb/miyabi/internal/tasks"
)

// ProcessScanPage persists file associations and movie records for a scanned page within a transaction.
func ProcessScanPage(ctx context.Context, db *ent.Client, taskID int, directoryPath string, videos []Video, payload *domain.ScanPayload, prepare func([]Video) []Video, tasksSvc *tasks.Service) error {
	return ent.WithTx(ctx, db, func(tx *ent.Tx) error {
		run := scanRun{scanner: &Scanner{tasksSvc: tasksSvc}, taskID: taskID, payload: payload}
		return run.processPageTx(ctx, tx, directoryPath, videos, prepare)
	})
}

// processPageTx reads identities and writes file associations in the same transaction.
// prepare accounts for identified videos and can filter or defer unknown files.
func (r *scanRun) processPageTx(ctx context.Context, tx *ent.Tx, directoryPath string, videos []Video, prepare func([]Video) []Video) error {
	indexChanged := false
	offlineChanged := false

	if len(videos) > 0 {
		ids := make([]string, 0, len(videos))
		for _, video := range videos {
			ids = append(ids, video.ID)
		}
		account := file.AccountIDEQ(r.payload.Source.AccountID)
		previous, err := tx.File.Query().Where(account, file.FileIDIn(ids...)).
			Select(file.FieldID, file.FieldFileID, file.FieldName, file.FieldParentID, file.FieldSize,
				file.FieldSha1, file.FieldPickCode, file.FieldUploadTime, file.FieldAccountID, file.FieldRootID, file.FieldPath, file.FieldMovieID).
			WithMovie(func(q *ent.MovieQuery) {
				q.Select(movie.FieldID, movie.FieldCode, movie.FieldManualCode, movie.FieldScrapeStatus)
			}).All(ctx)
		if err != nil {
			return fmt.Errorf("load previous file associations: %w", err)
		}
		previousFiles := make(map[string]*ent.File, len(previous))
		for _, entry := range previous {
			previousFiles[entry.FileID] = entry
		}
		if prepare != nil {
			for _, video := range videos {
				old := previousFiles[video.ID]
				if video.DirectoryCode != "" && old != nil && old.AccountID == r.payload.Source.AccountID &&
					directoryPartConflict(video.DirectoryCode, video.File, old) {
					return &domain.RetryError{Cause: domain.E(domain.KindConflict, "影片身份已更新，等待重新识别分段", nil)}
				}
			}
			IdentifyScanVideos(*r.payload, videos, previousFiles)
			videos = prepare(videos)
		}
		ids = ids[:0]
		codes := make(map[string]int)
		for _, video := range videos {
			ids = append(ids, video.ID)
			if video.Code != "" {
				codes[video.Code] = 0
			}
		}
		for _, entry := range previous {
			// A scraped record with the exact number already outranks every equivalent match.
			if film := entry.Edges.Movie; film != nil && film.ScrapeStatus == movie.ScrapeStatusDone {
				if _, needed := codes[film.Code]; needed {
					codes[film.Code] = film.ID
				}
			}
		}
		if len(codes) > 0 && r.payload.OfflineTaskID != 0 && r.payload.TargetID != "" && !slices.ContainsFunc(videos, func(v Video) bool { return v.Manual }) {
			id, err := IndexDownloadedMovie(ctx, tx, *r.payload)
			if err != nil {
				return err
			}
			for code := range codes {
				codes[code] = id
			}
		} else if len(codes) > 0 {
			var numbers []string
			for code, id := range codes {
				if id == 0 {
					numbers = append(numbers, code)
				}
			}
			indexed, err := indexMovies(ctx, tx, numbers)
			if err != nil {
				return err
			}
			maps.Copy(codes, indexed)
		}
		if r.movieIDs != nil {
			r.trackMovies(tx, codes)
		}
		builders := make([]*ent.FileCreate, 0, len(videos))
		var unchanged []string
		var previousMovies []int
		for _, video := range videos {
			old := previousFiles[video.ID]
			if old != nil && old.Name == video.Name && old.ParentID == video.ParentID &&
				old.Size == video.Size && old.Sha1 == video.SHA1 && old.PickCode == video.PickCode &&
				old.UploadTime == video.UploadTime &&
				old.AccountID == r.payload.Source.AccountID && old.RootID == r.payload.Source.Directory.ID &&
				old.Path == path.Join(directoryPath, video.Name) && domain.ValueOrZero(old.MovieID) == codes[video.Code] {
				unchanged = append(unchanged, video.ID)
				continue
			}
			indexChanged = true
			if old != nil && old.MovieID != nil && *old.MovieID != codes[video.Code] {
				previousMovies = append(previousMovies, *old.MovieID)
			}
			builder := tx.File.Create().SetFileID(video.ID).SetName(video.Name).SetSize(video.Size).
				SetPickCode(video.PickCode).SetSha1(video.SHA1).SetParentID(video.ParentID).
				SetAccountID(r.payload.Source.AccountID).SetRootID(r.payload.Source.Directory.ID).
				SetUploadTime(video.UploadTime).
				SetPath(path.Join(directoryPath, video.Name)).SetScanID(r.payload.ScanID)
			if video.Code != "" {
				builder.SetMovieID(codes[video.Code])
			}
			builders = append(builders, builder)
		}
		if len(builders) > 0 {
			if err := tx.File.CreateBulk(builders...).OnConflictColumns(file.FieldAccountID, file.FieldFileID).
				UpdateNewValues().UpdateMovieID().Exec(ctx); err != nil {
				return fmt.Errorf("index scanned files: %w", err)
			}
		}
		if len(unchanged) > 0 {
			if err := tx.File.Update().Where(account, file.FileIDIn(unchanged...)).SetScanID(r.payload.ScanID).Exec(ctx); err != nil {
				return fmt.Errorf("mark unchanged scanned files: %w", err)
			}
		}
		removed, removedSubtitles, err := removeUnreferencedMovies(ctx, tx, previousMovies)
		if err != nil {
			return err
		}
		r.payload.Scan.RemovedMovies += len(removed)
		r.payload.ObsoleteCodes = append(r.payload.ObsoleteCodes, removed...)
		r.payload.ObsoleteSubtitles = mergeRemovedSubtitles(r.payload.ObsoleteSubtitles, removedSubtitles)
		if len(videos) > 0 && r.payload.OfflineTaskID != 0 {
			record, err := tx.OfflineDownload.Get(ctx, r.payload.OfflineTaskID)
			if err != nil {
				return err
			}
			known := make(map[string]bool, len(record.FileIds))
			for _, id := range record.FileIds {
				known[id] = true
			}
			for _, id := range ids {
				if !known[id] {
					record.FileIds = append(record.FileIds, id)
					known[id], offlineChanged = true, true
				}
			}
			if offlineChanged {
				if err := tx.OfflineDownload.UpdateOneID(record.ID).SetFileIds(record.FileIds).Exec(ctx); err != nil {
					return err
				}
			}
		}
	}
	progress := *r.payload
	if r.checkpointProgress != nil {
		progress.Scan = *r.checkpointProgress
		// Deletions already committed by earlier chunks cannot be replayed.
		progress.Scan.RemovedMovies = r.payload.Scan.RemovedMovies
	}
	if err := SaveScanProgress(ctx, tx.Task, r.taskID, progress); err != nil {
		return err
	}
	var change tasks.Change
	if indexChanged {
		change = tasks.ChangeLibrary
	} else if offlineChanged {
		change = tasks.ChangeOffline
	}
	r.notifyAfterCommit(tx, change, false)
	return nil
}

// Folder aliases and video names may resolve to the same movie. Only count
// their final associations once the batch has committed.
func (r *scanRun) trackMovies(tx *ent.Tx, ids map[string]int) {
	tx.OnCommit(func(next ent.Committer) ent.Committer {
		return ent.CommitFunc(func(ctx context.Context, tx *ent.Tx) error {
			if err := next.Commit(ctx, tx); err != nil {
				return err
			}
			for _, id := range ids {
				r.movieIDs[id] = struct{}{}
			}
			r.payload.Scan.Movies = len(r.movieIDs)
			return nil
		})
	})
}

// Keep revisions and wakeups consistent with committed scan data.
func (r *scanRun) notifyAfterCommit(tx *ent.Tx, change tasks.Change, queued bool) {
	svc := r.scanner.tasksSvc
	if svc == nil {
		return
	}
	tx.OnCommit(func(next ent.Committer) ent.Committer {
		return ent.CommitFunc(func(ctx context.Context, tx *ent.Tx) error {
			if err := next.Commit(ctx, tx); err != nil {
				return err
			}
			switch change {
			case tasks.ChangeLibrary:
				svc.NotifyLibraryChanged()
			case tasks.ChangeOffline:
				svc.NotifyOfflineChanged()
			default:
				svc.NotifyUI()
			}
			if queued {
				svc.WakePool(tasks.KindScrape)
			}
			return nil
		})
	})
}

// IndexDownloadedMovie binds a completed download target to a movie record with its known JavDB ID.
func IndexDownloadedMovie(ctx context.Context, tx *ent.Tx, payload domain.ScanPayload) (int, error) {
	code := codeid.Normalize(payload.Code)
	if err := tx.Movie.Create().SetCode(code).OnConflict().Ignore().Exec(ctx); err != nil {
		return 0, fmt.Errorf("index downloaded movie: %w", err)
	}
	record, err := tx.Movie.Query().Where(movie.CodeEQ(code)).Only(ctx)
	if err != nil {
		return 0, fmt.Errorf("resolve downloaded movie association: %w", err)
	}
	return record.ID, nil
}

// mergeRemovedSubtitles appends persisted owned subtitle names by movie code.
func mergeRemovedSubtitles(dst, src map[string][]string) map[string][]string {
	if len(src) == 0 {
		return dst
	}
	if dst == nil {
		dst = make(map[string][]string, len(src))
	}
	for code, names := range src {
		if len(names) > 0 {
			dst[code] = append(dst[code], names...)
		}
	}
	return dst
}

// removeUnreferencedMovies deletes movie records that no longer have any associated media files and returns their codes and owned exported subtitle names.
func removeUnreferencedMovies(ctx context.Context, tx *ent.Tx, ids []int) ([]string, map[string][]string, error) {
	if len(ids) == 0 {
		return nil, nil, nil
	}
	var removedCodes []string
	removedSubtitles := make(map[string][]string)
	for start := 0; start < len(ids); start += 500 {
		batchIDs := ids[start:min(start+500, len(ids))]
		records, err := tx.Movie.Query().Where(
			movie.IDIn(batchIDs...), movie.Not(movie.HasFiles()),
		).Select(movie.FieldID, movie.FieldCode).All(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("find unreferenced movies: %w", err)
		}
		if len(records) == 0 {
			continue
		}
		removeIDs := make([]int, 0, len(records))
		codesByID := make(map[int]string, len(records))
		for _, record := range records {
			removeIDs = append(removeIDs, record.ID)
			codesByID[record.ID] = record.Code
			removedCodes = append(removedCodes, record.Code)
		}
		tracks, err := tx.Subtitle.Query().
			Where(subtitle.MovieIDIn(removeIDs...), subtitle.SourceURLNEQ("")).
			Select(subtitle.FieldMovieID, subtitle.FieldLanguage, subtitle.FieldVersionTag, subtitle.FieldFormat).All(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("find removed movie subtitles: %w", err)
		}
		for _, track := range tracks {
			code, ok := codesByID[track.MovieID]
			if !ok {
				continue
			}
			target := subtitlemeta.Target{Stem: nfo.FileStem(code)}
			name := target.ExportFileName(subtitlemeta.Kind{
				Language: subtitlemeta.Language(track.Language),
				Version:  subtitlemeta.VersionTag(track.VersionTag),
				Format:   track.Format,
			})
			removedSubtitles[code] = append(removedSubtitles[code], name)
		}
		_, err = tx.Movie.Delete().Where(
			movie.IDIn(batchIDs...), movie.Not(movie.HasFiles()),
		).Exec(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("remove movies without files: %w", err)
		}
	}
	return removedCodes, removedSubtitles, nil
}

// SaveScanProgress updates a scan task record's payload with latest progress.
func SaveScanProgress(ctx context.Context, client *ent.TaskClient, taskID int, payload domain.ScanPayload) error {
	encoded, err := tasks.EncodePayload(payload)
	if err != nil {
		return err
	}
	if err := client.UpdateOneID(taskID).SetPayload(encoded).Exec(ctx); err != nil {
		return fmt.Errorf("save scan progress: %w", err)
	}
	return nil
}

// ReportScan saves progress and notifies the task bus.
func ReportScan(ctx context.Context, client *ent.TaskClient, taskID int, payload domain.ScanPayload, tasksSvc *tasks.Service) error {
	if err := SaveScanProgress(ctx, client, taskID, payload); err != nil {
		return err
	}
	if tasksSvc != nil {
		tasksSvc.NotifyUI()
	}
	return nil
}
