package sukebei

import (
	"net/url"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/magnetsearch"
	"github.com/ppxb/miyabi/internal/netx"
)

const defaultBaseURL = "https://sukebei.nyaa.si"

// Options configures a Sukebei client.
type Options struct {
	Timeout time.Duration
	Proxy   *netx.ProxyManager
	BaseURL string
}

// New creates a Sukebei client using the shared fingerprint transport.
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
		Source:  domain.MagnetSourceSukebei,
		Name:    "Sukebei",
		BaseURL: base,
		Timeout: timeout,
		Proxy:   proxy,
		Accept:  "application/xml,text/xml;q=0.9,*/*;q=0.8",
		Endpoint: func(baseURL, code string) string {
			params := url.Values{}
			params.Set("page", "rss")
			params.Set("q", code)
			params.Set("c", "0_0")
			params.Set("f", "0")
			return baseURL + "/?" + params.Encode()
		},
		Parse: findMagnets,
	}
}

// findMagnets keeps only single-work entries whose parsed code matches.
func findMagnets(body []byte, code string) ([]domain.Magnet, error) {
	entries, err := parseFeed(body)
	if err != nil {
		return nil, err
	}
	magnets := make([]domain.Magnet, 0, len(entries))
	for _, entry := range entries {
		if isCompilation(entry.Title) {
			continue
		}
		got, ok := codeid.Parse(entry.Title)
		if !ok || !codeid.IsFormatEquivalent(got, code) {
			continue
		}
		magnets = append(magnets, domain.Magnet{
			Hash:      entry.InfoHash,
			Name:      entry.Title,
			Size:      entry.Size,
			CreatedAt: entry.CreatedAt,
			Sources:   []string{domain.MagnetSourceSukebei},
		})
	}
	return magnets, nil
}
