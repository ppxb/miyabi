package netx

import (
	"context"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"golang.org/x/time/rate"
)

// Default request policy shared by every cloud storage client. It keeps
// provider traffic at a conservative rate so scans, playback and offline
// polling cannot exhaust an upstream's risk-control budget.
const (
	DefaultRequestGap   = 500 * time.Millisecond
	DefaultMinuteLimit  = 120
	DefaultHourLimit    = 7200
	DefaultMaxInFlight  = 2
	DefaultTimeout      = 35 * time.Second
	DefaultRetries      = 2
	DefaultRetryWait    = time.Second
	DefaultMaxRetryWait = 5 * time.Second
)

// DefaultThrottleOptions builds the shared cloud-storage request policy:
// 2 requests per second with rolling minute/hour caps and two in-flight slots.
func DefaultThrottleOptions(base http.RoundTripper) ThrottleOptions {
	return ThrottleOptions{
		Base:         base,
		Limiter:      rate.NewLimiter(rate.Every(DefaultRequestGap), 1),
		MinuteLimit:  DefaultMinuteLimit,
		HourLimit:    DefaultHourLimit,
		MaxInFlight:  DefaultMaxInFlight,
		Timeout:      DefaultTimeout,
		Retries:      DefaultRetries,
		RetryWait:    DefaultRetryWait,
		MaxRetryWait: DefaultMaxRetryWait,
	}
}

// ThrottleOptions configures ThrottleTransport.
type ThrottleOptions struct {
	// Base sends each attempt; nil means http.DefaultTransport.
	Base http.RoundTripper
	// Limiter spaces requests; nil disables pacing.
	Limiter *rate.Limiter
	// MinuteLimit and HourLimit enable rolling request windows per transport.
	// Zero disables the corresponding window.
	MinuteLimit int
	HourLimit   int
	// MaxInFlight bounds concurrent exchanges until response headers arrive;
	// body streaming happens after the slot is released.
	MaxInFlight int
	// Timeout bounds each attempt's network I/O; zero means 35s.
	Timeout time.Duration
	// Retries is the number of extra attempts after the first.
	Retries int
	// RetryWait is the delay between attempts when the server gives no hint.
	RetryWait time.Duration
	// MaxRetryWait caps both inline retry waiting and the shared cooldown.
	// A longer Retry-After ends the retry loop and is returned to the caller,
	// which schedules the work later instead of holding a worker.
	MaxRetryWait time.Duration
}

// ThrottleTransport spaces, bounds, and briefly retries requests for an
// upstream account. Retry-After from any response is enforced for every
// request sharing the transport, because the upstream limit is per account.
type ThrottleTransport struct {
	// Base sends each attempt. Replace it only before any request is in flight.
	Base         http.RoundTripper
	limiter      *rate.Limiter
	windows      []*requestWindow
	inFlight     chan struct{}
	timeout      time.Duration
	retries      int
	retryWait    time.Duration
	maxRetryWait time.Duration

	mu         sync.Mutex
	retryAfter time.Time
}

// NewThrottleTransport builds a transport; options are copied, not retained.
func NewThrottleTransport(options ThrottleOptions) *ThrottleTransport {
	transport := &ThrottleTransport{
		Base:         options.Base,
		limiter:      options.Limiter,
		timeout:      options.Timeout,
		retries:      options.Retries,
		retryWait:    options.RetryWait,
		maxRetryWait: options.MaxRetryWait,
	}
	if transport.Base == nil {
		transport.Base = http.DefaultTransport
	}
	if transport.timeout <= 0 {
		transport.timeout = 35 * time.Second
	}
	if transport.retryWait <= 0 {
		transport.retryWait = time.Second
	}
	if transport.maxRetryWait <= 0 {
		transport.maxRetryWait = 5 * time.Second
	}
	if options.MinuteLimit > 0 {
		transport.windows = append(transport.windows, newRequestWindow(options.MinuteLimit, time.Minute))
	}
	if options.HourLimit > 0 {
		transport.windows = append(transport.windows, newRequestWindow(options.HourLimit, time.Hour))
	}
	if options.MaxInFlight > 0 {
		transport.inFlight = make(chan struct{}, options.MaxInFlight)
	}
	return transport
}

func (t *ThrottleTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.inFlight != nil {
		select {
		case t.inFlight <- struct{}{}:
			defer func() { <-t.inFlight }()
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	}
	for attempt := 0; ; attempt++ {
		if err := t.admit(req.Context()); err != nil {
			return nil, err
		}
		attemptReq, err := replayRequest(req, attempt)
		if err != nil {
			return nil, err
		}
		// The deadline starts after admission and shared backoff, and lives
		// until the response body is consumed or closed.
		ctx, cancel := context.WithTimeout(req.Context(), t.timeout)
		resp, roundErr := t.Base.RoundTrip(attemptReq.Clone(ctx))
		if resp != nil && resp.Body != nil {
			resp.Body = &timedResponseBody{ReadCloser: resp.Body, cancel: cancel}
		} else {
			cancel()
		}
		hint := t.recordRetryAfter(resp)
		retry, wait := t.retryDecision(req, resp, roundErr, hint, attempt)
		if !retry {
			return resp, roundErr
		}
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if wait > 0 && !sleep(req.Context(), wait) {
			return nil, req.Context().Err()
		}
	}
}

// admit waits for the shared backoff deadline and the request limiter. The
// deadline is rechecked after both waits: another response may have extended
// it meanwhile.
func (t *ThrottleTransport) admit(ctx context.Context) error {
	for {
		t.mu.Lock()
		remaining := time.Until(t.retryAfter)
		t.mu.Unlock()
		if remaining > 0 {
			if !sleep(ctx, remaining) {
				return ctx.Err()
			}
			continue
		}
		if t.limiter != nil {
			if err := t.limiter.Wait(ctx); err != nil {
				return err
			}
		}
		for _, window := range t.windows {
			if err := window.acquire(ctx); err != nil {
				return err
			}
		}
		t.mu.Lock()
		blocked := time.Now().Before(t.retryAfter)
		t.mu.Unlock()
		if !blocked {
			return nil
		}
	}
}

// recordRetryAfter extends the shared deadline and returns the full hint for
// this response. Only a short cooldown is enforced on the transport; a longer
// hint goes back to the caller so other workers and in-flight slots are not
// held for its full duration.
func (t *ThrottleTransport) recordRetryAfter(resp *http.Response) time.Duration {
	if resp == nil {
		return 0
	}
	hint := domain.ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
	if hint <= 0 {
		return 0
	}
	t.mu.Lock()
	until := time.Now().Add(min(hint, t.maxRetryWait))
	if until.After(t.retryAfter) {
		t.retryAfter = until
	}
	t.mu.Unlock()
	return hint
}

// retryDecision retries a bounded number of times. Non-idempotent requests are
// only retried for 429, which the upstream rejects before processing. A hint
// longer than MaxRetryWait is handed to the caller instead of awaited here.
func (t *ThrottleTransport) retryDecision(req *http.Request, resp *http.Response, err error,
	hint time.Duration, attempt int) (bool, time.Duration) {
	if attempt >= t.retries || !replayable(req) {
		return false, 0
	}
	if err != nil {
		if req.Context().Err() != nil || !idempotent(req.Method) {
			return false, 0
		}
		return true, t.retryWait
	}
	if resp == nil {
		return false, 0
	}
	retryable := resp.StatusCode == http.StatusTooManyRequests ||
		(idempotent(req.Method) && retryableStatus(resp.StatusCode))
	if !retryable {
		return false, 0
	}
	wait := hint
	if wait <= 0 {
		wait = t.retryWait
	}
	if wait > t.maxRetryWait {
		return false, 0
	}
	return true, wait
}

func retryableStatus(status int) bool {
	switch status {
	case http.StatusRequestTimeout, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func idempotent(method string) bool {
	return method == http.MethodGet || method == http.MethodHead
}

func replayable(req *http.Request) bool {
	return req.Body == nil || req.Body == http.NoBody || req.GetBody != nil
}

func replayRequest(req *http.Request, attempt int) (*http.Request, error) {
	if attempt == 0 || req.Body == nil || req.Body == http.NoBody {
		return req, nil
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, err
	}
	clone := req.Clone(req.Context())
	clone.Body = body
	return clone, nil
}

func sleep(ctx context.Context, wait time.Duration) bool {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

type timedResponseBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *timedResponseBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		b.cancel()
	}
	return n, err
}

func (b *timedResponseBody) Close() error {
	defer b.cancel()
	return b.ReadCloser.Close()
}
