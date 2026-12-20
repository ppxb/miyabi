package offline

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/domain/download"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/offlinedownload"
	"github.com/ppxb/miyabi/internal/ent/subscription"
	"github.com/ppxb/miyabi/internal/magnet"
	"github.com/ppxb/miyabi/internal/settings"
)

const (
	autoDownloadBatchSize         = 20
	autoDownloadSweepBatch        = 200
	autoDownloadMagnetRetry       = 6 * time.Hour
	autoDownloadNewMaxAttempts    = 28
	autoDownloadCatalogueAttempts = 3
	autoDownloadSubmitAttempts    = 5
	autoDownloadSubmitRetryBase   = 5 * time.Minute
	autoDownloadSubmitRetryMax    = 6 * time.Hour
)

// AutoDownload processes queued works of followed actors according to the
// shared settings. Pending items are cleared when automatic download is off,
// catalogue items are dropped in new-work mode, and full mode sweeps existing
// works of followed actors into the queue.
func (s *Service) AutoDownload(ctx context.Context) error {
	cfg, err := settings.LoadSubscription(ctx, s.database)
	if err != nil {
		return fmt.Errorf("load subscription settings: %w", err)
	}
	now := s.now()
	switch cfg.AutoDownload.Mode {
	case settings.AutoDownloadOff:
		_, err := s.resetAutoDownloadPending(ctx, nil)
		return err
	case settings.AutoDownloadNew:
		origin := subscription.AutoDownloadOriginCatalogue
		if _, err := s.resetAutoDownloadPending(ctx, &origin); err != nil {
			return err
		}
	case settings.AutoDownloadAll:
		if err := s.enqueueCatalogueAutoDownloads(ctx, now); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported auto download mode %q", cfg.AutoDownload.Mode)
	}
	return s.processAutoDownloads(ctx, now)
}

func autoDownloadModeAllows(mode settings.AutoDownloadMode, origin subscription.AutoDownloadOrigin) bool {
	switch mode {
	case settings.AutoDownloadOff:
		return false
	case settings.AutoDownloadNew:
		return origin == subscription.AutoDownloadOriginNew
	case settings.AutoDownloadAll:
		return true
	default:
		return false
	}
}

func (s *Service) autoDownloadAccountReady(ctx context.Context, accountID, directoryID string) (bool, error) {
	if directoryID != "" {
		_, ok, err := s.drive.MountFor(ctx, accountID, directoryID)
		return ok, err
	}
	_, ok, err := s.drive.Mount(ctx, accountID)
	return ok, err
}

func (s *Service) resetAutoDownloadPending(ctx context.Context, origin *subscription.AutoDownloadOrigin) (int, error) {
	update := s.database.Subscription.Update().
		Where(
			subscription.KindEQ(subscription.KindMovie),
			subscription.AutoDownloadStateEQ(subscription.AutoDownloadStatePending),
		)
	if origin != nil {
		update = update.Where(subscription.AutoDownloadOriginEQ(*origin))
	}
	updated, err := update.
		SetAutoDownloadState(subscription.AutoDownloadStateNone).
		SetAutoDownloadOrigin(subscription.AutoDownloadOriginNone).
		SetAutoDownloadAttempts(0).
		ClearAutoDownloadNextAt().
		ClearAutoDownloadError().
		Save(ctx)
	if err != nil {
		return 0, fmt.Errorf("reset pending auto downloads: %w", err)
	}
	return updated, nil
}

// enqueueCatalogueAutoDownloads queues existing works of followed actors that
// were imported before full-catalogue mode was selected.
func (s *Service) enqueueCatalogueAutoDownloads(ctx context.Context, now time.Time) error {
	rows, err := s.database.Subscription.Query().
		Where(
			subscription.KindEQ(subscription.KindMovie),
			subscription.AutoDownloadStateEQ(subscription.AutoDownloadStateNone),
			subscription.OriginIDNotNil(),
		).
		Order(ent.Asc(subscription.FieldID)).
		Limit(autoDownloadSweepBatch).
		All(ctx)
	if err != nil {
		return fmt.Errorf("list works for auto download: %w", err)
	}
	for _, record := range rows {
		_, err := s.database.Subscription.Update().
			Where(
				subscription.IDEQ(record.ID),
				subscription.AutoDownloadStateEQ(subscription.AutoDownloadStateNone),
			).
			SetAutoDownloadState(subscription.AutoDownloadStatePending).
			SetAutoDownloadOrigin(subscription.AutoDownloadOriginCatalogue).
			SetAutoDownloadNextAt(download.InitialAttempt(record.ReleaseDate, now)).
			SetAutoDownloadAttempts(0).
			ClearAutoDownloadError().
			Save(ctx)
		if err != nil {
			return fmt.Errorf("queue auto download %d: %w", record.ID, err)
		}
	}
	return nil
}

func (s *Service) dueAutoDownloads(ctx context.Context, now time.Time) ([]*ent.Subscription, error) {
	base := s.database.Subscription.Query().
		Where(
			subscription.KindEQ(subscription.KindMovie),
			subscription.AutoDownloadStateEQ(subscription.AutoDownloadStatePending),
			subscription.AutoDownloadNextAtLTE(now),
		)
	records, err := base.Clone().
		Where(subscription.AutoDownloadOriginEQ(subscription.AutoDownloadOriginNew)).
		Order(ent.Asc(subscription.FieldAutoDownloadNextAt), ent.Asc(subscription.FieldID)).
		Limit(autoDownloadBatchSize).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("load due auto downloads: %w", err)
	}
	remaining := autoDownloadBatchSize - len(records)
	if remaining == 0 {
		return records, nil
	}
	catalogue, err := base.Clone().
		Where(subscription.AutoDownloadOriginEQ(subscription.AutoDownloadOriginCatalogue)).
		Order(ent.Asc(subscription.FieldAutoDownloadNextAt), ent.Asc(subscription.FieldID)).
		Limit(remaining).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("load due auto downloads: %w", err)
	}
	return append(records, catalogue...), nil
}

func (s *Service) processAutoDownloads(ctx context.Context, now time.Time) error {
	records, err := s.dueAutoDownloads(ctx, now)
	if err != nil {
		return err
	}
	var errs []error
	for _, record := range records {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Reload settings for each item so turning auto download off or
		// switching modes stops the rest of this batch promptly.
		cfg, err := settings.LoadSubscription(ctx, s.database)
		if err != nil {
			return fmt.Errorf("load subscription settings: %w", err)
		}
		if !autoDownloadModeAllows(cfg.AutoDownload.Mode, record.AutoDownloadOrigin) {
			return nil
		}
		ready, err := s.autoDownloadAccountReady(ctx, cfg.AutoDownload.AccountID, cfg.AutoDownload.DirectoryID)
		if err != nil {
			return fmt.Errorf("check auto download account: %w", err)
		}
		if !ready {
			// Keep the work pending without consuming attempts; a missing or
			// disconnected account is a configuration condition, not a work failure.
			return nil
		}
		if err := s.processAutoDownload(ctx, cfg, record, now); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.WarnContext(ctx, "process automatic download failed", "subscription", record.ID, "code", record.Code, "error", err)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Service) processAutoDownload(ctx context.Context, cfg settings.Subscription, record *ent.Subscription, now time.Time) error {
	code := codeid.Normalize(record.Code)
	if code == "" {
		slog.WarnContext(ctx, "skip automatic download without catalogue code", "subscription", record.ID)
		return s.terminalAutoDownload(ctx, record.ID, subscription.AutoDownloadStateSkipped, record.AutoDownloadAttempts, "")
	}
	// Existing library rows and offline tasks win over an automatic retry, so
	// manual work and cancelled tasks are never duplicated or replayed.
	if exists, err := s.database.Movie.Query().Where(movie.CodeEQ(code)).Exist(ctx); err != nil {
		return fmt.Errorf("check library for auto download: %w", err)
	} else if exists {
		return s.terminalAutoDownload(ctx, record.ID, subscription.AutoDownloadStateSkipped, record.AutoDownloadAttempts, "")
	}
	if exists, err := s.database.OfflineDownload.Query().Where(offlinedownload.CodeEQ(code)).Exist(ctx); err != nil {
		return fmt.Errorf("check offline tasks for auto download: %w", err)
	} else if exists {
		return s.terminalAutoDownload(ctx, record.ID, subscription.AutoDownloadStateSkipped, record.AutoDownloadAttempts, "")
	}
	magnets, err := s.catalogue.CatalogueMagnetsByCode(ctx, code)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		slog.WarnContext(ctx, "auto download magnet lookup failed", "subscription", record.ID, "code", code, "error", err)
		return s.scheduleAutoDownloadAttempt(ctx, record, now, domain.PublicMessage(err), autoDownloadMaxAttempts(record), autoDownloadMagnetRetry)
	}
	best, found := magnet.NewPicker(cfg.Preferences).Pick(magnets)
	if !found {
		reason := "暂未找到可用磁力"
		if len(magnets) > 0 {
			reason = "暂未找到符合偏好的磁力"
		}
		return s.scheduleAutoDownloadAttempt(ctx, record, now, reason, autoDownloadMaxAttempts(record), autoDownloadMagnetRetry)
	}
	if _, err := s.addForAccount(ctx, cfg.AutoDownload.AccountID, cfg.AutoDownload.DirectoryID, code, best.Hash, false); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// A rejected attempt leaves a history row, but no recovery work.
		if permanentSubmissionRejection(err) {
			return s.terminalAutoDownload(ctx, record.ID, subscription.AutoDownloadStateFailed, record.AutoDownloadAttempts+1, domain.PublicMessage(err))
		}
		// A pending submission belongs to offline recovery, not the subscription queue.
		hasTask, checkErr := s.database.OfflineDownload.Query().Where(offlinedownload.CodeEQ(code)).Exist(ctx)
		if checkErr != nil {
			return fmt.Errorf("check offline task after auto download failure: %w", checkErr)
		}
		if hasTask {
			return s.terminalAutoDownload(ctx, record.ID, subscription.AutoDownloadStateSubmitted, record.AutoDownloadAttempts+1, "")
		}
		attempts := record.AutoDownloadAttempts + 1
		if isPermanentAutoDownloadError(err) {
			slog.WarnContext(ctx, "automatic download rejected", "subscription", record.ID, "code", code, "error", err)
			return s.terminalAutoDownload(ctx, record.ID, subscription.AutoDownloadStateFailed, attempts, domain.PublicMessage(err))
		}
		ready, mountErr := s.autoDownloadAccountReady(ctx, cfg.AutoDownload.AccountID, cfg.AutoDownload.DirectoryID)
		if mountErr != nil {
			return fmt.Errorf("check auto download account: %w", mountErr)
		}
		if !ready {
			return nil
		}
		slog.WarnContext(ctx, "automatic download failed; will retry", "subscription", record.ID, "code", code, "error", err)
		return s.scheduleAutoDownloadAttempt(ctx, record, now, domain.PublicMessage(err), autoDownloadSubmitAttempts,
			autoDownloadSubmitDelay(attempts))
	}
	return s.terminalAutoDownload(ctx, record.ID, subscription.AutoDownloadStateSubmitted, record.AutoDownloadAttempts+1, "")
}

func autoDownloadMaxAttempts(record *ent.Subscription) int {
	if record.AutoDownloadOrigin == subscription.AutoDownloadOriginCatalogue {
		return autoDownloadCatalogueAttempts
	}
	return autoDownloadNewMaxAttempts
}

func autoDownloadSubmitDelay(attempts int) time.Duration {
	delay := autoDownloadSubmitRetryBase * time.Duration(1<<min(attempts-1, 6))
	return min(delay, autoDownloadSubmitRetryMax)
}

func isPermanentAutoDownloadError(err error) bool {
	return errors.Is(err, ErrMagnetNotFound) || domain.IsKind(err, domain.KindConflict)
}

func (s *Service) scheduleAutoDownloadAttempt(ctx context.Context, record *ent.Subscription, now time.Time, message string, maxAttempts int, delay time.Duration) error {
	attempts := record.AutoDownloadAttempts + 1
	if attempts >= maxAttempts {
		return s.terminalAutoDownload(ctx, record.ID, subscription.AutoDownloadStateFailed, attempts, message)
	}
	_, err := s.database.Subscription.Update().
		Where(
			subscription.IDEQ(record.ID),
			subscription.AutoDownloadStateEQ(subscription.AutoDownloadStatePending),
		).
		SetAutoDownloadAttempts(attempts).
		SetAutoDownloadNextAt(now.Add(delay)).
		SetAutoDownloadError(message).
		Save(ctx)
	if err != nil {
		return fmt.Errorf("reschedule auto download %d: %w", record.ID, err)
	}
	return nil
}

func (s *Service) terminalAutoDownload(ctx context.Context, id int, state subscription.AutoDownloadState, attempts int, message string) error {
	update := s.database.Subscription.Update().
		Where(
			subscription.IDEQ(id),
			subscription.AutoDownloadStateEQ(subscription.AutoDownloadStatePending),
		).
		SetAutoDownloadState(state).
		SetAutoDownloadAttempts(attempts).
		ClearAutoDownloadNextAt()
	if message != "" {
		update = update.SetAutoDownloadError(message)
	} else {
		update = update.ClearAutoDownloadError()
	}
	if _, err := update.Save(ctx); err != nil {
		return fmt.Errorf("update auto download %d: %w", id, err)
	}
	return nil
}
