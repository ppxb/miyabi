// Package magnetsearch provides the shared fingerprint-backed HTTP client used
// by magnet sources that search a single torrent index.
package magnetsearch

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"

	http "github.com/bogdanfinn/fhttp"
	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/netx"
	"golang.org/x/time/rate"
)

const (
	defaultTimeout = 15 * time.Second
	defaultRate    = 1
	defaultBurst   = 2
	maxBodyBytes   = 8 << 20
	userAgent      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36"
)

// Options describes a single torrent index.
type Options struct {
	// Source is the magnet source ID reported by Name.
	Source string
	// Name is the display name used in upstream error messages.
	Name    string
	BaseURL string
	Timeout time.Duration
	Proxy   *netx.ProxyManager
	Accept  string
	// Endpoint builds the search URL for a normalized code.
	Endpoint func(baseURL, code string) string
	// Parse extracts matching magnets from the response body.
	Parse func(body []byte, code string) ([]domain.Magnet, error)
}

// Client searches one torrent index for magnets by catalogue code.
type Client struct {
	source    string
	name      string
	limiter   *rate.Limiter
	http      netx.FingerprintHTTPClient
	baseURL   string
	accept    string
	endpoint  func(baseURL, code string) string
	parse     func(body []byte, code string) ([]domain.Magnet, error)
	done      chan struct{}
	closeOnce sync.Once
}

// New creates a search client using the shared fingerprint transport.
func New(options Options) (*Client, error) {
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	fingerprint, err := netx.NewProxiedFingerprintClient(options.Proxy, netx.FingerprintOptions{Timeout: timeout, CookieJar: true})
	if err != nil {
		return nil, fmt.Errorf("create %s fingerprint client: %w", options.Name, err)
	}
	client := newClient(options, fingerprint, rate.NewLimiter(rate.Limit(defaultRate), defaultBurst))
	go client.watchProxy(fingerprint)
	return client, nil
}

// NewForTest builds a client around an injected transport with no rate limit.
func NewForTest(transport netx.FingerprintHTTPClient, options Options) *Client {
	return newClient(options, transport, rate.NewLimiter(rate.Inf, 0))
}

func newClient(options Options, transport netx.FingerprintHTTPClient, limiter *rate.Limiter) *Client {
	return &Client{
		source:   options.Source,
		name:     options.Name,
		limiter:  limiter,
		http:     transport,
		baseURL:  options.BaseURL,
		accept:   options.Accept,
		endpoint: options.Endpoint,
		parse:    options.Parse,
		done:     make(chan struct{}),
	}
}

// Name identifies the index as a magnet source.
func (c *Client) Name() string { return c.source }

func (c *Client) watchProxy(fingerprint *netx.ProxiedFingerprintClient) {
	fingerprint.Watch(c.done, func() {
		_ = fingerprint.Refresh()
	})
}

// Find returns the magnets whose search result matches the code.
func (c *Client) Find(ctx context.Context, ref domain.MovieRef) ([]domain.Magnet, error) {
	code := codeid.Normalize(ref.Code)
	if code == "" {
		return nil, nil
	}
	body, err := c.search(ctx, code)
	if err != nil {
		return nil, err
	}
	return c.parse(body, code)
}

func (c *Client) search(ctx context.Context, code string) ([]byte, error) {
	if err := c.limiter.Wait(ctx); err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint(c.baseURL, code), nil)
	if err != nil {
		return nil, fmt.Errorf("create %s request: %w", c.name, err)
	}
	request.Header.Set("User-Agent", userAgent)
	request.Header.Set("Accept", c.accept)

	response, err := c.http.Do(request)
	if err != nil {
		return nil, domain.E(domain.KindUpstream, c.name+" 请求失败", err)
	}
	defer response.Body.Close()
	if response.StatusCode == 403 || response.StatusCode == 503 {
		_, _ = io.CopyN(io.Discard, response.Body, 4096)
		return nil, domain.Blocked(fmt.Sprintf("%s 返回状态 %d", c.name, response.StatusCode))
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, _ = io.CopyN(io.Discard, response.Body, 4096)
		return nil, domain.E(domain.KindUpstream, fmt.Sprintf("%s 返回状态 %d", c.name, response.StatusCode), nil)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBodyBytes))
	if err != nil {
		return nil, domain.E(domain.KindUpstream, "读取 "+c.name+" 响应失败", err)
	}
	if netx.IsCloudflareInterstitial(body) {
		return nil, domain.Blocked(c.name + " 遇到 Cloudflare 挑战")
	}
	return body, nil
}

// Close releases the transport and stops proxy watching. Safe to call twice.
func (c *Client) Close() {
	c.closeOnce.Do(func() {
		close(c.done)
		if fingerprint, ok := c.http.(*netx.ProxiedFingerprintClient); ok {
			fingerprint.Close()
		}
	})
}
