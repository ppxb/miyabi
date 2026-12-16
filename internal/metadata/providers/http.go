package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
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
	body, _, err := c.getWithHeaders(ctx, target)
	return body, err
}

func (c *client) getHTML(ctx context.Context, target string) (string, error) {
	body, header, err := c.getWithHeaders(ctx, target)
	if err != nil {
		return "", err
	}
	return decodeHTML(body, header.Get("Content-Type")), nil
}

// getHTMLAccept fetches an HTML page that only serves pages matching a
// specific Accept header.
func (c *client) getHTMLAccept(ctx context.Context, target, accept string) (string, error) {
	if err := c.admit(ctx); err != nil {
		return "", err
	}
	req, err := c.request(ctx, target)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", accept)
	body, header, err := c.doWith(req, "metadata", 16<<20, metadataStatus)
	if err != nil {
		return "", err
	}
	return decodeHTML(body, header.Get("Content-Type")), nil
}

func (c *client) getWithHeaders(ctx context.Context, target string) ([]byte, http.Header, error) {
	if err := c.admit(ctx); err != nil {
		return nil, nil, err
	}
	req, err := c.request(ctx, target)
	if err != nil {
		return nil, nil, err
	}
	return c.doWith(req, "metadata", 16<<20, metadataStatus)
}

// request builds the GET used for pages and images, carrying the source's
// browser headers.
func (c *client) request(ctx context.Context, target string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("Referer", c.base)
	if strings.HasPrefix(target, c.base) {
		req.Header.Set("Cookie", c.cookie)
	}
	return req, nil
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
	result, _, err := c.doWith(req, source, maxBody, status)
	return result, err
}

// metadataStatus maps provider statuses the way they have always been mapped:
// 404 is a miss, any other non-200 is a retryable HTTP error.
func metadataStatus(response *http.Response) error {
	if response.StatusCode == http.StatusNotFound {
		return metadata.ErrNotFound
	}
	return &domain.HTTPError{Source: "metadata", StatusCode: response.StatusCode, RetryAfter: domain.ParseRetryAfter(response.Header.Get("Retry-After"), time.Now())}
}

// doWith runs req through the shared polite client. source labels HTTP and
// oversized-response errors, maxBody caps the response body and status maps
// non-200 responses (nil keeps netx.PoliteClient's default).
func (c *client) doWith(req *http.Request, source string, maxBody int64, status func(*http.Response) error) ([]byte, http.Header, error) {
	polite := netx.PoliteClient{HTTP: c.http, MaxBody: maxBody, Source: source, Status: status}
	body, header, err := polite.DoWithHeaders(req.Context(), req)
	if err != nil {
		if errors.Is(err, metadata.ErrNotFound) {
			return nil, nil, err
		}
		if errors.Is(err, netx.ErrBodyTooLarge) {
			return nil, nil, fmt.Errorf("%s response exceeds %d MiB", source, maxBody>>20)
		}
		return nil, nil, c.failed(err)
	}
	return body, header, nil
}

// mediaTarget rejects image URLs outside the https hosts this source owns.
func (c *client) mediaTarget(target string) error {
	u, err := url.Parse(target)
	if err != nil || !validMediaURL(u) {
		return domain.E(domain.KindInvalid, "无效的来源图片地址", err)
	}
	if hostMatches(u.Hostname(), c.hosts...) {
		return nil
	}
	return domain.E(domain.KindInvalid, "图片地址不属于此来源", nil)
}

func (c *client) Media(ctx context.Context, target string) (domain.Media, error) {
	if err := c.mediaTarget(target); err != nil {
		return domain.Media{}, err
	}
	body, err := c.get(ctx, target)
	if err != nil {
		return domain.Media{}, err
	}
	return domain.Media{Body: body, ContentType: http.DetectContentType(body)}, nil
}

// mediaHeaderBytes bounds the prefix fetched for a dimension check: enough
// for image.DecodeConfig, far below a typical cover.
const mediaHeaderBytes = 256 << 10

// MediaHeader streams an image's leading bytes so callers can check its
// dimensions before paying for the full payload. complete reports that the
// returned body is the whole image.
func (c *client) MediaHeader(ctx context.Context, target string) (domain.Media, bool, error) {
	if err := c.mediaTarget(target); err != nil {
		return domain.Media{}, false, err
	}
	if err := c.admit(ctx); err != nil {
		return domain.Media{}, false, err
	}
	req, err := c.request(ctx, target)
	if err != nil {
		return domain.Media{}, false, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", mediaHeaderBytes-1))
	resp, err := c.http.Do(req)
	if err != nil {
		return domain.Media{}, false, c.failed(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		statusErr := metadataStatus(resp)
		if errors.Is(statusErr, metadata.ErrNotFound) {
			return domain.Media{}, false, statusErr
		}
		return domain.Media{}, false, c.failed(statusErr)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, mediaHeaderBytes))
	if err != nil {
		return domain.Media{}, false, c.failed(err)
	}
	complete := resp.StatusCode == http.StatusOK && len(body) < mediaHeaderBytes
	if resp.StatusCode == http.StatusPartialContent {
		complete = partialComplete(resp.Header.Get("Content-Range"), int64(len(body)))
	}
	return domain.Media{Body: body, ContentType: http.DetectContentType(body)}, complete, nil
}

// partialComplete reports whether a 206 body covers the whole resource. A short
// partial response must not be mistaken for a complete image.
func partialComplete(contentRange string, bodyLen int64) bool {
	span, total, ok := strings.Cut(strings.TrimPrefix(contentRange, "bytes "), "/")
	if !ok || total == "*" || !strings.HasPrefix(span, "0-") {
		return false
	}
	size, err := strconv.ParseInt(total, 10, 64)
	if err != nil {
		return false
	}
	return bodyLen >= size
}
