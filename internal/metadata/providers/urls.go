package providers

import (
	"net/url"

	"github.com/ppxb/miyabi/internal/htmlx"
)

// mediaURL resolves ref against base and returns it only when it is an https
// URL free of credentials and explicit ports on a host accepted by allow.
// An empty ref yields nil.
func mediaURL(base, ref string, allow func(host string) bool) *url.URL {
	if ref == "" {
		return nil
	}
	u, err := url.Parse(htmlx.Absolute(base, ref))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || !allow(u.Hostname()) {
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
