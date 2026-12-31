package offline

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/domain/download"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/offlinedownload"
	"github.com/ppxb/miyabi/internal/pan"
)

// AddForAccount validates and records a new offline download for the given
// account directory, waiting for the remote submission to finish. Background
// automation uses this when it needs the remote result immediately. An empty
// directoryID targets the account's first mounted directory.
func (service *Service) AddForAccount(ctx context.Context, accountID, directoryID, movieID, hash string) (domain.OfflineSubmission, error) {
	return service.addForAccount(ctx, accountID, directoryID, movieID, hash, false)
}

// AcceptForAccount validates and records a new offline download in submitting
// state, then wakes the sync worker to perform the remote submission in the
// background. The returned task is immediately visible and cancellable.
func (service *Service) AcceptForAccount(ctx context.Context, accountID, directoryID, movieID, hash string) (domain.OfflineSubmission, error) {
	return service.addForAccount(ctx, accountID, directoryID, movieID, hash, true)
}

// AcceptLink validates and records an offline download for a user-pasted
// magnet link that is not tied to a catalogue movie. The completion scan
// identifies the movie from the downloaded filename.
func (service *Service) AcceptLink(ctx context.Context, accountID, directoryID, link string) (domain.OfflineSubmission, error) {
	hash, ok := pan.MagnetHash(link)
	if !ok {
		hash, ok = pan.MagnetHash(magnetPrefix + strings.TrimSpace(link))
	}
	if !ok {
		return domain.OfflineSubmission{}, domain.E(domain.KindInvalid, "不是有效的磁力链", nil)
	}
	return service.addForAccount(ctx, accountID, directoryID, "", hash, true)
}

// resolveMagnet confirms the hash belongs to the movie and returns its code.
func (service *Service) resolveMagnet(ctx context.Context, movieID, hash string) (string, error) {
	code := codeid.Normalize(movieID)
	magnets, err := service.catalogue.CatalogueMagnetsByCode(ctx, code)
	if err != nil {
		return "", err
	}
	for _, magnet := range magnets {
		if strings.EqualFold(magnet.Hash, hash) {
			return code, nil
		}
	}
	return "", ErrMagnetNotFound
}

const maxWarmers = 2

// warmMetadata resolves a code's metadata in the background to populate the
// shared scrape cache. Failures are ignored: the later scrape will retry.
func (service *Service) warmMetadata(code string) {
	if service.metadata == nil || code == "" {
		return
	}
	code = codeid.Normalize(code)
	service.warmMu.Lock()
	defer service.warmMu.Unlock()
	if code == "" || service.rootCtx.Err() != nil || service.warming[code] || len(service.warming) >= maxWarmers {
		return
	}
	service.warming[code] = true
	service.warmers.Go(func() {
		defer func() {
			service.warmMu.Lock()
			delete(service.warming, code)
			service.warmMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(service.rootCtx, 60*time.Second)
		defer cancel()
		_, _ = service.metadata.Resolve(ctx, domain.MovieRef{Code: code})
	})
}

func (service *Service) addForAccount(ctx context.Context, accountID, directoryID, movieID, hash string, deferSubmit bool) (domain.OfflineSubmission, error) {
	hash = strings.ToLower(hash)
	if parsed, ok := pan.MagnetHash(magnetPrefix + hash); !ok || parsed != hash {
		return domain.OfflineSubmission{}, submissionRejection{domain.E(domain.KindInvalid, "不是有效的磁力链", nil)}
	}
	// An empty movieID is a manual link with no catalogue movie to verify.
	code := ""
	if movieID != "" {
		var err error
		code, err = service.resolveMagnet(ctx, movieID, hash)
		if err != nil {
			return domain.OfflineSubmission{}, err
		}
	}
	_, prefs, err := service.config(ctx)
	if err != nil {
		return domain.OfflineSubmission{}, err
	}

	if accountID == "" {
		return domain.OfflineSubmission{}, domain.E(domain.KindInvalid, "请选择网盘账号", nil)
	}
	var source domain.LibrarySource
	var ok bool
	if directoryID == "" {
		source, ok, err = service.drive.Mount(ctx, accountID)
	} else {
		source, ok, err = service.drive.MountFor(ctx, accountID, directoryID)
	}
	if err != nil {
		return domain.OfflineSubmission{}, err
	}
	if !ok {
		message := "所选网盘账号未挂载媒体目录"
		if directoryID != "" {
			message = "所选媒体目录未挂载或已被移除"
		}
		return domain.OfflineSubmission{}, domain.E(domain.KindInvalid, message, nil)
	}
	sess, err := service.drive.OpenSource(ctx, source)
	if err != nil {
		return domain.OfflineSubmission{}, fmt.Errorf("open pan account for offline download: %w", err)
	}
	directory := source.Directory

	unlock, err := service.operations.Lock(ctx, source.AccountID, hash)
	if err != nil {
		return domain.OfflineSubmission{}, err
	}
	defer unlock()

	existing, err := service.database.OfflineDownload.Query().Where(
		offlinedownload.AccountIDEQ(source.AccountID), candidateHash(hash), activeDownload()).First(ctx)
	if err == nil {
		if existing.DirectoryID != directory.ID {
			return domain.OfflineSubmission{}, domain.E(domain.KindConflict, "该磁力正在下载到另一个目录，请先在网盘客户端处理该任务", nil)
		}
		if existing.Status == offlinedownload.StatusFailed {
			return domain.OfflineSubmission{}, domain.E(domain.KindConflict, "上次提交结果未确认，请先在网盘中核对并取消原任务", nil)
		}
		return service.submission(ctx, existing, &source)
	}
	if !ent.IsNotFound(err) {
		return domain.OfflineSubmission{}, fmt.Errorf("find active offline task: %w", err)
	}

	previous, err := service.database.OfflineDownload.Query().Where(
		offlinedownload.AccountIDEQ(source.AccountID), offlinedownload.DirectoryIDEQ(directory.ID),
		candidateHash(hash), offlinedownload.StatusEQ(offlinedownload.StatusDone)).
		Order(ent.Desc(offlinedownload.FieldID)).First(ctx)
	if err == nil {
		state, err := service.submission(ctx, previous, &source)
		if err != nil {
			return domain.OfflineSubmission{}, err
		}
		if state.Processing {
			return state, nil
		}
	} else if !ent.IsNotFound(err) {
		return domain.OfflineSubmission{}, fmt.Errorf("find download workflow: %w", err)
	}

	if err := ctx.Err(); err != nil {
		return domain.OfflineSubmission{}, err
	}
	if deferSubmit {
		state := &download.Recovery{Preferences: prefs, CurrentHash: hash, Action: actionSubmit,
			Attempts: []download.Attempt{{Hash: hash, StartedAt: service.now()}}}
		created, err := service.createRecord(ctx, code, hash, source, state)
		if err != nil {
			return domain.OfflineSubmission{}, fmt.Errorf("record offline download: %w", err)
		}
		service.tasks.NotifyOfflineChanged()
		service.wakeSync()
		return service.submission(ctx, created, &source)
	}

	done, ok := service.drive.StartWork()
	if !ok {
		return domain.OfflineSubmission{}, context.Canceled
	}
	defer done()

	// Once a remote mutation starts, finish recording it even if the tab closes.
	submitContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), service.submitTimeout)
	defer cancel()
	state := &download.Recovery{Preferences: prefs, CurrentHash: hash, Action: actionSubmit, SubmissionStarted: true,
		Attempts: []download.Attempt{{Hash: hash, StartedAt: service.now()}}}
	created, err := service.createRecord(submitContext, code, hash, source, state)
	if err != nil {
		return domain.OfflineSubmission{}, fmt.Errorf("record offline download: %w", err)
	}
	remote, err := service.submit(submitContext, sess, hash, nil)
	if err != nil {
		// This is the first request, so a refusal leaves nothing to reconcile.
		state.SubmissionStarted = !isSubmissionRejection(err)
		return domain.OfflineSubmission{}, service.deferAction(submitContext, created, state, fmt.Errorf("submit offline download: %w", err))
	}
	if err := service.recordSubmission(submitContext, created, state, remote); err != nil {
		return domain.OfflineSubmission{}, service.deferAction(submitContext, created, state, err)
	}
	service.tasks.NotifyOfflineChanged()
	service.wakeSync()
	created, err = service.database.OfflineDownload.Get(submitContext, created.ID)
	if err != nil {
		return domain.OfflineSubmission{}, err
	}
	return service.submission(submitContext, created, &source)
}

// createRecord stores a new offline download transactionally. The caller
// persists the recovery state that governs any later remote submission.
func (service *Service) createRecord(ctx context.Context, code, hash string, source domain.LibrarySource, state *download.Recovery) (*ent.OfflineDownload, error) {
	var created *ent.OfflineDownload
	err := service.drive.Commit(ctx, func(tx *ent.Tx) error {
		var err error
		created, err = tx.OfflineDownload.Create().
			SetCode(code).SetHash(hash).SetInfoHash(hash).SetRecovery(state).
			SetAccountID(source.AccountID).SetDirectoryID(source.Directory.ID).
			Save(ctx)
		return err
	})
	return created, err
}
