package javbus

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/url"
	"strings"
	"time"

	http "github.com/bogdanfinn/fhttp"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/netx"
	"github.com/ppxb/miyabi/internal/ttlcache"
	"golang.org/x/sync/singleflight"
	"golang.org/x/time/rate"
)

// JavBus has a single public endpoint; there are no mirrors to manage.
const (
	baseURL        = "https://www.javbus.com"
	defaultTimeout = 15 * time.Second
	defaultRate    = 1
	defaultBurst   = 2
	maxBodyBytes   = 2 << 20

	detailCacheTTL = 5 * time.Minute
	detailCacheCap = 256
)

type HTTPClient = netx.FingerprintHTTPClient

// Options configures a JavBus client.
type Options struct {
	Timeout time.Duration
	Proxy   *netx.ProxyManager

	testClient HTTPClient
}

// Client accesses JavBus for movie magnets and metadata.
type Client struct {
	fetch *netx.Client

	cache *ttlcache.Cache[string, string]
	group singleflight.Group
}

// javbusStatus leaves response semantics to validateResponse except for
// redirects, whose bodies must not be consumed.
func javbusStatus(response *netx.Response) error {
	if response.StatusCode == 301 || response.StatusCode == 302 {
		return netx.ErrSkipBody
	}
	return nil
}

func javbusFetchConfig(limiter *rate.Limiter) netx.Config {
	return netx.Config{
		Source:  "javbus",
		Limiter: limiter,
		MaxBody: maxBodyBytes,
		Status:  javbusStatus,
		CloudflareError: func() error {
			return domain.Blocked("JavBus 触发了 Cloudflare 验证")
		},
	}
}

type defaultTestHTTPClient struct{}

func (defaultTestHTTPClient) Do(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: 404,
		Body:       io.NopCloser(strings.NewReader("not found")),
		Header:     make(http.Header),
	}, nil
}

func (defaultTestHTTPClient) CloseIdleConnections() {}

// New creates a JavBus client.
func New(options Options) (*Client, error) {
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	limiter := rate.NewLimiter(rate.Limit(defaultRate), defaultBurst)
	if options.testClient != nil {
		return &Client{
			fetch: netx.NewFingerprintWithHTTP(options.testClient, javbusFetchConfig(limiter)),
			cache: ttlcache.New[string, string](detailCacheTTL, detailCacheCap),
		}, nil
	}
	fetch, err := netx.NewFingerprint(options.Proxy, timeout, javbusFetchConfig(limiter))
	if err != nil {
		return nil, fmt.Errorf("create JavBus fingerprint client: %w", err)
	}
	return &Client{
		fetch: fetch,
		cache: ttlcache.New[string, string](detailCacheTTL, detailCacheCap),
	}, nil
}

// NewForTest creates a JavBus client for testing.
func NewForTest(testClients ...HTTPClient) *Client {
	var cl HTTPClient = defaultTestHTTPClient{}
	if len(testClients) > 0 && testClients[0] != nil {
		cl = testClients[0]
	}
	return &Client{
		fetch: netx.NewFingerprintWithHTTP(cl, javbusFetchConfig(rate.NewLimiter(rate.Inf, 0))),
		cache: ttlcache.New[string, string](detailCacheTTL, detailCacheCap),
	}
}

// Name identifies the magnet source.
func (c *Client) Name() string {
	return domain.MagnetSourceJavBus
}

// Find retrieves magnets for the specified movie reference.
func (c *Client) Find(ctx context.Context, ref domain.MovieRef) ([]domain.Magnet, error) {
	code := strings.TrimSpace(ref.Code)
	if code == "" {
		return nil, nil
	}

	// Skip categories JavBus does not curate or formats with irregular quality.
	if ref.Zone == domain.ZoneWestern || ref.Zone == domain.ZoneAnime || ref.Zone == domain.ZoneFC2 {
		return nil, nil
	}
	if strings.HasPrefix(strings.ToUpper(code), "FC2") {
		return nil, nil
	}

	gid, uc, img, err := c.ensureDetailParams(ctx, code)
	if err != nil {
		return nil, err
	}
	if gid == "" {
		// Movie was not found on JavBus.
		return nil, nil
	}

	return c.fetchMagnets(ctx, code, gid, uc, img)
}

func (c *Client) ensureDetailParams(ctx context.Context, code string) (gid, uc, img string, err error) {
	body, err := c.MoviePage(ctx, code)
	if err != nil || body == "" {
		return "", "", "", err
	}
	params, err := extractDetailParams(body)
	return params.GID, params.UC, params.Img, err
}

// MoviePage retrieves the verified page shared by metadata and magnet parsing.
// Successful pages are cached briefly so a metadata scrape and the magnet lookup
// for the same code share one HTTP request. Callers must pass a normalized code
// (the metadata and catalogue magnet paths both normalize before calling).
func (c *Client) MoviePage(ctx context.Context, code string) (string, error) {
	if body, ok := c.cache.Get(code); ok {
		return body, nil
	}
	// The flight is shared by every caller for this code, so it must not be
	// cancelled by whichever caller happened to start it; the HTTP client's
	// timeout still bounds the request. Waiters stop with their own context.
	result := c.group.DoChan(code, func() (any, error) {
		if body, ok := c.cache.Get(code); ok {
			return body, nil
		}
		body, err := c.fetchPage(context.WithoutCancel(ctx), code)
		if err != nil {
			return "", err
		}
		if body != "" {
			c.cache.Set(code, body)
		}
		return body, nil
	})
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case res := <-result:
		if res.Err != nil {
			return "", res.Err
		}
		return res.Val.(string), nil
	}
}

// fetchPage performs the detail request without consulting the cache.
func (c *Client) fetchPage(ctx context.Context, code string) (string, error) {
	detailURL := fmt.Sprintf("%s/%s?existmag=all", baseURL, url.PathEscape(code))
	resp, err := c.get(ctx, detailURL, "详情页", http.Header{
		"Accept": {"text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"},
	})
	if err != nil {
		return "", err
	}

	if resp.StatusCode == 301 || resp.StatusCode == 302 {
		location := resp.Header.Get("Location")
		if strings.Contains(location, "driver-verify") {
			return "", domain.Blocked("JavBus 需要进行驱动验证")
		}
		return "", domain.E(domain.KindUpstream, fmt.Sprintf("JavBus 发生了意外重定向：%s", location), nil)
	}

	body := string(resp.Body)
	if resp.StatusCode == 404 || isNotFoundPage(body) {
		return "", nil
	}

	if err := c.validateResponse(resp.StatusCode, body); err != nil {
		return "", err
	}

	return body, nil
}

func (c *Client) fetchMagnets(ctx context.Context, code, gid, uc, img string) ([]domain.Magnet, error) {
	floor := rand.IntN(1000) + 1
	ajaxURL := fmt.Sprintf("%s/ajax/uncledatoolsbyajax.php?gid=%s&lang=zh&img=%s&uc=%s&floor=%d",
		baseURL, url.QueryEscape(gid), url.QueryEscape(img), url.QueryEscape(uc), floor)

	resp, err := c.get(ctx, ajaxURL, "磁力列表", http.Header{
		"Referer":          {fmt.Sprintf("%s/%s", baseURL, url.PathEscape(code))},
		"X-Requested-With": {"XMLHttpRequest"},
	})
	if err != nil {
		return nil, err
	}

	if resp.StatusCode == 301 || resp.StatusCode == 302 {
		return nil, domain.Blocked("JavBus 需要进行驱动验证")
	}

	body := string(resp.Body)
	if err := c.validateResponse(resp.StatusCode, body); err != nil {
		return nil, err
	}

	return parseMagnetsHTML(body)
}

// get shares transport handling; the shared client reads the bounded body so
// callers only interpret status/headers/content.
func (c *Client) get(ctx context.Context, requestURL, operation string, headers http.Header) (*netx.Response, error) {
	request := netx.Request{
		Method: "GET",
		URL:    requestURL,
		Header: make(map[string][]string, len(headers)+2),
	}
	for key, values := range headers {
		request.Header[key] = values
	}
	request.Header["Cookie"] = []string{"dv=1; existmag=all"}
	resp, err := c.fetch.Do(ctx, request, netx.Call{})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, netx.ErrBodyTooLarge) {
			return nil, domain.E(domain.KindUpstream, "读取 JavBus "+operation+"响应失败", err)
		}
		var readErr *netx.ReadError
		if errors.As(err, &readErr) {
			return nil, domain.E(domain.KindUpstream, "读取 JavBus "+operation+"响应失败", readErr.Err)
		}
		if errors.Is(err, domain.ErrBlocked) {
			return nil, err
		}
		return nil, domain.E(domain.KindUpstream, "JavBus "+operation+"请求失败", err)
	}
	return resp, nil
}

func (c *Client) validateResponse(status int, body string) error {
	if isCloudflareChallenge(body) || status == 403 || status == 503 {
		return domain.Blocked("JavBus 触发了 Cloudflare 验证")
	}
	if isDriverVerify(body) {
		return domain.Blocked("JavBus 需要进行驱动验证")
	}
	if status < 200 || status >= 300 {
		return domain.E(domain.KindUpstream, fmt.Sprintf("JavBus 返回了异常状态码 %d", status), nil)
	}
	return nil
}

// Close releases network resources and proxy watching.
func (c *Client) Close() {
	if c.fetch != nil {
		c.fetch.Close()
	}
}
