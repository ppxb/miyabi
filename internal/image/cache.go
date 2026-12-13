package image

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	stdimage "image"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/disintegration/imaging"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/syncx"
	_ "golang.org/x/image/webp" // Register WebP decoding for covers and NFO artwork.
	"golang.org/x/sync/singleflight"
)

const URLPrefix = "/api/library/artwork/"

const (
	negativeCacheTTL   = 30 * time.Second
	negativeCacheLimit = 256
)

// Cache instances sharing a destination also share its in-flight write.
var imageWrites singleflight.Group

type Cache struct {
	directory  string
	artwork    syncx.ContextRWLock
	fetches    singleflight.Group
	negativeMu sync.Mutex
	negative   map[string]negativeEntry
}

type negativeEntry struct {
	err     error
	expires time.Time
}

// Hold the shared artwork lock from cache writes through the commit of their
// database references so concurrent scrapes, reconciles and local imports do
// not serialize each other. Pruning takes the exclusive lock via TryLockArtwork.
func (cache *Cache) RLockArtwork(ctx context.Context) error { return cache.artwork.RLock(ctx) }
func (cache *Cache) RUnlockArtwork()                        { cache.artwork.RUnlock() }
func (cache *Cache) TryLockArtwork() bool                   { return cache.artwork.TryLock() }
func (cache *Cache) UnlockArtwork()                         { cache.artwork.Unlock() }

type Artwork struct {
	Poster    string `json:"poster"`
	Fanart    string `json:"fanart"`
	Thumbnail string `json:"thumbnail"`
}

func NewCache(dataDir string) (*Cache, error) {
	directory := filepath.Join(dataDir, "images")
	// Thumbnails are URL-derived and disposable, so they live in their own
	// namespace that the artwork reference prune never scans.
	if err := os.MkdirAll(filepath.Join(directory, thumbnailDirectoryName), 0o755); err != nil {
		return nil, fmt.Errorf("create image cache: %w", err)
	}
	return &Cache{directory: directory}, nil
}

func (cache *Cache) FromCover(body []byte, layout domain.CoverLayout) (Artwork, error) {
	cover, err := imaging.Decode(bytes.NewReader(body), imaging.AutoOrientation(true))
	if err != nil {
		return Artwork{}, fmt.Errorf("decode cover image: %w", err)
	}
	return cache.FromDecodedCover(cover, layout)
}

// FromDecodedCover crops a poster from an already oriented cover.
func (cache *Cache) FromDecodedCover(cover stdimage.Image, layout domain.CoverLayout) (Artwork, error) {
	poster, err := cropPoster(cover, layout)
	if err != nil {
		return Artwork{}, err
	}
	return cache.saveArtwork(poster, cover)
}

// FromDecodedPoster uses the authored image for both artwork roles.
func (cache *Cache) FromDecodedPoster(poster stdimage.Image, original []byte) (Artwork, error) {
	url, err := cache.saveSource(poster, original)
	if err != nil {
		return Artwork{}, err
	}
	thumbnail, err := cache.save(imaging.Resize(poster, 480, 0, imaging.Lanczos))
	return Artwork{Poster: url, Fanart: url, Thumbnail: thumbnail}, err
}

// RecropPoster upgrades a generated poster from the cached full cover, keeping
// the original fanart and thumbnail bytes and URLs intact.
func (cache *Cache) RecropPoster(artwork Artwork, layout domain.CoverLayout) (Artwork, error) {
	body, err := cache.ReadURL(artwork.Fanart)
	if err != nil {
		return Artwork{}, fmt.Errorf("read cover for poster: %w", err)
	}
	cover, err := imaging.Decode(bytes.NewReader(body), imaging.AutoOrientation(true))
	if err != nil {
		return Artwork{}, fmt.Errorf("decode cover for poster: %w", err)
	}
	poster, err := cropPoster(cover, layout)
	if err != nil {
		return Artwork{}, err
	}
	artwork.Poster, err = cache.save(poster)
	return artwork, err
}

func (cache *Cache) Restore(poster, fanart []byte) (Artwork, error) {
	posterImage, err := imaging.Decode(bytes.NewReader(poster), imaging.AutoOrientation(true))
	if err != nil {
		return Artwork{}, fmt.Errorf("decode NFO poster: %w", err)
	}
	if bytes.Equal(poster, fanart) {
		return cache.FromDecodedPoster(posterImage, poster)
	}
	fanartImage, err := imaging.Decode(bytes.NewReader(fanart), imaging.AutoOrientation(true))
	if err != nil {
		return Artwork{}, fmt.Errorf("decode NFO fanart: %w", err)
	}
	return cache.saveRestored(posterImage, fanartImage, poster, fanart)
}

// saveRestored keeps an already valid JPEG byte-for-byte instead of re-encoding
// it, so importing a Miyabi export stays lossless and idempotent. Other formats
// are converted to JPEG from the decoded image.
func (cache *Cache) saveRestored(poster, fanart stdimage.Image, posterBody, fanartBody []byte) (Artwork, error) {
	var artwork Artwork
	var err error
	artwork.Poster, err = cache.saveSource(poster, posterBody)
	if err != nil {
		return Artwork{}, err
	}
	artwork.Fanart, err = cache.saveSource(fanart, fanartBody)
	if err != nil {
		return Artwork{}, err
	}
	artwork.Thumbnail, err = cache.save(imaging.Resize(fanart, 480, 0, imaging.Lanczos))
	return artwork, err
}

func (cache *Cache) saveSource(source stdimage.Image, original []byte) (string, error) {
	if isJPEG(original) {
		return cache.saveBytes(original)
	}
	return cache.save(source)
}

func isJPEG(body []byte) bool {
	_, format, err := stdimage.DecodeConfig(bytes.NewReader(body))
	return err == nil && format == "jpeg"
}

func (cache *Cache) saveArtwork(poster, fanart stdimage.Image) (Artwork, error) {
	var artwork Artwork
	var err error
	artwork.Poster, err = cache.save(poster)
	if err != nil {
		return Artwork{}, err
	}
	artwork.Fanart, err = cache.save(fanart)
	if err != nil {
		return Artwork{}, err
	}
	artwork.Thumbnail, err = cache.save(imaging.Resize(fanart, 480, 0, imaging.Lanczos))
	return artwork, err
}

func (cache *Cache) save(source stdimage.Image) (string, error) {
	var buffer bytes.Buffer
	if err := imaging.Encode(&buffer, source, imaging.JPEG, imaging.JPEGQuality(90)); err != nil {
		return "", fmt.Errorf("encode cached image: %w", err)
	}
	return cache.saveBytes(buffer.Bytes())
}

func (cache *Cache) saveBytes(body []byte) (string, error) {
	sum := sha256.Sum256(body)
	key := hex.EncodeToString(sum[:])
	destination, err := filepath.Abs(filepath.Join(cache.directory, key+".jpg"))
	if err != nil {
		return "", err
	}
	_, err, _ = imageWrites.Do(destination, func() (any, error) {
		return nil, cache.write(destination, body)
	})
	if err != nil {
		return "", err
	}
	return URLPrefix + key, nil
}

func (cache *Cache) write(destination string, body []byte) error {
	if info, err := os.Stat(destination); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("cached image is not a regular file")
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	temporary, err := os.CreateTemp(cache.directory, "image-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	_, writeErr := temporary.Write(body)
	closeErr := temporary.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := publishImage(temporary.Name(), destination, body); err != nil {
		return fmt.Errorf("store image cache: %w", err)
	}
	return nil
}

func publishImage(temporary, destination string, body []byte) error {
	err := os.Rename(temporary, destination)
	if err == nil {
		return nil
	}
	// Concurrent writers can fail to replace the same file on Windows. Accept
	// another writer's result only when it contains the complete expected image.
	if info, statErr := os.Stat(destination); statErr == nil && info.Mode().IsRegular() && info.Size() == int64(len(body)) {
		if saved, readErr := os.ReadFile(destination); readErr == nil && bytes.Equal(saved, body) {
			return nil
		}
	}
	return err
}

func (cache *Cache) Read(key string) ([]byte, error) {
	name, err := cache.filePath(key)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(name)
}

// FetchMedia loads the original bytes for a remote image URL.
type FetchMedia func(context.Context, string) (domain.Media, error)

// Thumbnail serves source resized to width, reading and writing the thumbnail
// cache around the fetch. Concurrent requests for the same source and width
// share one fetch. Cache write failures are logged and do not fail the
// response. Originals are cached too when no resize is needed.
func (cache *Cache) Thumbnail(ctx context.Context, source string, width int, fetch FetchMedia) (domain.Media, error) {
	key := ThumbnailKey(source, width)
	if body, err := cache.readThumbnail(key); err == nil {
		return cachedMedia(body), nil
	}
	if err := cache.negativeHit(key); err != nil {
		return domain.Media{}, err
	}
	value, err, _ := cache.fetches.Do(key, func() (any, error) {
		// Another request may have filled the cache between the lookup and Do.
		if body, err := cache.readThumbnail(key); err == nil {
			return cachedMedia(body), nil
		}
		// A caller that leaves must not cancel the fetch shared by other callers.
		media, err := fetch(context.WithoutCancel(ctx), source)
		if err != nil {
			cache.rememberFailure(key, err)
			return domain.Media{}, err
		}
		return cache.storeThumbnail(ctx, width, key, media), nil
	})
	if err != nil {
		return domain.Media{}, err
	}
	return value.(domain.Media), nil
}

func (cache *Cache) storeThumbnail(ctx context.Context, width int, key string, media domain.Media) domain.Media {
	body, resized, cacheable := Thumbnail(media.Body, width)
	if !cacheable {
		return media
	}
	if resized {
		media.Body, media.ContentType = body, "image/jpeg"
	}
	if err := cache.writeThumbnail(key, media.Body); err != nil {
		slog.WarnContext(ctx, "write thumbnail cache", "error", err)
	}
	// Reclaiming expired thumbnails scans the whole directory, so a periodic
	// task runs it instead of the request goroutine.
	return media
}

func cachedMedia(body []byte) domain.Media {
	return domain.Media{Body: body, ContentType: http.DetectContentType(body)}
}

func (cache *Cache) negativeHit(key string) error {
	cache.negativeMu.Lock()
	defer cache.negativeMu.Unlock()
	entry, ok := cache.negative[key]
	if !ok {
		return nil
	}
	if time.Now().Before(entry.expires) {
		return entry.err
	}
	delete(cache.negative, key)
	return nil
}

// rememberFailure keeps short-lived 404/502 responses from repeatedly reaching
// the provider. Other errors may be transient and are retried immediately.
func (cache *Cache) rememberFailure(key string, err error) {
	kind := domain.KindOf(err)
	if kind != domain.KindNotFound && kind != domain.KindUpstream {
		return
	}
	now := time.Now()
	cache.negativeMu.Lock()
	defer cache.negativeMu.Unlock()
	if cache.negative == nil {
		cache.negative = make(map[string]negativeEntry, negativeCacheLimit)
	}
	for existing, entry := range cache.negative {
		if !now.Before(entry.expires) {
			delete(cache.negative, existing)
		}
	}
	if len(cache.negative) >= negativeCacheLimit {
		return
	}
	cache.negative[key] = negativeEntry{err: err, expires: now.Add(negativeCacheTTL)}
}

// ThumbnailKey derives the cache key of a proxied image thumbnail. The version
// prefix lets a change in resize output invalidate existing entries.
func ThumbnailKey(source string, width int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("thumbnail:v1:%d:%s", width, source)))
	return hex.EncodeToString(sum[:])
}

// readThumbnail loads a resized image from the thumbnail namespace.
func (cache *Cache) readThumbnail(key string) ([]byte, error) {
	name, err := cache.thumbnailPath(key)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(name)
}

// writeThumbnail stores a resized image in the thumbnail namespace. Thumbnail
// keys are URL-derived, so TTL/capacity reclaims them instead of artwork
// reference pruning.
func (cache *Cache) writeThumbnail(key string, body []byte) error {
	destination, err := cache.thumbnailPath(key)
	if err != nil {
		return err
	}
	_, err, _ = imageWrites.Do(destination, func() (any, error) {
		return nil, cache.write(destination, body)
	})
	return err
}

func (cache *Cache) thumbnailDir() string {
	return filepath.Join(cache.directory, thumbnailDirectoryName)
}

func (cache *Cache) thumbnailPath(key string) (string, error) {
	if err := validateImageKey(key); err != nil {
		return "", err
	}
	return filepath.Join(cache.thumbnailDir(), key+".jpg"), nil
}

func (cache *Cache) filePath(key string) (string, error) {
	if err := validateImageKey(key); err != nil {
		return "", err
	}
	return filepath.Join(cache.directory, key+".jpg"), nil
}

func validateImageKey(key string) error {
	if len(key) != 64 {
		return fmt.Errorf("invalid artwork key")
	}
	_, err := hex.DecodeString(key)
	return err
}

func (cache *Cache) ReadURL(url string) ([]byte, error) {
	if !strings.HasPrefix(url, URLPrefix) {
		return nil, fmt.Errorf("image is not in the local cache")
	}
	return cache.Read(strings.TrimPrefix(url, URLPrefix))
}

func (cache *Cache) Exists(artwork Artwork) (bool, error) {
	for _, url := range []string{artwork.Poster, artwork.Fanart, artwork.Thumbnail} {
		if url == "" {
			return false, nil
		}
		if !strings.HasPrefix(url, URLPrefix) {
			return false, fmt.Errorf("image is not in the local cache")
		}
		name, err := cache.filePath(strings.TrimPrefix(url, URLPrefix))
		if err != nil {
			return false, err
		}
		if _, err := os.Stat(name); os.IsNotExist(err) {
			return false, nil
		} else if err != nil {
			return false, err
		}
	}
	return true, nil
}
