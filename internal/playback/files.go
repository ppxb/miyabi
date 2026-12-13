package playback

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/pan"
	"golang.org/x/sync/errgroup"
)

// StartHLS opens a transcode session with the available video renditions.
func (service *Service) StartHLS(ctx context.Context, fileID, userAgent string) (Playback, error) {
	opened, err := service.openFile(ctx, fileID)
	if err != nil {
		return Playback{}, err
	}
	sources, err := opened.sess.PlayURL(ctx, opened.pickCode, userAgent)
	if err != nil {
		if errors.Is(err, pan.ErrTranscodeUnavailable) {
			return Playback{}, drive.ErrTranscodeUnavailable
		}
		return Playback{}, fmt.Errorf("get playback URL: %w", err)
	}
	result, err := service.createSession(opened.source, opened.sess.AuthorizationVersion(), hlsSpecs(sources))
	if err != nil {
		return Playback{}, err
	}
	result.FileID = domain.FileReference(opened.source.AccountID, opened.fileID)
	return result, nil
}

type openedFile struct {
	source   domain.LibrarySource
	sess     drive.Session
	fileID   string
	pickCode string
	name     string
}

func (service *Service) openFile(ctx context.Context, fileID string) (openedFile, error) {
	query := service.database.File.Query().Select(file.FieldFileID, file.FieldScanID, file.FieldAccountID,
		file.FieldRootID, file.FieldPickCode, file.FieldName, file.FieldPath, file.FieldIsFolder, file.FieldMovieID)
	record, err := database.ReferencedFile(ctx, query, fileID)
	if err != nil {
		return openedFile{}, fmt.Errorf("read indexed video: %w", err)
	}
	return service.openFileRecord(ctx, record)
}

func (service *Service) openFileRecord(ctx context.Context, record *ent.File) (openedFile, error) {
	fileID := record.FileID
	sess, source, err := service.drive.OpenFileSource(ctx, record.AccountID, record.RootID)
	if err != nil {
		if errors.Is(err, drive.ErrSourceChanged) {
			return openedFile{}, domain.E(domain.KindNotFound, "当前挂载目录中未找到该影片的媒体文件", nil)
		}
		return openedFile{}, err
	}
	if record.IsFolder {
		if record.MovieID == nil {
			return openedFile{}, domain.E(domain.KindNotFound, "影片文件夹未关联影片", nil)
		}
		resolved, err := drive.ResolveFolder(ctx, sess, source, *record.MovieID, record)
		if err != nil {
			return openedFile{}, err
		}
		if len(resolved) == 0 {
			return openedFile{}, domain.E(domain.KindNotFound, "影片文件夹中没有可播放的视频", nil)
		}
		record = resolved[0]
		fileID = record.FileID
	}
	pickCode, name := record.PickCode, record.Name
	// Only ask the provider for file info when the index predates pick-code storage.
	if pickCode == "" {
		info, err := sess.Info(ctx, fileID)
		if err != nil {
			return openedFile{}, fmt.Errorf("read video: %w", err)
		}
		if info.IsDirectory || !domain.IsVideo(info.Name) || !drive.WithinSource(info, source) {
			return openedFile{}, domain.E(domain.KindNotFound, "视频已不在当前媒体目录中，请重新扫描", fs.ErrNotExist)
		}
		pickCode, name = info.PickCode, info.Name
	}
	if !domain.IsVideo(name) {
		return openedFile{}, domain.E(domain.KindNotFound, "视频已不在当前媒体目录中，请重新扫描", fs.ErrNotExist)
	}
	if pickCode == "" {
		return openedFile{}, fmt.Errorf("provider returned no pick code for video")
	}
	return openedFile{source: source, sess: sess, fileID: fileID, pickCode: pickCode, name: name}, nil
}

// folderResolveWorkers bounds concurrent remote listings for one movie.
const folderResolveWorkers = 4

// resolveMovieFolders expands folder placeholders before choosing a playable
// file. It is called by movie-level playback and by the primary-file endpoint.
func (service *Service) resolveMovieFolders(ctx context.Context, movieID int, records []*ent.File) ([]*ent.File, error) {
	folderIndexes := make([]int, 0, len(records))
	for i, record := range records {
		if record.IsFolder {
			folderIndexes = append(folderIndexes, i)
		}
	}
	if len(folderIndexes) == 0 {
		return records, nil
	}
	resolved := make([][]*ent.File, len(records))
	failures := make([]error, len(records))
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(folderResolveWorkers)
	for _, index := range folderIndexes {
		record := records[index]
		group.Go(func() error {
			sess, source, err := service.drive.OpenFileSource(groupCtx, record.AccountID, record.RootID)
			if err != nil {
				failures[index] = fmt.Errorf("open movie folder source %s: %w", record.Path, err)
				return nil
			}
			files, err := drive.ResolveFolder(groupCtx, sess, source, movieID, record)
			if err != nil {
				failures[index] = fmt.Errorf("resolve movie folder %s: %w", record.Path, err)
				return nil
			}
			resolved[index] = files
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	var files []*ent.File
	var errs []error
	for index, record := range records {
		if !record.IsFolder {
			files = append(files, record)
			continue
		}
		if failures[index] != nil {
			errs = append(errs, failures[index])
			continue
		}
		files = append(files, resolved[index]...)
	}
	for _, err := range errs {
		slog.WarnContext(ctx, "skip unavailable movie folder", "movie_id", movieID, "error", err)
	}
	if len(files) == 0 && len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return files, nil
}

// StartMovie starts playback for a movie's primary video in one call. When the
// preferred file cannot be opened, it tries the remaining copies in order.
func (service *Service) StartMovie(ctx context.Context, movieID int, userAgent string) (Playback, error) {
	var (
		records   []*ent.File
		resume    *domain.WatchResume
		fileErr   error
		resumeErr error
	)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		records, fileErr = service.database.File.Query().
			Where(file.MovieIDEQ(movieID)).
			Select(file.FieldFileID, file.FieldScanID, file.FieldSize, file.FieldAccountID, file.FieldRootID, file.FieldPickCode, file.FieldName, file.FieldPath, file.FieldIsFolder, file.FieldMovieID).
			Order(ent.Desc(file.FieldSize), ent.Asc(file.FieldPath), ent.Asc(file.FieldID)).All(ctx)
	}()
	go func() {
		defer wg.Done()
		resume, resumeErr = service.Resume(ctx, movieID)
	}()
	wg.Wait()
	if fileErr != nil {
		return Playback{}, fmt.Errorf("read indexed videos: %w", fileErr)
	}
	if resumeErr != nil {
		return Playback{}, resumeErr
	}
	records, fileErr = service.resolveMovieFolders(ctx, movieID, records)
	if fileErr != nil {
		return Playback{}, fileErr
	}
	candidates, resume := playableFiles(records, resume)
	if len(candidates) == 0 {
		return Playback{}, domain.E(domain.KindNotFound, "当前挂载目录中未找到可播放的文件", nil)
	}
	var errs []error
	for _, target := range candidates {
		if err := ctx.Err(); err != nil {
			return Playback{}, err
		}
		targetResume := resumeFor(target, resume)
		if target.AccountID == domain.LocalAccountID {
			if _, err := service.LocateLocalFile(ctx, target.FileID); err != nil {
				errs = append(errs, err)
				continue
			}
			result, err := service.startLocalPlayback(ctx, target, targetResume)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			return result, nil
		}
		opened, err := service.openFileRecord(ctx, target)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		specs, err := service.resolveSpecs(ctx, opened.sess, opened.source.AccountID, target.FileID, opened.pickCode, userAgent)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		result, err := service.createSession(opened.source, opened.sess.AuthorizationVersion(), specs)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		result.FileID = domain.FileReference(target.AccountID, target.FileID)
		result.Resume = targetResume
		return result, nil
	}
	if len(errs) > 0 {
		return Playback{}, joinPlaybackErrors(errs)
	}
	return Playback{}, domain.E(domain.KindNotFound, "当前挂载目录中未找到可播放的文件", nil)
}

// playableFiles returns every indexed file in playback priority order: the
// resumed file first when it still exists, then the rest by size (largest
// first). Folder placeholders are size zero until resolved, so sorting here
// applies the real sizes of their videos as well.
func playableFiles(records []*ent.File, resume *domain.WatchResume) ([]*ent.File, *domain.WatchResume) {
	if len(records) == 0 {
		return nil, nil
	}
	records = slices.Clone(records)
	slices.SortStableFunc(records, func(a, b *ent.File) int {
		if a.Size != b.Size {
			if a.Size > b.Size {
				return -1
			}
			return 1
		}
		if a.Path != b.Path {
			return strings.Compare(a.Path, b.Path)
		}
		return strings.Compare(a.FileID, b.FileID)
	})
	if resume != nil {
		accountID, fileID := domain.ParseFileReference(resume.FileID)
		match := -1
		for index, item := range records {
			if item.FileID == fileID && (accountID == "" || item.AccountID == accountID) {
				if match >= 0 {
					return records, nil
				}
				match = index
			}
		}
		if match >= 0 {
			item := records[match]
			copy(records[1:match+1], records[:match])
			records[0] = item
			if ref := domain.FileReference(item.AccountID, item.FileID); ref != resume.FileID {
				updated := *resume
				updated.FileID = ref
				resume = &updated
			}
			return records, resume
		}
	}
	return records, nil
}

func resumeFor(target *ent.File, resume *domain.WatchResume) *domain.WatchResume {
	if resume == nil || resume.FileID != domain.FileReference(target.AccountID, target.FileID) {
		return nil
	}
	return resume
}

// joinPlaybackErrors keeps every attempt's cause while surfacing a
// non-not-found failure first, so an unauthorized or unavailable provider is
// not hidden by a later missing local copy.
func joinPlaybackErrors(errs []error) error {
	ordered := make([]error, 0, len(errs))
	for _, err := range errs {
		if domain.KindOf(err) != domain.KindNotFound {
			ordered = append(ordered, err)
		}
	}
	for _, err := range errs {
		if domain.KindOf(err) == domain.KindNotFound {
			ordered = append(ordered, err)
		}
	}
	return errors.Join(ordered...)
}

// PrimaryFile reports the file MPV should open for a movie, and whether it is a
// local file (served from disk) or a cloud file (served through the cloud relay).
type PrimaryFile struct {
	FileID   string `json:"file_id"`
	Name     string `json:"name"`
	Local    bool   `json:"local"`
	Provider string `json:"provider,omitempty"`
}

func (service *Service) PrimaryFile(ctx context.Context, movieID int) (PrimaryFile, error) {
	records, err := service.database.File.Query().
		Where(file.MovieIDEQ(movieID)).
		Select(file.FieldFileID, file.FieldScanID, file.FieldName, file.FieldSize, file.FieldAccountID, file.FieldRootID, file.FieldPickCode, file.FieldPath, file.FieldIsFolder, file.FieldMovieID).
		Order(ent.Desc(file.FieldSize), ent.Asc(file.FieldPath), ent.Asc(file.FieldID)).All(ctx)
	if err != nil {
		return PrimaryFile{}, fmt.Errorf("read indexed videos: %w", err)
	}
	records, err = service.resolveMovieFolders(ctx, movieID, records)
	if err != nil {
		return PrimaryFile{}, err
	}
	candidates, _ := playableFiles(records, nil)
	if len(candidates) == 0 {
		return PrimaryFile{}, domain.E(domain.KindNotFound, "当前挂载目录中未找到可播放的文件", nil)
	}
	var errs []error
	for _, target := range candidates {
		local := target.AccountID == domain.LocalAccountID
		if local {
			if _, err := service.LocateLocalFile(ctx, target.FileID); err != nil {
				errs = append(errs, err)
				continue
			}
			return PrimaryFile{FileID: target.FileID, Name: target.Name, Local: true}, nil
		}
		opened, err := service.openFileRecord(ctx, target)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		provider := opened.source.Provider
		if provider == "" && service.drive != nil {
			if source, ok, err := service.drive.Mount(ctx, target.AccountID); err == nil && ok {
				provider = source.Provider
			}
		}
		return PrimaryFile{FileID: domain.FileReference(target.AccountID, target.FileID), Name: target.Name, Provider: provider}, nil
	}
	if len(errs) > 0 {
		return PrimaryFile{}, joinPlaybackErrors(errs)
	}
	return PrimaryFile{}, domain.E(domain.KindNotFound, "当前挂载目录中未找到可播放的文件", nil)
}

// resolveSpecs asks the shared drive resolver for a direct URL or transcoded
// streams, then maps the result to the player's source list.
func (service *Service) resolveSpecs(ctx context.Context, sess drive.MediaSession, accountID, fileID, pickCode, userAgent string) ([]mediaSpec, error) {
	media, err := service.drive.ResolveMedia(ctx, sess, accountID, fileID, pickCode, userAgent)
	if err != nil {
		return nil, err
	}
	if media.DownloadURL != "" {
		return []mediaSpec{{address: media.DownloadURL, mediaType: "video/mp4", label: "原画"}}, nil
	}
	return hlsSpecs(media.Streams), nil
}

func hlsSpecs(sources []pan.PlaySource) []mediaSpec {
	specs := make([]mediaSpec, 0, len(sources))
	for _, item := range sources {
		// HLS is only the transcode fallback. The direct download branch above
		// is the only true original source, so renditions show their resolution.
		label := fmt.Sprintf("%dp", item.Height)
		specs = append(specs, mediaSpec{address: item.URL, mediaType: "application/x-mpegurl", label: label, playlist: true})
	}
	return specs
}

// LocateLocalFile resolves an indexed local file to its absolute path on disk.
// Paths that leave every configured local source directory are refused, and a
// path that exists under more than one root is reported as ambiguous instead of
// silently picking one, since file rows do not record which root they came from.
func (service *Service) LocateLocalFile(ctx context.Context, fileID string) (string, error) {
	record, err := service.database.File.Query().
		Where(file.FileIDEQ(fileID), file.AccountIDEQ(domain.LocalAccountID)).
		Select(file.FieldPath).Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return "", domain.E(domain.KindNotFound, "本地文件不存在，请重新扫描", fs.ErrNotExist)
		}
		return "", err
	}
	if service.localRoots == nil {
		return "", domain.E(domain.KindNotFound, "本地文件不在已配置的本地目录中，请重新扫描", fs.ErrNotExist)
	}
	roots, err := service.localRoots(ctx)
	if err != nil {
		return "", err
	}
	var canonicalRoots []string
	for _, root := range roots {
		if canonical := canonicalPath(root); canonical != "" {
			canonicalRoots = append(canonicalRoots, canonical)
		}
	}
	var candidates []string
	if filepath.IsAbs(record.Path) {
		candidates = []string{record.Path}
	} else {
		for _, root := range canonicalRoots {
			candidates = append(candidates, filepath.Join(root, record.Path))
		}
	}
	var found []string
	for _, candidate := range candidates {
		real := canonicalPath(candidate)
		if real == "" || !withinAny(canonicalRoots, real) {
			continue
		}
		if info, err := os.Stat(real); err == nil && info.Mode().IsRegular() {
			found = append(found, real)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return "", domain.E(domain.KindNotFound, "本地文件不在已配置的本地目录中，请重新扫描", fs.ErrNotExist)
	default:
		return "", domain.E(domain.KindConflict, "本地文件在多个目录中都存在，无法确定播放哪个，请检查本地源配置", nil)
	}
}

// LocalStream resolves an indexed local file for serving. A .strm file returns
// its validated wrapper URL as target with an empty path; any other file
// returns its absolute path with an empty target.
func (service *Service) LocalStream(ctx context.Context, fileID string) (path, target string, err error) {
	path, err = service.LocateLocalFile(ctx, fileID)
	if err != nil {
		return "", "", err
	}
	if !strings.EqualFold(filepath.Ext(path), ".strm") {
		return path, "", nil
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	target = firstNonBlankLine(string(body))
	parsed, parseErr := url.Parse(target)
	if target == "" || parseErr != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", "", domain.E(domain.KindInvalid, "本地 STRM 内容不是可播放的链接", nil)
	}
	return "", target, nil
}

// canonicalPath returns the absolute, symlink-resolved form of a path, or "" on
// error (for example a path that does not exist yet).
func canonicalPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}

func withinAny(roots []string, target string) bool {
	for _, root := range roots {
		rel, err := filepath.Rel(root, target)
		if err != nil || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		return true
	}
	return false
}

// startLocalPlayback exposes a local file through this server (see the
// /api/play-local route) instead of the cloud proxy session.
func (service *Service) startLocalPlayback(ctx context.Context, record *ent.File, resume *domain.WatchResume) (Playback, error) {
	if !domain.IsMedia(record.Name) {
		return Playback{}, domain.E(domain.KindNotFound, "视频已不在当前媒体目录中，请重新扫描", fs.ErrNotExist)
	}
	return Playback{
		FileID:  domain.FileReference(record.AccountID, record.FileID),
		Sources: []MediaSource{{Src: "/api/play-local/" + record.FileID, Type: service.localMediaType(ctx, record), Label: "原画"}},
		Source: domain.LibrarySource{
			AccountID: domain.LocalAccountID,
			Directory: domain.LibraryDirectory{ID: domain.LocalAccountID, Name: "本地目录"},
		},
		Resume: resume,
	}, nil
}

func (service *Service) localMediaType(ctx context.Context, record *ent.File) string {
	if strings.EqualFold(filepath.Ext(record.Name), ".m3u8") {
		return "application/x-mpegurl"
	}
	if strings.EqualFold(filepath.Ext(record.Name), ".strm") {
		if path, err := service.LocateLocalFile(ctx, record.FileID); err == nil {
			if body, err := os.ReadFile(path); err == nil && isHLSURL(firstNonBlankLine(string(body))) {
				return "application/x-mpegurl"
			}
		}
	}
	return "video/mp4"
}

func firstNonBlankLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func isHLSURL(target string) bool {
	parsed, err := url.Parse(target)
	if err != nil {
		return false
	}
	ext := strings.ToLower(filepath.Ext(parsed.Path))
	return ext == ".m3u8" || ext == ".m3u"
}
