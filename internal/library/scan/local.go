package scan

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"entgo.io/ent/dialect/sql"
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
	mediaSeen := 0

	err = filepath.WalkDir(rootDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		result.FilesScanned++
		dir := filepath.Dir(path)
		group := dirs[dir]
		if group == nil {
			group = &dirGroup{}
			dirs[dir] = group
		}
		name := d.Name()
		info, infoErr := d.Info()
		if infoErr != nil {
			return nil
		}

		if domain.IsMedia(name) {
			mediaSeen++
			group.mediaFiles = append(group.mediaFiles, info)
		} else if strings.EqualFold(filepath.Ext(name), ".nfo") {
			group.nfoFiles = append(group.nfoFiles, path)
		} else if isImageFile(name) {
			group.imageFiles = append(group.imageFiles, path)
		} else if domain.IsSubtitle(name) {
			group.subFiles = append(group.subFiles, path)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk local directory %s: %w", rootDir, err)
	}

	batch := make([]localMedia, 0, localScanBatchSize)
	for dir, group := range dirs {
		if ctx.Err() != nil {
			return nil, ctx.Err()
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
				subPaths: findMatchingSubtitles(stem, group.subFiles),
			})
			if len(batch) == localScanBatchSize {
				if err := s.ingestBatch(ctx, rootDir, batch, result); err != nil {
					return nil, err
				}
				batch = batch[:0]
			}
		}
	}

	if len(batch) > 0 {
		if err := s.ingestBatch(ctx, rootDir, batch, result); err != nil {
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

// staleFileBatchSize bounds how many indexed paths are loaded per query, and
// staleStatWorkers bounds how many of them are checked on disk at once.
const (
	staleFileBatchSize = 256
	staleStatWorkers   = 8
)

// removeStaleLocalFiles deletes local file rows under rootDir whose path no
// longer exists, then removes movies left without any files. Local sources
// share one root, so the path scopes the delete to the scanned directory.
func (s *LocalScanner) removeStaleLocalFiles(ctx context.Context, rootDir string, mediaSeen int) (removedFiles, removedMovies int, err error) {
	prefix := strings.TrimSuffix(rootDir, string(filepath.Separator)) + string(filepath.Separator)
	indexed := file.And(
		file.AccountIDEQ(domain.LocalAccountID),
		file.RootIDEQ(domain.LocalAccountID),
		func(selector *sql.Selector) {
			selector.Where(sql.ExprP("substr("+selector.C(file.FieldPath)+", 1, length(?)) = ?", prefix, prefix))
		},
	)
	// Inspect the disk outside the write transaction: SQLite's writer lock is
	// taken up front, and slow volumes must not hold it while paths are checked.
	// Batches keep a large library from sitting in memory at once, and bounded
	// concurrency overlaps stat latency on slow or network volumes.
	var missing []int
	afterID := 0
	sem := make(chan struct{}, staleStatWorkers)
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
		fullBatch := len(records) == staleFileBatchSize

		absent := make([]bool, len(records))
		var group sync.WaitGroup
		for i, record := range records {
			group.Go(func() {
				sem <- struct{}{}
				defer func() { <-sem }()
				// A file that still exists is kept even when this walk could not
				// identify it, so a temporary NFO or stat failure cannot drop it.
				info, statErr := os.Stat(record.Path)
				absent[i] = os.IsNotExist(statErr) || statErr == nil && info.IsDir()
			})
		}
		group.Wait()
		for i, gone := range absent {
			if gone {
				missing = append(missing, records[i].ID)
			}
		}
		if err := ctx.Err(); err != nil {
			return 0, 0, err
		}
		if !fullBatch {
			break
		}
	}
	if len(missing) == 0 {
		return 0, 0, nil
	}
	if mediaSeen == 0 {
		// No media file anywhere in the walk usually means the volume is not
		// mounted; deleting every indexed file then would empty the library.
		return 0, 0, domain.E(domain.KindInvalid, "本地目录为空，已保留现有索引；请确认存储已挂载后重新扫描", nil)
	}
	err = ent.WithTx(ctx, s.db, func(tx *ent.Tx) error {
		movieIDs, err := tx.File.Query().Where(file.IDIn(missing...)).QueryMovie().IDs(ctx)
		if err != nil {
			return fmt.Errorf("find removed local movie files: %w", err)
		}
		removedFiles, err = tx.File.Delete().Where(file.IDIn(missing...)).Exec(ctx)
		if err != nil {
			return fmt.Errorf("remove missing local file indexes: %w", err)
		}
		codes, err := removeUnreferencedMovies(ctx, tx, movieIDs)
		if err != nil {
			return err
		}
		removedMovies = len(codes)
		return nil
	})
	return removedFiles, removedMovies, err
}

func isImageFile(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".jpg" || ext == ".jpeg" || ext == ".png" || ext == ".webp"
}

func findMatchingNFO(dir, stem, code string, nfoFiles []string) string {
	candidates := []string{filepath.Join(dir, stem+".nfo")}
	if code != "" {
		candidates = append(candidates, filepath.Join(dir, code+".nfo"))
	}
	candidates = append(candidates, filepath.Join(dir, "movie.nfo"))
	for _, cand := range candidates {
		for _, f := range nfoFiles {
			if strings.EqualFold(f, cand) {
				return f
			}
		}
	}
	if len(nfoFiles) == 1 {
		return nfoFiles[0]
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

func findMatchingArtwork(dir, stem string, imageFiles []string) (posterPath, fanartPath string) {
	posterNames := []string{
		"poster.jpg", "cover.jpg",
		stem + "-poster.jpg", stem + "-cover.jpg", stem + ".jpg",
		"poster.png", "cover.png",
		stem + "-poster.png", stem + "-cover.png", stem + ".png",
	}
	fanartNames := []string{
		"fanart.jpg", stem + "-fanart.jpg",
		"fanart.png", stem + "-fanart.png",
	}

	for _, name := range posterNames {
		target := filepath.Join(dir, name)
		for _, f := range imageFiles {
			if strings.EqualFold(f, target) {
				posterPath = f
				break
			}
		}
		if posterPath != "" {
			break
		}
	}

	for _, name := range fanartNames {
		target := filepath.Join(dir, name)
		for _, f := range imageFiles {
			if strings.EqualFold(f, target) {
				fanartPath = f
				break
			}
		}
		if fanartPath != "" {
			break
		}
	}
	return posterPath, fanartPath
}

// findMatchingSubtitles returns the subtitles named after a media file, such
// as IPX-123.zh-CN.srt for IPX-123.strm. A lone subtitle belongs to the lone
// media file in its directory.
func findMatchingSubtitles(stem string, subFiles []string) []string {
	var matches []string
	for _, f := range subFiles {
		if strings.HasPrefix(strings.ToLower(filepath.Base(f)), strings.ToLower(stem)+".") {
			matches = append(matches, f)
		}
	}
	if len(matches) == 0 && len(subFiles) == 1 {
		return subFiles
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
