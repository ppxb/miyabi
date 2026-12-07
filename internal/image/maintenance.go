package image

import (
	"context"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	thumbnailDirectoryName = "thumbnails"
	thumbnailTTL           = 7 * 24 * time.Hour
	thumbnailMaxBytes      = int64(512 << 20)
	thumbnailSweepInterval = time.Hour
)

type CacheStats struct {
	SizeBytes        int64 `json:"size_bytes"`
	EntryCount       int   `json:"entry_count"`
	UnusedSizeBytes  int64 `json:"unused_size_bytes"`
	UnusedEntryCount int   `json:"unused_entry_count"`
}

type cachedFile struct {
	name string
	url  string
	size int64
}

// Stats reports artwork cache usage. URL-derived thumbnails live in a separate
// namespace and are reclaimed by sweepThumbnails, not by reference tracking.
func (cache *Cache) Stats(ctx context.Context, retained map[string]bool) (CacheStats, error) {
	files, err := cache.files(ctx)
	if err != nil {
		return CacheStats{}, err
	}
	var stats CacheStats
	for _, file := range files {
		stats.SizeBytes += file.size
		stats.EntryCount++
		if !retained[file.url] {
			stats.UnusedSizeBytes += file.size
			stats.UnusedEntryCount++
		}
	}
	return stats, nil
}

// Prune removes only cache-owned artwork JPEG files. Thumbnails live in a
// subdirectory and are managed by sweepThumbnails. The caller must serialize
// the reference snapshot and pruning with artwork generation and publication.
func (cache *Cache) Prune(ctx context.Context, retained map[string]bool) error {
	files, err := cache.files(ctx)
	if err != nil {
		return err
	}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if retained[file.url] {
			continue
		}
		if err := os.Remove(filepath.Join(cache.directory, file.name)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove unused artwork: %w", err)
		}
	}
	return nil
}

// sweepThumbnails reclaims expired thumbnails and the oldest entries beyond the
// size cap. The throttle bounds directory scans to once per interval on the
// calling request goroutine.
func (cache *Cache) sweepThumbnails(now time.Time) {
	cache.sweepMu.Lock()
	elapsed := now.Sub(cache.sweptAt)
	if !cache.sweptAt.IsZero() && elapsed >= 0 && elapsed < thumbnailSweepInterval {
		cache.sweepMu.Unlock()
		return
	}
	cache.sweptAt = now
	cache.sweepMu.Unlock()
	if err := cache.pruneThumbnails(now, thumbnailTTL, thumbnailMaxBytes); err != nil {
		slog.Warn("prune thumbnail cache", "error", err)
		// Retry on the next write instead of waiting a full interval.
		cache.sweepMu.Lock()
		if cache.sweptAt.Equal(now) {
			cache.sweptAt = time.Time{}
		}
		cache.sweepMu.Unlock()
	}
}

func (cache *Cache) pruneThumbnails(now time.Time, ttl time.Duration, maxBytes int64) error {
	directory := cache.thumbnailDir()
	entries, err := os.ReadDir(directory)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read thumbnail cache: %w", err)
	}
	type candidate struct {
		name    string
		size    int64
		modTime time.Time
	}
	candidates := make([]candidate, 0, len(entries))
	var total int64
	for _, entry := range entries {
		key, found := strings.CutSuffix(entry.Name(), ".jpg")
		if !found || len(key) != 64 || entry.Type()&os.ModeType != 0 {
			continue
		}
		if _, err := hex.DecodeString(key); err != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if now.Sub(info.ModTime()) > ttl {
			if err := os.Remove(filepath.Join(directory, entry.Name())); err == nil || os.IsNotExist(err) {
				continue
			}
			// A locked or read-only file still occupies space; count it so the
			// capacity pass can retry it.
		}
		candidates = append(candidates, candidate{name: entry.Name(), size: info.Size(), modTime: info.ModTime()})
		total += info.Size()
	}
	if total <= maxBytes {
		return nil
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].modTime.Before(candidates[j].modTime) })
	for _, file := range candidates {
		if total <= maxBytes {
			break
		}
		if err := os.Remove(filepath.Join(directory, file.name)); err == nil || os.IsNotExist(err) {
			total -= file.size
		}
	}
	return nil
}

func (cache *Cache) files(ctx context.Context) ([]cachedFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(cache.directory)
	if err != nil {
		return nil, fmt.Errorf("read image cache: %w", err)
	}
	files := make([]cachedFile, 0, len(entries))
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := entry.Name()
		key, found := strings.CutSuffix(name, ".jpg")
		if !found || len(key) != 64 || entry.Type()&os.ModeType != 0 {
			continue
		}
		if _, err := hex.DecodeString(key); err != nil {
			continue
		}
		info, err := entry.Info()
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read cached image size: %w", err)
		}
		if info.Mode().IsRegular() {
			files = append(files, cachedFile{name: name, url: URLPrefix + key, size: info.Size()})
		}
	}
	return files, nil
}
