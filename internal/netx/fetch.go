package netx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/ppxb/miyabi/internal/domain"
	"golang.org/x/time/rate"
)

// ErrSkipBody tells Client.Do to return a status/header-only Response without
// reading the body (used for redirects whose bodies must not be consumed).
var ErrSkipBody = errors.New("skip response body")

// ReadError marks a failure while reading a response body, distinct from a
// transport error before the response arrived.
type ReadError struct{ Err error }

func (e *ReadError) Error() string { return e.Err.Error() }
func (e *ReadError) Unwrap() error { return e.Err }

// DefaultUserAgent is the shared browser identity for external page fetches.
const DefaultUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36"

// Request describes one external fetch independently of the transport stack.
type Request struct {
	Method string
	URL    string
	Header http.Header
	Body   []byte
}

// Response is a fully read (bounded) upstream response.
type Response struct {
	StatusCode int
	Header     http.Header
	Body       []byte
}

// StatusMapper maps a non-2xx response to a domain error. Returning nil treats
// the response as an accepted result so callers can inspect its headers/body.
type StatusMapper func(*Response) error

// Call overrides per-request behavior on top of the Client defaults.
type Call struct {
	Source     string
	MaxBody    int64
	Prefix     bool
	Status     StatusMapper
	NoRedirect bool
}

// Config configures a Client. Exactly one transport constructor is paired with it.
type Config struct {
	Source    string
	UserAgent string
	Limiter   *rate.Limiter
	Gate      *RequestGate
	MaxBody   int64
	Status    StatusMapper
	// RetryCooldown records retryable failures and Retry-After hints in the
	// shared gate. FailFastCooldown surfaces an active cooldown as RetryError
	// instead of waiting; MinCooldown raises short/empty hints to a minimum.
	RetryCooldown    bool
	MinCooldown      time.Duration
	FailFastCooldown bool
	// SkipWait makes Do leave limiter/cooldown waiting to the caller, which
	// coordinates the same Gate itself (for example with a deadline).
	SkipWait    bool
	NoRedirect  bool
	SafeOptions []SafeOption
	// CloudflareError overrides the error returned for detected challenge pages.
	CloudflareError func() error
}

// RequestGate coordinates a source's rate limiter with its shared Retry-After
// cooldown. The zero value is not usable; construct it with NewRequestGate.
type RequestGate struct {
	limiter *rate.Limiter
	mu      sync.Mutex
	until   time.Time
	cause   error
}

// NewRequestGate creates a gate; a nil limiter disables rate pacing.
func NewRequestGate(limiter *rate.Limiter) *RequestGate {
	return &RequestGate{limiter: limiter}
}

// Cooldown reports the remaining shared cooldown (negative or zero when open).
func (g *RequestGate) Cooldown() time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	return time.Until(g.until)
}

// CooldownCause returns the error that set the current cooldown, if any.
func (g *RequestGate) CooldownCause() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cause
}

// Extend moves the cooldown deadline forward by delay, never shortening an
// existing deadline, and records cause when it sets the new deadline.
func (g *RequestGate) Extend(delay time.Duration, cause error) {
	if delay <= 0 {
		return
	}
	until := time.Now().Add(delay)
	g.mu.Lock()
	if until.After(g.until) {
		g.until = until
		if cause != nil {
			g.cause = cause
		}
	}
	g.mu.Unlock()
}

// ClearCooldown opens the gate immediately.
func (g *RequestGate) ClearCooldown() {
	g.mu.Lock()
	g.until = time.Time{}
	g.cause = nil
	g.mu.Unlock()
}

// WaitLimiter waits for one rate-limiter token, honoring ctx.
func (g *RequestGate) WaitLimiter(ctx context.Context) error {
	if g.limiter == nil {
		return ctx.Err()
	}
	return g.limiter.Wait(ctx)
}

// WaitCooldown waits delay or returns early when ctx ends.
func (g *RequestGate) WaitCooldown(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Wait blocks for the active cooldown and a rate token, rechecking the cooldown
// after acquiring the token so a concurrent Retry-After cannot slip through.
func (g *RequestGate) Wait(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if delay := g.Cooldown(); delay > 0 {
			if err := g.WaitCooldown(ctx, delay); err != nil {
				return err
			}
			continue
		}
		if err := g.WaitLimiter(ctx); err != nil {
			return err
		}
		if g.Cooldown() <= 0 {
			return nil
		}
	}
}

// StatusError builds the shared HTTP error, parsing Retry-After seconds or dates.
func StatusError(source string, statusCode int, header http.Header) error {
	return &domain.HTTPError{
		Source:     source,
		StatusCode: statusCode,
		RetryAfter: domain.ParseRetryAfter(header.Get("Retry-After"), time.Now()),
	}
}

// ReadBody reads at most max bytes and rejects larger bodies instead of
// silently truncating them.
func ReadBody(reader io.Reader, max int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(reader, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > max {
		return nil, fmt.Errorf("%w: %d > %d bytes", ErrBodyTooLarge, len(body), max)
	}
	return body, nil
}

type rawResponse struct {
	status int
	header http.Header
	body   io.ReadCloser
}

type doer interface {
	roundTrip(ctx context.Context, req Request, noRedirect bool) (*rawResponse, error)
	closeIdleConnections()
}

type stdBackend struct {
	client *http.Client
}

func (b *stdBackend) roundTrip(ctx context.Context, req Request, noRedirect bool) (*rawResponse, error) {
	var body io.Reader
	if len(req.Body) > 0 {
		body = bytes.NewReader(req.Body)
	}
	native, err := http.NewRequestWithContext(ctx, req.Method, req.URL, body)
	if err != nil {
		return nil, err
	}
	copyHeader(native.Header, req.Header)
	client := b.client
	if noRedirect {
		clone := *b.client
		clone.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &clone
	}
	response, err := client.Do(native)
	if err != nil {
		return nil, err
	}
	return &rawResponse{status: response.StatusCode, header: response.Header, body: response.Body}, nil
}

func (b *stdBackend) closeIdleConnections() { b.client.CloseIdleConnections() }

type fingerprintBackend struct {
	client FingerprintHTTPClient
}

func (b *fingerprintBackend) roundTrip(ctx context.Context, req Request, _ bool) (*rawResponse, error) {
	var body io.Reader
	if len(req.Body) > 0 {
		body = bytes.NewReader(req.Body)
	}
	native, err := fhttp.NewRequestWithContext(ctx, req.Method, req.URL, body)
	if err != nil {
		return nil, err
	}
	for key, values := range req.Header {
		for _, value := range values {
			native.Header.Add(key, value)
		}
	}
	response, err := b.client.Do(native)
	if err != nil {
		return nil, err
	}
	return &rawResponse{status: response.StatusCode, header: http.Header(response.Header), body: response.Body}, nil
}

func (b *fingerprintBackend) closeIdleConnections() { b.client.CloseIdleConnections() }

// Client is the single external fetch policy core. Two constructors choose the
// transport adapter: SafeTransport (standard library) or the fingerprint client.
type Client struct {
	doer      doer
	config    Config
	gate      *RequestGate
	closeOnce sync.Once
	closeFn   func()
}

// NewStd creates a standard-library client backed by a shared SSRF-safe transport.
func NewStd(proxy *ProxyManager, timeout time.Duration, config Config) *Client {
	return NewStdWithHTTP(NewSafeDownloadClient(proxy, timeout, config.SafeOptions...), config)
}

// NewStdWithHTTP wraps an existing standard-library client (custom transports/tests).
func NewStdWithHTTP(client *http.Client, config Config) *Client {
	return newClient(&stdBackend{client: client}, config, nil)
}

// NewFingerprint creates a fingerprint client and owns its proxy subscription:
// proxy changes refresh the underlying tls-client and Close stops the watcher.
func NewFingerprint(proxy *ProxyManager, timeout time.Duration, config Config) (*Client, error) {
	fingerprint, err := NewProxiedFingerprintClient(proxy, FingerprintOptions{Timeout: timeout, CookieJar: true})
	if err != nil {
		return nil, err
	}
	stop := make(chan struct{})
	go fingerprint.Watch(stop, func() {
		if err := fingerprint.Refresh(); err != nil {
			slog.Warn("refresh fingerprint proxy client", "source", config.Source, "error", err)
		}
	})
	return newClient(&fingerprintBackend{client: fingerprint}, config, func() {
		close(stop)
		fingerprint.Close()
	}), nil
}

// NewFingerprintWithHTTP wraps an injected fingerprint client (tests/custom).
func NewFingerprintWithHTTP(client FingerprintHTTPClient, config Config) *Client {
	return newClient(&fingerprintBackend{client: client}, config, nil)
}

func newClient(backend doer, config Config, closeFn func()) *Client {
	if config.UserAgent == "" {
		config.UserAgent = DefaultUserAgent
	}
	if config.MaxBody <= 0 {
		config.MaxBody = 4 << 20
	}
	gate := config.Gate
	if gate == nil {
		gate = NewRequestGate(config.Limiter)
	}
	if closeFn == nil {
		closeFn = backend.closeIdleConnections
	}
	return &Client{doer: backend, config: config, gate: gate, closeFn: closeFn}
}

// Close releases idle connections and, for owned fingerprint clients, stops
// the proxy watcher and subscription. Safe to call more than once.
func (c *Client) Close() {
	c.closeOnce.Do(func() {
		if c.closeFn != nil {
			c.closeFn()
		}
	})
}

// ClearCooldown opens the shared cooldown immediately.
func (c *Client) ClearCooldown() { c.gate.ClearCooldown() }

func (c *Client) source(call Call) string {
	if call.Source != "" {
		return call.Source
	}
	return c.config.Source
}

func (c *Client) wait(ctx context.Context) error {
	if !c.config.FailFastCooldown {
		return c.gate.Wait(ctx)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if delay := c.gate.Cooldown(); delay > 0 {
		return &domain.RetryError{Cause: c.gate.CooldownCause(), After: delay}
	}
	if err := c.gate.WaitLimiter(ctx); err != nil {
		return err
	}
	if delay := c.gate.Cooldown(); delay > 0 {
		return &domain.RetryError{Cause: c.gate.CooldownCause(), After: delay}
	}
	return nil
}

func (c *Client) observe(err error) error {
	if err == nil || !c.config.RetryCooldown {
		return err
	}
	wait, retry := domain.RetryDelay(err)
	if !retry {
		return err
	}
	wait = max(wait, c.config.MinCooldown)
	if wait <= 0 {
		return err
	}
	c.gate.Extend(wait, err)
	if c.config.FailFastCooldown {
		return &domain.RetryError{Cause: err, After: c.gate.Cooldown()}
	}
	return err
}

// Do executes one request through the configured transport and shared policy.
func (c *Client) Do(ctx context.Context, req Request, call Call) (*Response, error) {
	if req.Method == "" {
		req.Method = http.MethodGet
	}
	header := make(http.Header, len(req.Header)+1)
	copyHeader(header, req.Header)
	if header.Get("User-Agent") == "" {
		header.Set("User-Agent", c.config.UserAgent)
	}
	req.Header = header

	if !c.config.SkipWait {
		if err := c.wait(ctx); err != nil {
			return nil, err
		}
	}
	raw, err := c.doer.roundTrip(ctx, req, call.NoRedirect || c.config.NoRedirect)
	if err != nil {
		return nil, c.observe(err)
	}
	defer raw.body.Close()

	if raw.status < 200 || raw.status >= 300 {
		mapper := call.Status
		if mapper == nil {
			mapper = c.config.Status
		}
		var statusErr error
		if mapper != nil {
			statusErr = mapper(&Response{StatusCode: raw.status, Header: raw.header})
		} else {
			statusErr = StatusError(c.source(call), raw.status, raw.header)
		}
		if errors.Is(statusErr, ErrSkipBody) {
			return &Response{StatusCode: raw.status, Header: raw.header}, nil
		}
		if statusErr != nil {
			return nil, c.observe(statusErr)
		}
	}

	limit := call.MaxBody
	if limit <= 0 {
		limit = c.config.MaxBody
	}
	var body []byte
	if call.Prefix {
		body, err = io.ReadAll(io.LimitReader(raw.body, limit))
	} else {
		body, err = ReadBody(raw.body, limit)
	}
	if err != nil {
		observed := err
		if !errors.Is(err, ErrBodyTooLarge) {
			observed = &ReadError{Err: err}
		}
		return nil, c.observe(observed)
	}
	if !call.Prefix && IsCloudflareInterstitial(body) {
		var challenge error = domain.Blocked(c.source(call) + " 遇到 Cloudflare 挑战")
		if c.config.CloudflareError != nil {
			challenge = c.config.CloudflareError()
		}
		return nil, c.observe(challenge)
	}
	return &Response{StatusCode: raw.status, Header: raw.header, Body: body}, nil
}

func copyHeader(destination, source http.Header) {
	for key, values := range source {
		for _, value := range values {
			destination.Add(key, value)
		}
	}
}
