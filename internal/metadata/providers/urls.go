package providers

import (
	"net/url"
	"strings"

	"github.com/ppxb/miyabi/internal/htmlx"
)

// hostMatches accepts a configured domain and its subdomains.
func hostMatches(host string, domains ...string) bool {
	host = strings.ToLower(host)
	for _, domain := range domains {
		if domain != "" && (host == domain || strings.HasSuffix(host, "."+domain)) {
			return true
		}
	}
	return false
}

func validMediaURL(u *url.URL) bool {
	return u.Scheme == "https" && u.User == nil && u.Port() == "" && !strings.HasSuffix(u.Host, ":")
}

// mediaURL resolves ref against base and returns it only when it is an https
// URL free of credentials and explicit ports on a host accepted by allow.
// An empty ref yields nil.
func mediaURL(base, ref string, allow func(host string) bool) *url.URL {
	if ref == "" {
		return nil
	}
	u, err := url.Parse(htmlx.Absolute(base, ref))
	if err != nil || !validMediaURL(u) || !allow(u.Hostname()) {
		return nil
	}
	return u
}

// mediaURLString serializes mediaURL, yielding "" when the URL is rejected.
func mediaURLString(base, ref string, allow func(host string) bool) string {
	if u := mediaURL(base, ref, allow); u != nil {
		return u.String()
	}
	return ""
}
