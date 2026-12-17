package scan

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	subtitlemeta "github.com/ppxb/miyabi/internal/domain/subtitle"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/ent/subtitle"
	"github.com/ppxb/miyabi/internal/export"
	mediaimage "github.com/ppxb/miyabi/internal/image"
	"github.com/ppxb/miyabi/internal/nfo"
)

// LocalScanProgress is a snapshot delivered to a LocalScanObserver while a
// local scan runs.
type LocalScanProgress struct {
	CurrentPath  string
	FilesScanned int
	MediaFiles   int
	MoviesAdded  int
	NFORead      int
}

// LocalScanObserver is called at directory and ingest batch boundaries.
// Returning an error stops the scan and propagates that error to the caller.
type LocalScanObserver func(context.Context, LocalScanProgress) error

const localCheckpointFiles = 250

// LocalScanResult summarizes the outcome of a local directory scan.
type LocalScanResult struct {
	FilesScanned    int   `json:"files_scanned"`
	MediaFiles      int   `json:"media_files"`
	MoviesAdded     int   `json:"movies_added"`
	NFORead         int   `json:"nfo_read"`
	RemovedFiles    int   `json:"removed_files"`
	RemovedMovies   int   `json:"removed_movies"`
	PendingMovieIDs []int `json:"-"`
	pending         map[int]struct{}
}

func (r *LocalScanResult) addPending(movieID int) {
	if r.pending == nil {
		r.pending = make(map[int]struct{})
	}
	r.pending[movieID] = struct{}{}
}

// LocalScanner scans a local directory structure containing .strm and video files.
type LocalScanner struct {
	db       *ent.Client
	images   *mediaimage.Cache
	notifier export.MediaNotifier
}

// NewLocalScanner creates a new LocalScanner.
func NewLocalScanner(db *ent.Client, images *mediaimage.Cache) *LocalScanner {
	return &LocalScanner{
		db:     db,
		images: images,
	}
}

// SetMediaNotifier sets the notification handler for discovered media folders.
func (s *LocalScanner) SetMediaNotifier(notifier export.MediaNotifier) {
	s.notifier = notifier
}

type dirGroup struct {
	mediaFiles []fs.FileInfo
	nfoFiles   []string
	imageFiles []string
	subFiles   []string
}

// Scan walks rootDir and imports any found media (.strm, .mp4, etc.) into the
// SQLite database. Indexed files that no longer exist under rootDir are
// removed once the walk completes, so files deleted from disk leave the library.
func (s *LocalScanner) Scan(ctx context.Context, rootDir string) (*LocalScanResult, error) {
	return s.ScanWithObserver(ctx, rootDir, nil)
}

// ScanWithObserver is Scan with an optional progress/pause observer invoked at
// directory and ingest batch boundaries.
func (s *LocalScanner) ScanWithObserver(ctx context.Context, rootDir string, observe LocalScanObserver) (*LocalScanResult, error) {
	rootDir, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, fmt.Errorf("resolve local directory: %w", err)
	}
	stat, err := os.Stat(rootDir)
	if err != nil {
		return nil, fmt.Errorf("stat local directory %s: %w", rootDir, err)
	}
	if !stat.IsDir() {
		return nil, fmt.Errorf("local path %s is not a directory", rootDir)
	}

	result := &LocalScanResult{}
	dirs := make(map[string]*dirGroup)
	mediaSeen := make(map[string]bool)

	err = filepath.WalkDir(rootDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			return s.notifyProgress(ctx, observe, result, path)
		}
		result.FilesScanned++
		dir := filepath.Dir(path)
		group := dirs[dir]
		if group == nil {
			group = &dirGroup{}
			dirs[dir] = group
		}
		name := d.Name()
		switch {
		case domain.IsSTRM(name):
			info, infoErr := d.Info()
			if infoErr != nil {
				return infoErr
			}
			mediaSeen[path] = true
			group.mediaFiles = append(group.mediaFiles, info)
		case domain.IsVideo(name):
			info, infoErr := d.Info()
			if infoErr != nil {
				return infoErr
			}
			if info.Size() >= domain.MinVideoSize {
				mediaSeen[path] = true
				group.mediaFiles = append(group.mediaFiles, info)
			}
		case strings.EqualFold(filepath.Ext(name), ".nfo"):
			group.nfoFiles = append(group.nfoFiles, path)
		case isImageFile(name):
			group.imageFiles = append(group.imageFiles, path)
		case domain.IsSubtitle(name):
			group.subFiles = append(group.subFiles, path)
		}
		if result.FilesScanned%localCheckpointFiles == 0 {
			return s.notifyProgress(ctx, observe, result, path)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk local directory %s: %w", rootDir, err)
	}

	if err := s.migrateLocalRoot(ctx, rootDir); err != nil {
		return nil, err
	}
	batch := make([]localMedia, 0, localScanBatchSize)
	batchPath := rootDir
	for dir, group := range dirs {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err := s.notifyProgress(ctx, observe, result, dir); err != nil {
			return nil, err
		}
		if len(group.mediaFiles) == 0 {
			continue
		}
		for _, media := range group.mediaFiles {
			mediaPath := filepath.Join(dir, media.Name())
			stem := strings.TrimSuffix(media.Name(), filepath.Ext(media.Name()))

			code, ok := codeid.Parse(media.Name())
			if !ok || code == "" {
				code, ok = codeid.Parse(filepath.Base(dir))
			}
			nfoPath := findMatchingNFO(dir, stem, code, group.nfoFiles)
			// A local-NFO library may keep the catalogue number only inside the
			// NFO when neither the file nor its folder names it. Fall back to the
			// matched NFO's code so those movies are not silently skipped.
			if (!ok || code == "") && nfoPath != "" {
				if docCode, err := readNFOCode(nfoPath); err == nil && docCode != "" {
					code, ok = docCode, true
				}
			}
			if !ok || code == "" {
				continue
			}
			result.MediaFiles++

			posterPath, fanartPath := findMatchingArtwork(dir, stem, group.imageFiles)
			batch = append(batch, localMedia{
				path: mediaPath, name: media.Name(), size: media.Size(), code: code,
				nfoPath:    nfoPath,
				posterPath: posterPath, fanartPath: fanartPath,
				subPaths: findMatchingSubtitles(stem, code, group.subFiles),
			})
			batchPath = dir
			if len(batch) == localScanBatchSize {
				if err := s.ingestReportedBatch(ctx, rootDir, batch, result, observe, batchPath); err != nil {
					return nil, err
				}
				batch = batch[:0]
			}
		}
	}

	if len(batch) > 0 {
		if err := s.ingestReportedBatch(ctx, rootDir, batch, result, observe, batchPath); err != nil {
			return nil, err
		}
	}
	removedFiles, removedMovies, err := s.removeStaleLocalFiles(ctx, rootDir, mediaSeen)
	if err != nil {
		return nil, err
	}
	result.RemovedFiles, result.RemovedMovies = removedFiles, removedMovies
	// Publish the deduplicated IDs in a stable order: directories are visited
	// through a map, so the insertion order is not deterministic.
	result.PendingMovieIDs = make([]int, 0, len(result.pending))
	for movieID := range result.pending {
		result.PendingMovieIDs = append(result.PendingMovieIDs, movieID)
	}
	slices.Sort(result.PendingMovieIDs)
	return result, nil
}

func (s *LocalScanner) notifyProgress(ctx context.Context, observe LocalScanObserver, result *LocalScanResult, currentPath string) error {
	if observe == nil {
		return nil
	}
	return observe(ctx, LocalScanProgress{
		CurrentPath:  currentPath,
		FilesScanned: result.FilesScanned,
		MediaFiles:   result.MediaFiles,
		MoviesAdded:  result.MoviesAdded,
		NFORead:      result.NFORead,
	})
}

func (s *LocalScanner) ingestReportedBatch(ctx context.Context, rootDir string, batch []localMedia, result *LocalScanResult, observe LocalScanObserver, currentPath string) error {
	if err := s.notifyProgress(ctx, observe, result, currentPath); err != nil {
		return err
	}
	if err := s.ingestBatch(ctx, rootDir, batch, result); err != nil {
		return err
	}
	return s.notifyProgress(ctx, observe, result, currentPath)
}

func (s *LocalScanner) migrateLocalRoot(ctx context.Context, rootDir string) error {
	base := strings.TrimSuffix(rootDir, string(filepath.Separator))
	return s.db.File.Update().Where(
		file.AccountIDEQ(domain.LocalAccountID), file.RootIDEQ(domain.LocalAccountID),
		file.PathGTE(base+string(filepath.Separator)), file.PathLT(base+string(filepath.Separator+1)),
	).SetRootID(rootDir).Exec(ctx)
}

const staleFileBatchSize = 500

func (s *LocalScanner) removeStaleLocalFiles(ctx context.Context, rootDir string, mediaSeen map[string]bool) (removedFiles, removedMovies int, err error) {
	indexed := file.And(file.AccountIDEQ(domain.LocalAccountID), file.RootIDEQ(rootDir))
	var missing []int
	afterID := 0
	for {
		records, err := s.db.File.Query().
			Where(indexed, file.IDGT(afterID)).
			Order(ent.Asc(file.FieldID)).
			Limit(staleFileBatchSize).
			Select(file.FieldID, file.FieldPath).
			All(ctx)
		if err != nil {
			return 0, 0, fmt.Errorf("find local files under %s: %w", rootDir, err)
		}
		if len(records) == 0 {
			break
		}
		afterID = records[len(records)-1].ID
		for _, record := range records {
			if !mediaSeen[record.Path] {
				missing = append(missing, record.ID)
			}
		}
		if len(records) < staleFileBatchSize {
			break
		}
	}
	if len(missing) == 0 {
		return 0, 0, nil
	}
	if len(mediaSeen) == 0 {
		// No media file anywhere in the walk usually means the volume is not
		// mounted; deleting every indexed file then would empty the library.
		return 0, 0, domain.E(domain.KindInvalid, "本地目录为空，已保留现有索引；请确认存储已挂载后重新扫描", nil)
	}
	err = ent.WithTx(ctx, s.db, func(tx *ent.Tx) error {
		for batch := range slices.Chunk(missing, staleFileBatchSize) {
			stale := file.And(indexed, file.IDIn(batch...))
			movieIDs, err := tx.File.Query().Where(stale).QueryMovie().IDs(ctx)
			if err != nil {
				return fmt.Errorf("find removed local movie files: %w", err)
			}
			count, err := tx.File.Delete().Where(stale).Exec(ctx)
			if err != nil {
				return fmt.Errorf("remove missing local file indexes: %w", err)
			}
			codes, _, err := removeUnreferencedMovies(ctx, tx, movieIDs)
			if err != nil {
				return err
			}
			removedFiles += count
			removedMovies += len(codes)
		}
		return nil
	})
	return removedFiles, removedMovies, err
}

var imageExtensions = map[string]bool{
	".jpg":  true,
	".jpeg": true,
	".png":  true,
	".webp": true,
}

func isImageFile(name string) bool {
	return imageExtensions[strings.ToLower(filepath.Ext(name))]
}

// findMatchingNFO returns the NFO named after the media file stem or its
// catalogue number. Without an exact match the media is treated as having no
// NFO and is scraped normally instead of guessing ownership.
func findMatchingNFO(dir, stem, code string, nfoFiles []string) string {
	candidates := []string{filepath.Join(dir, stem+".nfo")}
	if code != "" {
		candidates = append(candidates, filepath.Join(dir, code+".nfo"))
	}
	for _, cand := range candidates {
		for _, f := range nfoFiles {
			if strings.EqualFold(f, cand) {
				return f
			}
		}
	}
	return ""
}

// readNFOCode returns the normalized catalogue number stored inside an NFO file.
func readNFOCode(path string) (string, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	doc, err := nfo.Decode(body)
	if err != nil {
		return "", err
	}
	return codeid.Normalize(doc.Code), nil
}

func artworkCandidateNames(bases []string) []string {
	names := make([]string, 0, len(bases)*4)
	for _, extensions := range [][]string{{".jpg", ".jpeg"}, {".png", ".webp"}} {
		for _, base := range bases {
			for _, extension := range extensions {
				names = append(names, base+extension)
			}
		}
	}
	return names
}

func findMatchingArtwork(dir, stem string, imageFiles []string) (posterPath, fanartPath string) {
	posterNames := artworkCandidateNames([]string{
		"poster", "cover", stem + "-poster", stem + "-cover", stem,
	})
	fanartNames := artworkCandidateNames([]string{
		"fanart", stem + "-fanart",
	})
	present := make(map[string]string, len(imageFiles))
	for _, path := range imageFiles {
		present[strings.ToLower(path)] = path
	}
	find := func(names []string) string {
		for _, name := range names {
			if path, ok := present[strings.ToLower(filepath.Join(dir, name))]; ok {
				return path
			}
		}
		return ""
	}
	return find(posterNames), find(fanartNames)
}

// findMatchingSubtitles returns the subtitles named after a media file stem
// or catalogue number, such as IPX-123.zh-CN.srt for IPX-123.strm or
// ABP-001.srt for ABP-001-title.mp4. Without an exact prefix match nothing is
// attached, so a shared directory never hands one movie another movie's file.
func findMatchingSubtitles(stem, code string, subFiles []string) []string {
	var matches []string
	for _, f := range subFiles {
		base := strings.ToLower(filepath.Base(f))
		if strings.HasPrefix(base, strings.ToLower(stem)+".") ||
			code != "" && strings.HasPrefix(base, strings.ToLower(code)+".") {
			matches = append(matches, f)
		}
	}
	return matches
}

// localSubtitleIndex answers indexLocalSubtitle's duplicate checks from one
// query per batch. Rows created by the same transaction are added as they
// appear, so later files in the batch still see them.
type localSubtitleIndex struct {
	paths  map[localSubtitlePath]bool
	tracks map[localSubtitleTrack]bool
}

type localSubtitlePath struct {
	movieID int
	path    string
}

type localSubtitleTrack struct {
	movieID  int
	language string
	version  string
	format   string
}

func loadLocalSubtitleIndex(ctx context.Context, tx *ent.Tx, movieIDs []int) (*localSubtitleIndex, error) {
	index := &localSubtitleIndex{
		paths:  make(map[localSubtitlePath]bool),
		tracks: make(map[localSubtitleTrack]bool),
	}
	if len(movieIDs) == 0 {
		return index, nil
	}
	records, err := tx.Subtitle.Query().Where(subtitle.MovieIDIn(movieIDs...)).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("load local subtitles: %w", err)
	}
	for _, record := range records {
		index.paths[localSubtitlePath{record.MovieID, record.StoragePath}] = true
		if record.SourceURL != "" {
			index.tracks[localSubtitleTrack{record.MovieID, record.Language, record.VersionTag, record.Format}] = true
		}
	}
	return index, nil
}

// indexLocalSubtitle records a subtitle already beside a local .strm. A copy
// exported for a downloaded track of the same kind is not a second track.
func indexLocalSubtitle(ctx context.Context, tx *ent.Tx, index *localSubtitleIndex, movieID int, subPath string) error {
	name := filepath.Base(subPath)
	format := subtitlemeta.Format(filepath.Ext(name))
	if format == "" {
		return nil
	}
	language := string(subtitlemeta.DetectLanguage(name, ""))
	version := string(subtitlemeta.DetectVersion(name))
	pathKey := localSubtitlePath{movieID, subPath}
	trackKey := localSubtitleTrack{movieID, language, version, format}
	if index.paths[pathKey] || index.tracks[trackKey] {
		return nil
	}
	if err := tx.Subtitle.Create().SetMovieID(movieID).SetName(name).SetFormat(format).
		SetLanguage(language).SetVersionTag(version).
		SetSource("local").SetStoragePath(subPath).Exec(ctx); err != nil {
		return err
	}
	index.paths[pathKey] = true
	return nil
}
