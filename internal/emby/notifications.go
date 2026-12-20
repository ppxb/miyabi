package emby

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/embynotification"
)

func (s *Service) NotifyUpdated(ctx context.Context, path string) error {
	queued, err := s.enqueueNotification(ctx, s.db, path)
	if err != nil || !queued {
		return err
	}
	s.wake()
	return nil
}

// NotifyUpdatedTx commits the notification with the caller's library changes.
func (s *Service) NotifyUpdatedTx(ctx context.Context, tx *ent.Tx, path string) error {
	queued, err := s.enqueueNotification(ctx, tx.Client(), path)
	if err != nil || !queued {
		return err
	}
	// Other connections cannot see the row before the caller commits.
	tx.OnCommit(func(next ent.Committer) ent.Committer {
		return ent.CommitFunc(func(ctx context.Context, tx *ent.Tx) error {
			if err := next.Commit(ctx, tx); err != nil {
				return err
			}
			s.wake()
			return nil
		})
	})
	return nil
}

func (s *Service) enqueueNotification(ctx context.Context, db *ent.Client, path string) (bool, error) {
	cfg := s.currentConfig()
	if !cfg.ready() || strings.TrimSpace(path) == "" {
		return false, nil
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return false, fmt.Errorf("resolve %s notification path: %w", s.serverLabel(), err)
	}
	if !inLocalDir(path, cfg.LocalDir) {
		return false, nil
	}
	now := time.Now()
	if err := db.EmbyNotification.Create().SetTarget(s.serverKind()).SetPath(path).SetNextAttemptAt(now).
		OnConflictColumns(embynotification.FieldTarget, embynotification.FieldPath).
		Update(func(update *ent.EmbyNotificationUpsert) {
			update.AddRevision(1).SetAttempts(0).SetLastError("").SetNextAttemptAt(now).SetUpdatedAt(now)
		}).Exec(ctx); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Service) wake() {
	select {
	case s.wakeNotifications <- struct{}{}:
	default:
	}
}

// RetryPending bypasses backoff once, including when a manual library scan
// starts. It must not change Revision: that token only guards rows updated
// while a request is in flight, and bumping it here lets a completed request
// miss its own row.
func (s *Service) RetryPending(ctx context.Context) error {
	if err := s.db.EmbyNotification.Update().Where(embynotification.TargetEQ(s.serverKind())).SetNextAttemptAt(time.Now()).Exec(ctx); err != nil {
		return err
	}
	s.wake()
	return nil
}

// inLocalDir reports whether path lies in the Emby local directory, the only
// tree Emby can see; path must be absolute.
func inLocalDir(path, localDir string) bool {
	if localDir == "" {
		return false
	}
	dir, err := filepath.Abs(localDir)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func notificationBackoff(attempts int) time.Duration {
	return min(15*time.Second*time.Duration(1<<min(attempts, 5)), 5*time.Minute)
}

// notificationFallbackInterval bounds how long scheduled retries and rows
// queued by another process wait; local enqueues wake the worker directly.
const notificationFallbackInterval = 30 * time.Second

// notificationBatchDelay coalesces a scan's burst of updated paths into one
// Emby request.
const notificationBatchDelay = 200 * time.Millisecond

// notificationPageSize bounds one Emby request; a full page wakes the worker
// again so a large backlog does not wait for the fallback ticker.
const notificationPageSize = 50

func (s *Service) worker(ctx context.Context) {
	defer s.wg.Done()
	ticker := time.NewTicker(notificationFallbackInterval)
	defer ticker.Stop()
	shutdown := func() {
		flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		s.flushNotifications(flushCtx)
		cancel()
	}
	for {
		select {
		case <-ctx.Done():
			shutdown()
			return
		case <-ticker.C:
			s.flushNotifications(ctx)
		case <-s.wakeNotifications:
			timer := time.NewTimer(notificationBatchDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				shutdown()
				return
			case <-timer.C:
			}
			s.flushNotifications(ctx)
		}
	}
}

func (s *Service) flushNotifications(ctx context.Context) {
	cfg := s.currentConfig()
	if !cfg.ready() {
		return
	}
	rows, err := s.db.EmbyNotification.Query().Where(
		embynotification.TargetEQ(s.serverKind()),
		embynotification.NextAttemptAtLTE(time.Now()),
	).
		Order(ent.Asc(embynotification.FieldNextAttemptAt), ent.Asc(embynotification.FieldID)).
		Limit(notificationPageSize).All(ctx)
	if err != nil {
		slog.ErrorContext(ctx, fmt.Sprintf("load %s notifications", s.serverLabel()), "error", err)
		return
	}
	if len(rows) == 0 {
		return
	}
	fullPage := len(rows) == notificationPageSize
	var valid, stale []*ent.EmbyNotification
	var paths []string
	for _, row := range rows {
		if !inLocalDir(row.Path, cfg.LocalDir) {
			stale = append(stale, row)
			continue
		}
		valid = append(valid, row)
		paths = append(paths, row.Path)
	}
	// Queued under an older Emby directory: no retry can ever deliver them.
	if len(stale) > 0 {
		if err := s.finishNotifications(ctx, stale, nil); err != nil {
			slog.ErrorContext(ctx, fmt.Sprintf("drop stale %s notifications", s.serverLabel()), "error", err)
			fullPage = false
		}
	}
	if len(valid) == 0 {
		if fullPage {
			s.wake()
		}
		return
	}
	err = s.sendBatch(ctx, cfg, paths)
	if saveErr := s.finishNotifications(ctx, valid, err); saveErr != nil {
		slog.ErrorContext(ctx, fmt.Sprintf("save %s notification result", s.serverLabel()), "error", saveErr)
		fullPage = false
	}
	if err != nil {
		slog.WarnContext(ctx, fmt.Sprintf("%s notification failed; retained for retry", s.serverLabel()), "count", len(valid), "error", err)
		return
	}
	s.actors.schedule(25 * time.Second)
	if cfg.WarmMedia {
		s.requestWarm()
	}
	// Only a successfully handled full page continues immediately; a failed
	// page waits for its backoff and the fallback ticker.
	if fullPage {
		s.wake()
	}
}

func (s *Service) finishNotifications(ctx context.Context, rows []*ent.EmbyNotification, result error) error {
	return ent.WithTx(ctx, s.db, func(tx *ent.Tx) error {
		for _, row := range rows {
			// An update arriving during the request owns a newer revision and must survive.
			match := embynotification.And(embynotification.IDEQ(row.ID), embynotification.RevisionEQ(row.Revision))
			if result == nil {
				if _, err := tx.EmbyNotification.Delete().Where(match).Exec(ctx); err != nil {
					return err
				}
			} else {
				if err := tx.EmbyNotification.Update().Where(match).AddAttempts(1).
					SetNextAttemptAt(time.Now().Add(notificationBackoff(row.Attempts))).SetLastError(domain.PublicMessage(result)).Exec(ctx); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
