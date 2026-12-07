package image

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCachePruneOnlyRemovesUnreferencedManagedImages(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	kept, unused := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for name, body := range map[string]string{
		kept + ".jpg": "keep", unused + ".jpg": "unused",
		"notes.txt": "not owned by the cache", "image-partial.tmp": "pending",
		strings.Repeat("z", 64) + ".jpg": "not a cache key",
	} {
		if err := os.WriteFile(filepath.Join(cache.directory, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	directory := filepath.Join(cache.directory, strings.Repeat("c", 64)+".jpg")
	if err := os.Mkdir(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "keep.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	retained := map[string]bool{URLPrefix + kept: true}
	stats, err := cache.Stats(t.Context(), retained)
	if err != nil || stats != (CacheStats{SizeBytes: 10, EntryCount: 2, UnusedSizeBytes: 6, UnusedEntryCount: 1}) {
		t.Fatalf("stats=%+v err=%v", stats, err)
	}
	for range 2 {
		if err := cache.Prune(t.Context(), retained); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(cache.directory, unused+".jpg")); !os.IsNotExist(err) {
		t.Fatalf("unused cache file still exists: %v", err)
	}
	for _, name := range []string{kept + ".jpg", "notes.txt", "image-partial.tmp", strings.Repeat("z", 64) + ".jpg", filepath.Join(filepath.Base(directory), "keep.txt")} {
		if _, err := os.Stat(filepath.Join(cache.directory, name)); err != nil {
			t.Fatalf("prune removed protected or unrelated file %q: %v", name, err)
		}
	}
	stats, err = cache.Stats(t.Context(), retained)
	if err != nil || stats != (CacheStats{SizeBytes: 4, EntryCount: 1}) {
		t.Fatalf("post-cleanup stats=%+v err=%v", stats, err)
	}
}

func TestCacheMaintenanceHonorsCancellationBeforeRemovingFiles(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(cache.directory, strings.Repeat("a", 64)+".jpg")
	if err := os.WriteFile(name, []byte("untouched"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := cache.Prune(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("prune error = %v", err)
	}
	if _, err := cache.Stats(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("stats error = %v", err)
	}
	if _, err := os.Stat(name); err != nil {
		t.Fatal(err)
	}
}

func TestCachePruneDoesNotFollowSymbolicLinks(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "outside.jpg")
	if err := os.WriteFile(target, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(cache.directory, strings.Repeat("a", 64)+".jpg")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symbolic links unavailable: %v", err)
	}
	if err := cache.Prune(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatalf("cache cleanup changed the symbolic link: %v", err)
	}
	if body, err := os.ReadFile(target); err != nil || string(body) != "outside" {
		t.Fatalf("cache cleanup changed a file outside the cache: %q %v", body, err)
	}
}

func TestCachePruneLeavesThumbnailsUntouched(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key := ThumbnailKey("https://cdn.example/cover.png", 80)
	if err := cache.writeThumbnail(key, []byte("thumbnail")); err != nil {
		t.Fatal(err)
	}
	if err := cache.Prune(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if body, err := cache.readThumbnail(key); err != nil || string(body) != "thumbnail" {
		t.Fatalf("prune removed thumbnail: %q %v", body, err)
	}
	stats, err := cache.Stats(t.Context(), nil)
	if err != nil || stats != (CacheStats{}) {
		t.Fatalf("stats counted thumbnails: %+v %v", stats, err)
	}
}

func TestCacheThumbnailSweepExpiresOldEntries(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	oldKey, freshKey := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, key := range []string{oldKey, freshKey} {
		if err := cache.writeThumbnail(key, []byte("thumb")); err != nil {
			t.Fatal(err)
		}
	}
	oldName, err := cache.thumbnailPath(oldKey)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(oldName, old, old); err != nil {
		t.Fatal(err)
	}
	if err := cache.pruneThumbnails(time.Now(), time.Hour, 1<<20); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.readThumbnail(oldKey); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired thumbnail retained: %v", err)
	}
	if _, err := cache.readThumbnail(freshKey); err != nil {
		t.Fatalf("fresh thumbnail removed: %v", err)
	}
}

func TestCacheThumbnailSweepIsThrottled(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key := strings.Repeat("a", 64)
	old := time.Now().Add(-8 * 24 * time.Hour)
	if err := cache.writeThumbnail(key, []byte("thumb")); err != nil {
		t.Fatal(err)
	}
	name, err := cache.thumbnailPath(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(name, old, old); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	cache.sweepThumbnails(now)
	if _, err := cache.readThumbnail(key); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("first sweep kept expired thumbnail: %v", err)
	}

	if err := cache.writeThumbnail(key, []byte("thumb")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(name, old, old); err != nil {
		t.Fatal(err)
	}
	cache.sweepThumbnails(now.Add(30 * time.Minute))
	if _, err := cache.readThumbnail(key); err != nil {
		t.Fatalf("throttled sweep removed thumbnail: %v", err)
	}
	cache.sweepThumbnails(now.Add(2 * time.Hour))
	if _, err := cache.readThumbnail(key); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("due sweep kept expired thumbnail: %v", err)
	}
}

func TestCacheThumbnailSweepEnforcesSizeCap(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)}
	for _, key := range keys {
		if err := cache.writeThumbnail(key, []byte("0123456789")); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	for i, key := range keys {
		name, err := cache.thumbnailPath(key)
		if err != nil {
			t.Fatal(err)
		}
		modTime := now.Add(time.Duration(i-len(keys)) * time.Hour)
		if err := os.Chtimes(name, modTime, modTime); err != nil {
			t.Fatal(err)
		}
	}
	if err := cache.pruneThumbnails(now, 24*time.Hour, 25); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.readThumbnail(keys[0]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("oldest thumbnail retained: %v", err)
	}
	for _, key := range keys[1:] {
		if _, err := cache.readThumbnail(key); err != nil {
			t.Fatalf("newer thumbnail removed: %v", err)
		}
	}
}
