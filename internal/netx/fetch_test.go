package netx

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/ppxb/miyabi/internal/domain"
	"golang.org/x/time/rate"
)

func TestStdClientAppliesPolicy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			if got := r.Header.Get("User-Agent"); got != DefaultUserAgent {
				t.Errorf("User-Agent = %q, want default", got)
			}
			_, _ = w.Write([]byte("page"))
		case "/big":
			_, _ = w.Write([]byte("too large"))
		case "/challenge":
			_, _ = w.Write([]byte(`<html><title>Just a moment...</title></html>`))
		case "/limited":
			w.Header().Set("Retry-After", time.Now().Add(30*time.Second).UTC().Format(http.TimeFormat))
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	defer server.Close()

	client := NewStdWithHTTP(server.Client(), Config{Source: "fixture", MaxBody: 4})
	defer client.Close()
	response, err := client.Do(t.Context(), Request{URL: server.URL + "/ok"}, Call{})
	if err != nil || string(response.Body) != "page" {
		t.Fatalf("ok response = %q, %v", response.Body, err)
	}
	if _, err := client.Do(t.Context(), Request{URL: server.URL + "/big"}, Call{}); !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("oversized body error = %v, want ErrBodyTooLarge", err)
	}
	challengeClient := NewStdWithHTTP(server.Client(), Config{Source: "fixture", MaxBody: 64})
	defer challengeClient.Close()
	if _, err := challengeClient.Do(t.Context(), Request{URL: server.URL + "/challenge"}, Call{}); !errors.Is(err, domain.ErrBlocked) {
		t.Fatalf("challenge error = %v, want blocked", err)
	}
	var httpError *domain.HTTPError
	if _, err := client.Do(t.Context(), Request{URL: server.URL + "/limited"}, Call{Status: func(response *Response) error {
		return StatusError("fixture", response.StatusCode, response.Header)
	}}); !errors.As(err, &httpError) || httpError.StatusCode != http.StatusTooManyRequests || httpError.RetryAfter <= 0 || httpError.RetryAfter > 30*time.Second {
		t.Fatalf("Retry-After date error = %#v", err)
	}
}

func TestStdClientCooldownFailsFastAndClears(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()
	client := NewStdWithHTTP(server.Client(), Config{
		Source:           "fixture",
		MaxBody:          16,
		RetryCooldown:    true,
		MinCooldown:      15 * time.Second,
		FailFastCooldown: true,
	})
	defer client.Close()
	_, err := client.Do(t.Context(), Request{URL: server.URL}, Call{})
	if delay, retry := domain.RetryDelay(err); !retry || delay < 59*time.Second {
		t.Fatalf("first error = %v, retry=%v delay=%v", err, retry, delay)
	}
	_, err = client.Do(t.Context(), Request{URL: server.URL}, Call{})
	if delay, retry := domain.RetryDelay(err); !retry || delay < 59*time.Second {
		t.Fatalf("cooldown error = %v, retry=%v delay=%v", err, retry, delay)
	}
	if calls.Load() != 1 {
		t.Fatalf("requests during cooldown = %d, want 1", calls.Load())
	}
	client.ClearCooldown()
	if _, err := client.Do(t.Context(), Request{URL: server.URL}, Call{}); err != nil || calls.Load() != 2 {
		t.Fatalf("recovered request = %v, calls=%d", err, calls.Load())
	}
}

type skipBodyRoundTripper struct {
	reads int
}

func (transport *skipBodyRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusFound,
		Header:     http.Header{"Location": {"/next"}},
		Body:       &countingReader{transport: transport},
	}, nil
}

type countingReader struct {
	transport *skipBodyRoundTripper
}

func (reader *countingReader) Read([]byte) (int, error) {
	reader.transport.reads++
	return 0, errors.New("body must not be read")
}

func (*countingReader) Close() error { return nil }

func TestClientSkipBodyLeavesRedirectUnread(t *testing.T) {
	transport := &skipBodyRoundTripper{}
	client := NewStdWithHTTP(&http.Client{Transport: transport}, Config{Source: "fixture", MaxBody: 16})
	defer client.Close()
	response, err := client.Do(t.Context(), Request{URL: "https://example.test"}, Call{NoRedirect: true, Status: func(response *Response) error {
		if response.StatusCode == http.StatusFound {
			return ErrSkipBody
		}
		return nil
	}})
	if err != nil || response.StatusCode != http.StatusFound || response.Header.Get("Location") != "/next" || transport.reads != 0 {
		t.Fatalf("response=%+v err=%v reads=%d", response, err, transport.reads)
	}
}

type stubFingerprintHTTPClient struct {
	request  *fhttp.Request
	status   int
	header   fhttp.Header
	body     string
	closures int
}

func (client *stubFingerprintHTTPClient) Do(request *fhttp.Request) (*fhttp.Response, error) {
	client.request = request
	return &fhttp.Response{
		StatusCode: client.status,
		Header:     client.header,
		Body:       io.NopCloser(strings.NewReader(client.body)),
	}, nil
}

func (*stubFingerprintHTTPClient) CloseIdleConnections() {}

func TestFingerprintClientSharesPolicy(t *testing.T) {
	stub := &stubFingerprintHTTPClient{status: http.StatusOK, body: "page"}
	client := NewFingerprintWithHTTP(stub, Config{Source: "fp", MaxBody: 4})
	response, err := client.Do(t.Context(), Request{URL: "https://example.test", Header: http.Header{"Accept": {"text/html"}}}, Call{})
	if err != nil || string(response.Body) != "page" {
		t.Fatalf("response=%q err=%v", response.Body, err)
	}
	if stub.request == nil || stub.request.Header.Get("User-Agent") != DefaultUserAgent || stub.request.Header.Get("Accept") != "text/html" {
		t.Fatalf("request headers = %v", stub.request.Header)
	}

	big := &stubFingerprintHTTPClient{status: http.StatusOK, body: "too large"}
	bigClient := NewFingerprintWithHTTP(big, Config{Source: "fp", MaxBody: 3})
	if _, err := bigClient.Do(t.Context(), Request{URL: "https://example.test"}, Call{}); !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("oversized body error = %v", err)
	}

	challenge := &stubFingerprintHTTPClient{status: http.StatusOK, body: `<title>Just a moment...</title>`}
	challengeClient := NewFingerprintWithHTTP(challenge, Config{Source: "fp", MaxBody: 64})
	if _, err := challengeClient.Do(t.Context(), Request{URL: "https://example.test"}, Call{}); !errors.Is(err, domain.ErrBlocked) {
		t.Fatalf("challenge error = %v", err)
	}
}

func TestFingerprintClientRefreshesProxyAndCloses(t *testing.T) {
	labelServer := func(label string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, label)
		}))
	}
	direct, proxied := labelServer("direct"), labelServer("proxied")
	defer direct.Close()
	defer proxied.Close()
	manager, err := NewProxyManager(ProxyConfig{})
	if err != nil {
		t.Fatal(err)
	}
	client, err := NewFingerprint(manager, time.Second, Config{Source: "test", MaxBody: 64})
	if err != nil {
		t.Fatal(err)
	}
	read := func() string {
		t.Helper()
		response, err := client.Do(context.Background(), Request{URL: direct.URL}, Call{})
		if err != nil {
			t.Fatal(err)
		}
		return string(response.Body)
	}
	if got := read(); got != "direct" {
		t.Fatalf("direct body = %q", got)
	}
	applyProxy(t, manager, ProxyConfig{Enabled: true, URL: proxied.URL})
	deadline := time.Now().Add(2 * time.Second)
	for read() != "proxied" {
		if time.Now().After(deadline) {
			t.Fatal("proxy change did not refresh fingerprint client")
		}
		time.Sleep(20 * time.Millisecond)
	}
	client.Close()
	client.Close()
	if len(manager.subs) != 0 {
		t.Fatal("proxy subscription leaked after Close")
	}
}

func TestRequestGateWaitsForCooldown(t *testing.T) {
	gate := NewRequestGate(rate.NewLimiter(rate.Inf, 1))
	gate.Extend(50*time.Millisecond, errors.New("limited"))
	start := time.Now()
	if err := gate.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
		t.Fatalf("cooldown waited %v", elapsed)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := gate.WaitLimiter(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled limiter wait = %v", err)
	}
}
