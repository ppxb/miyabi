package offline

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/pan"
)

const magnetPrefix = "magnet:?xt=urn:btih:"

// Only a rejection at a known submission boundary can release the remote
// cancellation guard. The same error kinds also occur during reconciliation.
type submissionRejection struct{ error }

func (e submissionRejection) Unwrap() error { return e.error }

func isSubmissionRejection(err error) bool {
	var rejection submissionRejection
	return errors.As(err, &rejection)
}

func permanentSubmissionRejection(err error) bool {
	return isSubmissionRejection(err) && !domain.IsKind(err, domain.KindRateLimited)
}

func addMagnet(ctx context.Context, sess drive.Session, hash string) (pan.OfflineTask, error) {
	infoHash, err := sess.AddOffline(ctx, magnetPrefix+hash)
	if err != nil && !errors.Is(err, drive.ErrSourceChanged) && (pan.IsOfflineRejection(err) || domain.IsKind(err, domain.KindRateLimited)) {
		return pan.OfflineTask{}, submissionRejection{err}
	}
	return pan.OfflineTask{Hash: infoHash}, err
}

type remoteTaskCache struct {
	tasks    map[string]pan.OfflineTask
	complete bool
}

func (c *remoteTaskCache) get(hash string) (pan.OfflineTask, bool) {
	if c == nil || c.tasks == nil {
		return pan.OfflineTask{}, false
	}
	task, ok := c.tasks[strings.ToLower(hash)]
	return task, ok
}

func (c *remoteTaskCache) record(task pan.OfflineTask) {
	if c == nil || task.Hash == "" {
		return
	}
	if c.tasks == nil {
		c.tasks = make(map[string]pan.OfflineTask)
	}
	c.tasks[strings.ToLower(task.Hash)] = task
}

func (c *remoteTaskCache) delete(hash string) {
	if c == nil || c.tasks == nil {
		return
	}
	delete(c.tasks, strings.ToLower(hash))
}

func (c *remoteTaskCache) markComplete() {
	if c != nil {
		c.complete = true
	}
}

// A failed task with neither progress nor a location may be a transient listing.
// Bypass the sync cache once, then let the caller handle the latest status.
func (service *Service) confirmFailedTask(ctx context.Context, sess drive.Session, remote pan.OfflineTask, cache *remoteTaskCache) (pan.OfflineTask, bool, error) {
	if remote.Status != pan.OfflineStatusFailed || remote.FileID != "" || !remote.ProgressUnknown {
		return remote, true, nil
	}
	fresh, found, err := service.lookupRemoteTask(ctx, sess, remote.Hash, nil)
	if found {
		cache.record(fresh)
	} else if err == nil {
		cache.delete(remote.Hash)
	}
	return fresh, found, err
}

// directoryMatches treats a missing remote directory as unknown rather than a
// different directory; only a reported mismatch rejects the task.
func directoryMatches(remoteDirectoryID, expectedDirectoryID string) bool {
	return remoteDirectoryID == "" || remoteDirectoryID == expectedDirectoryID
}

// Check task ownership independently of the output: even a missing file
// doesn't make another directory's history ours to remove.
func checkRemovalTarget(remote pan.OfflineTask, directoryID string) error {
	if !directoryMatches(remote.DirectoryID, directoryID) {
		return domain.E(domain.KindConflict, "网盘任务位于其他目录", nil)
	}
	switch {
	case remote.FileID != "" || remote.Status == pan.OfflineStatusFailed:
		return nil
	case remote.Status == pan.OfflineStatusWaiting:
		// A queued task has not produced a location yet.
		return nil
	case remote.Status == pan.OfflineStatusRunning && !remote.ProgressUnknown && rawProgress(remote) == 0:
		return nil
	case remote.Status == pan.OfflineStatusDone:
		return domain.E(domain.KindConflict, "网盘的历史任务未提供资源位置，请先在网盘客户端清理该任务记录", nil)
	default:
		return domain.E(domain.KindConflict, "网盘任务未提供资源位置，请先在网盘客户端确认下载结果", nil)
	}
}

// submit reuses active downloads and removes only stale terminal history, never files.
// The caller holds the account/hash lock, never the shared Pan state lock.
func (service *Service) submit(ctx context.Context, sess drive.Session, hash string, cache *remoteTaskCache) (pan.OfflineTask, error) {
	task, err := addMagnet(ctx, sess, hash)
	if !errors.Is(err, pan.ErrOfflineExists) {
		return task, err
	}
	remote, err := service.findRemoteTask(ctx, sess, hash, cache)
	if err != nil {
		return pan.OfflineTask{}, err
	}
	remote, found, err := service.confirmFailedTask(ctx, sess, remote, cache)
	if err != nil {
		return pan.OfflineTask{}, err
	}
	if !found {
		return pan.OfflineTask{}, domain.E(domain.KindBusy, "暂未确认网盘历史任务状态，请稍后重试", nil)
	}
	source := sess.Source()
	if remote.Status == pan.OfflineStatusWaiting || remote.Status == pan.OfflineStatusRunning {
		if !directoryMatches(remote.DirectoryID, source.Directory.ID) {
			return pan.OfflineTask{}, submissionRejection{domain.E(domain.KindConflict, "网盘已有该磁力的下载任务，目标目录与当前媒体目录不一致", nil)}
		}
		return remote, nil
	}
	if remote.Status != pan.OfflineStatusDone && remote.Status != pan.OfflineStatusFailed {
		return pan.OfflineTask{}, fmt.Errorf("网盘返回了未知的离线任务状态 %d", remote.Status)
	}
	if err := checkRemovalTarget(remote, source.Directory.ID); err != nil {
		return pan.OfflineTask{}, submissionRejection{err}
	}
	if remote.FileID != "" {
		present, err := service.remoteHasVideo(ctx, sess, remote.FileID)
		if err != nil {
			return pan.OfflineTask{}, err
		}
		if present {
			if remote.Status == pan.OfflineStatusFailed {
				return pan.OfflineTask{}, submissionRejection{domain.E(domain.KindConflict, "网盘任务失败但目录内仍有视频，请先在网盘客户端确认完整性", nil)}
			}
			return remote, nil
		}
	}
	if err := sess.RemoveOffline(ctx, remote.Hash); err != nil {
		return pan.OfflineTask{}, fmt.Errorf("remove stale task history: %w", err)
	}
	cache.delete(remote.Hash)
	return addMagnet(ctx, sess, hash)
}

func (service *Service) findRemoteTask(ctx context.Context, sess drive.Session, hash string, cache *remoteTaskCache) (pan.OfflineTask, error) {
	if remote, ok := cache.get(hash); ok {
		return remote, nil
	}
	if cache != nil {
		// The provider explicitly reported the task exists, so a prior complete listing
		// cannot prove it absent.
		cache.complete = false
	}
	remote, found, err := service.lookupRemoteTask(ctx, sess, hash, cache)
	if err != nil {
		return pan.OfflineTask{}, err
	}
	if found {
		return remote, nil
	}
	return pan.OfflineTask{}, domain.E(domain.KindBusy, "网盘提示任务已存在，但任务列表中未找到它，请稍后重试", nil)
}

func (service *Service) lookupRemoteTask(ctx context.Context, sess drive.Session, hash string, cache *remoteTaskCache) (pan.OfflineTask, bool, error) {
	if remote, ok := cache.get(hash); ok {
		return remote, true, nil
	}
	if cache != nil && cache.complete {
		return pan.OfflineTask{}, false, nil
	}
	var found *pan.OfflineTask
	page := 0
	err := drive.WalkOfflinePages(ctx, func(page int) (pan.OfflinePage, error) {
		return sess.OfflineTasks(ctx, page)
	}, func(remote pan.OfflinePage) (bool, error) {
		page++
		for _, download := range remote.Tasks {
			cache.record(download)
			if found == nil && strings.EqualFold(download.Hash, hash) {
				task := download
				found = &task
			}
		}
		if page >= remote.PageCount {
			cache.markComplete()
		}
		return found == nil, nil
	})
	if err != nil {
		return pan.OfflineTask{}, false, fmt.Errorf("find task: %w", err)
	}
	if found != nil {
		return *found, true, nil
	}
	return pan.OfflineTask{}, false, nil
}

// remoteHasVideo reports whether the task output contains a usable video.
// Files below MinVideoSize are previews or partial downloads, not finished output.
// Only pan.ErrNotFound proves the target is absent; other not-found
// classifications may come from a failed parent lookup and must be retried.
func (service *Service) remoteHasVideo(ctx context.Context, sess drive.Session, id string) (bool, error) {
	info, err := sess.Info(ctx, id)
	if errors.Is(err, pan.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check existing resource: %w", err)
	}
	source := sess.Source()
	if !drive.WithinSource(info, source) {
		return false, domain.E(domain.KindConflict, "该磁力的资源已在媒体目录之外，请先在网盘中移动资源", nil)
	}
	if !info.IsDirectory {
		return domain.IsVideo(info.Name) && info.Size >= domain.MinVideoSize, nil
	}
	directories := []string{info.ID}
	seen := map[string]bool{info.ID: true}
	found := false
	for next := 0; next < len(directories) && !found; next++ {
		dirID := directories[next]
		err := drive.WalkFilePages(ctx, func(offset int) (pan.FilePage, error) {
			return sess.List(ctx, dirID, offset)
		}, func(page pan.FilePage) (bool, error) {
			if source.Directory.ID != "0" &&
				!slices.ContainsFunc(page.Path, func(dir pan.Directory) bool { return dir.ID == source.Directory.ID }) {
				return false, domain.E(domain.KindNotFound, "下载目录已移出媒体目录", nil)
			}
			for _, entry := range page.Files {
				if entry.IsDirectory {
					if !seen[entry.ID] {
						seen[entry.ID] = true
						directories = append(directories, entry.ID)
					}
				} else if domain.IsVideo(entry.Name) && entry.Size >= domain.MinVideoSize {
					found = true
					return false, nil
				}
			}
			return true, nil
		})
		if err != nil {
			return false, fmt.Errorf("check downloaded video files: %w", err)
		}
	}
	return found, nil
}
