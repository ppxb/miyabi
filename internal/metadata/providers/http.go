package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/metadata"
	"github.com/ppxb/miyabi/internal/netx"
	"golang.org/x/time/rate"
)

type client struct {
	http          *http.Client
	limiter       *rate.Limiter
	base          string
	cookie        string
	hosts         []string
	cooldownMu    sync.Mutex
	cooldownUntil time.Time
	cooldownError error
}

func (c *client) Close() { c.http.CloseIdleConnections() }

func (c *client) cooldown() error {
	c.cooldownMu.Lock()
	defer c.cooldownMu.Unlock()
	if wait := time.Until(c.cooldownUntil); wait > 0 {
		return &domain.RetryError{Cause: c.cooldownError, After: wait}
	}
	return nil
}

func (c *client) admit(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.cooldown(); err != nil {
		return err
	}
	if err := c.limiter.Wait(ctx); err != nil {
		return err
	}
	return c.cooldown()
}

func (c *client) failed(err error) error {
	if wait, retry := domain.RetryDelay(err); retry {
		c.cooldownMu.Lock()
		until := time.Now().Add(max(wait, 15*time.Second))
		if until.After(c.cooldownUntil) {
			c.cooldownUntil, c.cooldownError = until, err
		}
		defer c.cooldownMu.Unlock()
		return &domain.RetryError{Cause: err, After: time.Until(c.cooldownUntil)}
	}
	return err
}

func newClient(proxy *netx.ProxyManager, base, cookie string, hosts ...string) client {
	return client{http: netx.NewSafeDownloadClient(proxy, 20*time.Second), limiter: rate.NewLimiter(2, 2), base: base, cookie: cookie, hosts: hosts}
}

func (c *client) get(ctx context.Context, target string) ([]byte, error) {
	if err := c.admit(ctx); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("Referer", c.base)
	if strings.HasPrefix(target, c.base) {
		req.Header.Set("Cookie", c.cookie)
	}
	return c.do(req)
}

// postJSON sends a JSON request body and reads a JSON response. The shared
// limiter, cooldown, status handling and body cap apply as for get.
func (c *client) postJSON(ctx context.Context, target string, payload any) ([]byte, error) {
	return c.postJSONWith(ctx, target, payload, nil, "metadata", 16<<20, metadataStatus)
}

// postJSONWith is postJSON with per-call overrides: header entries replace the
// defaults, maxBody caps the response body, source labels generated errors and
// status maps non-200 responses (nil keeps netx.PoliteClient's default).
func (c *client) postJSONWith(ctx context.Context, target string, payload any, header http.Header, source string, maxBody int64, status func(*http.Response) error) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode request: %w", err)
	}
	if err := c.admit(ctx); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Referer", c.base)
	if strings.HasPrefix(target, c.base) {
		req.Header.Set("Cookie", c.cookie)
	}
	for key, values := range header {
		req.Header.Del(key)
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	return c.doWith(req, source, maxBody, status)
}

// metadataStatus maps provider statuses the way they have always been mapped:
// 404 is a miss, any other non-200 is a retryable HTTP error.
func metadataStatus(response *http.Response) error {
	if response.StatusCode == http.StatusNotFound {
		return metadata.ErrNotFound
	}
	return &domain.HTTPError{Source: "metadata", StatusCode: response.StatusCode, RetryAfter: domain.ParseRetryAfter(response.Header.Get("Retry-After"), time.Now())}
}

func (c *client) do(req *http.Request) ([]byte, error) {
	return c.doWith(req, "metadata", 16<<20, metadataStatus)
}

// doWith runs req through the shared polite client. source labels HTTP and
// oversized-response errors, maxBody caps the response body and status maps
// non-200 responses (nil keeps netx.PoliteClient's default).
func (c *client) doWith(req *http.Request, source string, maxBody int64, status func(*http.Response) error) ([]byte, error) {
	polite := netx.PoliteClient{HTTP: c.http, MaxBody: maxBody, Source: source, Status: status}
	body, err := polite.Do(req.Context(), req)
	if err != nil {
		if errors.Is(err, metadata.ErrNotFound) {
			return nil, err
		}
		if errors.Is(err, netx.ErrBodyTooLarge) {
			return nil, fmt.Errorf("%s response exceeds %d MiB", source, maxBody>>20)
		}
		return nil, c.failed(err)
	}
	return body, nil
}

func (c *client) Media(ctx context.Context, target string) (domain.Media, error) {
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return domain.Media{}, domain.E(domain.KindInvalid, "无效的来源图片地址", err)
	}
	allowed := false
	for _, host := range c.hosts {
		if u.Hostname() == host || strings.HasSuffix(u.Hostname(), "."+host) {
			allowed = true
			break
		}
	}
	if !allowed {
		return domain.Media{}, domain.E(domain.KindInvalid, "图片地址不属于此来源", nil)
	}
	body, err := c.get(ctx, target)
	if err != nil {
		return domain.Media{}, err
	}
	return domain.Media{Body: body, ContentType: http.DetectContentType(body)}, nil
}
