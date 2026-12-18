package library

import (
	"context"
	"encoding/json"

	"entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/sqljson"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/task"
	"github.com/ppxb/miyabi/internal/tasks"
)

// retryUpdateBatch bounds IN (...) lists to stay below SQLite's bind limit.
const retryUpdateBatch = 500

// RetryTask resumes a failed scan or retries only its failed metadata children.
// Keep IDs and payloads so checkpoints, cached artwork and offline links survive.
func (s *Service) RetryTask(ctx context.Context, id int) (domain.TaskInfo, error) {
	parent, err := s.database.Task.Get(ctx, id)
	if err != nil {
		return domain.TaskInfo{}, err
	}
	if parent.Type != string(tasks.KindScan) {
		return domain.TaskInfo{}, domain.E(domain.KindInvalid, "该任务不是扫描任务", nil)
	}
	input, err := tasks.DecodePayload[domain.ScanPayload](parent.Payload)
	if err != nil {
		return domain.TaskInfo{}, err
	}
	commit := func(fn func(*ent.Tx) error) error { return ent.WithTx(ctx, s.database, fn) }
	if input.Source.AccountID == domain.LocalAccountID {
		if input.Source.Directory.Name == embyLocalDirectoryName {
			root, err := s.localScanRoot()
			if err != nil {
				return domain.TaskInfo{}, err
			}
			if root != input.Source.Directory.ID {
				return domain.TaskInfo{}, domain.E(domain.KindConflict, "Emby 本地目录已变更，请扫描当前目录", nil)
			}
		}
	} else {
		sess, err := s.drive.OpenSource(ctx, input.Source)
		if err != nil {
			return domain.TaskInfo{}, err
		}
		commit = func(fn func(*ent.Tx) error) error { return sess.Commit(ctx, fn) }
	}
	var queued []tasks.Kind
	err = commit(func(tx *ent.Tx) error {
		current, err := tx.Task.Get(ctx, id)
		if err != nil {
			return err
		}
		if current.Status == task.StatusQueued || current.Status == task.StatusRunning {
			return domain.E(domain.KindConflict, "任务正在处理中，无需重复重试", nil)
		}
		failed, err := tx.Task.Query().Where(task.TypeEQ(string(tasks.KindScrape)),
			task.StatusEQ(task.StatusFailed), func(selector *sql.Selector) {
				selector.Where(sql.Or(sqljson.ValueEQ(task.FieldPayload, id, sqljson.Path("scan_task_id")),
					sql.ExprP(selector.C(task.FieldID)+" IN (SELECT value FROM json_each(?, '$.reused_tasks'))", string(current.Payload))))
			}).Select(task.FieldID, task.FieldPayload).All(ctx)
		if err != nil {
			return err
		}
		if len(failed) > 0 {
			ids := make([]int, 0, len(failed))
			movieIDs := make([]int, 0, len(failed))
			seenMovies := make(map[int]struct{}, len(failed))
			for _, child := range failed {
				ids = append(ids, child.ID)
				var payload struct {
					MovieID int `json:"movie_id"`
				}
				if err := json.Unmarshal(child.Payload, &payload); err == nil && payload.MovieID > 0 {
					if _, ok := seenMovies[payload.MovieID]; !ok {
						seenMovies[payload.MovieID] = struct{}{}
						movieIDs = append(movieIDs, payload.MovieID)
					}
				}
			}
			for start := 0; start < len(ids); start += retryUpdateBatch {
				batch := ids[start:min(start+retryUpdateBatch, len(ids))]
				if _, err := tx.Task.Update().Where(task.IDIn(batch...)).
					SetStatus(task.StatusQueued).SetProgress(0).SetRetryCount(0).ClearRetryAt().ClearError().Save(ctx); err != nil {
					return err
				}
			}
			for start := 0; start < len(movieIDs); start += retryUpdateBatch {
				batch := movieIDs[start:min(start+retryUpdateBatch, len(movieIDs))]
				if _, err := tx.Movie.Update().
					Where(movie.IDIn(batch...), movie.ScrapeStatusEQ(movie.ScrapeStatusFailed)).
					SetScrapeStatus(movie.ScrapeStatusPending).Save(ctx); err != nil {
					return err
				}
			}
			queued = append(queued, tasks.KindScrape)
		}
		if current.Status == task.StatusFailed {
			queued = append(queued, tasks.KindScan)
			return tx.Task.UpdateOneID(id).SetStatus(task.StatusQueued).SetProgress(0).SetRetryCount(0).ClearRetryAt().ClearError().Exec(ctx)
		}
		if len(failed) == 0 {
			return domain.E(domain.KindConflict, "没有可重试的失败项", nil)
		}
		return nil
	})
	if err != nil {
		return domain.TaskInfo{}, err
	}
	s.tasks.NotifyLibraryChanged()
	s.tasks.NotifyOfflineChanged()
	s.tasks.WakePool(queued...)
	parent, err = s.database.Task.Get(ctx, id)
	if err != nil {
		return domain.TaskInfo{}, err
	}
	infos, err := s.Workflows(ctx, []*ent.Task{parent})
	if err != nil {
		return domain.TaskInfo{}, err
	}
	return infos[0], nil
}
