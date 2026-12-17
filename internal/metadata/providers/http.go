package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/metadata"
	"github.com/ppxb/miyabi/internal/netx"
	"golang.org/x/time/rate"
)

type client struct {
	fetch  *netx.Client
	base   string
	cookie string
	hosts  []string
}

func (c *client) Close() {
	if c.fetch != nil {
		c.fetch.Close()
	}
}

func providerFetchConfig(limiter *rate.Limiter) netx.Config {
	return netx.Config{
		Source:           "metadata",
		Limiter:          limiter,
		MaxBody:          16 << 20,
		Status:           metadataStatus,
		RetryCooldown:    true,
		MinCooldown:      15 * time.Second,
		FailFastCooldown: true,
	}
}

func newClient(proxy *netx.ProxyManager, base, cookie string, hosts ...string) client {
	return newClientWithLimiter(proxy, base, cookie, rate.NewLimiter(2, 2), hosts...)
}

func newClientWithLimiter(proxy *netx.ProxyManager, base, cookie string, limiter *rate.Limiter, hosts ...string) client {
	return client{
		fetch:  netx.NewStd(proxy, 20*time.Second, providerFetchConfig(limiter)),
		base:   base,
		cookie: cookie,
		hosts:  hosts,
	}
}

func newClientWithHTTP(httpClient *http.Client, base, cookie string, limiter *rate.Limiter, hosts ...string) client {
	return client{
		fetch:  netx.NewStdWithHTTP(httpClient, providerFetchConfig(limiter)),
		base:   base,
		cookie: cookie,
		hosts:  hosts,
	}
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
	request := c.request(http.MethodGet, target, nil, http.Header{"Accept": {accept}})
	response, err := c.do(ctx, request, "metadata", 16<<20, nil)
	if err != nil {
		return "", err
	}
	return decodeHTML(response.Body, response.Header.Get("Content-Type")), nil
}

func (c *client) getWithHeaders(ctx context.Context, target string) ([]byte, http.Header, error) {
	request := c.request(http.MethodGet, target, nil, nil)
	response, err := c.do(ctx, request, "metadata", 16<<20, nil)
	if err != nil {
		return nil, nil, err
	}
	return response.Body, response.Header, nil
}

// request builds the neutral GET/POST request carrying the source's browser
// headers. The shared client supplies the default User-Agent.
func (c *client) request(method, target string, body []byte, header http.Header) netx.Request {
	headers := make(http.Header, len(header)+2)
	for key, values := range header {
		headers[key] = append([]string(nil), values...)
	}
	headers.Set("Referer", c.base)
	if c.cookie != "" && strings.HasPrefix(target, c.base) {
		headers.Set("Cookie", c.cookie)
	}
	return netx.Request{Method: method, URL: target, Header: headers, Body: body}
}

// postJSON sends a JSON request body and reads a JSON response. The shared
// limiter, cooldown, status handling and body cap apply as for get.
func (c *client) postJSON(ctx context.Context, target string, payload any) ([]byte, error) {
	return c.postJSONWith(ctx, target, payload, nil, "metadata", 16<<20, metadataStatus)
}

// postJSONWith is postJSON with per-call overrides: header entries replace the
// defaults, maxBody caps the response body, source labels generated errors and
// status maps non-200 responses (nil keeps the default HTTPError mapping).
func (c *client) postJSONWith(ctx context.Context, target string, payload any, header http.Header, source string, maxBody int64, status netx.StatusMapper) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode request: %w", err)
	}
	headers := http.Header{
		"Content-Type": {"application/json"},
		"Accept":       {"application/json"},
	}
	for key, values := range header {
		headers[key] = append([]string(nil), values...)
	}
	request := c.request(http.MethodPost, target, body, headers)
	if status == nil {
		status = func(response *netx.Response) error {
			return netx.StatusError(source, response.StatusCode, response.Header)
		}
	}
	response, err := c.do(ctx, request, source, maxBody, status)
	if err != nil {
		return nil, err
	}
	return response.Body, nil
}

// metadataStatus maps provider statuses the way they have always been mapped:
// 404 is a miss, any other non-200 is a retryable HTTP error.
func metadataStatus(response *netx.Response) error {
	if response.StatusCode == http.StatusNotFound {
		return metadata.ErrNotFound
	}
	return netx.StatusError("metadata", response.StatusCode, response.Header)
}

// do runs a request through the shared client. source labels oversized-body
// errors and maxBody caps the response body; status overrides the provider's
// default mapper when non-nil.
func (c *client) do(ctx context.Context, request netx.Request, source string, maxBody int64, status netx.StatusMapper) (*netx.Response, error) {
	response, err := c.fetch.Do(ctx, request, netx.Call{Source: source, MaxBody: maxBody, Status: status})
	if err != nil {
		if errors.Is(err, netx.ErrBodyTooLarge) {
			return nil, fmt.Errorf("%s response exceeds %d MiB", source, maxBody>>20)
		}
		return nil, err
	}
	return response, nil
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
	request := c.request(http.MethodGet, target, nil, http.Header{
		"Range": {fmt.Sprintf("bytes=0-%d", mediaHeaderBytes-1)},
	})
	response, err := c.fetch.Do(ctx, request, netx.Call{MaxBody: mediaHeaderBytes, Prefix: true})
	if err != nil {
		return domain.Media{}, false, err
	}
	body := response.Body
	complete := response.StatusCode == http.StatusOK && len(body) < mediaHeaderBytes
	if response.StatusCode == http.StatusPartialContent {
		complete = partialComplete(response.Header.Get("Content-Range"), int64(len(body)))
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
