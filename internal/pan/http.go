package pan

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/ppxb/miyabi/internal/netx"
)

// MaxBody bounds upstream response bodies read by pan providers.
const MaxBody = 16 << 20

// IsAuthRejection checks a credentialed request. A generic 403 can come from
// a permission check or a gateway, so require an explicit OAuth error there.
func IsAuthRejection(status int, raw []byte) bool {
	switch status {
	case http.StatusUnauthorized:
		return true
	case http.StatusBadRequest, http.StatusForbidden:
		var payload struct {
			Error string `json:"error"`
		}
		return json.Unmarshal(raw, &payload) == nil && invalidCredential(payload.Error)
	}
	return false
}

func invalidCredential(code string) bool {
	return code == "invalid_grant" || code == "invalid_token"
}

// ReadBody reads at most MaxBody bytes from an upstream response body.
func ReadBody(body io.Reader) ([]byte, error) {
	return io.ReadAll(io.LimitReader(body, MaxBody))
}

// NewHTTPClients builds the provider API client under the shared throttle
// policy and the media client that only bounds the wait for response headers.
// A nil proxy keeps traffic direct; overseas providers such as PikPak pass the
// upstream proxy manager so requests follow the configured proxy and fall back
// to direct connections when it is disabled.
func NewHTTPClients(proxy *netx.ProxyManager) (api, media *http.Client) {
	apiTransport := netx.NewThrottleTransport(netx.DefaultThrottleOptions(netx.NewTransport(proxy)))
	return &http.Client{Transport: apiTransport}, newMediaClient(proxy)
}

func newMediaClient(proxy *netx.ProxyManager) *http.Client {
	transport := netx.NewTransport(proxy)
	transport.ResponseHeaderTimeout = requestTimeout
	return &http.Client{Transport: transport}
}

// UpstreamDetail renders a short ": detail" suffix for an upstream error body,
// preferring known JSON message fields and falling back to flattened raw text.
func UpstreamDetail(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var payload struct {
		Msg              string `json:"msg"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
		Message          string `json:"message"`
	}
	if json.Unmarshal(raw, &payload) == nil {
		for _, value := range []string{payload.Msg, payload.Error, payload.ErrorDescription, payload.Message} {
			if value = strings.TrimSpace(value); value != "" {
				return ": " + truncate(value, 200)
			}
		}
	}
	text := strings.Join(strings.Fields(string(raw)), " ")
	if text == "" {
		return ""
	}
	return ": " + truncate(text, 200)
}

func truncate(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}
