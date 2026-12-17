package api

import (
	"bytes"
	"context"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/disintegration/imaging"
	"github.com/ppxb/miyabi/internal/domain"
	mediaimage "github.com/ppxb/miyabi/internal/image"
)

type imageCatalogueStub struct {
	CatalogueManager
	calls int
	body  []byte
	err   error
}

func (stub *imageCatalogueStub) Media(context.Context, string) (domain.Media, error) {
	stub.calls++
	if stub.err != nil {
		return domain.Media{}, stub.err
	}
	return domain.Media{ContentType: "image/png", Body: stub.body}, nil
}

func TestImageHandlerCachesThumbnails(t *testing.T) {
	cache, err := mediaimage.NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, imaging.New(200, 100, color.White)); err != nil {
		t.Fatal(err)
	}
	stub := &imageCatalogueStub{body: buffer.Bytes()}
	signer := fixedImageSigner()
	router := NewRouter(Dependencies{
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Access:      NewAccessGateService("", ""),
		Catalogue:   stub,
		Images:      cache,
		ImageSigner: signer,
	})
	target := signer.SignedURL("https://cdn.example/cover.png") + "&w=80"
	var etag string
	for attempt := 1; attempt <= 2; attempt++ {
		request := httptest.NewRequest(http.MethodGet, target, nil)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "image/jpeg" {
			t.Fatalf("attempt %d: status=%d content-type=%q", attempt, response.Code, response.Header().Get("Content-Type"))
		}
		if response.Header().Get("Cache-Control") != "private, max-age=86400" {
			t.Fatalf("attempt %d: cache-control = %q", attempt, response.Header().Get("Cache-Control"))
		}
		if attempt == 1 {
			etag = response.Header().Get("ETag")
			if etag == "" {
				t.Fatal("response missing ETag")
			}
		} else if response.Header().Get("ETag") != etag {
			t.Fatalf("attempt %d: etag = %q, want %q", attempt, response.Header().Get("ETag"), etag)
		}
		decoded, err := imaging.Decode(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		if got := decoded.Bounds().Dx(); got != 80 {
			t.Fatalf("attempt %d: width = %d, want 80", attempt, got)
		}
	}
	if stub.calls != 1 {
		t.Fatalf("upstream calls = %d, want 1", stub.calls)
	}

	request := httptest.NewRequest(http.MethodGet, target, nil)
	request.Header.Set("If-None-Match", etag)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusNotModified || response.Body.Len() != 0 || stub.calls != 1 {
		t.Fatalf("revalidated: status=%d body=%s calls=%d", response.Code, response.Body, stub.calls)
	}
}

func TestImageHandlerCachesOriginalImages(t *testing.T) {
	cache, err := mediaimage.NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, imaging.New(200, 100, color.White)); err != nil {
		t.Fatal(err)
	}
	stub := &imageCatalogueStub{body: buffer.Bytes()}
	signer := fixedImageSigner()
	router := NewRouter(Dependencies{
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Access:      NewAccessGateService("", ""),
		Catalogue:   stub,
		Images:      cache,
		ImageSigner: signer,
	})
	target := signer.SignedURL("https://cdn.example/cover.png")
	for attempt := 1; attempt <= 2; attempt++ {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, target, nil))
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "image/png" ||
			!bytes.Equal(response.Body.Bytes(), buffer.Bytes()) {
			t.Fatalf("attempt %d: status=%d content-type=%q", attempt, response.Code, response.Header().Get("Content-Type"))
		}
	}
	if stub.calls != 1 {
		t.Fatalf("upstream calls = %d, want 1", stub.calls)
	}
}

func TestImageHandlerCachesProviderFailures(t *testing.T) {
	cache, err := mediaimage.NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stub := &imageCatalogueStub{err: domain.E(domain.KindNotFound, "image missing", nil)}
	signer := fixedImageSigner()
	router := NewRouter(Dependencies{
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Access:      NewAccessGateService("", ""),
		Catalogue:   stub,
		Images:      cache,
		ImageSigner: signer,
	})
	target := signer.SignedURL("https://cdn.example/missing.png") + "&w=80"
	for attempt := 1; attempt <= 2; attempt++ {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, target, nil))
		if response.Code != http.StatusNotFound {
			t.Fatalf("attempt %d: status=%d body=%s", attempt, response.Code, response.Body)
		}
	}
	if stub.calls != 1 {
		t.Fatalf("upstream calls = %d, want 1", stub.calls)
	}
}

func TestImageHandlerRejectsUnsignedOrTamperedRequests(t *testing.T) {
	cache, err := mediaimage.NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stub := &imageCatalogueStub{}
	signer := fixedImageSigner()
	router := NewRouter(Dependencies{
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Access:      NewAccessGateService("", ""),
		Catalogue:   stub,
		Images:      cache,
		ImageSigner: signer,
	})
	signed := signer.SignedURL("https://cdn.example/cover.png")
	token := strings.TrimPrefix(signed, "/api/image?t=")
	for _, target := range []string{
		"/api/image?url=" + url.QueryEscape("https://cdn.example/cover.png"),
		"/api/image?t=invalid",
		"/api/image?t=" + "A" + token[1:],
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, target, nil))
		if response.Code != http.StatusBadRequest {
			t.Errorf("target %q: status = %d body = %s, want 400", target, response.Code, response.Body)
		}
	}
	if stub.calls != 0 {
		t.Fatalf("upstream calls = %d, want 0", stub.calls)
	}
}
