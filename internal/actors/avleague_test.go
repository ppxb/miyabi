package actors

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/html"
)

func TestParseMeasurements(t *testing.T) {
	m, cup := parseMeasurements("B:84（F） / W:58 / H:88")
	if m != "B:84 / W:58 / H:88" || cup != "F" {
		t.Fatalf("parseMeasurements = %q %q", m, cup)
	}
}

func TestJapaneseDate(t *testing.T) {
	if got := japaneseDate("1993年8月16日（33歳）"); got != "1993-08-16" {
		t.Fatalf("japaneseDate = %q", got)
	}
}

func TestAvLeagueGallerySkipsPlaceholderData(t *testing.T) {
	doc, _ := html.Parse(bytes.NewBufferString(`<html><body>
<div class="i-pic-box"><div><img src="data:image/gif;base64,xxx" data-layzr="https://www.av-league.com/image/act/1/1-0.webp"></div></div>
</body></html>`))
	images := avLeagueGallery(doc, "https://www.av-league.com/")
	want := []string{"https://www.av-league.com/image/act/1/1-0.webp"}
	if !slices.Equal(images, want) {
		t.Fatalf("gallery = %v, want %v", images, want)
	}
}

func TestAvLeagueGalleryCollectsProfilePhotoAndWorkCapturesCapped(t *testing.T) {
	var page strings.Builder
	page.WriteString(`<html><body><div class="i-pic-box"><div class="i-pic"><img src="/image/act/1/1-0.webp"></div></div>`)
	page.WriteString(`<img src="/image/cap_4/100/100-0.jpg"><img src="/image/cap_4/100/100-0.jpg"><img src="/img/logo.png">`)
	for i := range 30 {
		fmt.Fprintf(&page, `<div class="detail-work-media"><img src="/image/cap_4/%d/%d-0.jpg"></div>`, 200+i, 200+i)
	}
	page.WriteString(`</body></html>`)
	doc, _ := html.Parse(strings.NewReader(page.String()))

	images := avLeagueGallery(doc, "https://www.av-league.com/")
	if len(images) != avLeagueMaxImages {
		t.Fatalf("len(images) = %d, want %d", len(images), avLeagueMaxImages)
	}
	want := []string{
		"https://www.av-league.com/image/act/1/1-0.webp",
		"https://www.av-league.com/image/cap_4/100/100-0.jpg",
		"https://www.av-league.com/image/cap_4/200/200-0.jpg",
	}
	for i, u := range want {
		if images[i] != u {
			t.Fatalf("images[%d] = %q, want %q", i, images[i], u)
		}
	}
}

func TestLoadImageCachesOnDisk(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("\xff\xd8\xff\xe0fakejpeg"))
	}))
	defer srv.Close()

	svc := &Service{dataDir: t.TempDir(), imageHTTP: srv.Client()}
	src := imageSource{provider: "av-league", ref: srv.URL}
	first, err := svc.loadImage(t.Context(), src)
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.loadImage(t.Context(), src)
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) || len(first) == 0 {
		t.Fatalf("cached bytes mismatch")
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("expected 1 remote fetch, got %d", hits)
	}
}

// A search miss is a not-found, but a found actress whose page has no name
// (challenge or layout change) is an error, so enrichment retries later.
func TestAvLeagueNamelessPageIsNotAMiss(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/search/") {
			_, _ = w.Write([]byte(`<div class="l-name"><a href="/actress/123.html">三上悠亜</a></div>`))
			return
		}
		_, _ = w.Write([]byte(`<html><body>challenge</body></html>`))
	}))
	defer srv.Close()
	a := &AVLeague{http: srv.Client(), base: srv.URL + "/"}

	if _, err := a.Lookup(t.Context(), "三上悠亜"); err == nil || errors.Is(err, ErrProviderNotFound) {
		t.Fatalf("nameless page: err = %v, want a retryable error", err)
	}
	if _, err := a.Lookup(t.Context(), "存在しない"); !errors.Is(err, ErrProviderNotFound) {
		t.Fatalf("search miss: err = %v, want ErrProviderNotFound", err)
	}
}

func TestAvLeagueSpacesRequests(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	a := &AVLeague{http: srv.Client(), base: srv.URL + "/", minInterval: 100 * time.Millisecond}

	start := time.Now()
	for range 2 {
		if _, err := a.get(t.Context(), srv.URL); err != nil {
			t.Fatal(err)
		}
	}
	if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
		t.Fatalf("two requests took %v, want at least the throttle interval", elapsed)
	}
	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Fatalf("hits = %d, want 2", got)
	}
}

func TestAvLeagueHonorsRetryAfter(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if atomic.AddInt32(&hits, 1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	a := &AVLeague{http: srv.Client(), base: srv.URL + "/"}

	start := time.Now()
	body, err := a.get(t.Context(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "ok" {
		t.Fatalf("body = %q, want ok", body)
	}
	if elapsed := time.Since(start); elapsed < time.Second {
		t.Fatalf("retry after 429 took %v, want at least 1s", elapsed)
	}
}

func TestAvLeagueCircuitBreaker(t *testing.T) {
	var hits int32
	var forbidden atomic.Bool
	forbidden.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		if forbidden.Load() {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`<html><body>no match</body></html>`))
	}))
	defer srv.Close()
	a := &AVLeague{http: srv.Client(), base: srv.URL + "/"}

	lookup := func() error {
		_, err := a.Lookup(t.Context(), "三上悠亜")
		return err
	}
	plainForbidden := func(i int) {
		t.Helper()
		err := lookup()
		if err == nil || errors.Is(err, errProviderCooldownStarted) || errors.Is(err, errProviderCoolingDown) {
			t.Fatalf("403 #%d: err = %v, want a plain error", i, err)
		}
	}

	// A non-403 response resets the consecutive count: two 403s, one miss, then
	// two more 403s must not trip the breaker yet.
	plainForbidden(1)
	plainForbidden(2)
	forbidden.Store(false)
	if err := lookup(); !errors.Is(err, ErrProviderNotFound) {
		t.Fatalf("reset lookup: err = %v, want ErrProviderNotFound", err)
	}
	forbidden.Store(true)
	plainForbidden(1)
	plainForbidden(2)
	if err := lookup(); !errors.Is(err, errProviderCooldownStarted) {
		t.Fatalf("trip: err = %v, want errProviderCooldownStarted", err)
	}
	hitsBeforeCooling := atomic.LoadInt32(&hits)

	// The open breaker skips the provider without making a request.
	if err := lookup(); !errors.Is(err, errProviderCoolingDown) {
		t.Fatalf("cooling: err = %v, want errProviderCoolingDown", err)
	}
	if got := atomic.LoadInt32(&hits); got != hitsBeforeCooling {
		t.Fatalf("cooling lookup made %d requests", got-hitsBeforeCooling)
	}

	// Once the cooldown expires, requests resume.
	a.mu.Lock()
	a.cooldownUntil = time.Now().Add(-time.Second)
	a.mu.Unlock()
	plainForbidden(1)
}
