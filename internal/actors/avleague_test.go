package actors

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/netx"
	"golang.org/x/net/html"
	"golang.org/x/time/rate"
)

func avLeagueTestClient(httpClient *http.Client, limiter *rate.Limiter) *netx.Client {
	if limiter == nil {
		limiter = rate.NewLimiter(rate.Inf, 0)
	}
	return netx.NewStdWithHTTP(httpClient, avLeagueClientConfig(limiter))
}

func actorTestImageClient(httpClient *http.Client) *netx.Client {
	return netx.NewStdWithHTTP(httpClient, netx.Config{Source: "actors", MaxBody: 10 << 20})
}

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

	svc := &Service{dataDir: t.TempDir(), imageHTTP: netx.NewStdWithHTTP(srv.Client(), netx.Config{Source: "actors", MaxBody: 10 << 20})}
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
	a := &AVLeague{http: avLeagueTestClient(srv.Client(), nil), base: srv.URL + "/"}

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
	limiter := rate.NewLimiter(rate.Every(100*time.Millisecond), 1)
	a := &AVLeague{http: avLeagueTestClient(srv.Client(), limiter), base: srv.URL + "/", limiter: limiter}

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

// The limiter must not hold the state lock while it waits: a 403 has to reach
// the circuit breaker even while another request is waiting for its turn.
func TestAvLeagueWaitDoesNotBlockBreakerState(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	limiter := rate.NewLimiter(rate.Every(time.Hour), 1)
	a := &AVLeague{http: avLeagueTestClient(srv.Client(), limiter), base: srv.URL + "/", limiter: limiter}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, err := a.get(ctx, srv.URL); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = a.get(ctx, srv.URL) // blocks in the limiter: the token is exhausted
	}()
	time.Sleep(20 * time.Millisecond)

	stateOK := make(chan struct{})
	go func() {
		defer close(stateOK)
		a.coolingDown()
		a.recordForbidden()
		a.proxyActive()
	}()
	select {
	case <-stateOK:
	case <-time.After(2 * time.Second):
		t.Fatal("breaker state is blocked behind the limiter wait")
	}
	cancel()
	<-done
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
	a := &AVLeague{http: avLeagueTestClient(srv.Client(), nil), base: srv.URL + "/"}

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
	a := &AVLeague{http: avLeagueTestClient(srv.Client(), nil), base: srv.URL + "/"}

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

// avLeagueRoute answers every request with a fixed status, standing in for one
// of av-league's routes in the fallback tests without touching the network.
type avLeagueRoute struct {
	hits   *int32
	status int
	body   string
}

func (r avLeagueRoute) RoundTrip(req *http.Request) (*http.Response, error) {
	atomic.AddInt32(r.hits, 1)
	return &http.Response{
		StatusCode: r.status,
		Body:       io.NopCloser(strings.NewReader(r.body)),
		Request:    req,
	}, nil
}

func TestAvLeagueFallsBackToDirectAfterProxyForbidden(t *testing.T) {
	var proxyHits, directHits int32
	proxy, err := netx.NewProxyManager(netx.ProxyConfig{Enabled: true, URL: "http://127.0.0.1:7890"})
	if err != nil {
		t.Fatal(err)
	}
	a := &AVLeague{
		http:   avLeagueTestClient(&http.Client{Transport: avLeagueRoute{hits: &proxyHits, status: http.StatusForbidden}}, nil),
		direct: avLeagueTestClient(&http.Client{Transport: avLeagueRoute{hits: &directHits, status: http.StatusOK, body: "ok"}}, nil),
		proxy:  proxy,
	}

	for range 2 {
		body, err := a.get(t.Context(), "https://www.av-league.com/search/search.php?k=x")
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != "ok" {
			t.Fatalf("body = %q, want ok", body)
		}
	}
	if got := atomic.LoadInt32(&proxyHits); got != 1 {
		t.Fatalf("proxy hits = %d, want 1", got)
	}
	if got := atomic.LoadInt32(&directHits); got != 2 {
		t.Fatalf("direct hits = %d, want 2", got)
	}
}

func TestAvLeagueDirectForbiddenTripsBreaker(t *testing.T) {
	var proxyHits, directHits int32
	proxy, err := netx.NewProxyManager(netx.ProxyConfig{Enabled: true, URL: "http://127.0.0.1:7890"})
	if err != nil {
		t.Fatal(err)
	}
	a := &AVLeague{
		http:   avLeagueTestClient(&http.Client{Transport: avLeagueRoute{hits: &proxyHits, status: http.StatusForbidden}}, nil),
		direct: avLeagueTestClient(&http.Client{Transport: avLeagueRoute{hits: &directHits, status: http.StatusForbidden}}, nil),
		proxy:  proxy,
	}

	for i := 1; i <= 2; i++ {
		if _, err := a.get(t.Context(), "https://www.av-league.com/search/search.php?k=x"); err == nil {
			t.Fatalf("403 #%d: err = nil, want an error", i)
		}
	}
	if _, err := a.get(t.Context(), "https://www.av-league.com/search/search.php?k=x"); !errors.Is(err, errProviderCooldownStarted) {
		t.Fatalf("trip: err = %v, want errProviderCooldownStarted", err)
	}
	if got := atomic.LoadInt32(&proxyHits); got != 1 {
		t.Fatalf("proxy hits = %d, want 1", got)
	}
	if got := atomic.LoadInt32(&directHits); got != 3 {
		t.Fatalf("direct hits = %d, want 3", got)
	}
}

func TestNewAVLeagueWiresDirectClientAndInterval(t *testing.T) {
	proxy, err := netx.NewProxyManager(netx.ProxyConfig{Enabled: true, URL: "http://127.0.0.1:7890"})
	if err != nil {
		t.Fatal(err)
	}
	a := NewAVLeague(proxy)
	if a.limiter == nil {
		t.Fatal("limiter = nil, want request spacing")
	}
	if got := a.limiter.Limit(); got != rate.Every(time.Minute) {
		t.Fatalf("limiter rate = %v, want one request per minute", got)
	}
	if got := a.limiter.Burst(); got != 1 {
		t.Fatalf("limiter burst = %d, want 1", got)
	}
	if a.http == nil || a.direct == nil || a.http == a.direct {
		t.Fatalf("clients http=%v direct=%v, want distinct proxied and direct clients", a.http, a.direct)
	}
}

func TestAvLeagueProxyChangeResetsDirectFallback(t *testing.T) {
	var proxyHits, directHits int32
	proxy, err := netx.NewProxyManager(netx.ProxyConfig{Enabled: true, URL: "http://127.0.0.1:7890"})
	if err != nil {
		t.Fatal(err)
	}
	a := &AVLeague{
		http:   avLeagueTestClient(&http.Client{Transport: avLeagueRoute{hits: &proxyHits, status: http.StatusForbidden}}, nil),
		direct: avLeagueTestClient(&http.Client{Transport: avLeagueRoute{hits: &directHits, status: http.StatusOK, body: "ok"}}, nil),
		proxy:  proxy,
	}
	target := "https://www.av-league.com/search/search.php?k=x"
	if body, err := a.get(t.Context(), target); err != nil || string(body) != "ok" {
		t.Fatalf("first get = %q, %v", body, err)
	}
	if body, err := a.get(t.Context(), target); err != nil || string(body) != "ok" {
		t.Fatalf("second get = %q, %v", body, err)
	}
	if got := atomic.LoadInt32(&proxyHits); got != 1 {
		t.Fatalf("proxy hits before change = %d, want 1", got)
	}
	next := netx.ProxyConfig{Enabled: true, URL: "http://127.0.0.1:7891"}
	normalized, parsed, err := netx.Normalize(next)
	if err != nil {
		t.Fatal(err)
	}
	proxy.Apply(normalized, parsed)
	if body, err := a.get(t.Context(), target); err != nil || string(body) != "ok" {
		t.Fatalf("third get = %q, %v", body, err)
	}
	if got := atomic.LoadInt32(&proxyHits); got != 2 {
		t.Fatalf("proxy hits after change = %d, want 2", got)
	}
	if got := atomic.LoadInt32(&directHits); got != 3 {
		t.Fatalf("direct hits = %d, want 3", got)
	}
}

func TestAvLeagueStatusParsesRetryAfterDateAndCaps(t *testing.T) {
	for _, tc := range []struct {
		name   string
		header string
		min    time.Duration
		max    time.Duration
	}{
		{name: "http date", header: time.Now().Add(2 * time.Second).UTC().Format(http.TimeFormat), min: time.Second, max: 2 * time.Second},
		{name: "capped seconds", header: "120", min: 30 * time.Second, max: 30 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := avLeagueStatus(&netx.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     http.Header{"Retry-After": {tc.header}},
			})
			var response *domain.HTTPError
			if !errors.As(err, &response) || response.RetryAfter < tc.min || response.RetryAfter > tc.max {
				t.Fatalf("status error = %#v", err)
			}
		})
	}
}
