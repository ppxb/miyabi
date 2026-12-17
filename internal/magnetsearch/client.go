// Package magnetsearch provides the shared fingerprint-backed HTTP client used
// by magnet sources that search a single torrent index.
package magnetsearch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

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
	source   string
	name     string
	fetch    *netx.Client
	baseURL  string
	accept   string
	endpoint func(baseURL, code string) string
	parse    func(body []byte, code string) ([]domain.Magnet, error)
}

func fetchConfig(name string, limiter *rate.Limiter) netx.Config {
	return netx.Config{
		Source:  name,
		Limiter: limiter,
		MaxBody: maxBodyBytes,
		CloudflareError: func() error {
			return domain.Blocked(name + " 遇到 Cloudflare 挑战")
		},
	}
}

// New creates a search client using the shared fingerprint transport.
func New(options Options) (*Client, error) {
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	fetch, err := netx.NewFingerprint(options.Proxy, timeout, fetchConfig(options.Name, rate.NewLimiter(rate.Limit(defaultRate), defaultBurst)))
	if err != nil {
		return nil, fmt.Errorf("create %s fingerprint client: %w", options.Name, err)
	}
	return newClient(options, fetch), nil
}

// NewForTest builds a client around an injected transport with no rate limit.
func NewForTest(transport netx.FingerprintHTTPClient, options Options) *Client {
	fetch := netx.NewFingerprintWithHTTP(transport, fetchConfig(options.Name, rate.NewLimiter(rate.Inf, 0)))
	return newClient(options, fetch)
}

func newClient(options Options, fetch *netx.Client) *Client {
	return &Client{
		source:   options.Source,
		name:     options.Name,
		fetch:    fetch,
		baseURL:  options.BaseURL,
		accept:   options.Accept,
		endpoint: options.Endpoint,
		parse:    options.Parse,
	}
}

// Name identifies the index as a magnet source.
func (c *Client) Name() string { return c.source }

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
	request := netx.Request{
		Method: http.MethodGet,
		URL:    c.endpoint(c.baseURL, code),
		Header: http.Header{"Accept": {c.accept}},
	}
	response, err := c.fetch.Do(ctx, request, netx.Call{
		MaxBody: maxBodyBytes,
		Status: func(response *netx.Response) error {
			if response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusServiceUnavailable {
				return domain.Blocked(fmt.Sprintf("%s 返回状态 %d", c.name, response.StatusCode))
			}
			if response.StatusCode < 200 || response.StatusCode >= 300 {
				return domain.E(domain.KindUpstream, fmt.Sprintf("%s 返回状态 %d", c.name, response.StatusCode), nil)
			}
			return nil
		},
	})
	if err != nil {
		var kind domain.HasKind
		if errors.As(err, &kind) {
			return nil, err
		}
		if errors.Is(err, netx.ErrBodyTooLarge) {
			return nil, domain.E(domain.KindUpstream, "读取 "+c.name+" 响应失败", err)
		}
		var readErr *netx.ReadError
		if errors.As(err, &readErr) {
			return nil, domain.E(domain.KindUpstream, "读取 "+c.name+" 响应失败", readErr.Err)
		}
		return nil, domain.E(domain.KindUpstream, c.name+" 请求失败", err)
	}
	return response.Body, nil
}

// Close releases the transport and stops proxy watching. Safe to call twice.
func (c *Client) Close() {
	if c.fetch != nil {
		c.fetch.Close()
	}
}
