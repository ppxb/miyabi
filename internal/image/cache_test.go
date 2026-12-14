package image

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	stdimage "image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
)

func TestFromCoverConcurrentSavesAreIdempotent(t *testing.T) {
	cover := stdimage.NewRGBA(stdimage.Rect(0, 0, 48, 32))
	for y := range 32 {
		for x := range 48 {
			cover.SetRGBA(x, y, color.RGBA{R: uint8(x * 5), G: uint8(y * 7), B: 90, A: 255})
		}
	}
	var body bytes.Buffer
	if err := png.Encode(&body, cover); err != nil {
		t.Fatal(err)
	}

	for attempt := range 5 {
		t.Run(fmt.Sprint(attempt), func(t *testing.T) {
			directory := t.TempDir()
			var caches [2]*Cache
			for i := range caches {
				cache, err := NewCache(directory)
				if err != nil {
					t.Fatal(err)
				}
				caches[i] = cache
			}
			type result struct {
				artwork Artwork
				err     error
			}
			const writers = 32
			start := make(chan struct{})
			results := make(chan result, writers)
			var workers sync.WaitGroup
			for i := range writers {
				workers.Go(func() {
					<-start
					artwork, err := caches[i%len(caches)].FromCover(body.Bytes(), "single")
					results <- result{artwork: artwork, err: err}
				})
			}
			close(start)
			workers.Wait()
			close(results)

			var expected Artwork
			for result := range results {
				if result.err != nil {
					t.Errorf("concurrent save failed: %v", result.err)
					continue
				}
				if expected == (Artwork{}) {
					expected = result.artwork
				}
				if result.artwork != expected {
					t.Errorf("concurrent save returned different artwork: %+v, want %+v", result.artwork, expected)
				}
			}
			for _, url := range []string{expected.Poster, expected.Fanart, expected.Thumbnail} {
				data, err := caches[0].ReadURL(url)
				if err != nil {
					t.Fatal(err)
				}
				sum := sha256.Sum256(data)
				if url != URLPrefix+hex.EncodeToString(sum[:]) {
					t.Errorf("cached content does not match its key: %s", url)
				}
				if _, format, err := stdimage.Decode(bytes.NewReader(data)); err != nil || format != "jpeg" {
					t.Errorf("cached image is not a complete JPEG: format=%s, error=%v", format, err)
				}
			}
			entries, err := os.ReadDir(caches[0].directory)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if strings.HasSuffix(entry.Name(), ".tmp") {
					t.Errorf("temporary image was not removed: %s", entry.Name())
				}
			}
		})
	}
}

// BE-L-14: an already valid JPEG sidecar must reach the cache byte-for-byte so
// repeated local imports are lossless and idempotent.
func TestRestoreKeepsJPEGSourceBytes(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	encode := func(width, height int) []byte {
		img := stdimage.NewRGBA(stdimage.Rect(0, 0, width, height))
		for y := range height {
			for x := range width {
				img.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 128, A: 255})
			}
		}
		var body bytes.Buffer
		if err := jpeg.Encode(&body, img, &jpeg.Options{Quality: 85}); err != nil {
			t.Fatal(err)
		}
		return body.Bytes()
	}
	poster, fanart := encode(40, 60), encode(90, 50)
	artwork, err := cache.Restore(poster, fanart)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct {
		name string
		url  string
		body []byte
	}{{"poster", artwork.Poster, poster}, {"fanart", artwork.Fanart, fanart}} {
		sum := sha256.Sum256(want.body)
		if want.url != URLPrefix+hex.EncodeToString(sum[:]) {
			t.Errorf("%s was re-encoded instead of copied: %s", want.name, want.url)
			continue
		}
		saved, err := cache.ReadURL(want.url)
		if err != nil || !bytes.Equal(saved, want.body) {
			t.Errorf("%s bytes changed: %v", want.name, err)
		}
	}
	thumbnail, err := cache.ReadURL(artwork.Thumbnail)
	if err != nil {
		t.Fatal(err)
	}
	if _, format, err := stdimage.Decode(bytes.NewReader(thumbnail)); err != nil || format != "jpeg" {
		t.Fatalf("thumbnail is not a complete JPEG: format=%s error=%v", format, err)
	}
}

func TestSaveRejectsDirectoryAtCacheKey(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cover := stdimage.NewRGBA(stdimage.Rect(0, 0, 2, 2))
	url, err := cache.save(cover)
	if err != nil {
		t.Fatal(err)
	}
	name, err := cache.filePath(strings.TrimPrefix(url, URLPrefix))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(name, 0o755); err != nil {
		t.Fatal(err)
	}
	if url, err := cache.save(cover); err == nil || url != "" {
		t.Fatalf("directory reported as cached image: url=%q, error=%v", url, err)
	}
}

func TestSaveReportsMissingCacheDirectory(t *testing.T) {
	cache := &Cache{directory: filepath.Join(t.TempDir(), "missing")}
	if url, err := cache.save(stdimage.NewRGBA(stdimage.Rect(0, 0, 2, 2))); !os.IsNotExist(err) || url != "" {
		t.Fatalf("missing cache directory reported as success: url=%q, error=%v", url, err)
	}
	if err := os.Mkdir(cache.directory, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.save(stdimage.NewRGBA(stdimage.Rect(0, 0, 2, 2))); err != nil {
		t.Fatalf("failed write prevented a later retry: %v", err)
	}
}

func TestCacheThumbnailCachesResizedImages(t *testing.T) {
	ctx := t.Context()
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := "https://cdn.example/cover.png"
	original := testPNG(t, 200, 100)
	fetches := 0
	fetch := func(context.Context, string) (domain.Media, error) {
		fetches++
		return domain.Media{Body: original, ContentType: "image/png"}, nil
	}

	media, err := cache.Thumbnail(ctx, source, 80, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if fetches != 1 || media.ContentType != "image/jpeg" {
		t.Fatalf("fetches = %d content type = %q", fetches, media.ContentType)
	}
	cached, err := cache.readThumbnail(ThumbnailKey(source, 80))
	if err != nil || !bytes.Equal(cached, media.Body) {
		t.Fatalf("thumbnail not cached: %v", err)
	}

	media, err = cache.Thumbnail(ctx, source, 80, func(context.Context, string) (domain.Media, error) {
		t.Fatal("thumbnail cache miss")
		return domain.Media{}, nil
	})
	if err != nil || !bytes.Equal(media.Body, cached) || media.ContentType != "image/jpeg" {
		t.Fatalf("cached thumbnail = %+v, error = %v", media, err)
	}
}

func TestCacheThumbnailCachesImagesNarrowerThanRequested(t *testing.T) {
	ctx := t.Context()
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := "https://cdn.example/narrow.png"
	original := testPNG(t, 80, 40)
	fetches := 0
	fetch := func(context.Context, string) (domain.Media, error) {
		fetches++
		return domain.Media{Body: original, ContentType: "image/png"}, nil
	}
	media, err := cache.Thumbnail(ctx, source, 160, fetch)
	if err != nil || media.ContentType != "image/png" || !bytes.Equal(media.Body, original) {
		t.Fatalf("media = %+v, error = %v", media, err)
	}
	if cached, err := cache.readThumbnail(ThumbnailKey(source, 160)); err != nil || !bytes.Equal(cached, original) {
		t.Fatalf("narrow image not cached: %v", err)
	}
	cached, err := cache.Thumbnail(ctx, source, 160, func(context.Context, string) (domain.Media, error) {
		t.Fatal("narrow image cache miss")
		return domain.Media{}, nil
	})
	if err != nil || cached.ContentType != "image/png" || !bytes.Equal(cached.Body, original) {
		t.Fatalf("cached narrow image = %+v, error = %v", cached, err)
	}
	if fetches != 1 {
		t.Fatalf("fetches = %d, want 1", fetches)
	}
}

func TestCacheThumbnailServesResizedImageWhenCacheWriteFails(t *testing.T) {
	cache := &Cache{directory: filepath.Join(t.TempDir(), "missing")}
	source := "https://cdn.example/cover.png"
	media, err := cache.Thumbnail(t.Context(), source, 80, func(context.Context, string) (domain.Media, error) {
		return domain.Media{Body: testPNG(t, 200, 100), ContentType: "image/png"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if media.ContentType != "image/jpeg" || len(media.Body) == 0 {
		t.Fatalf("media = %+v", media)
	}
}

func TestCacheThumbnailCachesOriginalWithoutWidth(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := "https://cdn.example/cover.png"
	original := testPNG(t, 200, 100)
	fetches := 0
	fetch := func(context.Context, string) (domain.Media, error) {
		fetches++
		return domain.Media{Body: original, ContentType: "image/png"}, nil
	}
	media, err := cache.Thumbnail(t.Context(), source, 0, fetch)
	if err != nil || media.ContentType != "image/png" || !bytes.Equal(media.Body, original) {
		t.Fatalf("media = %+v, error = %v", media, err)
	}
	if cached, err := cache.readThumbnail(ThumbnailKey(source, 0)); err != nil || !bytes.Equal(cached, original) {
		t.Fatalf("width-0 image not cached: %v", err)
	}
	cached, err := cache.Thumbnail(t.Context(), source, 0, func(context.Context, string) (domain.Media, error) {
		t.Fatal("width-0 image cache miss")
		return domain.Media{}, nil
	})
	if err != nil || cached.ContentType != "image/png" || !bytes.Equal(cached.Body, original) {
		t.Fatalf("cached width-0 image = %+v, error = %v", cached, err)
	}
	if fetches != 1 {
		t.Fatalf("fetches = %d, want 1", fetches)
	}

	failure := errors.New("fetch failed")
	if _, err := cache.Thumbnail(t.Context(), "https://cdn.example/broken.png", 80, func(context.Context, string) (domain.Media, error) {
		return domain.Media{}, failure
	}); !errors.Is(err, failure) {
		t.Fatalf("fetch error = %v", err)
	}
}

func TestCacheThumbnailMergesConcurrentFetches(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := "https://cdn.example/wide.png"
	failure := errors.New("fetch failed")
	var mu sync.Mutex
	fetches := 0
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	fetch := func(context.Context, string) (domain.Media, error) {
		mu.Lock()
		fetches++
		mu.Unlock()
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		return domain.Media{}, failure
	}

	// The fetch fails without caching, so every caller that does not join the
	// in-flight request must call the provider itself.
	const callers = 4
	start := make(chan struct{})
	var ready, wait sync.WaitGroup
	ready.Add(callers)
	errs := make(chan error, callers)
	for range callers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			ready.Done()
			<-start
			_, err := cache.Thumbnail(context.Background(), source, 80, fetch)
			errs <- err
		}()
	}
	ready.Wait()
	close(start)
	<-entered
	// Let the other callers reach the in-flight request before it can finish.
	time.Sleep(20 * time.Millisecond)
	close(release)
	wait.Wait()
	close(errs)
	for err := range errs {
		if !errors.Is(err, failure) {
			t.Fatalf("error = %v", err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if fetches != 1 {
		t.Fatalf("fetches = %d, want 1", fetches)
	}
}

func TestCacheThumbnailDoesNotCacheUndecodableBodies(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, width := range []int{0, 80} {
		source := fmt.Sprintf("https://cdn.example/html-%d.jpg", width)
		fetches := 0
		fetch := func(context.Context, string) (domain.Media, error) {
			fetches++
			return domain.Media{Body: []byte("<html>blocked</html>"), ContentType: "text/html"}, nil
		}
		for attempt := 1; attempt <= 2; attempt++ {
			media, err := cache.Thumbnail(t.Context(), source, width, fetch)
			if err != nil || media.ContentType != "text/html" {
				t.Fatalf("width %d attempt %d: media = %+v, error = %v", width, attempt, media, err)
			}
		}
		if fetches != 2 {
			t.Fatalf("width %d: fetches = %d, want 2", width, fetches)
		}
		if _, err := cache.readThumbnail(ThumbnailKey(source, width)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("width %d: undecodable body was cached: %v", width, err)
		}
	}
}

func TestCacheThumbnailNegativeCachesProviderFailures(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, failure := range []error{
		domain.E(domain.KindNotFound, "missing", nil),
		domain.E(domain.KindUpstream, "upstream failed", nil),
	} {
		source := "https://cdn.example/" + domain.KindOf(failure).String() + ".jpg"
		fetches := 0
		fetch := func(context.Context, string) (domain.Media, error) {
			fetches++
			return domain.Media{}, failure
		}
		for attempt := 1; attempt <= 2; attempt++ {
			if _, err := cache.Thumbnail(t.Context(), source, 80, fetch); !errors.Is(err, failure) {
				t.Fatalf("%s attempt %d: error = %v", source, attempt, err)
			}
		}
		if fetches != 1 {
			t.Fatalf("%s fetches = %d, want 1", source, fetches)
		}
	}
}

func TestCacheThumbnailRetriesUnclassifiedErrors(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	failure := errors.New("dial failed")
	fetches := 0
	fetch := func(context.Context, string) (domain.Media, error) {
		fetches++
		return domain.Media{}, failure
	}
	for attempt := 1; attempt <= 2; attempt++ {
		if _, err := cache.Thumbnail(t.Context(), "https://cdn.example/unstable.png", 80, fetch); !errors.Is(err, failure) {
			t.Fatalf("attempt %d: error = %v", attempt, err)
		}
	}
	if fetches != 2 {
		t.Fatalf("unclassified error was cached: fetches = %d, want 2", fetches)
	}
}

func TestWritePropagatesMissingParentAndAllowsRetry(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(cache.directory, "missing", "image.jpg")
	body := []byte("complete image")
	if err := cache.write(destination, body); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing destination parent error was lost: %v", err)
	}
	if err := os.Mkdir(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := cache.write(destination, body); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(destination); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("retry wrote %q, err = %v", got, err)
	}
}

func TestMatchesImageOnlyAcceptsMatchingCompletedFile(t *testing.T) {
	body := []byte("complete image")
	for _, test := range []struct {
		name      string
		data      []byte
		directory bool
		wantErr   bool
	}{
		{name: "matching", data: body},
		{name: "different same size", data: []byte("different data"), wantErr: true},
		{name: "truncated", data: body[:3], wantErr: true},
		{name: "missing", wantErr: true},
		{name: "directory", directory: true, wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			destination := filepath.Join(dir, "image.jpg")
			if test.directory {
				if err := os.Mkdir(destination, 0o755); err != nil {
					t.Fatal(err)
				}
			} else if test.data != nil {
				if err := os.WriteFile(destination, test.data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if matched := matchesImage(destination, body); matched == test.wantErr {
				t.Fatalf("matchesImage = %t, want %t", matched, !test.wantErr)
			}
		})
	}
}

func TestEmptyArtworkIsRewritten(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	body := testPNG(t, 24, 12)
	url, err := cache.saveBytes(body)
	if err != nil {
		t.Fatal(err)
	}
	name, err := cache.filePath(strings.TrimPrefix(url, URLPrefix))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(name, 0); err != nil {
		t.Fatal(err)
	}
	artwork := Artwork{Poster: url, Fanart: url, Thumbnail: url}
	if hit, err := cache.Exists(artwork); err != nil || hit {
		t.Fatalf("empty artwork hit=%t, err=%v", hit, err)
	}
	if _, err := cache.ReadURL(url); !os.IsNotExist(err) {
		t.Fatalf("empty artwork read error = %v", err)
	}
	if _, err := cache.saveBytes(body); err != nil {
		t.Fatal(err)
	}
	if got, err := cache.ReadURL(url); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("failed to restore artwork: %v", err)
	}
}

func TestEmptyThumbnailIsRefetched(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const source = "https://cdn.example/thumbnail.png"
	key := ThumbnailKey(source, 0)
	name, err := cache.thumbnailPath(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	original := testPNG(t, 30, 20)
	_, err = cache.Thumbnail(t.Context(), source, 0, func(context.Context, string) (domain.Media, error) {
		return domain.Media{Body: original, ContentType: "image/png"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := cache.readThumbnail(key); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("failed to restore thumbnail: %v", err)
	}
}
