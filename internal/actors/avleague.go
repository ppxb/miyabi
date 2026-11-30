package actors

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ppxb/miyabi/internal/netx"
	"golang.org/x/net/html"
)

const (
	// avLeagueMinInterval spaces requests; the site rate-limits aggressively.
	avLeagueMinInterval = time.Minute
	// avLeagueMaxRetryAfter caps how long a 429 response can stall a lookup.
	avLeagueMaxRetryAfter = 30 * time.Second
	// avLeagueTripAfter consecutive 403 responses open the circuit breaker.
	avLeagueTripAfter = 3
	// avLeagueCooldown skips av-league lookups after the breaker opens.
	avLeagueCooldown = 30 * time.Minute
)

// AVLeague adapts av-league.com actress profiles (birthday, height, measurements,
// cup, blood type, nationality, debut date, aliases, images).
type AVLeague struct {
	http   *http.Client
	direct *http.Client
	proxy  *netx.ProxyManager
	base   string

	// minInterval spaces requests; zero disables throttling (used by tests).
	minInterval time.Duration
	mu          sync.Mutex
	next        time.Time
	// directOnly is set once the configured proxy is refused with 403; later
	// requests then bypass it.
	directOnly bool
	// forbidden counts consecutive 403 responses; cooldownUntil is when the
	// circuit breaker closes again.
	forbidden     int
	cooldownUntil time.Time
}

func NewAVLeague(proxy *netx.ProxyManager) *AVLeague {
	return &AVLeague{
		http:        netx.NewSafeDownloadClient(proxy, 25*time.Second),
		direct:      netx.NewSafeDownloadClient(nil, 25*time.Second),
		proxy:       proxy,
		base:        "https://www.av-league.com/",
		minInterval: avLeagueMinInterval,
	}
}

func (*AVLeague) Name() string { return "av-league" }

func (a *AVLeague) Lookup(ctx context.Context, name string) (*Profile, error) {
	if a.coolingDown() {
		return nil, errProviderCoolingDown
	}
	id, err := a.searchID(ctx, name)
	if err != nil {
		return nil, err
	}
	if id == "" {
		return nil, ErrProviderNotFound
	}
	return a.fetch(ctx, id)
}

// errAVLeagueForbidden marks a 403 from either route. get decides whether the
// proxy route falls back to a direct request.
var errAVLeagueForbidden = errors.New("av-league status 403")

// get fetches target through the configured proxy when one is active. A proxy
// 403 switches this provider to a direct connection, which av-league allows
// even when it refuses the proxy's egress on its endpoints.
func (a *AVLeague) get(ctx context.Context, target string) ([]byte, error) {
	if a.proxyActive() {
		data, err := a.download(ctx, a.http, target)
		if !errors.Is(err, errAVLeagueForbidden) {
			return data, err
		}
		a.useDirectOnly()
	}
	data, err := a.download(ctx, a.directClient(), target)
	if !errors.Is(err, errAVLeagueForbidden) {
		return data, err
	}
	slog.WarnContext(ctx, "av-league direct request forbidden", "url", target)
	if tripped := a.recordForbidden(); tripped {
		// Stop the round: the next profile would hit the same block.
		return nil, fmt.Errorf("%w: %w", errProviderCooldownStarted, err)
	}
	return nil, err
}

// download makes one route's request up to three times, backing off on rate
// limiting and transient server errors. A 403 is final for the route and does
// not touch the circuit breaker; get owns that decision.
func (a *AVLeague) download(ctx context.Context, client *http.Client, target string) ([]byte, error) {
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		if err := a.wait(ctx); err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120.0.0.0 Safari/537.36")
		req.Header.Set("Accept-Language", "ja")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusForbidden {
			resp.Body.Close()
			return nil, errAVLeagueForbidden
		}
		a.resetForbidden()
		if resp.StatusCode == http.StatusOK {
			data, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			resp.Body.Close()
			return data, readErr
		}
		lastErr = fmt.Errorf("av-league status %d", resp.StatusCode)
		retryAfter := time.Duration(0)
		if resp.StatusCode == http.StatusTooManyRequests {
			retryAfter = avLeagueRetryAfter(resp.Header.Get("Retry-After"))
		}
		resp.Body.Close()
		// Back off on rate limiting / transient server errors.
		if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode < 500 {
			return nil, lastErr
		}
		if attempt == 3 {
			break
		}
		delay := time.Duration(attempt) * 2 * time.Second
		if retryAfter > 0 {
			delay = retryAfter
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
	return nil, lastErr
}

// proxyActive reports whether the next request should use the configured proxy.
func (a *AVLeague) proxyActive() bool {
	a.mu.Lock()
	directOnly := a.directOnly
	a.mu.Unlock()
	return a.proxy != nil && !directOnly && a.proxy.Resolve() != nil
}

func (a *AVLeague) useDirectOnly() {
	a.mu.Lock()
	a.directOnly = true
	a.mu.Unlock()
}

// directClient returns the client that bypasses the proxy. Tests that build
// AVLeague by hand only set http, which is direct when no manager is involved.
func (a *AVLeague) directClient() *http.Client {
	if a.direct != nil {
		return a.direct
	}
	return a.http
}

// wait spaces requests by minInterval so the site's rate limiter is not hit.
func (a *AVLeague) wait(ctx context.Context) error {
	if a.minInterval <= 0 {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if d := time.Until(a.next); d > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
		}
	}
	a.next = time.Now().Add(a.minInterval)
	return nil
}

func (a *AVLeague) coolingDown() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return time.Now().Before(a.cooldownUntil)
}

// recordForbidden counts consecutive 403 responses and reports whether this one
// tripped the circuit breaker.
func (a *AVLeague) recordForbidden() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.forbidden++
	if a.forbidden < avLeagueTripAfter {
		return false
	}
	a.forbidden = 0
	a.cooldownUntil = time.Now().Add(avLeagueCooldown)
	return true
}

func (a *AVLeague) resetForbidden() {
	a.mu.Lock()
	a.forbidden = 0
	a.mu.Unlock()
}

// avLeagueRetryAfter parses a Retry-After delay in seconds, capped so a long
// server-requested pause cannot block the worker indefinitely.
func avLeagueRetryAfter(header string) time.Duration {
	seconds, err := strconv.Atoi(strings.TrimSpace(header))
	if err != nil || seconds <= 0 {
		return 0
	}
	delay := time.Duration(seconds) * time.Second
	if delay > avLeagueMaxRetryAfter {
		return avLeagueMaxRetryAfter
	}
	return delay
}

func (a *AVLeague) searchID(ctx context.Context, name string) (string, error) {
	body, err := a.get(ctx, a.base+"search/search.php?k="+url.QueryEscape(name))
	if err != nil {
		return "", err
	}
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	want := normalizeName(name)
	for _, e := range nodes(doc, func(n *html.Node) bool {
		return n.Data == "div" && hasClass(n, "l-name")
	}) {
		link := first(e, func(n *html.Node) bool { return n.Data == "a" })
		if link == nil {
			continue
		}
		if normalizeName(text(link)) != want {
			continue
		}
		href := attr(link, "href")
		if i := strings.LastIndex(href, "/"); i >= 0 {
			id := strings.TrimSuffix(href[i+1:], ".html")
			if id != "" {
				return id, nil
			}
		}
	}
	return "", nil
}

func (a *AVLeague) fetch(ctx context.Context, id string) (*Profile, error) {
	pageURL := a.base + "actress/" + id + ".html"
	body, err := a.get(ctx, pageURL)
	if err != nil {
		return nil, err
	}
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	p := &Profile{SourceID: id, SourceURL: pageURL}
	if pan := elementByID(doc, "pan"); pan != nil {
		if span := tag(pan, "span"); span != nil {
			p.Name = strings.TrimSpace(text(span))
		} else {
			p.Name = strings.TrimSpace(text(pan))
		}
	}
	// The search already found this actress, so a page without her name is a
	// challenge or layout change, not a miss: report it so the lookup retries.
	if p.Name == "" {
		return nil, fmt.Errorf("av-league actress page %s has no name", id)
	}
	if prof := elementByID(doc, "j-prof"); prof != nil {
		for _, span := range nodes(prof, func(n *html.Node) bool { return n.Data == "span" }) {
			t := text(span)
			if name, aliases, found := strings.Cut(t, ":"); found && strings.Contains(name, "別名") {
				for _, alias := range strings.Split(aliases, "、") {
					if alias = strings.TrimSpace(alias); alias != "" {
						p.Aliases = append(p.Aliases, alias)
					}
				}
			}
		}
	}
	contents := elementByID(doc, "contents")
	for _, tr := range nodes(contents, func(n *html.Node) bool { return n.Data == "tr" }) {
		th := first(tr, func(n *html.Node) bool { return n.Data == "th" })
		td := first(tr, func(n *html.Node) bool { return n.Data == "td" })
		if th == nil || td == nil {
			continue
		}
		label, value := strings.TrimSpace(text(th)), strings.TrimSpace(text(td))
		switch label {
		case "3サイズ":
			p.Measurements, p.CupSize = parseMeasurements(value)
		case "身長":
			p.Height = integer(strings.TrimRight(value, "cm"))
		case "血液型":
			p.BloodType = strings.TrimRight(value, "型")
		case "生年月日":
			p.Birthday = japaneseDate(value)
		case "出身":
			p.Nationality = value
		case "デビュー":
			p.DebutDate = japaneseDate(value)
		}
	}
	// The page has no dedicated avatar: .i-pic-box is a 300x400 profile photo,
	// so av-league contributes gallery images only.
	p.Images = avLeagueGallery(doc, a.base)
	return p, nil
}

func parseMeasurements(s string) (measurements, cup string) {
	var b, w, h int
	for _, item := range strings.Split(s, "/") {
		key, data, found := strings.Cut(item, ":")
		if !found {
			continue
		}
		switch strings.TrimSpace(key) {
		case "B":
			if ss := avLeagueMeasurements.FindStringSubmatch(data); len(ss) == 3 {
				b, _ = strconv.Atoi(ss[1])
				cup = ss[2]
			}
		case "W":
			w = integer(data)
		case "H":
			h = integer(data)
		}
	}
	if b != 0 && w != 0 && h != 0 {
		measurements = fmt.Sprintf("B:%d / W:%d / H:%d", b, w, h)
	}
	return measurements, cup
}

var avLeagueMeasurements = regexp.MustCompile(`(\d+)（([A-Z])）`)

var avLeagueDate = regexp.MustCompile(`^(\d{4})年(\d{1,2})月(\d{1,2})日`)

func japaneseDate(s string) string {
	if m := avLeagueDate.FindStringSubmatch(strings.TrimSpace(s)); m != nil {
		return fmt.Sprintf("%04d-%02d-%02d", integer(m[1]), integer(m[2]), integer(m[3]))
	}
	return ""
}

// avLeagueMaxImages caps the gallery so a prolific actress doesn't flood it.
const avLeagueMaxImages = 20

// avLeagueGallery collects the profile photo(s) in .i-pic-box and the work
// captures (/image/cap_*) in page order, deduplicated and capped. av-league has
// no dedicated avatar, so the profile photo belongs to the gallery.
func avLeagueGallery(doc *html.Node, base string) []string {
	seen := make(map[string]bool)
	var images []string
	add := func(ref string) {
		if len(images) >= avLeagueMaxImages || ref == "" || strings.HasPrefix(ref, "data:") {
			return
		}
		u := absoluteURL(base, ref)
		if u == "" || seen[u] {
			return
		}
		seen[u] = true
		images = append(images, u)
	}
	for _, box := range nodes(doc, func(n *html.Node) bool { return hasClass(n, "i-pic-box") }) {
		for _, img := range nodes(box, func(n *html.Node) bool { return n.Data == "img" }) {
			for _, k := range []string{"src", "data-layzr", "data-src"} {
				add(attr(img, k))
			}
		}
	}
	for _, img := range nodes(doc, func(n *html.Node) bool {
		return n.Data == "img" && strings.Contains(attr(n, "src"), "/image/cap_")
	}) {
		add(attr(img, "src"))
	}
	return images
}

func absoluteURL(base, ref string) string {
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	b, err := url.Parse(base)
	if err != nil {
		return ""
	}
	return b.ResolveReference(u).String()
}
