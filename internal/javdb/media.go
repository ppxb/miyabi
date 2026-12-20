package javdb

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/netx"
)

// mediaMaxBodyBytes caps CDN image downloads so a huge or hostile response
// cannot exhaust memory; images are small and 4 MiB matches the API limit.
const mediaMaxBodyBytes = 4 << 20

func mediaConfig() netx.Config {
	return netx.Config{
		Source:    "javdb",
		UserAgent: userAgent,
		MaxBody:   mediaMaxBodyBytes,
		// Never follow redirects that could leave the signed target.
		NoRedirect: true,
		// Media sources are selected by the server (verified /api/image tokens),
		// so a proxied request may delegate DNS resolution to the proxy.
		SafeOptions: []netx.SafeOption{netx.TrustedTargets()},
	}
}

func newMediaClient(options Options) *netx.Client {
	return netx.NewStd(options.Proxy, options.Timeout, mediaConfig())
}

func validateMediaURL(rawURL string) (*url.URL, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return nil, errors.New("JavDB media URL must be an absolute https URL")
	}
	if parsed.User != nil || parsed.Port() != "" {
		return nil, errors.New("JavDB media URL must not contain credentials or an explicit port")
	}
	return parsed, nil
}

// javdbImageURL maps JavDB's rotating image mirror onto the canonical CDN. The
// App API currently returns tp.mllsh.com/rhe951l4q/... URLs; that mirror is slow
// and flaky through proxies, while jdbstatic.com serves the same paths. The
// mirror has no small_covers directory, so those map to the equivalent cover.
func javdbImageURL(raw string) string {
	if raw == "" {
		return raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || !strings.EqualFold(parsed.Hostname(), "tp.mllsh.com") {
		return raw
	}
	rest, ok := strings.CutPrefix(parsed.Path, "/rhe951l4q/")
	if !ok {
		return raw
	}
	if strings.HasPrefix(rest, "small_covers/") {
		rest = "covers/" + strings.TrimPrefix(rest, "small_covers/")
	}
	parsed.Host = "c0.jdbstatic.com"
	parsed.Path = "/" + rest
	return parsed.String()
}

func isNowPrintingPlaceholder(parsed *url.URL) bool {
	return strings.HasSuffix(strings.ToLower(parsed.Path), "/now_printing.jpg")
}

// FetchMedia downloads and decodes a CDN image independently of API route
// selection and API rate limiting. Transient CDN failures are retried once.
func (c *Client) FetchMedia(ctx context.Context, rawURL string) (domain.Media, error) {
	parsed, err := validateMediaURL(javdbImageURL(rawURL))
	if err != nil {
		return domain.Media{}, err
	}
	if isNowPrintingPlaceholder(parsed) {
		return domain.Media{}, domain.E(domain.KindNotFound, "JavDB image is not available yet", nil)
	}
	var lastErr error
	for attempt := 0; attempt < mediaFetchAttempts; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(mediaRetryDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return domain.Media{}, ctx.Err()
			case <-timer.C:
			}
		}
		media, err := c.fetchMediaOnce(ctx, parsed.String())
		if err == nil {
			return media, nil
		}
		lastErr = err
		if !retryableMediaError(err) || ctx.Err() != nil {
			break
		}
	}
	return domain.Media{}, lastErr
}

const (
	mediaFetchAttempts = 2
	mediaRetryDelay    = 300 * time.Millisecond
)

func retryableMediaError(err error) bool {
	if errors.Is(err, netx.ErrBodyTooLarge) {
		return false
	}
	var httpError *HTTPError
	if errors.As(err, &httpError) {
		return httpError.StatusCode == http.StatusForbidden ||
			httpError.StatusCode == http.StatusTooManyRequests ||
			httpError.StatusCode >= 500
	}
	return true
}

func (c *Client) fetchMediaOnce(ctx context.Context, target string) (domain.Media, error) {
	response, err := c.media.Do(ctx, netx.Request{Method: http.MethodGet, URL: target}, netx.Call{
		MaxBody: mediaMaxBodyBytes,
		Status: func(response *netx.Response) error {
			return &HTTPError{
				StatusCode: response.StatusCode,
				RetryAfter: domain.ParseRetryAfter(response.Header.Get("Retry-After"), time.Now()),
			}
		},
	})
	if err != nil {
		if errors.Is(err, netx.ErrBodyTooLarge) {
			return domain.Media{}, fmt.Errorf("JavDB image exceeds %d bytes: %w", mediaMaxBodyBytes, netx.ErrBodyTooLarge)
		}
		var httpError *HTTPError
		if errors.As(err, &httpError) {
			return domain.Media{}, err
		}
		return domain.Media{}, fmt.Errorf("download JavDB image: %w", err)
	}
	return decodeImagePayload(response.Body)
}

// The CDN serves either a standard image or a one-byte XOR key followed by the
// encoded image. Detect the decoded MIME type instead of forwarding octet-stream.
func decodeImagePayload(raw []byte) (domain.Media, error) {
	contentType := http.DetectContentType(raw)
	if strings.HasPrefix(contentType, "image/") {
		return domain.Media{ContentType: contentType, Body: raw}, nil
	}
	if len(raw) < 2 {
		return domain.Media{}, errors.New("JavDB media response is not a recognized image")
	}

	key := raw[0]
	decoded := make([]byte, len(raw)-1)
	for index := range decoded {
		decoded[index] = raw[index+1] ^ key
	}
	contentType = http.DetectContentType(decoded)
	if !strings.HasPrefix(contentType, "image/") {
		return domain.Media{}, errors.New("JavDB media response is not a recognized image")
	}
	return domain.Media{ContentType: contentType, Body: decoded}, nil
}
