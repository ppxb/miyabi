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

// FetchMedia downloads and decodes a CDN image independently of API route
// selection and API rate limiting.
func (c *Client) FetchMedia(ctx context.Context, rawURL string) (domain.Media, error) {
	parsed, err := validateMediaURL(rawURL)
	if err != nil {
		return domain.Media{}, err
	}
	response, err := c.media.Do(ctx, netx.Request{Method: http.MethodGet, URL: parsed.String()}, netx.Call{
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
			return domain.Media{}, fmt.Errorf("JavDB image exceeds %d bytes", mediaMaxBodyBytes)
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
