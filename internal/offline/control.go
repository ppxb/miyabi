package offline

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/domain/download"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/offlinedownload"
	"github.com/ppxb/miyabi/internal/pan"
)

func (s *Service) Cancel(ctx context.Context, id int) (domain.OfflineSubmission, error) {
	return s.advance(ctx, id, actionCancel, nil)
}

func (s *Service) TryNext(ctx context.Context, id int) (domain.OfflineSubmission, error) {
	return s.advance(ctx, id, "next", nil)
}

func (s *Service) advance(ctx context.Context, id int, requested string, cache *remoteTaskCache) (domain.OfflineSubmission, error) {
	cfg, prefs, err := s.config(ctx)
	if err != nil {
		return domain.OfflineSubmission{}, err
	}
	return s.advanceWithSettings(ctx, id, requested, cache, syncSettings{Config: cfg, prefs: prefs})
}

// Serialize controls and observations for one stable task ID. Remote calls run
// outside database transactions and retain a bounded shutdown lease.
func (s *Service) advanceWithSettings(ctx context.Context, id int, requested string, cache *remoteTaskCache, settings syncSettings) (domain.OfflineSubmission, error) {
	unlock, err := s.lockTask(ctx, id)
	if err != nil {
		return domain.OfflineSubmission{}, err
	}
	defer unlock()
	record, err := s.database.OfflineDownload.Get(ctx, id)
	if err != nil {
		return domain.OfflineSubmission{}, err
	}
	sourceValue, ok, err := s.drive.Mount(ctx, record.AccountID)
	if err != nil {
		return domain.OfflineSubmission{}, err
	}
	if !ok || sourceValue.Directory.ID != record.DirectoryID {
		return domain.OfflineSubmission{}, drive.ErrSourceChanged
	}
	source := &sourceValue
	if record.Status == offlinedownload.StatusDone || record.Status == offlinedownload.StatusCancelled {
		return s.submission(ctx, record, source)
	}
	prefs := settings.prefs
	state := recovery(record, prefs)
	if requested == "next" && (state.Action == actionSubmit || state.SubmissionRejected || state.SubmissionStarted) {
		return domain.OfflineSubmission{}, domain.E(domain.KindConflict, "提交未成功，请先确认下载任务后重新添加", nil)
	}
	if state.Action == actionCancel && state.CancellingAt.IsZero() {
		// Legacy checkpoints predate CancellingAt. Start the grace clock at the
		// first observation so an explicit cancel can eventually force it.
		state.CancellingAt = s.now()
	}
	if requested == actionSwitch && (!settings.AutoSwitch || state.Exhausted || record.Status == offlinedownload.StatusFailed && !state.SwitchPending) {
		return s.submission(ctx, record, source)
	}
	initiatedSwitch := false
	if requested == actionCancel {
		state.Action, state.NextHash = actionCancel, ""
	} else if (requested == actionSwitch || requested == "next") && state.Action == "" {
		next, err := s.nextCandidate(ctx, record, state)
		if err != nil {
			return domain.OfflineSubmission{}, s.deferAction(ctx, record, state, err)
		}
		if next == "" {
			state.SwitchPending = false
			state.Exhausted, state.Stalled = true, record.Status == offlinedownload.StatusRunning
			if err := s.database.OfflineDownload.UpdateOneID(id).SetRecovery(state).Exec(ctx); err != nil {
				return domain.OfflineSubmission{}, err
			}
			s.tasks.NotifyOfflineChanged()
			record.Recovery = state
			return s.submission(ctx, record, source)
		}
		initiatedSwitch = true
		state.Action, state.NextHash = actionSwitch, next
		state.Manual = requested == "next"
		state.Reason = "下载长时间无进展"
		if record.Status == offlinedownload.StatusFailed {
			state.Reason = "网盘离线任务失败"
		}
	}
	if state.Action == "" {
		return s.submission(ctx, record, source)
	}
	key := currentHash(record)
	if state.Action == actionSwitch {
		key = state.NextHash
	}
	unlockHash, err := s.operations.Lock(ctx, record.AccountID, key)
	if err != nil {
		return domain.OfflineSubmission{}, err
	}
	defer unlockHash()
	current, err := s.database.OfflineDownload.Get(ctx, id)
	if err != nil {
		return domain.OfflineSubmission{}, err
	}
	if current.Status == offlinedownload.StatusDone || current.Status == offlinedownload.StatusCancelled {
		return s.submission(ctx, current, source)
	}
	fresh := recovery(current, prefs)
	if requested == actionCancel {
		if fresh.SubmissionRejected || fresh.Action == actionSubmit && !fresh.SubmissionStarted {
			// A different workflow may own the same hash, even in another directory.
			fresh.Action, fresh.Reason = "", "已取消下载"
			fresh.RetryAt, fresh.Failures = time.Time{}, 0
			cancelled, err := s.database.OfflineDownload.UpdateOneID(id).
				SetStatus(offlinedownload.StatusCancelled).SetRecovery(fresh).ClearError().Save(ctx)
			if err != nil {
				return domain.OfflineSubmission{}, err
			}
			s.tasks.NotifyOfflineChanged()
			return s.submission(ctx, cancelled, source)
		}
		if fresh.Action != actionCancel || fresh.CancellingAt.IsZero() {
			fresh.CancellingAt = s.now()
			fresh.Failures, fresh.RetryAt = 0, time.Time{}
		}
		fresh.Action, fresh.NextHash = actionCancel, ""
		state = fresh
	} else if initiatedSwitch {
		if requested == actionSwitch && s.now().Before(fresh.RetryAt) {
			return s.submission(ctx, current, source)
		}
		if fresh.Action != "" {
			return s.submission(ctx, current, source)
		}
		fresh.Action, fresh.NextHash = actionSwitch, state.NextHash
		fresh.Manual = requested == "next"
		fresh.Reason = "下载长时间无进展"
		if current.Status == offlinedownload.StatusFailed {
			fresh.Reason = "网盘离线任务失败"
		}
		state = fresh
	} else {
		if fresh.Action == "" {
			return s.submission(ctx, current, source)
		}
		if requested != "next" && s.now().Before(fresh.RetryAt) {
			return s.submission(ctx, current, source)
		}
		expectedKey := currentHash(current)
		if fresh.Action == actionSwitch {
			expectedKey = fresh.NextHash
		}
		if expectedKey != key {
			return s.submission(ctx, current, source)
		}
		if fresh.Action == actionCancel && fresh.CancellingAt.IsZero() {
			fresh.CancellingAt = s.now()
		}
		state = fresh
	}
	record = current
	sess, err := s.drive.OpenSource(ctx, *source)
	if err != nil {
		return domain.OfflineSubmission{}, err
	}
	if err := ctx.Err(); err != nil {
		return domain.OfflineSubmission{}, err
	}
	done, ok := s.drive.StartWork()
	if !ok {
		return domain.OfflineSubmission{}, context.Canceled
	}
	defer done()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.submitTimeout)
	defer cancel()
	if err := sess.Commit(ctx, func(tx *ent.Tx) error {
		state.SwitchPending = false
		update := tx.OfflineDownload.UpdateOneID(id).SetRecovery(state)
		if state.Action != actionCancel {
			update.SetStatus(offlinedownload.StatusRunning)
		}
		return update.Exec(ctx)
	}); err != nil {
		return domain.OfflineSubmission{}, err
	}
	s.tasks.NotifyOfflineChanged()
	if state.Action == actionSubmit {
		err = s.resumeSubmission(ctx, sess, record, state, cache)
	} else {
		err = s.removeCurrent(ctx, sess, record, state, cache, requested == actionCancel)
		if err == nil && state.Action == actionSubmit {
			if updated, getErr := s.database.OfflineDownload.Get(ctx, id); getErr != nil {
				err = getErr
			} else {
				record = updated
				state = recovery(record, prefs)
				submitCtx, cancelSubmit := context.WithTimeout(context.WithoutCancel(ctx), s.submitTimeout)
				err = s.resumeSubmission(submitCtx, sess, record, state, cache)
				cancelSubmit()
			}
		}
	}
	if err != nil {
		return domain.OfflineSubmission{}, s.deferAction(ctx, record, state, err)
	}
	record, err = s.database.OfflineDownload.Get(ctx, id)
	if err != nil {
		return domain.OfflineSubmission{}, err
	}
	s.tasks.NotifyOfflineChanged()
	s.wakeSync()
	return s.submission(ctx, record, source)
}

func (s *Service) removeCurrent(ctx context.Context, sess drive.Session, record *ent.OfflineDownload, state *download.Recovery, cache *remoteTaskCache, userCancel bool) error {
	hash := record.InfoHash
	if hash == "" {
		hash = currentHash(record)
	}
	remote, found, err := s.lookupRemoteTask(ctx, sess, hash, cache)
	if err != nil {
		return err
	}
	wasFailed := remote.Status == pan.OfflineStatusFailed || state.RemoteStatus == pan.OfflineStatusFailed
	if state.Action == actionSwitch && found {
		remote, found, err = s.confirmFailedTask(ctx, sess, remote, cache)
		if err != nil {
			return err
		}
	}
	if found && state.SubmissionStarted && !directoryMatches(remote.DirectoryID, record.DirectoryID) {
		// A late listing of somebody else's task cannot confirm this submission.
		found = false
	}
	completeRemote := func() error {
		return sess.Commit(ctx, func(tx *ent.Tx) error {
			mount, err := s.currentMountForTx(ctx, tx, record)
			if err != nil {
				return err
			}
			return s.completeTask(ctx, tx, record, remote.FileID, mount)
		})
	}
	if found && remote.Status == pan.OfflineStatusDone {
		return completeRemote()
	}
	if found && remote.Status != pan.OfflineStatusWaiting && remote.Status != pan.OfflineStatusRunning && remote.Status != pan.OfflineStatusFailed {
		return fmt.Errorf("网盘返回了未知的离线任务状态 %d", remote.Status)
	}
	if state.Action == actionSwitch && found && !state.Manual && remote.Status != pan.OfflineStatusFailed {
		// A failed task that resumed at zero needs a new observation window.
		changed := remote.ProgressUnknown || rawProgress(remote) > state.Progress || remote.Status == pan.OfflineStatusWaiting
		if wasFailed || !state.RemovalStarted && changed {
			state.Action, state.NextHash, state.Reason = "", "", ""
			state.Stalled, state.RemovalStarted = false, false
			state.RemoteStatus = remote.Status
			state.ProgressAt, state.ObservedAt, state.Progress = s.now(), s.now(), rawProgress(remote)
			return sess.Commit(ctx, func(tx *ent.Tx) error {
				return tx.OfflineDownload.UpdateOneID(record.ID).SetRecovery(state).SetProgress(remote.Progress).ClearError().Exec(ctx)
			})
		}
	}
	if state.Action == actionSwitch && !state.RemovalStarted {
		if !found {
			return domain.E(domain.KindConflict, "网盘中未找到原任务，请确认下载结果后重试", nil)
		}
		present, err := s.database.Movie.Query().Where(movie.CodeEQ(codeid.Normalize(record.Code)), movie.HasFilesWith(
			file.AccountIDEQ(record.AccountID), file.RootIDEQ(record.DirectoryID))).Exist(ctx)
		if err != nil {
			return err
		}
		if present {
			state.Action, state.NextHash, state.Reason, state.Exhausted = "", "", "影片已入库，停止换源", true
			return sess.Commit(ctx, func(tx *ent.Tx) error { return tx.OfflineDownload.UpdateOneID(record.ID).SetRecovery(state).Exec(ctx) })
		}
		occupied, err := s.database.OfflineDownload.Query().Where(offlinedownload.AccountIDEQ(record.AccountID),
			candidateHash(state.NextHash), activeDownload(), offlinedownload.IDNEQ(record.ID)).Exist(ctx)
		if err != nil {
			return err
		}
		if occupied {
			return domain.E(domain.KindConflict, "候选磁力已有下载任务，稍后重试", nil)
		}
	}
	// A video can land even after a failed RemoveOffline. Check any reported
	// location on every attempt before removing the task.
	if state.Action == actionSwitch && found {
		if err := checkRemovalTarget(remote, record.DirectoryID); err != nil {
			return err
		}
		if remote.FileID != "" {
			videoPresent, err := s.remoteHasVideo(ctx, sess, remote.FileID)
			if err != nil {
				return err
			}
			if videoPresent {
				return completeRemote()
			}
		}
	}
	// A missing task list entry does not prove the submission never reached the
	// provider: lists can lag or truncate pages. Keep the cancellation pending
	// until removal succeeds, no submission was ever started, or the user
	// explicitly forces it after the grace period.
	if state.Action == actionCancel && !found && state.SubmissionStarted && !state.RemovalStarted {
		forced := userCancel && !state.CancellingAt.IsZero() && s.now().Sub(state.CancellingAt) >= cancelForceAfter
		if !forced {
			return domain.E(domain.KindConflict, "网盘中暂未找到该下载任务，取消操作将继续重试；如确认任务不存在，可稍后再次取消以强制结束", nil)
		}
	}
	if found {
		state.RemovalStarted = true
		if err := sess.Commit(ctx, func(tx *ent.Tx) error { return tx.OfflineDownload.UpdateOneID(record.ID).SetRecovery(state).Exec(ctx) }); err != nil {
			return err
		}
		if err := sess.RemoveOffline(ctx, hash); err != nil {
			return err
		}
		cache.delete(hash)
	}
	return sess.Commit(ctx, func(tx *ent.Tx) error {
		update := tx.OfflineDownload.UpdateOneID(record.ID).ClearError()
		if state.Action == actionCancel {
			state.Action, state.NextHash, state.Reason = "", "", "已取消下载"
			state.RetryAt, state.CancellingAt = time.Time{}, time.Time{}
			return update.SetStatus(offlinedownload.StatusCancelled).SetRecovery(state).Exec(ctx)
		}
		next := state.NextHash
		state.CurrentHash = next
		state.Attempts[len(state.Attempts)-1].Reason = state.Reason
		state.Attempts = append(state.Attempts, download.Attempt{Hash: next, StartedAt: s.now()})
		state.Action, state.NextHash = actionSubmit, ""
		state.RemovalStarted, state.SubmissionStarted, state.Stalled, state.Exhausted = false, false, false, false
		state.ObservedAt, state.ProgressAt, state.RetryAt = time.Time{}, time.Time{}, time.Time{}
		state.Progress, state.Failures = 0, 0
		return update.SetStatus(offlinedownload.StatusRunning).SetInfoHash(next).SetProgress(0).
			SetFileID("").SetFileIds(nil).SetAwaitingLocation(false).SetRecovery(state).Exec(ctx)
	})
}

func (s *Service) resumeSubmission(ctx context.Context, sess drive.Session, record *ent.OfflineDownload, state *download.Recovery, cache *remoteTaskCache) error {
	hash := currentHash(record)
	other, err := s.database.OfflineDownload.Query().Where(offlinedownload.AccountIDEQ(record.AccountID),
		candidateHash(hash), activeDownload(), offlinedownload.IDNEQ(record.ID)).Exist(ctx)
	if err != nil {
		return err
	}
	if other {
		return submissionRejection{domain.E(domain.KindConflict, "该磁力已有下载任务", nil)}
	}
	if state.SubmissionStarted {
		receipt := state.Attempts[len(state.Attempts)-1].InfoHash
		if receipt != "" {
			hash = receipt
		}
		remote, found, err := s.lookupRemoteTask(ctx, sess, hash, cache)
		if err != nil {
			return err
		}
		if found && (remote.Status == pan.OfflineStatusWaiting || remote.Status == pan.OfflineStatusRunning ||
			remote.Status == pan.OfflineStatusDone || receipt != "" && remote.Status == pan.OfflineStatusFailed) {
			if !directoryMatches(remote.DirectoryID, record.DirectoryID) {
				return submissionRejection{domain.E(domain.KindConflict, "网盘任务位于其他目录", nil)}
			}
			return s.recordSubmission(ctx, record, state, remote)
		}
		if receipt != "" {
			return domain.E(domain.KindBusy, "网盘已受理，暂未确认下载状态", nil)
		}
	}
	// Old checkpoints can already be over budget. They may resume a listed task
	// above, but must never issue one more AddOffline.
	if state.Failures > maxSubmissionRetries {
		return domain.E(domain.KindBusy, "已达到提交重试上限", nil)
	}
	previouslyStarted := state.SubmissionStarted
	state.SubmissionStarted = true
	if err := sess.Commit(ctx, func(tx *ent.Tx) error { return tx.OfflineDownload.UpdateOneID(record.ID).SetRecovery(state).Exec(ctx) }); err != nil {
		return err
	}
	remote, err := s.submit(ctx, sess, hash, cache)
	if err != nil {
		if isSubmissionRejection(err) {
			// A refusal cannot rule out an earlier request whose response was lost.
			state.SubmissionStarted = previouslyStarted
		}
		return err
	}
	return s.recordSubmission(ctx, record, state, remote)
}

// recordSubmission persists an already-submitted remote task unconditionally
// via drive.Commit so a disconnect or mount change during AddOffline never
// orphans a remote download; scan enqueueing still checks the live mount inside tx.
func (s *Service) recordSubmission(ctx context.Context, record *ent.OfflineDownload, state *download.Recovery, remote pan.OfflineTask) error {
	state.Action, state.NextHash = "", ""
	state.SubmissionStarted, state.RemovalStarted = false, false
	state.RetryAt, state.Failures = time.Time{}, 0
	state.Attempts[len(state.Attempts)-1].InfoHash = strings.ToLower(remote.Hash)
	state.ObservedAt, state.ProgressAt, state.Progress, state.RemoteStatus = s.now(), s.now(), rawProgress(remote), remote.Status
	err := s.drive.Commit(ctx, func(tx *ent.Tx) error {
		if err := tx.OfflineDownload.UpdateOneID(record.ID).SetInfoHash(remote.Hash).SetRecovery(state).SetProgress(remote.Progress).ClearError().Exec(ctx); err != nil {
			return err
		}
		if remote.Status == pan.OfflineStatusDone {
			mount, err := s.currentMountForTx(ctx, tx, record)
			if err != nil {
				return err
			}
			record.Recovery = state
			return s.completeTask(ctx, tx, record, remote.FileID, mount)
		}
		return nil
	})
	if err != nil {
		return err
	}
	// Prewarm only after a remote submission succeeded, so failures and
	// reconciliation checks do not trigger a wasted metadata scrape.
	s.warmMetadata(record.Code)
	return nil
}

func rawProgress(remote pan.OfflineTask) float64 {
	return max(remote.RawProgress, float64(remote.Progress))
}
