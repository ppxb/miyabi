package javdb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/netx"
)

// mediaMaxBodyBytes caps CDN image downloads so a huge or hostile response
// cannot exhaust memory; images are small and 4 MiB matches the API limit.
const mediaMaxBodyBytes = 4 << 20

func newMediaClient(options Options) *http.Client {
	// Media sources are selected by the server (verified /api/image tokens), so
	// a proxied request may delegate DNS resolution to the proxy.
	client := netx.NewSafeDownloadClient(options.Proxy, options.Timeout, netx.TrustedTargets())
	// Never follow redirects that could leave the signed target.
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return client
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
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return domain.Media{}, fmt.Errorf("create JavDB image request: %w", err)
	}
	request.Header.Set("User-Agent", userAgent)
	response, err := c.media.Do(request)
	if err != nil {
		return domain.Media{}, fmt.Errorf("download JavDB image: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return domain.Media{}, &HTTPError{StatusCode: response.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, mediaMaxBodyBytes+1))
	if err != nil {
		return domain.Media{}, fmt.Errorf("read JavDB image: %w", err)
	}
	if int64(len(body)) > mediaMaxBodyBytes {
		return domain.Media{}, fmt.Errorf("JavDB image exceeds %d bytes", mediaMaxBodyBytes)
	}
	return decodeImagePayload(body)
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
