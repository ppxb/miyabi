package scan

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/predicate"
	"github.com/ppxb/miyabi/internal/export"
	mediaimage "github.com/ppxb/miyabi/internal/image"
	"github.com/ppxb/miyabi/internal/pan"
	"github.com/ppxb/miyabi/internal/tasks"
)

// DefaultPacing is an optional extra delay between scan pages. Transports
// already throttle requests, so callers that need 115 risk-control pacing
// should construct a longer cooldown pacer explicitly.
func DefaultPacing(ctx context.Context) error {
	delay := 350*time.Millisecond + time.Duration(rand.N(150))*time.Millisecond
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(delay):
		return nil
	}
}

// Scanner encapsulates the dependencies required to execute library scan jobs.
type Scanner struct {
	driveSvc  *drive.Drive
	db        *ent.Client
	images    *mediaimage.Cache
	tasksSvc  *tasks.Service
	exportMgr *export.Manager
	// pace optionally delays pages for callers that need extra pacing; the
	// drive transports throttle requests, so it stays nil unless provided.
	pace     func(context.Context) error
	notifier export.MediaNotifier
}

// New creates a new Scanner with the provided dependencies.
func New(driveSvc *drive.Drive, db *ent.Client, images *mediaimage.Cache, tasksSvc *tasks.Service, exportMgr *export.Manager, pace func(context.Context) error) *Scanner {
	return &Scanner{
		driveSvc:  driveSvc,
		db:        db,
		images:    images,
		tasksSvc:  tasksSvc,
		exportMgr: exportMgr,
		pace:      pace,
	}
}

func (s *Scanner) SetMediaNotifier(notifier export.MediaNotifier) {
	s.notifier = notifier
}

// Run executes a library scan job. Normal scans walk every directory; catalog
// scans discover movie folders from the root and defer their file listing.
func (s *Scanner) Run(ctx context.Context, job tasks.Job) error {
	payload, err := tasks.DecodePayload[domain.ScanPayload](job.Payload)
	if err != nil {
		return err
	}
	if payload.OfflineTaskID != 0 && (payload.TargetID == "" || payload.Code == "") {
		return domain.E(domain.KindInvalid, "离线扫描缺少下载位置或 JavDB 影片信息", nil)
	}
	// The completion commit is durable once Stage is done; a restart only
	// retries Emby removals whose cleanup failed after that commit.
	run := scanRun{scanner: s, taskID: job.ID, payload: &payload}
	if payload.Scan.Stage == "done" {
		return run.drainRemovedExports(ctx)
	}
	sess, err := s.driveSvc.OpenSource(ctx, payload.Source)
	if err != nil {
		return err
	}
	source := sess.Source()
	payload.Source = source
	run.session = sess
	if payload.Scan.Stage == "reconciling" {
		return run.reconcile(ctx)
	}
	// A fresh scan gets a new marker; a resumed scan reuses its marker so files
	// indexed before an interruption remain valid during reconciliation.
	isResume := payload.ScanID != ""
	if !isResume {
		payload.ScanID = uuid.NewString()
		if err := DeleteScanCheckpoint(ctx, s.db, job.ID); err != nil {
			return err
		}
		payload.Scan = domain.ScanProgress{
			Stage:                 "scanning",
			CurrentPath:           source.Directory.Path,
			DirectoriesDiscovered: 1,
		}
	} else {
		payload.Scan.Stage = "scanning"
		if payload.Scan.CurrentPath == "" {
			payload.Scan.CurrentPath = source.Directory.Path
		}
	}
	if payload.TargetID != "" {
		return run.runTarget(ctx, isResume)
	}
	if payload.FolderCatalog {
		return run.catalog(ctx)
	}
	return run.walk(ctx, Directory{ID: source.Directory.ID, Path: source.Directory.Path}, isResume)
}

// scanRun holds mutable state for one job; none of it is shared across runs.
type scanRun struct {
	scanner     *Scanner
	session     drive.Session
	taskID      int
	payload     *domain.ScanPayload
	directories []Directory
	seen        map[string]bool
	codes       map[string]bool
	// skippedDirectories holds already-indexed directories skipped by an
	// incremental scan; their files are retained before reconciliation.
	skippedDirectories []Directory
	// Counters saved with the last checkpoint; chunk commits persist these so a
	// restart never double-counts work the checkpoint will replay.
	checkpointProgress *domain.ScanProgress
}

func (r *scanRun) savePage(ctx context.Context, directoryPath string, videos []Video, prepare func([]Video) []Video) error {
	return r.session.Commit(ctx, func(tx *ent.Tx) error {
		return r.processPageTx(ctx, tx, directoryPath, videos, prepare)
	})
}

func (r *scanRun) reconcile(ctx context.Context) error {
	// Cover jobs acquire artwork protection before export configuration and
	// source protection; keep the same order while restoring cached exports.
	if r.scanner.images != nil {
		if err := r.scanner.images.RLockArtwork(ctx); err != nil {
			return err
		}
		defer r.scanner.images.RUnlockArtwork()
	}
	return r.scanner.exportMgr.WithConfig(func(expCfg export.Config) error {
		// Export repair, artwork checks and directory cleanup are long I/O.
		// Keep them outside the drive commit lock so other accounts' writes and
		// task claims do not wait behind this scan.
		if err := r.cleanupReassignedExports(ctx, expCfg); err != nil {
			return err
		}
		reusable, err := r.prepareReconcile(ctx, expCfg)
		if err != nil {
			return err
		}
		if err := r.withCommit(ctx, func(tx *ent.Tx) error {
			return r.reconcileCleanupTx(ctx, tx)
		}); err != nil {
			return err
		}
		// Each page commits on its own, so a restart replans the remaining pages
		// and reuses the jobs already created by earlier ones.
		r.payload.ReusedTasks = nil
		for after := 0; ; {
			next := 0
			if err := r.withCommit(ctx, func(tx *ent.Tx) error {
				var err error
				next, _, err = r.reconcileEnqueueTx(ctx, tx, reusable, after)
				return err
			}); err != nil {
				return err
			}
			if next == 0 {
				break
			}
			after = next
		}
		if err := r.withCommit(ctx, func(tx *ent.Tx) error {
			return r.reconcileFinishTx(ctx, tx, expCfg)
		}); err != nil {
			return err
		}
		// Emby removals are durable in the payload until this succeeds.
		return r.cleanupPendingExports(ctx, expCfg)
	})
}

// withCommit bounds one database transaction. The source lock verifies the
// mount and the queue lock keeps enqueue decisions consistent with other
// writers; neither is held during export or cleanup I/O.
func (r *scanRun) withCommit(ctx context.Context, fn func(*ent.Tx) error) error {
	commit := func() error {
		if r.scanner.tasksSvc != nil {
			if err := r.scanner.tasksSvc.Queue().Lock(ctx); err != nil {
				return err
			}
			defer r.scanner.tasksSvc.Queue().Unlock()
		}
		return ent.WithTx(ctx, r.scanner.db, fn)
	}
	if r.session != nil {
		return r.session.WithSource(ctx, commit)
	}
	return commit()
}

func (r *scanRun) runTarget(ctx context.Context, isResume bool) error {
	info, err := drive.SourceInfo(ctx, r.session, r.payload.TargetID)
	if err != nil {
		return fmt.Errorf("read completed download: %w", err)
	}
	if r.payload.OfflineTaskID != 0 && info.ID == r.payload.Source.Directory.ID {
		return domain.E(domain.KindConflict, "网盘返回的是媒体根目录，无法确定本次下载的影片文件", nil)
	}
	r.payload.TargetPath = drive.FilePath(info.Path, info.Name)
	r.payload.TargetFile = !info.IsDirectory
	if r.payload.TargetFile {
		if !domain.IsVideo(info.Name) {
			return domain.E(domain.KindInvalid, "网盘下载结果不是视频文件", nil)
		}
		videos := []Video{IdentifyVideo(info.File)}
		if r.payload.OfflineTaskID != 0 {
			videos[0].Code = r.payload.Code
		}
		if err := applyKnownCodes(ctx, r.scanner.db, r.payload.Source.AccountID, videos, r.payload.OfflineTaskID == 0); err != nil {
			return err
		}
		if err := resolveTargetNFO(ctx, r.session, videos); err != nil {
			return err
		}
		r.payload.Scan.FilesScanned, r.payload.Scan.VideoFiles = 1, 1
		if err := r.savePage(ctx, path.Dir(r.payload.TargetPath), videos, func(videos []Video) []Video {
			if videos[0].Code != "" {
				r.payload.Scan.MatchedFiles, r.payload.Scan.Movies = 1, 1
			} else {
				r.payload.Scan.UnmatchedFiles = 1
			}
			return videos
		}); err != nil {
			return err
		}
		return r.reconcile(ctx)
	}
	return r.walk(ctx, Directory{ID: info.ID, Path: r.payload.TargetPath}, isResume)
}

// checkpointEvery bounds how often a walk persists its resume point. A restart
// re-indexes at most this many directories, and indexing the same directory
// twice is already handled by the scan marker.
const checkpointEvery = 25

// retainBatchSize bounds how many skipped directories one retention UPDATE
// covers. Each directory contributes a parent ID and a path predicate, keeping
// every statement well below SQLite's bound-parameter limit.
const retainBatchSize = 100

// saveCheckpoint persists the directories remaining from next so a restart
// resumes there instead of at the source root. The counters are snapshotted
// here too: chunk commits keep rewriting the payload while later directories
// are indexed, and their counters must match the checkpoint they carry.
func (r *scanRun) saveCheckpoint(ctx context.Context, next int) error {
	progress := r.payload.Scan
	r.checkpointProgress = &progress
	if err := SaveScanCheckpoint(ctx, r.scanner.db, r.taskID, *r.payload, r.directories[next:]); err != nil {
		return err
	}
	if r.scanner.tasksSvc != nil {
		r.scanner.tasksSvc.NotifyUI()
	}
	return nil
}

// indexedParentSet returns the parent IDs that already have indexed files for
// this account and root. An incremental scan skips those directories without
// listing them again.
func (r *scanRun) indexedParentSet(ctx context.Context) (map[string]bool, error) {
	query := r.scanner.db.File.Query().Where(database.LibraryFiles(r.payload.Source))
	if r.payload.ScanID != "" {
		// A resumed scan must re-list directories whose files only came from
		// its own partial run; otherwise a half-written page could be skipped.
		query = query.Where(file.ScanIDNEQ(r.payload.ScanID))
	}
	// Only the distinct parent IDs matter. Grouping in SQL avoids moving one
	// row per indexed file into memory just to deduplicate it here.
	var ids []string
	if err := query.GroupBy(file.FieldParentID).Scan(ctx, &ids); err != nil {
		return nil, err
	}
	parents := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id != "" {
			parents[id] = true
		}
	}
	return parents, nil
}

// retainSkippedDirectories marks files in already-indexed directories with the
// current scan ID. Reconciliation uses that ID to distinguish retained files
// from files deleted after the previous scan. Path prefixes cover files in
// nested subdirectories that were never listed because their parent was
// skipped.
func (r *scanRun) retainSkippedDirectories(ctx context.Context) error {
	if len(r.skippedDirectories) == 0 {
		return nil
	}
	directories := r.skippedDirectories
	if err := r.withCommit(ctx, func(tx *ent.Tx) error {
		for start := 0; start < len(directories); start += retainBatchSize {
			batch := directories[start:min(start+retainBatchSize, len(directories))]
			conditions := make([]predicate.File, 0, len(batch)*2)
			for _, directory := range batch {
				prefix := strings.TrimSuffix(directory.Path, "/") + "/"
				conditions = append(conditions, file.ParentIDEQ(directory.ID), file.PathHasPrefix(prefix))
			}
			if _, err := tx.File.Update().
				Where(database.LibraryFiles(r.payload.Source), file.Or(conditions...)).
				SetScanID(r.payload.ScanID).
				Save(ctx); err != nil {
				return fmt.Errorf("retain skipped directories: %w", err)
			}
		}
		return nil
	}); err != nil {
		return err
	}
	r.skippedDirectories = nil
	return nil
}

// checkpoint yields to a pause. It prefers the queue's cached flag, so walking
// every directory does not issue a settings query per directory.
func (r *scanRun) checkpoint(ctx context.Context) error {
	if r.scanner.tasksSvc != nil {
		return r.scanner.tasksSvc.Checkpoint(ctx)
	}
	return tasks.Checkpoint(ctx, r.scanner.db)
}

func (r *scanRun) walk(ctx context.Context, start Directory, isResume bool) error {
	r.seen = make(map[string]bool)
	directories, err := LoadScanCheckpoint(ctx, r.scanner.db, r.taskID)
	if err != nil {
		return err
	}
	r.directories = directories
	for _, d := range r.directories {
		r.seen[d.ID] = true
	}
	if len(r.directories) == 0 {
		r.directories = []Directory{start}
		r.seen[start.ID] = true
	}
	r.codes = make(map[string]bool)
	if isResume {
		existing, err := r.scanner.db.Movie.Query().Where(movie.HasFilesWith(file.ScanIDEQ(r.payload.ScanID))).Select(movie.FieldCode).Strings(ctx)
		if err != nil {
			return fmt.Errorf("load indexed movie codes: %w", err)
		}
		for _, code := range existing {
			r.codes[code] = true
		}
	}
	var indexedParents map[string]bool
	if r.payload.Incremental {
		var err error
		indexedParents, err = r.indexedParentSet(ctx)
		if err != nil {
			return fmt.Errorf("load indexed directories: %w", err)
		}
	}
	for next := 0; next < len(r.directories); next++ {
		directory := r.directories[next]
		r.payload.Scan.CurrentPath = directory.Path
		// Pause checks are cheap and run for every directory; progress and
		// checkpoint writes are throttled because the queue grows with the source.
		if err := r.checkpoint(ctx); err != nil {
			// Retain files skipped before this resume point, then persist the
			// exact resume point before yielding to the pause.
			if retainErr := r.retainSkippedDirectories(ctx); retainErr != nil {
				return errors.Join(err, retainErr)
			}
			if saveErr := r.saveCheckpoint(ctx, next); saveErr != nil {
				return errors.Join(err, saveErr)
			}
			return err
		}
		if next%checkpointEvery == 0 {
			if err := r.retainSkippedDirectories(ctx); err != nil {
				return err
			}
			if err := r.saveCheckpoint(ctx, next); err != nil {
				return err
			}
		}
		// An incremental scan treats a directory with indexed files as already
		// indexed; a full scan still traverses it and detects deletions or
		// replacements.
		if r.payload.Incremental && directory.ID != r.payload.Source.Directory.ID && indexedParents[directory.ID] {
			r.skippedDirectories = append(r.skippedDirectories, directory)
			r.payload.Scan.DirectoriesSkipped++
			continue
		}
		if err := r.indexDirectory(ctx, directory); err != nil {
			return err
		}
	}
	if err := r.retainSkippedDirectories(ctx); err != nil {
		return err
	}

	r.payload.Scan.Stage = "reconciling"
	r.payload.Scan.CurrentPath = r.payload.Source.Directory.Path
	if err := FinishScanTraversal(ctx, r.scanner.db, r.taskID, *r.payload, r.scanner.tasksSvc); err != nil {
		return err
	}
	if err := tasks.Checkpoint(ctx, r.scanner.db); err != nil {
		return err
	}
	return r.reconcile(ctx)
}

func (r *scanRun) indexDirectory(ctx context.Context, directory Directory) error {
	var directoryVideos []Video
	var sidecars []pan.File // names only; cloud NFO contents are never downloaded

	err := drive.WalkFilePages(ctx, func(offset int) (pan.FilePage, error) {
		if r.scanner.pace != nil {
			if err := r.scanner.pace(ctx); err != nil {
				return pan.FilePage{}, err
			}
		}
		page, err := r.session.List(ctx, directory.ID, offset)
		if err != nil {
			return pan.FilePage{}, err
		}
		if r.payload.Source.Directory.ID != "0" &&
			!slices.ContainsFunc(page.Path, func(d pan.Directory) bool { return d.ID == r.payload.Source.Directory.ID }) {
			return pan.FilePage{}, domain.E(domain.KindConflict, "该文件夹已移出媒体目录，请重新扫描", nil)
		}
		return page, nil
	}, func(page pan.FilePage) (bool, error) {
		for _, entry := range page.Files {
			if r.seen[entry.ID] {
				continue
			}
			r.seen[entry.ID] = true
			if entry.IsDirectory {
				r.directories = append(r.directories, Directory{ID: entry.ID, Path: path.Join(directory.Path, entry.Name)})
				r.payload.Scan.DirectoriesDiscovered++
				continue
			}
			r.payload.Scan.FilesScanned++
			if strings.EqualFold(path.Ext(entry.Name), ".nfo") {
				sidecars = append(sidecars, entry)
			}
			if !domain.IsVideo(entry.Name) {
				continue
			}
			r.payload.Scan.VideoFiles++
			directoryVideos = append(directoryVideos, IdentifyVideo(entry))
		}
		if !page.HasMore {
			r.payload.Scan.DirectoriesScanned++
		}
		return true, nil
	})
	if err != nil {
		return fmt.Errorf("scan %s: %w", directory.Path, err)
	}

	if err := resolveDirectoryParts(ctx, r.scanner.db, r.payload.Source.AccountID, directory.Path, directoryVideos, sidecars); err != nil {
		return err
	}
	// Apply single-NFO tolerance matching to establish standard catalogue identity.
	if len(sidecars) > 0 {
		if err := applyKnownCodes(ctx, r.scanner.db, r.payload.Source.AccountID, directoryVideos, r.payload.OfflineTaskID == 0); err != nil {
			return err
		}
	}

	// Save directory videos in chunks of 100.
	for startIdx := 0; startIdx < len(directoryVideos); startIdx += 100 {
		chunk := directoryVideos[startIdx:min(startIdx+100, len(directoryVideos))]
		if err := r.savePage(ctx, directory.Path, chunk, func(identified []Video) []Video {
			for _, video := range identified {
				if video.Code != "" {
					r.payload.Scan.MatchedFiles++
					r.codes[video.Code] = true
				} else {
					r.payload.Scan.UnmatchedFiles++
				}
			}

			r.payload.Scan.Movies = len(r.codes)
			return identified
		}); err != nil {
			return err
		}
	}
	return nil
}
