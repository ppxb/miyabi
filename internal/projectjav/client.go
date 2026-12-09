// Package projectjav scrapes projectjav.com, a torrent index whose search page
// lists each matching movie's magnet links inline. It is used as a supplementary
// magnet source and can be switched off from settings.
package projectjav

import (
	"net/url"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/magnetsearch"
	"github.com/ppxb/miyabi/internal/netx"
)

const defaultBaseURL = "https://projectjav.com"

// Options configures a ProjectJav client.
type Options struct {
	Timeout time.Duration
	Proxy   *netx.ProxyManager
	BaseURL string
}

// New creates a ProjectJav client using the shared fingerprint transport.
func New(options Options) (*magnetsearch.Client, error) {
	return magnetsearch.New(settings(options.BaseURL, options.Timeout, options.Proxy))
}

// NewForTest builds a client around an injected transport with no rate limit.
func NewForTest(transport netx.FingerprintHTTPClient) *magnetsearch.Client {
	return magnetsearch.NewForTest(transport, settings("", 0, nil))
}

func settings(baseURL string, timeout time.Duration, proxy *netx.ProxyManager) magnetsearch.Options {
	base := strings.TrimRight(baseURL, "/")
	if base == "" {
		base = defaultBaseURL
	}
	return magnetsearch.Options{
		Source:  domain.MagnetSourceProjectJav,
		Name:    "ProjectJav",
		BaseURL: base,
		Timeout: timeout,
		Proxy:   proxy,
		Accept:  "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8",
		Endpoint: func(baseURL, code string) string {
			return baseURL + "/?searchTerm=" + url.QueryEscape(code)
		},
		Parse: func(body []byte, code string) ([]domain.Magnet, error) {
			return parseSearch(body, code), nil
		},
	}
}
