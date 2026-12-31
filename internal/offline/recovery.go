package offline

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/sqljson"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/domain/download"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/offlinedownload"
	"github.com/ppxb/miyabi/internal/ent/predicate"
	"github.com/ppxb/miyabi/internal/magnet"
	"github.com/ppxb/miyabi/internal/pan"
)

const (
	actionCancel   = "cancel"
	actionSwitch   = "switch"
	actionSubmit   = "submit"
	observationGap = 90 * time.Second
	// Per candidate, in addition to the initial submission.
	maxSubmissionRetries = 5
	// observationRefresh bounds how stale a persisted observation may be for
	// recoverSource. It stays below observationGap so unchanged syncs can skip
	// their writes without hiding a stalled task.
	observationRefresh = observationGap / 2
	// cancelForceAfter bounds how long an unconfirmed cancellation keeps
	// retrying before an explicit user request may force it through. Automatic
	// recovery never forces, so a late-listed remote task is never abandoned
	// without a user decision.
	cancelForceAfter = 10 * time.Minute
)

// Recovery thresholds are internal policy, independent of user preferences.
type recoveryPolicy struct {
	zeroProgressTimeout time.Duration
	stalledTimeout      time.Duration
	completionGrace     time.Duration
	maxAttempts         int
}

func (p recoveryPolicy) timeout(progress float64) time.Duration {
	if progress == 0 {
		return p.zeroProgressTimeout
	}
	if progress >= 95 {
		return max(p.stalledTimeout, p.completionGrace)
	}
	return p.stalledTimeout
}

func recovery(record *ent.OfflineDownload, prefs magnet.Preferences) *download.Recovery {
	if record.Recovery != nil {
		state := *record.Recovery
		state.Attempts = slices.Clone(state.Attempts)
		return &state
	}
	return &download.Recovery{
		Preferences: prefs,
		CurrentHash: record.Hash,
		Attempts:    []download.Attempt{{Hash: record.Hash, InfoHash: record.InfoHash, StartedAt: record.CreatedAt}},
	}
}

// Hash remains the immutable history key; CurrentHash identifies the active
// candidate. Switching to a previously used hash must not hide this task.
func currentHash(record *ent.OfflineDownload) string {
	if record.Recovery != nil && record.Recovery.CurrentHash != "" {
		return record.Recovery.CurrentHash
	}
	return record.Hash
}

func candidateHash(hash string) predicate.OfflineDownload {
	return offlinedownload.Or(offlinedownload.HashEQ(hash), offlinedownload.InfoHashEQ(hash), func(s *sql.Selector) {
		s.Where(sqljson.ValueEQ(offlinedownload.FieldRecovery, hash, sqljson.Path("current_hash")))
	})
}

// A timed-out submission still owns its hashes until the user resolves it.
func activeDownload() predicate.OfflineDownload {
	return offlinedownload.Or(offlinedownload.StatusEQ(offlinedownload.StatusRunning),
		offlinedownload.And(offlinedownload.StatusEQ(offlinedownload.StatusFailed), func(s *sql.Selector) {
			s.Where(sqljson.ValueEQ(offlinedownload.FieldRecovery, true, sqljson.Path("submission_started")))
		}))
}

func (s *Service) lockTask(ctx context.Context, id int) (func(), error) {
	return s.operations.Lock(ctx, "task", fmt.Sprint(id))
}

func (s *Service) recoverSource(ctx context.Context, source domain.LibrarySource, settings syncSettings, cache *remoteTaskCache) error {
	records, err := s.database.OfflineDownload.Query().Where(
		offlinedownload.AccountIDEQ(source.AccountID), offlinedownload.DirectoryIDEQ(source.Directory.ID),
		func(q *sql.Selector) { q.Where(sql.ExprP("(" + database.OfflineRecoveryFilter + ")")) }).
		Order(ent.Asc(offlinedownload.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	var errs []error
	var submissions []*ent.OfflineDownload
	for _, record := range records {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(errs, err)...)
		}
		state := recovery(record, settings.prefs)
		if s.now().Before(state.RetryAt) {
			continue
		}
		if state.Action != "" {
			// Submissions are independent per magnet: run them together so one
			// slow pan request cannot hold up other accepted downloads.
			if state.Action == actionSubmit {
				submissions = append(submissions, record)
				continue
			}
			// Turning automation off never abandons a submission whose outcome
			// is unknown, or a cancellation explicitly requested by the user.
			if state.Action == actionSwitch && !settings.AutoSwitch && !state.Manual {
				continue
			}
			if _, err := s.advanceWithSettings(ctx, record.ID, "", cache, settings); err != nil {
				if errors.Is(err, drive.ErrSourceChanged) || errors.Is(err, pan.ErrUnauthorized) {
					return err
				}
				errs = append(errs, err)
			}
			continue
		}
		if state.Exhausted {
			continue
		}
		failed := record.Status == offlinedownload.StatusFailed && state.SwitchPending && state.RemoteStatus == pan.OfflineStatusFailed
		stalled := record.Status == offlinedownload.StatusRunning && state.RemoteStatus == pan.OfflineStatusRunning &&
			!state.ProgressAt.IsZero() && s.now().Sub(state.ObservedAt) <= observationGap &&
			s.now().Sub(state.ProgressAt) >= s.policy.timeout(state.Progress)
		if !failed && !stalled {
			continue
		}
		if !settings.AutoSwitch {
			if stalled && !state.Stalled {
				if err := s.markStalled(ctx, record.ID); err != nil {
					errs = append(errs, err)
				}
			}
			continue
		}
		if _, err := s.advanceWithSettings(ctx, record.ID, actionSwitch, cache, settings); err != nil {
			if errors.Is(err, drive.ErrSourceChanged) || errors.Is(err, pan.ErrUnauthorized) {
				return err
			}
			errs = append(errs, err)
		}
	}
	errs = append(errs, s.recoverSubmissions(ctx, submissions, settings)...)
	return errors.Join(errs...)
}

// recoverSubmissions finishes accepted submissions concurrently. Each worker
// owns its listing cache because ErrOfflineExists reconciliation may page the
// remote task list while other submissions are in flight.
func (s *Service) recoverSubmissions(ctx context.Context, records []*ent.OfflineDownload, settings syncSettings) []error {
	if len(records) == 0 {
		return nil
	}
	errs := make([]error, len(records))
	var workers sync.WaitGroup
	for index, record := range records {
		workers.Add(1)
		go func(index int, record *ent.OfflineDownload) {
			defer workers.Done()
			_, errs[index] = s.advanceWithSettings(ctx, record.ID, "", &remoteTaskCache{}, settings)
		}(index, record)
	}
	workers.Wait()
	return errs
}

func (s *Service) markStalled(ctx context.Context, id int) error {
	unlock, err := s.lockTask(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	record, err := s.database.OfflineDownload.Get(ctx, id)
	if err != nil {
		return err
	}
	if record.Status != offlinedownload.StatusRunning || record.Recovery == nil {
		return nil
	}
	state := recovery(record, record.Recovery.Preferences)
	if state.Action != "" || state.Stalled || state.RemoteStatus != pan.OfflineStatusRunning || s.now().Sub(state.ObservedAt) > observationGap || s.now().Sub(state.ProgressAt) < s.policy.timeout(state.Progress) {
		return nil
	}
	state.Stalled = true
	if err := s.database.OfflineDownload.UpdateOneID(id).SetRecovery(state).Exec(ctx); err != nil {
		return err
	}
	s.tasks.NotifyOfflineChanged()
	return nil
}

func (s *Service) nextCandidate(ctx context.Context, record *ent.OfflineDownload, state *download.Recovery) (string, error) {
	if record.Code == "" {
		state.Reason = "手动添加的链接不支持切换磁力"
		return "", nil
	}
	if len(state.Attempts) >= s.policy.maxAttempts {
		state.Reason = "已达磁力尝试上限"
		return "", nil
	}
	magnets, err := s.catalogue.CatalogueMagnetsByCode(ctx, record.Code)
	if err != nil {
		return "", err
	}
	tried := make(map[string]bool, len(state.Attempts)*2)
	for _, attempt := range state.Attempts {
		tried[strings.ToLower(attempt.Hash)] = true
		tried[strings.ToLower(attempt.InfoHash)] = true
	}
	// Do not attach a replacement to another user-initiated download.
	active, err := s.database.OfflineDownload.Query().Where(offlinedownload.AccountIDEQ(record.AccountID),
		activeDownload(), offlinedownload.IDNEQ(record.ID)).All(ctx)
	if err != nil {
		return "", err
	}
	for _, other := range active {
		tried[strings.ToLower(other.Hash)] = true
		tried[strings.ToLower(currentHash(other))] = true
		tried[strings.ToLower(other.InfoHash)] = true
	}
	candidates := make([]domain.Magnet, 0, len(magnets))
	for _, candidate := range magnets {
		if !tried[strings.ToLower(candidate.Hash)] {
			candidates = append(candidates, candidate)
		}
	}
	best, found := magnet.NewPicker(state.Preferences).Pick(candidates)
	if !found {
		state.Reason = "暂无其他符合偏好的磁力"
		return "", nil
	}
	return strings.ToLower(best.Hash), nil
}

func (s *Service) deferAction(ctx context.Context, record *ent.OfflineDownload, state *download.Recovery, cause error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	current, err := s.database.OfflineDownload.Get(ctx, record.ID)
	if err != nil {
		return errors.Join(cause, err)
	}
	attempt := state
	if current.Recovery != nil {
		state = recovery(current, state.Preferences)
	}
	update := s.database.OfflineDownload.UpdateOneID(record.ID)
	message := domain.PublicMessage(cause)
	state.Failures++
	if state.Action == actionSubmit {
		// Preserve an acknowledgement if the recordSubmission transaction failed.
		if len(attempt.Attempts) > 0 {
			last := attempt.Attempts[len(attempt.Attempts)-1]
			if last.InfoHash != "" && last.Hash == state.CurrentHash {
				state.Attempts[len(state.Attempts)-1].InfoHash = last.InfoHash
				update.SetInfoHash(last.InfoHash)
			}
		}
		if isSubmissionRejection(cause) {
			state.SubmissionStarted = attempt.SubmissionStarted
		}
		if permanentSubmissionRejection(cause) || state.Failures > maxSubmissionRetries {
			state.Action, state.SwitchPending = "", false
			state.RetryAt, state.Failures = time.Time{}, 0
			state.SubmissionRejected = !state.SubmissionStarted
			if state.SubmissionStarted {
				message = "自动重试已停止，请在网盘客户端确认提交结果：" + message
			}
			update.SetStatus(offlinedownload.StatusFailed)
		}
	}
	if state.Failures > 0 {
		state.RetryAt = s.now().Add(retryDelay(state.Failures, cause))
	}
	if err := update.SetRecovery(state).SetError(message).Exec(ctx); err != nil {
		return errors.Join(cause, err)
	}
	s.tasks.NotifyOfflineChanged()
	return cause
}

func retryDelay(failures int, cause error) time.Duration {
	// Recovery retries are scheduled, not waited: the next poll observes
	// RetryAt, so a long upstream cooldown never occupies a worker.
	wait := time.Minute * time.Duration(1<<min(failures-1, 6))
	if delay, ok := domain.RetryDelay(cause); ok {
		wait = max(wait, delay)
	}
	return wait
}
