package actors

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/htmlx"
	"github.com/ppxb/miyabi/internal/netx"
	"golang.org/x/net/html"
	"golang.org/x/time/rate"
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
	http   *netx.Client
	direct *netx.Client
	proxy  *netx.ProxyManager
	base   string

	// limiter spaces requests; nil disables throttling (used by tests).
	limiter *rate.Limiter
	mu      sync.Mutex
	// directOnly is set once the configured proxy is refused with 403; later
	// requests then bypass it until the proxy configuration changes.
	directOnly      bool
	directOnlyProxy string
	// forbidden counts consecutive 403 responses; cooldownUntil is when the
	// circuit breaker closes again.
	forbidden     int
	cooldownUntil time.Time
}

func avLeagueClientConfig(limiter *rate.Limiter) netx.Config {
	return netx.Config{
		Source:  "av-league",
		Limiter: limiter,
		MaxBody: 4 << 20,
		Status:  avLeagueStatus,
	}
}

func NewAVLeague(proxy *netx.ProxyManager) *AVLeague {
	limiter := rate.NewLimiter(rate.Every(avLeagueMinInterval), 1)
	config := avLeagueClientConfig(limiter)
	return &AVLeague{
		http:    netx.NewStd(proxy, 25*time.Second, config),
		direct:  netx.NewStd(nil, 25*time.Second, config),
		proxy:   proxy,
		base:    "https://www.av-league.com/",
		limiter: limiter,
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
	proxyURL := a.proxiedURL()
	if proxyURL != "" {
		data, err := a.download(ctx, a.http, target)
		if !errors.Is(err, errAVLeagueForbidden) {
			return data, err
		}
		a.useDirectOnly(proxyURL)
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

// avLeagueStatus maps a non-200 response: 403 stays a route-level sentinel and
// 429 keeps its capped Retry-After hint for the download backoff.
func avLeagueStatus(response *netx.Response) error {
	if response.StatusCode == http.StatusForbidden {
		return errAVLeagueForbidden
	}
	retryAfter := time.Duration(0)
	if response.StatusCode == http.StatusTooManyRequests {
		retryAfter = min(domain.ParseRetryAfter(response.Header.Get("Retry-After"), time.Now()), avLeagueMaxRetryAfter)
	}
	return &domain.HTTPError{Source: "av-league", StatusCode: response.StatusCode, RetryAfter: retryAfter}
}

// download makes one route's request up to three times, backing off on rate
// limiting and transient server errors. A 403 is final for the route and does
// not touch the circuit breaker; get owns that decision.
func (a *AVLeague) download(ctx context.Context, client *netx.Client, target string) ([]byte, error) {
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		request := netx.Request{
			Method: http.MethodGet,
			URL:    target,
			Header: http.Header{"Accept-Language": {"ja"}},
		}
		response, err := client.Do(ctx, request, netx.Call{MaxBody: 4 << 20})
		if errors.Is(err, errAVLeagueForbidden) {
			return nil, err
		}
		if err == nil {
			a.resetForbidden()
			return response.Body, nil
		}
		var responseErr *domain.HTTPError
		if !errors.As(err, &responseErr) {
			return nil, err
		}
		a.resetForbidden()
		lastErr = err
		// Back off on rate limiting / transient server errors.
		if responseErr.StatusCode != http.StatusTooManyRequests && responseErr.StatusCode < 500 {
			return nil, err
		}
		if attempt == 3 {
			break
		}
		delay := time.Duration(attempt) * 2 * time.Second
		if responseErr.RetryAfter > 0 {
			delay = responseErr.RetryAfter
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
	return nil, lastErr
}

// proxiedURL returns the configured proxy when requests should use it. A
// changed or disabled proxy clears a previous 403 fallback so the new route is
// tried again. Tests that build AVLeague by hand without a manager get "".
func (a *AVLeague) proxiedURL() string {
	var current string
	if a.proxy != nil {
		if u := a.proxy.Resolve(); u != nil {
			current = u.String()
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.directOnly && (current == "" || a.directOnlyProxy != current) {
		a.directOnly = false
		a.directOnlyProxy = ""
		a.forbidden = 0
	}
	if a.directOnly {
		return ""
	}
	return current
}

// proxyActive reports whether the next request should use the configured proxy.
func (a *AVLeague) proxyActive() bool { return a.proxiedURL() != "" }

func (a *AVLeague) useDirectOnly(proxyURL string) {
	a.mu.Lock()
	a.directOnly = true
	a.directOnlyProxy = proxyURL
	a.mu.Unlock()
}

// directClient returns the client that bypasses the proxy. Tests that build
// AVLeague by hand only set http, which is direct when no manager is involved.
func (a *AVLeague) directClient() *netx.Client {
	if a.direct != nil {
		return a.direct
	}
	return a.http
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

func (a *AVLeague) searchID(ctx context.Context, name string) (string, error) {
	body, err := a.get(ctx, a.base+"search/search.php?k="+url.QueryEscape(name))
	if err != nil {
		return "", err
	}
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	want := domain.NormalizeActorName(name)
	for _, e := range htmlx.Nodes(doc, func(n *html.Node) bool {
		return n.Data == "div" && htmlx.HasClass(n, "l-name")
	}) {
		link := htmlx.First(e, func(n *html.Node) bool { return n.Data == "a" })
		if link == nil {
			continue
		}
		if domain.NormalizeActorName(htmlx.Text(link)) != want {
			continue
		}
		href := htmlx.Attr(link, "href")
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
	if pan := htmlx.ElementByID(doc, "pan"); pan != nil {
		if span := htmlx.Tag(pan, "span"); span != nil {
			p.Name = strings.TrimSpace(htmlx.Text(span))
		} else {
			p.Name = strings.TrimSpace(htmlx.Text(pan))
		}
	}
	// The search already found this actress, so a page without her name is a
	// challenge or layout change, not a miss: report it so the lookup retries.
	if p.Name == "" {
		return nil, fmt.Errorf("av-league actress page %s has no name", id)
	}
	if prof := htmlx.ElementByID(doc, "j-prof"); prof != nil {
		for _, span := range htmlx.Nodes(prof, func(n *html.Node) bool { return n.Data == "span" }) {
			t := htmlx.Text(span)
			if name, aliases, found := strings.Cut(t, ":"); found && strings.Contains(name, "別名") {
				for _, alias := range strings.Split(aliases, "、") {
					if alias = strings.TrimSpace(alias); alias != "" {
						p.Aliases = append(p.Aliases, alias)
					}
				}
			}
		}
	}
	contents := htmlx.ElementByID(doc, "contents")
	for _, tr := range htmlx.Nodes(contents, func(n *html.Node) bool { return n.Data == "tr" }) {
		th := htmlx.First(tr, func(n *html.Node) bool { return n.Data == "th" })
		td := htmlx.First(tr, func(n *html.Node) bool { return n.Data == "td" })
		if th == nil || td == nil {
			continue
		}
		label, value := strings.TrimSpace(htmlx.Text(th)), strings.TrimSpace(htmlx.Text(td))
		switch label {
		case "3サイズ":
			p.Measurements, p.CupSize = parseMeasurements(value)
		case "身長":
			p.Height = htmlx.Integer(strings.TrimRight(value, "cm"))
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
			w = htmlx.Integer(data)
		case "H":
			h = htmlx.Integer(data)
		}
	}
	if b != 0 && w != 0 && h != 0 {
		measurements = fmt.Sprintf("B:%d / W:%d / H:%d", b, w, h)
	}
	return measurements, cup
}

var avLeagueMeasurements = regexp.MustCompile(`(\d+)（([A-Z])）`)

func japaneseDate(s string) string { return htmlx.JapaneseDate(s) }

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
		u := htmlx.Absolute(base, ref)
		if u == "" || seen[u] {
			return
		}
		seen[u] = true
		images = append(images, u)
	}
	for _, box := range htmlx.Nodes(doc, func(n *html.Node) bool { return htmlx.HasClass(n, "i-pic-box") }) {
		for _, img := range htmlx.Nodes(box, func(n *html.Node) bool { return n.Data == "img" }) {
			for _, k := range []string{"src", "data-layzr", "data-src"} {
				add(htmlx.Attr(img, k))
			}
		}
	}
	for _, img := range htmlx.Nodes(doc, func(n *html.Node) bool {
		return n.Data == "img" && strings.Contains(htmlx.Attr(n, "src"), "/image/cap_")
	}) {
		add(htmlx.Attr(img, "src"))
	}
	return images
}
