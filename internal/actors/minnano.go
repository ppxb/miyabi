package actors

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	cloudscraper "github.com/Advik-B/cloudscraper/lib"
	"github.com/Advik-B/cloudscraper/lib/proxy"
	useragent "github.com/Advik-B/cloudscraper/lib/user_agent"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/htmlx"
	"github.com/ppxb/miyabi/internal/netx"
	"github.com/ppxb/miyabi/internal/syncx"
	"golang.org/x/net/html"
	"golang.org/x/time/rate"
)

// MinNano adapts minnano-av.com actress profiles (aliases, birthday, sizes,
// blood type, birthplace, hobbies, debut work and a portrait). The site answers
// actress searches with a Cloudflare challenge, so requests go through
// cloudscraper, which keeps one solved session per proxy.
type MinNano struct {
	proxy *netx.ProxyManager
	base  string

	mu             sync.Mutex
	current        *minnanoSession
	gate           *netx.RequestGate
	newScraper     func(proxyURL string) (*cloudscraper.Scraper, error)
	requestTimeout time.Duration
}

// minnanoSession serializes requests on one scraper because the library swaps
// Transport.Proxy per request without synchronization, so concurrent Gets on
// one scraper race. A cancelled request abandons its session; the next lookup
// builds a fresh scraper instead of waiting behind the still-running call.
type minnanoSession struct {
	scraper  *cloudscraper.Scraper
	proxyKey string
	lock     syncx.ContextLock
	ctx      context.Context
	cancel   context.CancelFunc
}

func newMinNanoSession(scraper *cloudscraper.Scraper, proxyKey string) *minnanoSession {
	ctx, cancel := context.WithCancel(context.Background())
	return &minnanoSession{scraper: scraper, proxyKey: proxyKey, ctx: ctx, cancel: cancel}
}

const minnanoRequestTimeout = 20 * time.Second

func NewMinNano(proxy *netx.ProxyManager) *MinNano {
	return &MinNano{
		proxy:          proxy,
		base:           "https://www.minnano-av.com/",
		gate:           netx.NewRequestGate(rate.NewLimiter(2, 2)),
		requestTimeout: minnanoRequestTimeout,
	}
}

func (*MinNano) Name() string { return "minnano-av" }

func (m *MinNano) Lookup(ctx context.Context, name string) (*Profile, error) {
	session, err := m.sessionFor()
	if err != nil {
		return nil, err
	}
	searchURL := m.base + "search_result.php?search_scope=actress&search_word=" + url.QueryEscape(name) + "&search=search"
	body, err := m.get(ctx, session, searchURL)
	if err != nil {
		return nil, err
	}
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	// An exact hit renders the profile page itself; canonical names the actress.
	if id := minnanoPageID(doc); id != "" {
		return minnanoProfile(doc, m.base+"actress"+id+".html", id)
	}
	// A loose hit renders the result list; open the matching actress page.
	if minnanoIsList(doc) {
		id := minnanoListMatch(doc, name)
		if id == "" {
			// The list is a valid response without our exact name, so this is a
			// miss, not a challenge.
			return nil, ErrProviderNotFound
		}
		pageURL := m.base + "actress" + id + ".html"
		body, err := m.get(ctx, session, pageURL)
		if err != nil {
			return nil, err
		}
		doc, err := html.Parse(bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		if minnanoPageID(doc) != id {
			return nil, fmt.Errorf("minnano-av actress page %s is unrecognizable", id)
		}
		return minnanoProfile(doc, pageURL, id)
	}
	// Anything else (challenge or layout change) is an error so enrichment
	// retries later.
	return nil, fmt.Errorf("minnano-av search for %q returned an unrecognized page", name)
}

// sessionFor returns a session bound to the proxy currently configured, so a
// proxy change (and its new egress address) gets a fresh solved session.
func (m *MinNano) sessionFor() (*minnanoSession, error) {
	proxyURL := ""
	if m.proxy != nil {
		if u := m.proxy.Resolve(); u != nil {
			proxyURL = u.String()
		}
	}
	m.mu.Lock()
	if m.current != nil && m.current.proxyKey == proxyURL {
		current := m.current
		m.mu.Unlock()
		return current, nil
	}
	scraper, err := m.buildScraper(proxyURL)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	replaced := m.current
	session := newMinNanoSession(scraper, proxyURL)
	m.current = session
	m.mu.Unlock()
	if replaced != nil && replaced.cancel != nil {
		replaced.cancel()
	}
	return session, nil
}

func (m *MinNano) buildScraper(proxyURL string) (*cloudscraper.Scraper, error) {
	if m.newScraper != nil {
		return m.newScraper(proxyURL)
	}
	options := []cloudscraper.ScraperOption{
		cloudscraper.WithBrowser(useragent.Config{Browser: "chrome", Platform: "windows", Desktop: true}),
		// Plain 403s recurse without bound inside the library's 403 retry, so
		// let them surface as errors and retry on the next enrichment instead.
		// Cloudflare challenges are detected before this path and still solved.
		cloudscraper.WithSessionConfig(false, time.Hour, 0),
	}
	if proxyURL != "" {
		options = append(options, cloudscraper.WithProxies([]string{proxyURL}, proxy.Sequential, 5*time.Minute))
	}
	return cloudscraper.New(options...)
}

func (m *MinNano) abandon(session *minnanoSession) {
	m.mu.Lock()
	if m.current == session {
		m.current = nil
	}
	m.mu.Unlock()
	if session.cancel != nil {
		session.cancel()
	}
}

func (m *MinNano) get(ctx context.Context, session *minnanoSession, target string) ([]byte, error) {
	if m.gate != nil {
		if err := m.gate.Wait(ctx); err != nil {
			return nil, err
		}
	}
	for {
		sessionCtx := session.ctx
		if sessionCtx == nil {
			sessionCtx = context.Background()
		}
		merged, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(sessionCtx, cancel)
		lockErr := session.lock.Lock(merged)
		stop()
		cancel()
		if lockErr == nil {
			if sessionCtx.Err() != nil {
				session.lock.Unlock()
				next, err := m.sessionFor()
				if err != nil {
					return nil, err
				}
				session = next
				continue
			}
			break
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if sessionCtx.Err() != nil {
			next, err := m.sessionFor()
			if err != nil {
				return nil, err
			}
			session = next
			continue
		}
		return nil, lockErr
	}
	type result struct {
		body []byte
		err  error
	}
	// cloudscraper cannot bind a request to a context, so the request itself
	// keeps running after ctx ends. It releases this session's lock when done;
	// a timeout abandons the session so later lookups use a fresh scraper.
	done := make(chan result, 1)
	go func() {
		defer session.lock.Unlock()
		resp, err := session.scraper.Get(target)
		if err != nil {
			done <- result{err: err}
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			done <- result{err: fmt.Errorf("minnano-av status %d", resp.StatusCode)}
			return
		}
		body, err := netx.ReadBody(resp.Body, 4<<20)
		if err != nil {
			done <- result{err: err}
			return
		}
		if netx.IsCloudflareInterstitial(body) {
			done <- result{err: domain.Blocked("minnano-av 遇到 Cloudflare 挑战")}
			return
		}
		done <- result{body: body}
	}()
	timeout := m.requestTimeout
	if timeout <= 0 {
		timeout = minnanoRequestTimeout
	}
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case <-requestCtx.Done():
		m.abandon(session)
		return nil, requestCtx.Err()
	case res := <-done:
		return res.body, res.err
	}
}

var minnanoActressURL = regexp.MustCompile(`actress(\d+)\.html`)

// minnanoPageID reports the actress id of a profile page, empty on list pages.
func minnanoPageID(doc *html.Node) string {
	for _, link := range htmlx.Nodes(doc, func(n *html.Node) bool {
		return n.Data == "link" && htmlx.Attr(n, "rel") == "canonical"
	}) {
		if m := minnanoActressURL.FindStringSubmatch(htmlx.Attr(link, "href")); m != nil {
			return m[1]
		}
	}
	for _, meta := range htmlx.Nodes(doc, func(n *html.Node) bool {
		return n.Data == "meta" && htmlx.Attr(n, "property") == "og:url"
	}) {
		if m := minnanoActressURL.FindStringSubmatch(htmlx.Attr(meta, "content")); m != nil {
			return m[1]
		}
	}
	return ""
}

// minnanoIsList reports whether the page is an actress result list.
func minnanoIsList(doc *html.Node) bool {
	if htmlx.First(doc, func(n *html.Node) bool { return n.Data == "table" && htmlx.HasClass(n, "tbllist") }) != nil {
		return true
	}
	return htmlx.First(doc, func(n *html.Node) bool {
		return n.Data == "a" && minnanoActressURL.MatchString(htmlx.Attr(n, "href"))
	}) != nil
}

// minnanoListMatch finds the result-list entry whose name equals the search
// name, tolerating the spacing variants NormalizeActorName drops.
func minnanoListMatch(doc *html.Node, name string) string {
	want := domain.NormalizeActorName(name)
	for _, link := range htmlx.Nodes(doc, func(n *html.Node) bool {
		return n.Data == "a" && minnanoActressURL.MatchString(htmlx.Attr(n, "href"))
	}) {
		label := htmlx.Text(link)
		if label == "" {
			if img := htmlx.First(link, func(n *html.Node) bool { return n.Data == "img" }); img != nil {
				label = htmlx.Attr(img, "alt")
			}
		}
		if domain.NormalizeActorName(label) != want {
			continue
		}
		if m := minnanoActressURL.FindStringSubmatch(htmlx.Attr(link, "href")); m != nil {
			return m[1]
		}
	}
	return ""
}

// minnanoProfile reads the act-profile table of one actress page.
func minnanoProfile(doc *html.Node, pageURL, id string) (*Profile, error) {
	prof := htmlx.First(doc, func(n *html.Node) bool { return n.Data == "div" && htmlx.HasClass(n, "act-profile") })
	if prof == nil {
		return nil, fmt.Errorf("minnano-av actress page %s has no profile table", id)
	}
	p := &Profile{SourceID: id, SourceURL: pageURL}
	if h2 := htmlx.First(prof, func(n *html.Node) bool { return n.Data == "h2" }); h2 != nil {
		p.Name = minnanoName(htmlx.Text(h2))
	}
	if p.Name == "" {
		return nil, fmt.Errorf("minnano-av actress page %s has no name", id)
	}
	for _, tr := range htmlx.Nodes(prof, func(n *html.Node) bool { return n.Data == "tr" }) {
		span := htmlx.First(tr, func(n *html.Node) bool { return n.Data == "span" })
		if span == nil {
			continue
		}
		label := htmlx.Text(span)
		value := strings.TrimSpace(strings.TrimPrefix(htmlx.Text(tr), label))
		switch label {
		case "別名":
			if alias := minnanoAlias(value); alias != "" && alias != p.Name {
				p.Aliases = append(p.Aliases, alias)
			}
		case "生年月日":
			p.Birthday = htmlx.FindJapaneseDate(value)
		case "サイズ":
			p.Height, p.CupSize, p.Measurements = minnanoSizes(value)
		case "血液型":
			p.BloodType = strings.TrimSpace(strings.TrimSuffix(value, "型"))
		case "出身地":
			p.Nationality = value
		case "趣味・特技":
			p.Hobby = value
		case "デビュー作品":
			p.DebutDate = htmlx.FindJapaneseDate(value)
		}
	}
	if images := minnanoImages(doc, p.Name, pageURL); len(images) > 0 && !isPlaceholderAvatarURL(images[0]) {
		p.Avatar = images[0]
	}
	return p, nil
}

var minnanoCupRe = regexp.MustCompile(`([A-Z])カップ`)

// minnanoSizes parses "T159 / B88(Gカップ) / W57 / H83 / S23.5".
func minnanoSizes(s string) (height int, cup, measurements string) {
	var b, w, h int
	for _, item := range strings.Split(s, "/") {
		item = strings.TrimSpace(item)
		switch {
		case strings.HasPrefix(item, "T"):
			height = htmlx.Integer(item)
		case strings.HasPrefix(item, "B"):
			b = htmlx.Integer(item)
			if m := minnanoCupRe.FindStringSubmatch(item); m != nil {
				cup = m[1]
			}
		case strings.HasPrefix(item, "W"):
			w = htmlx.Integer(item)
		case strings.HasPrefix(item, "H"):
			h = htmlx.Integer(item)
		}
	}
	if b > 0 && w > 0 && h > 0 {
		measurements = fmt.Sprintf("B:%d / W:%d / H:%d", b, w, h)
	}
	return height, cup, measurements
}

// minnanoName keeps the main spelling of an h2 like
// "三上悠亜 （みかみゆあ / Mikami Yua）".
func minnanoName(s string) string {
	if i := strings.IndexAny(s, "（( "); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// minnanoAlias drops the kana/romanized parenthetical of an alias cell.
func minnanoAlias(s string) string {
	if i := strings.IndexAny(s, "（("); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// minnanoImages returns the actress portrait, preferring the image labelled
// with her name over the first portrait on the page.
func minnanoImages(doc *html.Node, name, base string) []string {
	fallback := ""
	for _, img := range htmlx.Nodes(doc, func(n *html.Node) bool { return n.Data == "img" }) {
		src := htmlx.Attr(img, "src")
		if !strings.Contains(src, "p_actress_125_125/") {
			continue
		}
		u := htmlx.Absolute(base, src)
		if u == "" {
			continue
		}
		if htmlx.Attr(img, "title") == name || htmlx.Attr(img, "alt") == name {
			return []string{u}
		}
		if fallback == "" {
			fallback = u
		}
	}
	if fallback != "" {
		return []string{fallback}
	}
	return nil
}
