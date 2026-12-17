package netx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// MaxSafeDownloadBytes is the maximum allowed response size for untrusted downloads (5MB).
	MaxSafeDownloadBytes int64 = 5 * 1024 * 1024
	// MaxRedirects is the maximum number of redirects allowed for safe downloads.
	MaxRedirects = 5
)

// nat64Prefixes are the NAT64 well-known and local-use prefixes. Their
// IPv4-embedded targets can be private, so the whole ranges are non-public.
// Network-specific NAT64 prefixes cannot be enumerated.
var nat64Prefixes = []netip.Prefix{
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
}

// IsPrivateOrLoopbackIP checks if an IP belongs to private, loopback, link-local,
// multicast, carrier-grade NAT, NAT64, or unspecified networks.
func IsPrivateOrLoopbackIP(ip net.IP) bool {
	if ip == nil {
		return true
	}

	// Standard checks
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}

	if addr, ok := netip.AddrFromSlice(ip); ok {
		addr = addr.Unmap()
		if addr.Is6() {
			for _, prefix := range nat64Prefixes {
				if prefix.Contains(addr) {
					return true
				}
			}
		}
	}

	// Check IPv4 specific ranges that might not be covered
	if ip4 := ip.To4(); ip4 != nil {
		// 0.0.0.0/8 (Current network)
		if ip4[0] == 0 {
			return true
		}
		// 100.64.0.0/10 (Shared Address Space / CGNAT)
		if ip4[0] == 100 && (ip4[1]&0xc0) == 64 {
			return true
		}
		// 192.0.0.0/24 (IETF Protocol Assignments)
		if ip4[0] == 192 && ip4[1] == 0 && ip4[2] == 0 {
			return true
		}
		// 198.18.0.0/15 (Benchmarking)
		if ip4[0] == 198 && (ip4[1]&0xfe) == 18 {
			return true
		}
		// 240.0.0.0/4 (Reserved)
		if ip4[0] >= 240 {
			return true
		}
	}

	return false
}

// validateSafeURLShape checks only syntax and literals: http/https, a non-empty
// host, no localhost, and no private/loopback IP literal. It never resolves DNS,
// so it is cheap; callers that can be proxied must use ValidateSafeURL instead.
func validateSafeURLShape(rawURL string) (*url.URL, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid url: %w", err)
	}

	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("unsupported scheme: %s (only http and https allowed)", parsed.Scheme)
	}

	hostname := parsed.Hostname()
	if hostname == "" {
		return nil, errors.New("empty hostname in url")
	}

	if strings.EqualFold(hostname, "localhost") {
		return nil, errors.New("access to localhost is prohibited")
	}

	if ip := net.ParseIP(hostname); ip != nil && IsPrivateOrLoopbackIP(ip) {
		return nil, fmt.Errorf("access to private/loopback IP %s is prohibited", ip)
	}

	return parsed, nil
}

// lookupIP is a package hook so tests can stub DNS without network access.
var lookupIP = func(ctx context.Context, host string) ([]net.IP, error) {
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

// resolvePublicIPs resolves host once and rejects empty answers and any
// private/loopback result.
func resolvePublicIPs(ctx context.Context, host string) ([]net.IP, error) {
	ips, err := lookupIP(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolve hostname %s: %w", host, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("no IP resolved for %s", host)
	}
	for _, ip := range ips {
		if IsPrivateOrLoopbackIP(ip) {
			return nil, fmt.Errorf("domain %s resolved to private/loopback IP %s", host, ip)
		}
	}
	return ips, nil
}

// ValidateSafeURL checks that the URL scheme is http/https and does not resolve to private/loopback IPs.
func ValidateSafeURL(ctx context.Context, rawURL string) (*url.URL, error) {
	parsed, err := validateSafeURLShape(rawURL)
	if err != nil {
		return nil, err
	}

	hostname := parsed.Hostname()
	// A public IP literal was already checked by the shape validation.
	if net.ParseIP(hostname) != nil {
		return parsed, nil
	}

	if _, err := resolvePublicIPs(ctx, hostname); err != nil {
		return nil, err
	}
	return parsed, nil
}

// proxyDecision pins the proxy selected for one request.
type proxyDecision struct {
	url *url.URL
}

type proxyDecisionKey struct{}

type trustedTargetKey struct{}

type safeConfig struct {
	trustedTargets bool
}

// SafeOption configures a safe download client.
type SafeOption func(*safeConfig)

// TrustedTargets marks URLs sent through this client as selected by the server,
// such as URLs decoded from a verified backend signature. When proxied, these
// requests skip local DNS resolution; direct dials still resolve and check every
// IP, and URL literals are still shape-checked through the proxy. Never use it
// for client-controlled URLs.
func TrustedTargets() SafeOption {
	return func(config *safeConfig) { config.trustedTargets = true }
}

func trustedTargetFor(req *http.Request) bool {
	trusted, _ := req.Context().Value(trustedTargetKey{}).(bool)
	return trusted
}

// SafeTransport resolves the active proxy once per request. The proxy callback
// and the dial-time SSRF check read that same decision, so a concurrent proxy
// configuration change cannot make them disagree.
type SafeTransport struct {
	*http.Transport
	proxyManager *ProxyManager
}

// RoundTrip pins the proxy decision before delegating to the underlying
// transport, then both the proxy callback and DialContext read that snapshot.
func (transport *SafeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var proxyURL *url.URL
	if transport.proxyManager != nil {
		proxyURL = transport.proxyManager.Resolve()
	}
	ctx := context.WithValue(req.Context(), proxyDecisionKey{}, proxyDecision{url: proxyURL})
	return transport.Transport.RoundTrip(req.WithContext(ctx))
}

// proxyDecisionFor returns the snapshot taken by SafeTransport.RoundTrip. A
// request without a snapshot is treated as direct, matching DialContext, so
// using the embedded transport directly can never bypass the dial-time check.
func proxyDecisionFor(req *http.Request) *url.URL {
	if decision, ok := req.Context().Value(proxyDecisionKey{}).(proxyDecision); ok {
		return decision.url
	}
	return nil
}

// NewSafeTransport creates an SSRF-protected transport. Direct connections are
// checked and pinned at dial time; proxied requests have their target validated
// before being handed to the proxy.
func NewSafeTransport(proxyManager *ProxyManager) *SafeTransport {
	transport := NewTransport(proxyManager)
	if proxyManager != nil {
		// The transport calls Proxy for every request, including each redirect
		// hop. A proxied request dials the proxy itself, so the dial-time check
		// below cannot see the target: resolve and validate it here instead.
		transport.Proxy = func(req *http.Request) (*url.URL, error) {
			proxyURL := proxyDecisionFor(req)
			if proxyURL == nil {
				return nil, nil
			}
			if trustedTargetFor(req) {
				if _, err := validateSafeURLShape(req.URL.String()); err != nil {
					return nil, err
				}
				return proxyURL, nil
			}
			if _, err := ValidateSafeURL(req.Context(), req.URL.String()); err != nil {
				return nil, err
			}
			return proxyURL, nil
		}
	}

	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}

	// Enforce SSRF protection at TCP dial time to prevent DNS rebinding attacks
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		// A proxied decision means addr is the proxy server itself (e.g.
		// 127.0.0.1:7890 or a LAN proxy); the target was already validated in
		// transport.Proxy. Without a decision the transport was used directly,
		// so the address is treated as a target and validated.
		if decision, ok := ctx.Value(proxyDecisionKey{}).(proxyDecision); ok && decision.url != nil {
			return dialer.DialContext(ctx, network, addr)
		}

		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}

		if strings.EqualFold(host, "localhost") {
			return nil, errors.New("access to localhost is prohibited")
		}

		if ip := net.ParseIP(host); ip != nil {
			if IsPrivateOrLoopbackIP(ip) {
				return nil, fmt.Errorf("access to private/loopback IP %s is prohibited", ip)
			}
			return dialer.DialContext(ctx, network, addr)
		}

		// Resolve domain once, check every IP, and connect only to those IPs.
		ips, err := resolvePublicIPs(ctx, host)
		if err != nil {
			return nil, err
		}

		var firstErr error

		// Connect to the verified IP directly
		for _, ip := range ips {
			target := net.JoinHostPort(ip.String(), port)
			conn, err := dialer.DialContext(ctx, network, target)
			if err == nil {
				return conn, nil
			}
			if firstErr == nil {
				firstErr = err
			}
		}

		return nil, firstErr
	}

	return &SafeTransport{Transport: transport, proxyManager: proxyManager}
}

// validatesTarget marks transports that perform SSRF validation themselves, so
// SafeDownload can avoid resolving DNS a second time.
func (*SafeTransport) validatesTarget() {}

type safePolicyTransport struct {
	base *SafeTransport
}

func (transport *safePolicyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := context.WithValue(req.Context(), trustedTargetKey{}, true)
	return transport.base.RoundTrip(req.WithContext(ctx))
}

func (*safePolicyTransport) validatesTarget() {}

func (transport *safePolicyTransport) CloseIdleConnections() {
	transport.base.CloseIdleConnections()
}

var (
	directSafeTransportOnce sync.Once
	directSafeTransport     *SafeTransport
)

func sharedSafeTransport(proxyManager *ProxyManager) *SafeTransport {
	if proxyManager == nil {
		directSafeTransportOnce.Do(func() {
			directSafeTransport = NewSafeTransport(nil)
		})
		return directSafeTransport
	}
	proxyManager.safeTransportOnce.Do(func() {
		proxyManager.safeTransport = NewSafeTransport(proxyManager)
	})
	return proxyManager.safeTransport
}

// NewSafeDownloadClient applies SSRF protection, redirect checks and a timeout.
// SafeDownload enforces the response body size limit.
// Callers provide a positive timeout. Clients built for the same proxy manager
// share one transport, so same-host requests reuse connections.
// TrustedTargets marks server-selected URLs that skip local DNS validation when
// routed through a proxy; ordinary URLs keep full local validation.
func NewSafeDownloadClient(proxyManager *ProxyManager, timeout time.Duration, options ...SafeOption) *http.Client {
	transport := sharedSafeTransport(proxyManager)
	var config safeConfig
	for _, option := range options {
		if option != nil {
			option(&config)
		}
	}
	var roundTripper http.RoundTripper = transport
	if config.trustedTargets {
		roundTripper = &safePolicyTransport{base: transport}
	}

	return &http.Client{
		Timeout:   timeout,
		Transport: roundTripper,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= MaxRedirects {
				return fmt.Errorf("stopped after %d redirects", MaxRedirects)
			}
			// The redirect hop is fully validated again by the transport (Proxy
			// hook or dial-time check), so a cheap shape check is enough here.
			if _, err := validateSafeURLShape(req.URL.String()); err != nil {
				return fmt.Errorf("redirect blocked: %w", err)
			}
			return nil
		},
	}
}

// SafeDownload verifies the URL and enforces the 5MB response body limit.
// Use NewSafeDownloadClient for dial-time and redirect protection.
func SafeDownload(ctx context.Context, client *http.Client, targetURL string) ([]byte, error) {
	if _, ok := client.Transport.(interface{ validatesTarget() }); ok {
		// Safe transports resolve DNS once at the transport boundary.
		if _, err := validateSafeURLShape(targetURL); err != nil {
			return nil, fmt.Errorf("safe url check failed: %w", err)
		}
	} else if _, err := ValidateSafeURL(ctx, targetURL); err != nil {
		return nil, fmt.Errorf("safe url check failed: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create download request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download status code %d", resp.StatusCode)
	}

	// Limit reader to maxBytes + 1 to detect overflow
	limitedReader := io.LimitReader(resp.Body, MaxSafeDownloadBytes+1)
	body, err := io.ReadAll(limitedReader)
	if err != nil {
		return nil, fmt.Errorf("reading response body failed: %w", err)
	}

	if int64(len(body)) > MaxSafeDownloadBytes {
		return nil, fmt.Errorf("download exceeded maximum allowed size (%d bytes)", MaxSafeDownloadBytes)
	}

	return body, nil
}
