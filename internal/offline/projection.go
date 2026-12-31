package offline

import (
	"context"
	"fmt"
	"log/slog"

	"entgo.io/ent/dialect/sql"
	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/offlinedownload"
	"github.com/ppxb/miyabi/internal/ent/predicate"
	"github.com/ppxb/miyabi/internal/ent/task"
	"github.com/ppxb/miyabi/internal/pan"
	"github.com/ppxb/miyabi/internal/tasks"
)

// Activity summarizes current offline download tasks alongside the active library source.
type Activity struct {
	Source *domain.LibrarySource      `json:"source,omitempty"`
	Tasks  []domain.OfflineSubmission `json:"tasks"`
}

// Activity only reads local tasks and the mounted file index. Keeping each
// magnet's latest workflow also retains long downloads until their final state.
// Activity summarizes offline tasks. With a single mounted account it reports
// that account (backwards compatible); with several it aggregates all of them.
func (service *Service) Activity(ctx context.Context) (Activity, error) {
	sources, err := service.drive.Mounts(ctx)
	if err != nil {
		return Activity{}, err
	}
	if len(sources) == 0 {
		return Activity{Tasks: []domain.OfflineSubmission{}}, nil
	}
	if len(sources) == 1 {
		return service.activityFor(ctx, sources[0])
	}
	records, err := latestOfflineTasks(ctx, service.database, mountedScope(sources), activityHistoryLimit)
	if err != nil {
		return Activity{}, fmt.Errorf("load offline activity: %w", err)
	}
	result := Activity{Tasks: []domain.OfflineSubmission{}}
	result.Tasks, err = service.submissions(ctx, records, sources...)
	return result, err
}

// ActivityForAccount summarizes one account's offline tasks (or every account
// when accountID is empty).
func (service *Service) ActivityForAccount(ctx context.Context, accountID string) (Activity, error) {
	if accountID == "" {
		return service.Activity(ctx)
	}
	sources, err := service.drive.MountsFor(ctx, accountID)
	if err != nil {
		return Activity{}, err
	}
	if len(sources) == 0 {
		return Activity{Tasks: []domain.OfflineSubmission{}}, nil
	}
	if len(sources) == 1 {
		return service.activityFor(ctx, sources[0])
	}
	records, err := latestOfflineTasks(ctx, service.database, mountedScope(sources), activityHistoryLimit)
	if err != nil {
		return Activity{}, fmt.Errorf("load offline activity: %w", err)
	}
	result := Activity{Tasks: []domain.OfflineSubmission{}}
	result.Tasks, err = service.submissions(ctx, records, sources...)
	return result, err
}

// activityHistoryLimit bounds the finished history per mount for the
// notification stream; the movie page queries its own records by code, and
// running (or awaiting-location) tasks are always kept.
const activityHistoryLimit = 50

// ActivityForCode summarizes every account's offline tasks for one movie code.
// The movie page uses this instead of the notification history window.
func (service *Service) ActivityForCode(ctx context.Context, code string) (Activity, error) {
	sources, err := service.drive.Mounts(ctx)
	if err != nil {
		return Activity{}, err
	}
	result := Activity{Tasks: []domain.OfflineSubmission{}}
	if len(sources) == 0 {
		return result, nil
	}
	records, err := latestOfflineTasks(ctx, service.database,
		offlinedownload.And(offlinedownload.CodeEQ(codeid.Normalize(code)), mountedScope(sources)), 0)
	if err != nil {
		return Activity{}, fmt.Errorf("load offline activity: %w", err)
	}
	result.Tasks, err = service.submissions(ctx, records, sources...)
	return result, err
}

func (service *Service) activityFor(ctx context.Context, source domain.LibrarySource) (Activity, error) {
	result := Activity{Source: &source, Tasks: []domain.OfflineSubmission{}}
	records, err := latestOfflineTasks(ctx, service.database, mountedScope([]domain.LibrarySource{source}), activityHistoryLimit)
	if err != nil {
		return result, fmt.Errorf("load offline activity: %w", err)
	}
	result.Tasks, err = service.submissions(ctx, records, source)
	return result, err
}

func mountedScope(sources []domain.LibrarySource) predicate.OfflineDownload {
	scopes := make([]predicate.OfflineDownload, 0, len(sources))
	for _, source := range sources {
		scopes = append(scopes, offlinedownload.And(
			offlinedownload.AccountIDEQ(source.AccountID),
			offlinedownload.DirectoryIDEQ(source.Directory.ID)))
	}
	return offlinedownload.Or(scopes...)
}

func (service *Service) submission(ctx context.Context, record *ent.OfflineDownload, source *domain.LibrarySource) (domain.OfflineSubmission, error) {
	var sources []domain.LibrarySource
	if source != nil {
		sources = []domain.LibrarySource{*source}
	}
	items, err := service.submissions(ctx, []*ent.OfflineDownload{record}, sources...)
	if err != nil {
		return domain.OfflineSubmission{}, err
	}
	return items[0], nil
}

type sourceScope struct {
	accountID   string
	directoryID string
}

type indexedFile struct {
	accountID   string
	directoryID string
	fileID      string
}

// Project task workflows and file presence in batches. The global observer and
// movie buttons share this view without a database query for every download.
func (service *Service) submissions(ctx context.Context, records []*ent.OfflineDownload, sources ...domain.LibrarySource) ([]domain.OfflineSubmission, error) {
	scopes := make(map[sourceScope]struct{}, len(sources))
	fileScopes := make([]predicate.File, 0, len(sources))
	for _, source := range sources {
		scopes[sourceScope{source.AccountID, source.Directory.ID}] = struct{}{}
		fileScopes = append(fileScopes, file.And(file.AccountIDEQ(source.AccountID), file.RootIDEQ(source.Directory.ID)))
	}
	inScope := func(record *ent.OfflineDownload) bool {
		_, ok := scopes[sourceScope{record.AccountID, record.DirectoryID}]
		return ok
	}
	var scanIDs []int
	var fileIDs []string
	for _, record := range records {
		if !inScope(record) || record.Status == offlinedownload.StatusRunning {
			continue
		}
		if record.ScanTaskID != 0 {
			scanIDs = append(scanIDs, record.ScanTaskID)
		}
		fileIDs = append(fileIDs, record.FileIds...)
	}
	scans := make(map[int]domain.TaskInfo)
	for start := 0; start < len(scanIDs); start += 500 {
		parents, err := service.database.Task.Query().Where(task.IDIn(scanIDs[start:min(start+500, len(scanIDs))]...)).All(ctx)
		if err != nil {
			return nil, fmt.Errorf("read download scan tasks: %w", err)
		}
		infos, err := service.library.Workflows(ctx, parents)
		if err != nil {
			return nil, err
		}
		for _, info := range infos {
			scans[info.ID] = info
		}
	}
	indexed := make(map[indexedFile]*ent.Movie)
	for start := 0; start < len(fileIDs); start += 500 {
		files, err := service.database.File.Query().Where(
			file.FileIDIn(fileIDs[start:min(start+500, len(fileIDs))]...),
			file.Or(fileScopes...)).
			Select(file.FieldFileID, file.FieldAccountID, file.FieldRootID, file.FieldMovieID).
			WithMovie(func(query *ent.MovieQuery) {
				query.Select(movie.FieldID, movie.FieldCode, movie.FieldScrapeStatus)
			}).All(ctx)
		if err != nil {
			return nil, fmt.Errorf("read downloaded file index: %w", err)
		}
		for _, entry := range files {
			indexed[indexedFile{entry.AccountID, entry.RootID, entry.FileID}] = entry.Edges.Movie
		}
	}
	result := make([]domain.OfflineSubmission, len(records))
	var missingScans []int
	for index, record := range records {
		item := &result[index]
		*item = domain.OfflineSubmission{
			TaskID:      record.ID,
			Code:        record.Code,
			AccountID:   record.AccountID,
			DirectoryID: record.DirectoryID,
			ScanTaskID:  record.ScanTaskID,
			Hash:        currentHash(record),
			Status:      string(record.Status),
			Progress:    record.Progress,
			Error:       record.Error,
			Phase:       "available",
		}
		if !inScope(record) {
			continue
		}
		item.CanCancel = record.Status == offlinedownload.StatusRunning || record.Status == offlinedownload.StatusFailed
		item.CanSwitch = item.CanCancel && record.Code != ""
		if state := record.Recovery; state != nil {
			item.AttemptCount, item.SwitchReason = len(state.Attempts), state.Reason
			item.CanSwitch = item.CanSwitch && state.Action == "" && !state.SubmissionRejected && !state.SubmissionStarted
			if state.RetryAt.After(service.now()) && item.CanCancel {
				item.RetryAt = &state.RetryAt
			}
			switch {
			case state.Action == actionCancel:
				item.DownloadState = "cancelling"
			case state.Action == actionSwitch:
				item.DownloadState = "switching"
			case state.Action == actionSubmit:
				item.DownloadState = "submitting"
			case state.Exhausted:
				item.DownloadState = "exhausted"
			case state.Stalled:
				item.DownloadState = "stalled"
			case record.Status == offlinedownload.StatusRunning && state.RemoteStatus == pan.OfflineStatusWaiting:
				item.DownloadState = "queued"
			}
			if item.RetryAt != nil {
				item.DownloadState = "waiting"
			}
			if !item.CanCancel {
				item.DownloadState = ""
			}
		}
		if record.Status == offlinedownload.StatusRunning {
			item.Phase = "downloading"
			continue
		}
		if record.ScanTaskID != 0 {
			// A missing historical workflow leaves the phase to the file index below.
			scan, found := scans[record.ScanTaskID]
			if !found {
				missingScans = append(missingScans, record.ScanTaskID)
			}
			item.Processing = found && (scan.Status == string(task.StatusQueued) || scan.Status == string(task.StatusRunning))
		} else if record.Status == offlinedownload.StatusDone && (record.FileID != "" || record.AwaitingLocation) {
			// Remote completion may arrive before its file location. Keep the
			// indexing workflow active without presenting it as a download.
			item.Processing = true
		}
		if item.Processing {
			item.Phase = "processing"
		}
		for _, id := range record.FileIds {
			matched, present := indexed[indexedFile{record.AccountID, record.DirectoryID, id}]
			if !present {
				continue
			}
			if matched != nil && (record.Code == "" || matched.Code == codeid.Normalize(record.Code)) {
				item.Phase = "in_library"
				item.LibraryID = matched.ID
				if matched.ScrapeStatus != movie.ScrapeStatusFailed {
					item.Error = nil
				}
				break
			}
			if !item.Processing {
				item.Phase = "downloaded"
			}
		}
	}
	if len(missingScans) > 0 {
		slog.WarnContext(ctx, "offline download scan tasks are missing", "scan_tasks", missingScans)
	}
	return result, nil
}

// latestOfflineTasks keeps each magnet's newest workflow per mounted scope.
// Active downloads (running or awaiting a location) are always kept; when
// limit > 0, finished history is limited per scope by its last update.
func latestOfflineTasks(ctx context.Context, database *ent.Client, scope predicate.OfflineDownload, limit int) ([]*ent.OfflineDownload, error) {
	table := sql.Table(offlinedownload.Table)
	latest := sql.Select(append(table.Columns(offlinedownload.Columns...),
		sql.As("ROW_NUMBER() OVER (PARTITION BY "+table.C(offlinedownload.FieldAccountID)+", "+
			table.C(offlinedownload.FieldDirectoryID)+", "+table.C(offlinedownload.FieldHash)+
			" ORDER BY "+table.C(offlinedownload.FieldID)+" DESC)", "magnet_rank"),
	)...).From(table)
	scope(latest)
	latest.As("latest")
	status := latest.C(offlinedownload.FieldStatus)
	active := "(" + status + " = '" + string(offlinedownload.StatusRunning) + "' OR (" + status + " = '" +
		string(offlinedownload.StatusDone) + "' AND " + latest.C(offlinedownload.FieldAwaitingLocation) + " = 1))"
	effective := "COALESCE(NULLIF(" + tasks.JSONExtract(latest.C(offlinedownload.FieldRecovery), "current_hash") + ", ''), " + latest.C(offlinedownload.FieldHash) + ")"
	current := sql.Select(append(latest.Columns(offlinedownload.Columns...),
		sql.As(active, "active"),
		sql.As("ROW_NUMBER() OVER (PARTITION BY "+latest.C(offlinedownload.FieldAccountID)+", "+
			latest.C(offlinedownload.FieldDirectoryID)+", "+effective+" ORDER BY "+active+" DESC, "+
			latest.C(offlinedownload.FieldID)+" DESC)", "candidate_rank"),
	)...).From(latest).Where(sql.EQ("magnet_rank", 1))
	current.As("current")
	history := "ROW_NUMBER() OVER (PARTITION BY " + current.C(offlinedownload.FieldAccountID) + ", " +
		current.C(offlinedownload.FieldDirectoryID) + ", " + current.C("active") +
		" ORDER BY " + current.C(offlinedownload.FieldUpdatedAt) + " DESC, " + current.C(offlinedownload.FieldID) + " DESC)"
	ranked := sql.Select(append(current.Columns(offlinedownload.Columns...),
		current.C("active"),
		sql.As(history, "history_rank"),
	)...).From(current).Where(sql.EQ("candidate_rank", 1))
	ranked.As("ranked")
	records, err := database.OfflineDownload.Query().Where(func(s *sql.Selector) {
		s.From(ranked)
		if limit > 0 {
			s.Where(sql.Or(sql.EQ(ranked.C("active"), 1), sql.LTE(ranked.C("history_rank"), limit)))
		}
		s.Select(ranked.Columns(offlinedownload.Columns...)...)
		s.OrderExpr(sql.Expr(ranked.C(offlinedownload.FieldID) + " DESC"))
	}).All(ctx)
	return records, err
}
