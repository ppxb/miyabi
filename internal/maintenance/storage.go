package maintenance

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Storage category identifiers shared with the settings diagnostics page.
const (
	StorageDatabase   = "database"
	StorageArtwork    = "artwork"
	StorageThumbnails = "thumbnails"
	StorageLogs       = "logs"
	StorageSubtitles  = "subtitles"
	StorageActors     = "actors"
	StorageEmby       = "emby"
	StorageOther      = "other"
)

var storageKinds = []string{
	StorageDatabase, StorageArtwork, StorageThumbnails, StorageLogs,
	StorageSubtitles, StorageActors, StorageEmby, StorageOther,
}

// StorageCategory describes one app-owned area under the data directory.
type StorageCategory struct {
	Kind      string `json:"kind"`
	SizeBytes int64  `json:"size_bytes"`
	FileCount int    `json:"file_count"`
}

// StorageUsage breaks the data directory down by app-owned area.
type StorageUsage struct {
	TotalSizeBytes int64             `json:"total_size_bytes"`
	FileCount      int               `json:"file_count"`
	ImageCount     int               `json:"image_count"`
	NFOCount       int               `json:"nfo_count"`
	SubtitleCount  int               `json:"subtitle_count"`
	Categories     []StorageCategory `json:"categories"`
}

// scanStorage partitions the data directory into app-owned areas without
// following symlinks. Unrecognized entries are counted under "other" so the
// total always covers the whole directory.
func (service *Service) scanStorage(ctx context.Context) (StorageUsage, error) {
	categories := make([]StorageCategory, len(storageKinds))
	index := make(map[string]int, len(storageKinds))
	for i, kind := range storageKinds {
		categories[i] = StorageCategory{Kind: kind}
		index[kind] = i
	}
	add := func(kind string, size int64, files int) {
		category := &categories[index[kind]]
		category.SizeBytes += size
		category.FileCount += files
	}
	var images, nfos, subtitles int
	addFile := func(kind, path string) {
		// Lstat instead of DirEntry.Info: Windows directory-entry metadata can
		// report stale sizes for open SQLite WAL/log files.
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			return
		}
		add(kind, info.Size(), 1)
		switch strings.ToLower(filepath.Ext(path)) {
		case ".jpg", ".jpeg", ".png", ".webp":
			images++
		case ".nfo":
			nfos++
		case ".srt", ".vtt", ".ass", ".ssa":
			subtitles++
		}
	}
	walk := func(kind, root string, images bool) error {
		return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				return nil
			}
			target := kind
			if images {
				rel, relErr := filepath.Rel(root, path)
				if relErr != nil {
					return relErr
				}
				if strings.SplitN(filepath.ToSlash(rel), "/", 2)[0] == "thumbnails" {
					target = StorageThumbnails
				}
			}
			addFile(target, path)
			return nil
		})
	}

	entries, err := os.ReadDir(service.directory)
	if err != nil {
		return StorageUsage{}, fmt.Errorf("read data directory: %w", err)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return StorageUsage{}, err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		name := entry.Name()
		path := filepath.Join(service.directory, name)
		switch {
		case name == "miyabi.db" || name == "miyabi.db-wal" || name == "miyabi.db-shm":
			addFile(StorageDatabase, path)
		case name == "images" && entry.IsDir():
			if err := walk(StorageArtwork, path, true); err != nil {
				return StorageUsage{}, fmt.Errorf("scan image cache: %w", err)
			}
		case name == "subtitles" && entry.IsDir():
			if err := walk(StorageSubtitles, path, false); err != nil {
				return StorageUsage{}, fmt.Errorf("scan subtitle cache: %w", err)
			}
		case name == "actors" && entry.IsDir():
			if err := walk(StorageActors, path, false); err != nil {
				return StorageUsage{}, fmt.Errorf("scan actor cache: %w", err)
			}
		case name == "gfriends_tree.json" && !entry.IsDir():
			addFile(StorageActors, path)
		case name == "emby" && entry.IsDir():
			if err := walk(StorageEmby, path, false); err != nil {
				return StorageUsage{}, fmt.Errorf("scan emby directory: %w", err)
			}
		case name == "miyabi.log" || strings.HasPrefix(name, "miyabi.log."):
			addFile(StorageLogs, path)
		case entry.IsDir():
			if err := walk(StorageOther, path, false); err != nil {
				return StorageUsage{}, fmt.Errorf("scan data directory entry %s: %w", name, err)
			}
		default:
			addFile(StorageOther, path)
		}
	}

	usage := StorageUsage{
		ImageCount:    images,
		NFOCount:      nfos,
		SubtitleCount: subtitles,
		Categories:    categories,
	}
	for _, category := range categories {
		usage.TotalSizeBytes += category.SizeBytes
		usage.FileCount += category.FileCount
	}
	return usage, nil
}
