package library

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/sqljson"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/task"
	"github.com/ppxb/miyabi/internal/tasks"
)

type metadataTaskGroup struct {
	MetadataReady bool        `json:"metadata_ready"`
	Retrying      int         `json:"retrying"`
	ParentID      int         `json:"parent_id"`
	Count         int         `json:"count"`
	Type          string      `json:"type"`
	Status        task.Status `json:"status"`
	Error         *string     `json:"error"`
	UpdatedAt     time.Time   `json:"updated_at"`
}

// ListTasks returns recent and active scans, folded with their metadata jobs.
func (s *Service) ListTasks(ctx context.Context) ([]domain.TaskInfo, error) {
	database := s.database
	records, err := database.Task.Query().Where(task.TypeEQ(string(tasks.KindScan))).
		Order(ent.Desc(task.FieldID)).Limit(20).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("list scan tasks: %w", err)
	}
	active, err := database.Task.Query().Where(task.TypeIn(string(tasks.KindScan), string(tasks.KindScrape)),
		task.StatusIn(task.StatusQueued, task.StatusRunning), func(s *sql.Selector) {
			s.Select("CASE WHEN type = '" + string(tasks.KindScan) + "' THEN id ELSE " + tasks.JSONExtract(task.FieldPayload, "scan_task_id") + " END").Distinct()
		}).Select(task.FieldID).Ints(ctx)
	if err != nil {
		return nil, fmt.Errorf("list active library tasks: %w", err)
	}
	// A recent scan may share work with a much older owner. Keep every dependent
	// scan visible, even after it falls outside the history page. Active scans
	// are already listed above, so only finished ones need the payload scan;
	// parsing a running scan's payload on every snapshot is what this avoids.
	shared, err := database.Task.Query().Where(
		task.TypeEQ(string(tasks.KindScan)),
		task.StatusIn(task.StatusDone, task.StatusFailed),
		func(s *sql.Selector) {
			s.Where(sql.ExprP("EXISTS (SELECT 1 FROM json_each(" + s.C(task.FieldPayload) + ", '$.reused_tasks') refs JOIN tasks child ON child.id = refs.value WHERE child.status IN ('queued','running'))"))
		}).IDs(ctx)
	if err != nil {
		return nil, err
	}
	active = append(active, shared...)
	ids := make(map[int]bool)
	for _, record := range records {
		ids[record.ID] = true
	}
	var missing []int
	for _, id := range active {
		if !ids[id] {
			missing = append(missing, id)
			ids[id] = true
		}
	}
	if len(missing) > 0 {
		parents, err := database.Task.Query().Where(task.IDIn(missing...)).All(ctx)
		if err != nil {
			return nil, err
		}
		records = append(records, parents...)
	}
	return s.Workflows(ctx, records)
}

// Workflows folds metadata child tasks into their parent scan workflow summaries.
func (s *Service) Workflows(ctx context.Context, records []*ent.Task) ([]domain.TaskInfo, error) {
	database := s.database
	result := make([]domain.TaskInfo, 0, len(records))
	if len(records) == 0 {
		return result, nil
	}
	paused, err := tasks.LibraryPaused(ctx, database)
	if err != nil {
		return nil, err
	}
	payloads := make(map[int]domain.ScanPayload, len(records))
	for _, record := range records {
		payload, err := tasks.DecodePayload[domain.ScanPayload](record.Payload)
		if err != nil {
			return nil, fmt.Errorf("read scan task %d: %w", record.ID, err)
		}
		payloads[record.ID] = payload
	}
	children, err := metadataGroups(ctx, database, records, payloads)
	if err != nil {
		return nil, fmt.Errorf("read metadata workflow progress: %w", err)
	}
	byParent := make(map[int][]metadataTaskGroup)
	for _, child := range children {
		byParent[child.ParentID] = append(byParent[child.ParentID], child)
	}
	for _, record := range records {
		info := scanTaskInfoFrom(record, payloads[record.ID])
		active, running, failed, artwork := false, false, false, false
		for _, child := range byParent[record.ID] {
			info.Scan.MetadataRetrying += child.Retrying
			if child.Type == string(tasks.KindScrape) {
				info.Scan.MetadataTotal += child.Count
			}
			if child.Status == task.StatusDone || child.Status == task.StatusFailed {
				info.Scan.MetadataCompleted += child.Count
			}
			active = active || child.Status == task.StatusQueued || child.Status == task.StatusRunning
			running = running || child.Status == task.StatusRunning
			artwork = artwork || (child.MetadataReady && child.Status == task.StatusRunning)
			if child.Status == task.StatusFailed {
				info.Scan.MetadataFailed += child.Count
				failed = true
				if info.Error == nil {
					info.Error = child.Error
				}
			}
			if child.UpdatedAt.After(info.UpdatedAt) {
				info.UpdatedAt = child.UpdatedAt
			}
		}
		if info.Scan.MetadataTotal > 0 && info.Status != string(task.StatusFailed) {
			info.Progress = info.Scan.MetadataCompleted * 100 / info.Scan.MetadataTotal
			if active {
				info.Status, info.Scan.Stage = string(task.StatusQueued), "scraping"
				if running {
					info.Status = string(task.StatusRunning)
				}
				if artwork {
					info.Scan.Stage = "artwork"
				}
			} else if failed {
				info.Status = string(task.StatusFailed)
			}
		}
		info.CanRetry = info.Status == string(task.StatusFailed)
		info.Paused = paused && (info.Status == string(task.StatusQueued) || info.Status == string(task.StatusRunning))
		result = append(result, info)
	}
	return result, nil
}

// Return one row per parent/type/status, with its count and latest change.
// Keep large metadata documents inside SQLite instead of decoding every child.
func metadataGroups(ctx context.Context, database *ent.Client, records []*ent.Task, payloads map[int]domain.ScanPayload) ([]metadataTaskGroup, error) {
	children := sql.Table(task.Table)
	parents := make([]any, 0, len(records))
	for _, record := range records {
		parents = append(parents, record.ID)
	}
	parent := tasks.JSONExtract(children.C(task.FieldPayload), "scan_task_id")
	result, err := queryMetadataGroups(ctx, database, parent, sqljson.ValueIn(children.C(task.FieldPayload), parents, sqljson.Path("scan_task_id")))
	if err != nil {
		return nil, err
	}
	reused := make(map[int][]int, len(records))
	ids := make(map[int]struct{})
	for _, record := range records {
		refs := payloads[record.ID].ReusedTasks
		if len(refs) == 0 {
			continue
		}
		seen := make(map[int]struct{}, len(refs))
		unique := make([]int, 0, len(refs))
		for _, id := range refs {
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			unique = append(unique, id)
			ids[id] = struct{}{}
		}
		reused[record.ID] = unique
	}
	if len(reused) == 0 {
		return result, nil
	}
	entries, err := loadReusedTaskEntries(ctx, database, ids)
	if err != nil {
		return nil, err
	}
	for parentID, refs := range reused {
		result = append(result, groupReusedTasks(parentID, refs, entries)...)
	}
	return result, nil
}

type reusedTaskEntry struct {
	ID            int         `json:"id"`
	Status        task.Status `json:"status"`
	Error         *string     `json:"error"`
	UpdatedAt     time.Time   `json:"updated_at"`
	RetryAt       *time.Time  `json:"retry_at"`
	MetadataReady bool        `json:"metadata_ready"`
}

// loadReusedTaskEntries loads every referenced scrape task in one query. The
// reference array is expanded in SQLite to stay below its bind limit.
func loadReusedTaskEntries(ctx context.Context, database *ent.Client, ids map[int]struct{}) (map[int]reusedTaskEntry, error) {
	list := make([]int, 0, len(ids))
	for id := range ids {
		list = append(list, id)
	}
	slices.Sort(list)
	idsJSON, err := json.Marshal(list)
	if err != nil {
		return nil, err
	}
	children := sql.Table(task.Table)
	filter := sql.ExprP(children.C(task.FieldID)+" IN (SELECT value FROM json_each(?))", string(idsJSON))
	reused := sql.Select(
		children.C(task.FieldID),
		children.C(task.FieldStatus),
		children.C(task.FieldError),
		children.C(task.FieldUpdatedAt),
		children.C(task.FieldRetryAt),
		sql.As("coalesce("+tasks.JSONExtract(children.C(task.FieldPayload), "metadata_ready")+", 0)", "metadata_ready"),
	).From(children).Where(sql.And(
		sql.EQ(children.C(task.FieldType), string(tasks.KindScrape)), filter)).As("reused_tasks")
	var rows []reusedTaskEntry
	if err := database.Task.Query().Where(func(s *sql.Selector) {
		s.Join(reused).On(s.C(task.FieldID), reused.C(task.FieldID))
		s.Select(s.C(task.FieldID), s.C(task.FieldStatus), s.C(task.FieldError), s.C(task.FieldUpdatedAt), s.C(task.FieldRetryAt), reused.C("metadata_ready"))
	}).Select(task.FieldID).Scan(ctx, &rows); err != nil {
		return nil, err
	}
	entries := make(map[int]reusedTaskEntry, len(rows))
	for _, row := range rows {
		entries[row.ID] = row
	}
	return entries, nil
}

// groupReusedTasks mirrors the parent/type/status grouping used for direct
// scan_task_id children; one referenced task may belong to several parents.
func groupReusedTasks(parentID int, refs []int, entries map[int]reusedTaskEntry) []metadataTaskGroup {
	groups := make(map[task.Status]*metadataTaskGroup, len(refs))
	latest := make(map[task.Status]int, len(refs))
	order := make([]task.Status, 0, len(refs))
	for _, id := range refs {
		entry, ok := entries[id]
		if !ok {
			continue
		}
		group, ok := groups[entry.Status]
		if !ok {
			group = &metadataTaskGroup{
				ParentID:  parentID,
				Type:      string(tasks.KindScrape),
				Status:    entry.Status,
				Error:     entry.Error,
				UpdatedAt: entry.UpdatedAt,
			}
			groups[entry.Status] = group
			latest[entry.Status] = entry.ID
			order = append(order, entry.Status)
		}
		group.Count++
		if entry.Status == task.StatusQueued && entry.RetryAt != nil {
			group.Retrying++
		}
		if entry.MetadataReady {
			group.MetadataReady = true
		}
		if entry.UpdatedAt.After(group.UpdatedAt) ||
			entry.UpdatedAt.Equal(group.UpdatedAt) && entry.ID > latest[entry.Status] {
			group.UpdatedAt, group.Error = entry.UpdatedAt, entry.Error
			latest[entry.Status] = entry.ID
		}
	}
	result := make([]metadataTaskGroup, 0, len(groups))
	for _, status := range order {
		result = append(result, *groups[status])
	}
	return result
}

func queryMetadataGroups(ctx context.Context, database *ent.Client, parent string, filter *sql.Predicate) ([]metadataTaskGroup, error) {
	children := sql.Table(task.Table)
	partition := "PARTITION BY " + parent + ", " + children.C(task.FieldType) + ", " + children.C(task.FieldStatus)
	groups := sql.Select(
		children.C(task.FieldID), sql.As(parent, "parent_id"),
		sql.As("COUNT(*) OVER ("+partition+")", "count"),
		sql.As("SUM(CASE WHEN "+children.C(task.FieldStatus)+" = 'queued' AND "+children.C(task.FieldRetryAt)+" IS NOT NULL THEN 1 ELSE 0 END) OVER ("+partition+")", "retrying"),
		sql.As("MAX(coalesce("+tasks.JSONExtract(children.C(task.FieldPayload), "metadata_ready")+", 0)) OVER ("+partition+")", "metadata_ready"),
		sql.As("ROW_NUMBER() OVER ("+partition+" ORDER BY "+children.C(task.FieldUpdatedAt)+" DESC, "+children.C(task.FieldID)+" DESC)", "position"),
	).From(children).Where(sql.And(sql.EQ(children.C(task.FieldType), string(tasks.KindScrape)), filter)).As("metadata_groups")
	var result []metadataTaskGroup
	err := database.Task.Query().Where(func(s *sql.Selector) {
		s.Join(groups).On(s.C(task.FieldID), groups.C(task.FieldID))
		s.Where(sql.EQ(groups.C("position"), 1))
		s.Select(s.C(task.FieldType), s.C(task.FieldStatus), s.C(task.FieldError), s.C(task.FieldUpdatedAt), groups.C("parent_id"), groups.C("count"), groups.C("metadata_ready"), groups.C("retrying"))
	}).Select(task.FieldID).Scan(ctx, &result)
	return result, err
}

// scanTaskInfo extracts domain.TaskInfo from a scan task ent.Task record.
func scanTaskInfo(record *ent.Task) (domain.TaskInfo, error) {
	payload, err := tasks.DecodePayload[domain.ScanPayload](record.Payload)
	if err != nil {
		return domain.TaskInfo{}, fmt.Errorf("read scan task %d: %w", record.ID, err)
	}
	return scanTaskInfoFrom(record, payload), nil
}

func scanTaskInfoFrom(record *ent.Task, payload domain.ScanPayload) domain.TaskInfo {
	return domain.TaskInfo{
		Rebuild: payload.Rebuild, BulkRescrape: payload.BulkRescrape, MovieID: payload.MovieID, Code: payload.Code,
		ID: record.ID, Type: record.Type, Status: string(record.Status), Progress: record.Progress,
		Error: record.Error, CanRetry: record.Status == task.StatusFailed, CreatedAt: record.CreatedAt, UpdatedAt: record.UpdatedAt,
		RetryAt: record.RetryAt, RetryCount: record.RetryCount,
		Source: payload.Source, Scan: payload.Scan, OfflineTaskID: payload.OfflineTaskID,
	}
}

// ensureScanTask finds an existing reusable scan task for the source or creates a new queued scan.
// A queued scan takes the requested mode, widening incremental to full but never
// narrowing it. A running scan is reused only when its work covers the request.
// Callers hold the queue lock, so a queued scan cannot be claimed meanwhile.
func ensureScanTask(ctx context.Context, taskClient *ent.TaskClient, source domain.LibrarySource, rebuild, metadataOnly, incremental, folderCatalog bool, reusable ...task.Status) (*ent.Task, error) {
	records, err := taskClient.Query().Where(
		task.TypeEQ(string(tasks.KindScan)), task.StatusIn(reusable...),
		func(selector *sql.Selector) {
			if rebuild {
				selector.Where(sqljson.ValueEQ(task.FieldPayload, true, sqljson.Path("rebuild")))
			}
			selector.Where(sql.And(
				sql.Not(sqljson.HasKey(task.FieldPayload, sqljson.Path("movie_id"))),
				sql.Not(sqljson.HasKey(task.FieldPayload, sqljson.Path("target_id"))),
				sqljson.ValueEQ(task.FieldPayload, source.AccountID, sqljson.Path("source", "account_id")),
				sqljson.ValueEQ(task.FieldPayload, source.Directory.ID, sqljson.Path("source", "directory", "id")),
			))
		},
	).Order(ent.Asc(task.FieldID)).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("find active scan: %w", err)
	}
	for _, record := range records {
		existing, err := tasks.DecodePayload[domain.ScanPayload](record.Payload)
		if err != nil {
			return nil, fmt.Errorf("read scan task %d: %w", record.ID, err)
		}
		// A completed scan may stay queued only to drain export cleanup; it
		// cannot satisfy a new scan request.
		if existing.Scan.Stage == "done" {
			continue
		}
		if record.Status != task.StatusQueued {
			if existing.FolderCatalog == folderCatalog && existing.MetadataOnly == metadataOnly &&
				(incremental || !existing.Incremental) {
				return record, nil
			}
			continue
		}
		widened := existing.Incremental && incremental
		modeChanged := existing.FolderCatalog != folderCatalog
		if existing.MetadataOnly == metadataOnly && existing.Incremental == widened && !modeChanged {
			return record, nil
		}
		if modeChanged || !incremental && existing.Incremental {
			// Switching scan mode or widening a paused incremental scan to a
			// full scan must restart from the root instead of resuming an
			// incompatible checkpoint.
			existing.ScanID = ""
			existing.Scan = domain.ScanProgress{Stage: "queued", CurrentPath: source.Directory.Path}
			existing.ReusedTasks = nil
			existing.ObsoleteCodes = nil
			existing.RemovedCodes = nil
			existing.ExportedCodes = nil
		}
		existing.MetadataOnly, existing.FolderCatalog = metadataOnly, folderCatalog
		if modeChanged {
			existing.Incremental = incremental
		} else {
			existing.Incremental = widened
		}
		encoded, err := tasks.EncodePayload(existing)
		if err != nil {
			return nil, err
		}
		updated, err := record.Update().SetPayload(encoded).Save(ctx)
		if err != nil {
			return nil, fmt.Errorf("update queued scan %d: %w", record.ID, err)
		}
		return updated, nil
	}
	payload, err := tasks.EncodePayload(domain.ScanPayload{
		Source: source, Rebuild: rebuild, MetadataOnly: metadataOnly, Incremental: incremental,
		FolderCatalog: folderCatalog,
		Scan:          domain.ScanProgress{Stage: "queued", CurrentPath: source.Directory.Path},
	})
	if err != nil {
		return nil, err
	}
	record, err := taskClient.Create().SetType(string(tasks.KindScan)).SetPayload(payload).Save(ctx)
	if err != nil {
		return nil, fmt.Errorf("queue library scan: %w", err)
	}
	return record, nil
}

// EnqueueScan reuses a queued or running full scan of the source or creates
// one. It serves manual retries, where any active scan is good enough.
func (s *Service) EnqueueScan(ctx context.Context, source domain.LibrarySource) (domain.TaskInfo, error) {
	return s.enqueueScan(ctx, source, false, task.StatusQueued, task.StatusRunning)
}

// EnqueueScanMode queues a scan that either auto-completes metadata or keeps
// only the local data.
func (s *Service) EnqueueScanMode(ctx context.Context, source domain.LibrarySource, metadataOnly bool) (domain.TaskInfo, error) {
	return s.enqueueScanWith(ctx, source, false, metadataOnly, false, false, task.StatusQueued, task.StatusRunning)
}

// EnqueueSyncMode queues an incremental scan that only completes pending movies.
func (s *Service) EnqueueSyncMode(ctx context.Context, source domain.LibrarySource, metadataOnly bool) (domain.TaskInfo, error) {
	return s.enqueueScanWith(ctx, source, false, metadataOnly, true, false, task.StatusQueued, task.StatusRunning)
}

// EnqueueCatalogScan queues a root-folder discovery scan for a cloud source.
func (s *Service) EnqueueCatalogScan(ctx context.Context, source domain.LibrarySource, rebuild bool, reusable ...task.Status) (domain.TaskInfo, error) {
	return s.enqueueScanWith(ctx, source, rebuild, false, false, true, reusable...)
}

// EnqueueCatalogSync queues the startup/source-change variant of the catalog
// scan: it still discovers folders from the root but only enqueues metadata
// work for pending movies.
func (s *Service) EnqueueCatalogSync(ctx context.Context, source domain.LibrarySource, reusable ...task.Status) (domain.TaskInfo, error) {
	return s.enqueueScanWith(ctx, source, false, false, true, true, reusable...)
}

// EnqueueFreshScan queues a full scan that observes the current mount. Only a
// scan that has not started yet is reused: a running one may have been issued
// against an earlier mount of the same directory and is about to fail its
// source check.
func (s *Service) EnqueueFreshScan(ctx context.Context, source domain.LibrarySource) (domain.TaskInfo, error) {
	return s.EnqueueCatalogScan(ctx, source, false, task.StatusQueued)
}

func (s *Service) enqueueScan(ctx context.Context, source domain.LibrarySource, rebuild bool, reusable ...task.Status) (domain.TaskInfo, error) {
	return s.enqueueScanWith(ctx, source, rebuild, false, false, false, reusable...)
}

func (s *Service) enqueueScanWith(ctx context.Context, source domain.LibrarySource, rebuild, metadataOnly, incremental, folderCatalog bool, reusable ...task.Status) (domain.TaskInfo, error) {
	if err := s.tasks.Queue().Lock(ctx); err != nil {
		return domain.TaskInfo{}, err
	}
	defer s.tasks.Queue().Unlock()
	record, err := ensureScanTask(ctx, s.database.Task, source, rebuild, metadataOnly, incremental, folderCatalog, reusable...)
	if err != nil {
		return domain.TaskInfo{}, err
	}
	s.tasks.NotifyUI()
	if record.Status == task.StatusQueued {
		s.tasks.WakePool()
	}
	return scanTaskInfo(record)
}
