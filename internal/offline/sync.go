package offline

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/domain/download"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/offlinedownload"
	"github.com/ppxb/miyabi/internal/magnet"
	"github.com/ppxb/miyabi/internal/pan"
)

type syncSettings struct {
	download.Config
	prefs magnet.Preferences
}

// Sync polls active and pending offline tasks for every mounted account and
// updates their state in the database. The scheduler runs syncs serially;
// per-magnet locks coordinate with submissions.
func (service *Service) Sync(ctx context.Context) error {
	sources, err := service.drive.Mounts(ctx)
	if err != nil || len(sources) == 0 {
		return err
	}
	cfg, prefs, err := service.config(ctx)
	if err != nil {
		return err
	}
	settings := syncSettings{Config: cfg, prefs: prefs}
	var errs []error
	for _, source := range sources {
		if err := service.syncSource(ctx, source, settings); err != nil {
			// An account that is logged out or remounted is skipped until its
			// next poll instead of failing the whole cycle.
			if errors.Is(err, drive.ErrMediaDirectoryRequired) || errors.Is(err, drive.ErrSourceChanged) || errors.Is(err, pan.ErrUnauthorized) {
				continue
			}
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (service *Service) syncSource(ctx context.Context, source domain.LibrarySource, settings syncSettings) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	sess, err := service.drive.OpenSource(ctx, source)
	if err != nil {
		if errors.Is(err, drive.ErrMediaDirectoryRequired) {
			return nil
		}
		return err
	}

	records, err := service.database.OfflineDownload.Query().Where(
		offlinedownload.AccountIDEQ(source.AccountID),
		offlinedownload.Or(offlinedownload.StatusEQ(offlinedownload.StatusRunning),
			offlinedownload.And(offlinedownload.StatusEQ(offlinedownload.StatusDone),
				offlinedownload.DirectoryIDEQ(source.Directory.ID), offlinedownload.ScanTaskIDEQ(0),
				offlinedownload.Or(offlinedownload.FileIDNEQ(""), offlinedownload.AwaitingLocationEQ(true))))).
		Order(ent.Desc(offlinedownload.FieldID)).All(ctx)
	if err != nil {
		return fmt.Errorf("load offline tasks: %w", err)
	}
	wanted := make(map[string][]*ent.OfflineDownload)
	seen := make(map[string]bool)
	var syncErrors []error
	for _, record := range records {
		if record.Recovery != nil && record.Recovery.Action != "" {
			continue
		}
		hash := strings.ToLower(record.Hash)
		if seen[hash] {
			continue
		}
		seen[hash] = true
		if record.Status == offlinedownload.StatusDone && record.FileID != "" {
			if err := service.updateTask(ctx, sess, record, pan.OfflineTask{Status: pan.OfflineStatusDone, FileID: record.FileID, Hash: record.InfoHash}, settings); err != nil {
				syncErrors = append(syncErrors, err)
			}
			continue
		}
		key := strings.ToLower(record.InfoHash)
		wanted[key] = append(wanted[key], record)
	}

	cache := &remoteTaskCache{}
	if len(wanted) > 0 {
		page := 0
		if err := drive.WalkOfflinePages(ctx, func(page int) (pan.OfflinePage, error) {
			return sess.OfflineTasks(ctx, page)
		}, func(remote pan.OfflinePage) (bool, error) {
			page++
			for _, download := range remote.Tasks {
				cache.record(download)
			}
			if page >= remote.PageCount {
				cache.markComplete()
			}
			for _, download := range remote.Tasks {
				if err := ctx.Err(); err != nil {
					return false, err
				}
				key := strings.ToLower(download.Hash)
				matches, ok := wanted[key]
				if !ok {
					continue
				}
				// A task we found is never missing, even if its update fails.
				// Keep syncing other tasks and retry this one on the next poll.
				delete(wanted, key)
				for _, record := range matches {
					if err := service.updateTask(ctx, sess, record, download, settings); err != nil {
						if errors.Is(err, drive.ErrSourceChanged) || errors.Is(err, pan.ErrUnauthorized) {
							return false, err
						}
						syncErrors = append(syncErrors, err)
					}
				}
			}
			return len(wanted) > 0, nil
		}); err != nil {
			// Do not mark unseen tasks missing after an incomplete listing.
			return errors.Join(append(syncErrors, fmt.Errorf("sync offline tasks: %w", err))...)
		}
	}

	for _, matches := range wanted {
		for _, record := range matches {
			if err := service.markMissing(ctx, sess, record); err != nil {
				syncErrors = append(syncErrors, err)
			}
		}
	}
	// A single record's sync error must not freeze the account's recovery
	// decisions: recoverSource works from persisted observations, so evaluate
	// every task as last observed and report the sync errors alongside.
	syncErr := errors.Join(syncErrors...)
	if err := service.recoverSource(ctx, source, settings, cache); err != nil {
		syncErr = errors.Join(syncErr, err)
	}
	return syncErr
}

// currentMountForTx returns the account's currently stored mount within tx
// when it still matches the download's directory, so a targeted scan is only
// queued while the task's own source is mounted.
func (service *Service) currentMountForTx(ctx context.Context, tx *ent.Tx, record *ent.OfflineDownload) (*domain.LibrarySource, error) {
	source, ok, err := service.drive.MountTx(ctx, tx, record.AccountID)
	if err != nil {
		return nil, err
	}
	if !ok || source.Directory.ID != record.DirectoryID {
		return nil, nil
	}
	return &source, nil
}

// updateTask applies a remote offline task state to a local offline task.
// The caller has already matched the remote task to the record by info hash.
func (service *Service) updateTask(ctx context.Context, sess drive.Session, record *ent.OfflineDownload, remote pan.OfflineTask, settings syncSettings) error {
	unlock, err := service.lockTask(ctx, record.ID)
	if err != nil {
		return err
	}
	defer unlock()

	notify := false
	err = sess.CommitAccount(ctx, func(tx *ent.Tx) error {
		current, err := tx.OfflineDownload.Get(ctx, record.ID)
		if err != nil {
			return err
		}
		// A remote page may have started loading before another completion
		// committed. Never regress terminal state or overwrite indexed files.
		if current.Hash != record.Hash || current.InfoHash != record.InfoHash ||
			current.Status == offlinedownload.StatusCancelled || current.Status == offlinedownload.StatusFailed || current.Status == offlinedownload.StatusDone && remote.Status != pan.OfflineStatusDone {
			return nil
		}
		if current.Recovery != nil && current.Recovery.Action != "" {
			return nil
		}
		status := offlinedownload.StatusRunning
		switch remote.Status {
		case pan.OfflineStatusWaiting, pan.OfflineStatusRunning:
		case pan.OfflineStatusDone:
			if current.Status == offlinedownload.StatusDone && (current.ScanTaskID != 0 ||
				current.FileID == "" && remote.FileID == "") {
				return nil
			}
			notify = true
			// Resolved inside tx for completions instead of once per synced
			// record: the directory may have been replaced since the poll
			// began, so the current mount must be confirmed atomically.
			scanSource, err := service.currentMountForTx(ctx, tx, current)
			if err != nil {
				return err
			}
			return service.completeTask(ctx, tx, current, remote.FileID, scanSource)
		case pan.OfflineStatusFailed:
			status = offlinedownload.StatusFailed
		default:
			return fmt.Errorf("provider returned unknown offline status %d", remote.Status)
		}
		state := recovery(current, settings.prefs)
		state.SwitchPending = status == offlinedownload.StatusFailed && settings.AutoSwitch && !state.Exhausted
		now, progress := service.now(), rawProgress(remote)
		if remote.ProgressUnknown {
			progress, remote.Progress = state.Progress, current.Progress
		}
		reset := remote.ProgressUnknown || state.ObservedAt.IsZero() || now.Sub(state.ObservedAt) > observationGap ||
			progress != state.Progress || remote.Status != state.RemoteStatus
		if reset {
			state.ProgressAt, state.Stalled = now, false
		}
		state.ObservedAt, state.Progress, state.RemoteStatus = now, progress, remote.Status
		update := tx.OfflineDownload.UpdateOneID(current.ID).SetStatus(status).SetProgress(remote.Progress).SetRecovery(state)
		if current.Recovery != nil && progress > current.Recovery.Progress && status == offlinedownload.StatusRunning {
			state.RetryAt, state.Failures = time.Time{}, 0
			update.ClearError()
		}
		if status == offlinedownload.StatusFailed {
			update.SetError("网盘离线下载失败，请在网盘客户端查看原因")
		}
		notify = current.Status != status || current.Progress != remote.Progress || current.Recovery != nil &&
			(current.Recovery.Stalled != state.Stalled || current.Recovery.RemoteStatus != state.RemoteStatus ||
				current.Error != nil && progress > current.Recovery.Progress)
		// Nothing but the observation time changed and the persisted one is
		// still fresh: skip the write instead of rewriting every running task
		// on each sync tick. Observation is refreshed at observationRefresh so
		// recoverSource keeps trusting ProgressAt.
		if !reset && status == current.Status && remote.Progress == current.Progress &&
			current.Recovery != nil && now.Sub(current.Recovery.ObservedAt) < observationRefresh {
			return nil
		}
		return update.Exec(ctx)
	})
	if err != nil {
		return fmt.Errorf("update offline task %d: %w", record.ID, err)
	}
	if notify {
		service.tasks.NotifyOfflineChanged()
	}
	return nil
}

func (service *Service) markMissing(ctx context.Context, sess drive.Session, record *ent.OfflineDownload) error {
	unlock, err := service.lockTask(ctx, record.ID)
	if err != nil {
		return err
	}
	defer unlock()

	changed := false
	err = sess.CommitAccount(ctx, func(tx *ent.Tx) error {
		current, err := tx.OfflineDownload.Get(ctx, record.ID)
		if err != nil {
			return err
		}
		if current.Hash != record.Hash || current.InfoHash != record.InfoHash || current.Recovery != nil && current.Recovery.Action != "" {
			return nil
		}
		update := tx.OfflineDownload.UpdateOneID(current.ID)
		switch current.Status {
		case offlinedownload.StatusRunning:
			update.SetStatus(offlinedownload.StatusFailed).SetError("网盘中未找到该任务，请在网盘客户端确认下载结果")
		case offlinedownload.StatusDone:
			if !current.AwaitingLocation || current.FileID != "" || current.ScanTaskID != 0 {
				return nil
			}
			update.SetAwaitingLocation(false).SetError("网盘已完成下载，但任务记录已移除，无法获取文件位置，请扫描媒体目录确认下载结果")
		default:
			return nil
		}
		changed = true
		return update.Exec(ctx)
	})
	if err == nil && changed {
		service.tasks.NotifyOfflineChanged()
	}
	return err
}

// Completion and targeted scan creation are one transaction. Never merge into
// a running scan: it might already have passed the newly downloaded directory.
func (service *Service) completeTask(ctx context.Context, tx *ent.Tx, record *ent.OfflineDownload, fileID string, scanSource *domain.LibrarySource) error {
	if record.Status == offlinedownload.StatusDone && record.FileID != "" {
		fileID = record.FileID
	}
	scanID := record.ScanTaskID
	if fileID != "" && scanID == 0 && scanSource != nil &&
		scanSource.Directory.ID == record.DirectoryID && scanSource.AccountID == record.AccountID {
		var err error
		scanID, err = service.library.EnqueueTargetedScan(ctx, tx, *scanSource, fileID, record.ID, record.Code)
		if err != nil {
			return err
		}
	}
	update := tx.OfflineDownload.UpdateOneID(record.ID).SetStatus(offlinedownload.StatusDone).
		SetProgress(100).ClearError().SetFileID(fileID).SetAwaitingLocation(fileID == "").SetScanTaskID(scanID)
	if record.Recovery != nil {
		state := recovery(record, record.Recovery.Preferences)
		state.Action, state.NextHash, state.Reason = "", "", ""
		state.Stalled, state.Exhausted = false, false
		state.RemoteStatus, state.Progress = pan.OfflineStatusDone, 100
		update.SetRecovery(state)
	}
	return update.Exec(ctx)
}
