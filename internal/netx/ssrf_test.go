package netx

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestIsPrivateOrLoopbackIP(t *testing.T) {
	tests := []struct {
		ip       string
		expected bool
	}{
		{"127.0.0.1", true},
		{"127.0.0.2", true},
		{"::1", true},
		{"10.0.0.1", true},
		{"172.16.0.1", true},
		{"172.31.255.255", true},
		{"192.168.1.1", true},
		{"169.254.1.1", true},
		{"100.64.0.1", true},
		{"0.0.0.0", true},
		{"::", true},
		{"255.255.255.255", true},
		{"240.0.0.0", true},
		{"250.1.2.3", true},
		{"::ffff:255.255.255.255", true},
		{"224.0.0.1", true},
		{"239.255.255.250", true},
		{"ff02::1", true},
		{"ff05::1:3", true},
		{"64:ff9b::10.0.0.1", true},
		{"64:ff9b::808:808", true},
		{"64:ff9b:1::1", true},
		{"2606:4700:4700::1111", false},
		{"8.8.8.8", false},
		{"1.1.1.1", false},
		{"104.21.23.45", false},
	}

	for _, tt := range tests {
		ip := net.ParseIP(tt.ip)
		if ip == nil {
			t.Fatalf("failed to parse %s", tt.ip)
		}
		if got := IsPrivateOrLoopbackIP(ip); got != tt.expected {
			t.Errorf("IP %s: got %v, want %v", tt.ip, got, tt.expected)
		}
	}
}

func TestValidateSafeURL(t *testing.T) {
	ctx := context.Background()

	// Prohibited URLs
	prohibited := []string{
		"http://127.0.0.1/secret",
		"http://localhost:8080/metrics",
		"http://192.168.1.1/admin",
		"http://10.10.10.10/token",
		"file:///etc/passwd",
		"ftp://example.com/file",
	}

	for _, u := range prohibited {
		_, err := ValidateSafeURL(ctx, u)
		if err == nil {
			t.Errorf("URL %s should be rejected", u)
		}
	}

	// A public literal avoids depending on external DNS.
	_, err := ValidateSafeURL(ctx, "https://93.184.216.34/subtitle.srt")
	if err != nil {
		t.Fatalf("public URL rejected: %v", err)
	}
}

func TestValidateSafeURLShapeSkipsDNS(t *testing.T) {
	rejected := []string{
		"http://127.0.0.1/secret",
		"http://localhost:8080/metrics",
		"http://192.168.1.1/admin",
		"file:///etc/passwd",
		"ftp://example.com/file",
		"http:///no-host",
	}
	for _, u := range rejected {
		if _, err := validateSafeURLShape(u); err == nil {
			t.Errorf("shape check should reject %s", u)
		}
	}
	accepted := []string{
		"https://93.184.216.34/subtitle.srt",
		"https://does-not-exist.invalid/subtitle.srt", // must not touch DNS
	}
	for _, u := range accepted {
		if _, err := validateSafeURLShape(u); err != nil {
			t.Errorf("shape check should accept %s: %v", u, err)
		}
	}
}

func TestSafeDownload_BlocksLoopback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("sensitive internal data"))
	}))
	defer server.Close()

	client := NewSafeDownloadClient(nil, 2*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	_, err := SafeDownload(ctx, client, server.URL)
	if err == nil {
		t.Fatalf("SafeDownload must block loopback test server")
	}
	if !strings.Contains(err.Error(), "prohibited") && !strings.Contains(err.Error(), "blocked") {
		t.Errorf("expected prohibition error, got: %v", err)
	}
}

func TestSafeTransportBlocksPrivateAddressesAtDialTime(t *testing.T) {
	transport := NewSafeTransport(nil)
	defer transport.CloseIdleConnections()
	for _, address := range []string{"127.0.0.1:80", "[::1]:80", "localhost:80", "10.0.0.1:80"} {
		t.Run(address, func(t *testing.T) {
			conn, err := transport.DialContext(t.Context(), "tcp", address)
			if conn != nil {
				conn.Close()
			}
			if err == nil || !strings.Contains(err.Error(), "prohibited") {
				t.Fatalf("expected dial-time rejection, got %v", err)
			}
		})
	}
}

func TestSafeTransportValidatesDirectDialWithoutProxySnapshot(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	manager, err := NewProxyManager(ProxyConfig{Enabled: true, URL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	transport := NewSafeTransport(manager)
	defer transport.CloseIdleConnections()

	conn, err := transport.DialContext(t.Context(), "tcp", listener.Addr().String())
	if conn != nil {
		conn.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "prohibited") {
		t.Fatalf("dial without a proxy snapshot must be validated, got %v", err)
	}
}

func TestSafeTransportProxyUsesRequestSnapshot(t *testing.T) {
	manager, err := NewProxyManager(ProxyConfig{Enabled: true, URL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	transport := NewSafeTransport(manager)

	snapshot, err := url.Parse("http://127.0.0.1:2")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), proxyDecisionKey{}, proxyDecision{url: snapshot})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://93.184.216.34/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	proxyURL, err := transport.Transport.Proxy(req)
	if err != nil || proxyURL == nil || proxyURL.String() != snapshot.String() {
		t.Fatalf("proxy = %v, err = %v, want snapshot %s", proxyURL, err, snapshot)
	}

	bare, err := http.NewRequest(http.MethodGet, "https://93.184.216.34/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	proxyURL, err = transport.Transport.Proxy(bare)
	if err != nil || proxyURL != nil {
		t.Fatalf("request without a snapshot must be direct, got %v, err = %v", proxyURL, err)
	}
}

func TestSafeTransportDialsProxyWhenSnapshotIsProxied(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	manager, err := NewProxyManager(ProxyConfig{})
	if err != nil {
		t.Fatal(err)
	}
	transport := NewSafeTransport(manager)
	defer transport.CloseIdleConnections()

	proxyURL, err := url.Parse("http://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), proxyDecisionKey{}, proxyDecision{url: proxyURL})
	conn, err := transport.DialContext(ctx, "tcp", listener.Addr().String())
	if err != nil {
		t.Fatalf("proxied dial should reach the proxy address: %v", err)
	}
	conn.Close()
}

func TestSafeDownload_PermitsLocalProxy(t *testing.T) {
	proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("proxied subtitle content"))
	}))
	defer proxyServer.Close()

	proxyManager, err := NewProxyManager(ProxyConfig{Enabled: true, URL: proxyServer.URL})
	if err != nil {
		t.Fatal(err)
	}

	client := NewSafeDownloadClient(proxyManager, 2*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// Downloading a public IP target via the local 127.0.0.1 proxy must succeed
	body, err := SafeDownload(ctx, client, "http://93.184.216.34/sub.srt")
	if err != nil {
		t.Fatalf("SafeDownload through local proxy should succeed, got: %v", err)
	}
	if string(body) != "proxied subtitle content" {
		t.Fatalf("expected proxied subtitle content, got: %s", string(body))
	}
}

func TestSafeDownloadLimitsAndRedirects(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/private":
			w.Header().Set("Location", "http://127.0.0.1/private")
			w.WriteHeader(http.StatusFound)
		case "/loop":
			w.Header().Set("Location", "http://93.184.216.34/loop")
			w.WriteHeader(http.StatusFound)
		case "/redirect":
			w.Header().Set("Location", "http://93.184.216.34/body")
			w.WriteHeader(http.StatusFound)
		case "/limit":
			_, _ = w.Write([]byte(strings.Repeat("x", int(MaxSafeDownloadBytes))))
		case "/overflow":
			_, _ = w.Write([]byte(strings.Repeat("x", int(MaxSafeDownloadBytes)+1)))
		case "/error":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			_, _ = w.Write([]byte("12345"))
		}
	}))
	defer proxy.Close()
	manager, err := NewProxyManager(ProxyConfig{Enabled: true, URL: proxy.URL})
	if err != nil {
		t.Fatal(err)
	}
	client := NewSafeDownloadClient(manager, time.Second)
	defer client.CloseIdleConnections()
	for _, tc := range []struct {
		path    string
		size    int
		failure string
	}{
		{"/body", 5, ""},
		{"/limit", int(MaxSafeDownloadBytes), ""},
		{"/overflow", 0, "exceeded"},
		{"/redirect", 5, ""},
		{"/private", 5, "redirect blocked"},
		{"/loop", 5, "stopped after"},
		{"/error", 5, "status code 503"},
	} {
		t.Run(tc.path+tc.failure, func(t *testing.T) {
			body, err := SafeDownload(t.Context(), client, "http://93.184.216.34"+tc.path)
			if tc.failure == "" {
				if err != nil || len(body) != tc.size {
					t.Fatalf("download bytes=%d: %v", len(body), err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.failure) {
				t.Fatalf("expected %q, got %v", tc.failure, err)
			}
		})
	}
}

// A proxied safe client validates the target itself before contacting the
// proxy, so a plain client.Do (not only SafeDownload) cannot reach a private
// address through it.
func TestSafeClientValidatesProxiedTargets(t *testing.T) {
	hits := 0
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write([]byte("ok"))
	}))
	defer proxy.Close()
	manager, err := NewProxyManager(ProxyConfig{Enabled: true, URL: proxy.URL})
	if err != nil {
		t.Fatal(err)
	}
	client := NewSafeDownloadClient(manager, time.Second)
	defer client.CloseIdleConnections()

	for _, target := range []string{"http://10.0.0.1/x", "http://127.0.0.1/x", "http://localhost/x"} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
		if err != nil {
			t.Fatal(err)
		}
		if resp, err := client.Do(req); err == nil {
			resp.Body.Close()
			t.Fatalf("%s reached the proxy", target)
		}
	}
	if hits != 0 {
		t.Fatalf("proxy contacted %d times for private targets", hits)
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://93.184.216.34/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("public target through proxy: %v", err)
	}
	resp.Body.Close()
	if hits != 1 {
		t.Fatalf("proxy hits = %d, want 1", hits)
	}
}

func stubLookupIP(t *testing.T, lookups func(context.Context, string) ([]net.IP, error)) {
	t.Helper()
	previous := lookupIP
	lookupIP = lookups
	t.Cleanup(func() { lookupIP = previous })
}

func TestSafeTransportDialRejectsEmptyDNSResult(t *testing.T) {
	stubLookupIP(t, func(context.Context, string) ([]net.IP, error) {
		return nil, nil
	})
	transport := NewSafeTransport(nil)
	defer transport.CloseIdleConnections()

	conn, err := transport.DialContext(t.Context(), "tcp", "empty.example:443")
	if conn != nil {
		conn.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "no IP resolved") {
		t.Fatalf("expected empty DNS result error, got conn=%v err=%v", conn, err)
	}
}

func TestSafeDownloadResolvesHostOnce(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer proxy.Close()
	manager, err := NewProxyManager(ProxyConfig{Enabled: true, URL: proxy.URL})
	if err != nil {
		t.Fatal(err)
	}
	lookups := 0
	stubLookupIP(t, func(context.Context, string) ([]net.IP, error) {
		lookups++
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	})
	client := NewSafeDownloadClient(manager, time.Second)
	defer client.CloseIdleConnections()

	body, err := SafeDownload(t.Context(), client, "http://example.com/sub.srt")
	if err != nil || string(body) != "ok" {
		t.Fatalf("download = %q, err = %v", body, err)
	}
	if lookups != 1 {
		t.Fatalf("DNS lookups = %d, want 1", lookups)
	}
}

func TestTrustedTargetSkipsLocalDNSWhenProxied(t *testing.T) {
	hits := 0
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write([]byte("image"))
	}))
	defer proxy.Close()
	manager, err := NewProxyManager(ProxyConfig{Enabled: true, URL: proxy.URL})
	if err != nil {
		t.Fatal(err)
	}
	lookups := 0
	stubLookupIP(t, func(context.Context, string) ([]net.IP, error) {
		lookups++
		return []net.IP{net.ParseIP("127.0.0.1")}, nil
	})
	client := NewSafeDownloadClient(manager, time.Second, TrustedTargets())
	defer client.CloseIdleConnections()

	body, err := SafeDownload(t.Context(), client, "http://cdn.example/cover.jpg")
	if err != nil || string(body) != "image" {
		t.Fatalf("trusted proxied download = %q, err = %v", body, err)
	}
	if lookups != 0 || hits != 1 {
		t.Fatalf("DNS lookups = %d, proxy hits = %d, want 0 and 1", lookups, hits)
	}
}

func TestTrustedTargetStillBlocksPrivateLiteralWhenProxied(t *testing.T) {
	hits := 0
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write([]byte("unexpected"))
	}))
	defer proxy.Close()
	manager, err := NewProxyManager(ProxyConfig{Enabled: true, URL: proxy.URL})
	if err != nil {
		t.Fatal(err)
	}
	client := NewSafeDownloadClient(manager, time.Second, TrustedTargets())
	defer client.CloseIdleConnections()

	_, err = SafeDownload(t.Context(), client, "http://127.0.0.1/x")
	if err == nil || !strings.Contains(err.Error(), "prohibited") {
		t.Fatalf("trusted private literal error = %v, want shape rejection", err)
	}
	if hits != 0 {
		t.Fatalf("proxy hits = %d, want 0", hits)
	}
}

func TestUntrustedHostStillValidatesProxyDNS(t *testing.T) {
	hits := 0
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write([]byte("unexpected"))
	}))
	defer proxy.Close()
	manager, err := NewProxyManager(ProxyConfig{Enabled: true, URL: proxy.URL})
	if err != nil {
		t.Fatal(err)
	}
	lookups := 0
	stubLookupIP(t, func(context.Context, string) ([]net.IP, error) {
		lookups++
		return []net.IP{net.ParseIP("127.0.0.1")}, nil
	})
	client := NewSafeDownloadClient(manager, time.Second)
	defer client.CloseIdleConnections()

	_, err = SafeDownload(t.Context(), client, "http://evil.example/x")
	if err == nil || !strings.Contains(err.Error(), "private/loopback") {
		t.Fatalf("untrusted proxied target error = %v, want private/loopback rejection", err)
	}
	if lookups != 1 || hits != 0 {
		t.Fatalf("DNS lookups = %d, proxy hits = %d, want 1 and 0", lookups, hits)
	}
}

func TestTrustedTargetStillValidatesDirectDial(t *testing.T) {
	stubLookupIP(t, func(context.Context, string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("127.0.0.1")}, nil
	})
	client := NewSafeDownloadClient(nil, time.Second, TrustedTargets())
	defer client.CloseIdleConnections()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://cdn.example/cover.jpg", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if resp != nil {
		resp.Body.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "private/loopback") {
		t.Fatalf("direct trusted target error = %v, want private/loopback rejection", err)
	}
}
