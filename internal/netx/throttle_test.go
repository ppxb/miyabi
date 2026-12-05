package netx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/time/rate"
)

type offlineRoundTrip func(*http.Request) (*http.Response, error)

func (roundTrip offlineRoundTrip) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTrip(request)
}

type blockedResponseBody struct {
	ctx    context.Context
	closed bool
}

func (b *blockedResponseBody) Read([]byte) (int, error) { <-b.ctx.Done(); return 0, b.ctx.Err() }
func (b *blockedResponseBody) Close() error             { b.closed = true; return nil }

func okResponse() *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}
}

func TestDefaultThrottleOptionsSharePolicy(t *testing.T) {
	transport := NewThrottleTransport(DefaultThrottleOptions(http.DefaultTransport))
	if transport.limiter == nil || transport.limiter.Burst() != 1 || transport.limiter.Limit() != rate.Limit(2) {
		t.Fatalf("limiter = %+v, want 2 requests/second burst 1", transport.limiter)
	}
	if len(transport.windows) != 2 {
		t.Fatalf("windows = %d, want minute and hour windows", len(transport.windows))
	}
	if cap(transport.inFlight) != 2 {
		t.Fatalf("in-flight capacity = %d, want 2", cap(transport.inFlight))
	}
	if transport.timeout != 35*time.Second || transport.retries != 2 ||
		transport.retryWait != time.Second || transport.maxRetryWait != 5*time.Second {
		t.Fatalf("timeout/retry policy = %v/%d/%v/%v", transport.timeout, transport.retries, transport.retryWait, transport.maxRetryWait)
	}
}

func TestThrottleTransportRateLimitsRetries(t *testing.T) {
	var requestTimes []time.Time
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		requestTimes = append(requestTimes, time.Now())
		count := len(requestTimes)
		mu.Unlock()
		if count < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	gap := 100 * time.Millisecond
	transport := NewThrottleTransport(ThrottleOptions{
		Base:         http.DefaultTransport,
		Limiter:      rate.NewLimiter(rate.Every(gap), 1),
		MaxInFlight:  2,
		Timeout:      35 * time.Second,
		Retries:      2,
		RetryWait:    10 * time.Millisecond,
		MaxRetryWait: 5 * time.Second,
	})
	response, err := (&http.Client{Transport: transport}).Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()

	mu.Lock()
	defer mu.Unlock()
	if len(requestTimes) != 3 {
		t.Fatalf("attempts = %d", len(requestTimes))
	}
	for i := 1; i < len(requestTimes); i++ {
		if diff := requestTimes[i].Sub(requestTimes[i-1]); diff < 90*time.Millisecond {
			t.Errorf("attempt %d interval %v shorter than limiter gap %v", i, diff, gap)
		}
	}
}

func TestThrottleTransportLimitsInFlightConcurrency(t *testing.T) {
	var current, peak int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		cur := atomic.AddInt64(&current, 1)
		for {
			old := atomic.LoadInt64(&peak)
			if cur <= old || atomic.CompareAndSwapInt64(&peak, old, cur) {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
		atomic.AddInt64(&current, -1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	transport := NewThrottleTransport(ThrottleOptions{
		Base:        http.DefaultTransport,
		Limiter:     rate.NewLimiter(rate.Inf, 1),
		MaxInFlight: 2,
		Timeout:     35 * time.Second,
	})
	client := &http.Client{Transport: transport}
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			response, err := client.Get(server.URL)
			if err == nil {
				response.Body.Close()
			}
		}()
	}
	wg.Wait()
	if max := atomic.LoadInt64(&peak); max > 2 {
		t.Fatalf("max in-flight = %d", max)
	}
}

func TestThrottleTransportRespectsRetryAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		start := time.Now()
		transport := NewThrottleTransport(ThrottleOptions{
			Base: offlineRoundTrip(func(*http.Request) (*http.Response, error) {
				attempts++
				if attempts == 1 {
					return &http.Response{StatusCode: http.StatusTooManyRequests,
						Header: http.Header{"Retry-After": {"1"}}, Body: http.NoBody}, nil
				}
				return okResponse(), nil
			}),
			Timeout:      35 * time.Second,
			Retries:      2,
			RetryWait:    10 * time.Millisecond,
			MaxRetryWait: 10 * time.Second,
		})
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com", nil)
		response, err := transport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if attempts != 2 || time.Since(start) != time.Second {
			t.Fatalf("attempts = %d elapsed = %v", attempts, time.Since(start))
		}
	})
}

func TestThrottleTransportRechecksExtendedDeadline(t *testing.T) {
	for _, stage := range []string{"backoff", "rate limit"} {
		t.Run(stage, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				limiter := rate.NewLimiter(rate.Inf, 1)
				if stage == "rate limit" {
					limiter = rate.NewLimiter(rate.Every(2*time.Second), 1)
					limiter.Allow()
				}
				called := make(chan time.Time, 1)
				transport := NewThrottleTransport(ThrottleOptions{
					Base: offlineRoundTrip(func(*http.Request) (*http.Response, error) {
						called <- time.Now()
						return okResponse(), nil
					}),
					Limiter:      limiter,
					MaxInFlight:  2,
					Timeout:      35 * time.Second,
					MaxRetryWait: time.Minute,
				})
				start := time.Now()
				if stage == "backoff" {
					transport.retryAfter = start.Add(2 * time.Second)
				}
				done := make(chan error, 1)
				req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com", nil)
				go func() {
					response, err := transport.RoundTrip(req)
					if response != nil {
						response.Body.Close()
					}
					done <- err
				}()
				synctest.Wait()
				time.Sleep(time.Second)
				transport.mu.Lock()
				transport.retryAfter = start.Add(5 * time.Second)
				transport.mu.Unlock()
				time.Sleep(time.Second)
				synctest.Wait()
				select {
				case <-called:
					t.Fatal("request escaped through the old deadline")
				default:
				}
				time.Sleep(3 * time.Second)
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				if at := <-called; at.Before(start.Add(5 * time.Second)) {
					t.Fatalf("request started at %v", at)
				}
			})
		})
	}
}

func TestThrottleTransportCancelBackoffReleasesSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		transport := NewThrottleTransport(ThrottleOptions{
			Base: offlineRoundTrip(func(*http.Request) (*http.Response, error) {
				t.Error("canceled backoff reached network")
				return nil, errors.New("unexpected request")
			}),
			Limiter:      rate.NewLimiter(rate.Inf, 1),
			MaxInFlight:  1,
			Timeout:      35 * time.Second,
			MaxRetryWait: time.Minute,
		})
		transport.retryAfter = time.Now().Add(time.Minute)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://example.com", nil)
		done := make(chan error, 1)
		go func() { _, err := transport.RoundTrip(req); done <- err }()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation = %v", err)
		}
		if len(transport.inFlight) != 0 {
			t.Fatal("cancellation leaked concurrency slot")
		}
	})
}

func TestThrottleTransportFreshDeadlineAfterRetryWait(t *testing.T) {
	for _, seconds := range []int{60, 120} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			t.Run(fmt.Sprintf("%s/%d", method, seconds), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					attempts := 0
					start := time.Now()
					transport := NewThrottleTransport(ThrottleOptions{
						Base: offlineRoundTrip(func(req *http.Request) (*http.Response, error) {
							attempts++
							deadline, ok := req.Context().Deadline()
							if !ok || deadline.Sub(time.Now()) != 35*time.Second {
								t.Error("attempt did not receive a fresh I/O deadline")
							}
							if attempts == 1 {
								return &http.Response{StatusCode: http.StatusTooManyRequests,
									Header: http.Header{"Retry-After": {fmt.Sprint(seconds)}}, Body: http.NoBody}, nil
							}
							return okResponse(), nil
						}),
						Timeout:      35 * time.Second,
						Retries:      2,
						RetryWait:    time.Second,
						MaxRetryWait: 120 * time.Second,
					})
					req, _ := http.NewRequestWithContext(t.Context(), method, "http://example.com", strings.NewReader("body"))
					response, err := transport.RoundTrip(req)
					if err != nil {
						t.Fatal(err)
					}
					response.Body.Close()
					if attempts != 2 || time.Since(start) != time.Duration(seconds)*time.Second {
						t.Fatalf("attempts = %d elapsed = %v", attempts, time.Since(start))
					}
				})
			})
		}
	}
}

func TestThrottleTransportLongRetryAfterSkipsInlineRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		start := time.Now()
		transport := NewThrottleTransport(ThrottleOptions{
			Base: offlineRoundTrip(func(*http.Request) (*http.Response, error) {
				attempts++
				return &http.Response{StatusCode: http.StatusTooManyRequests,
					Header: http.Header{"Retry-After": {"60"}}, Body: http.NoBody}, nil
			}),
			Timeout:      35 * time.Second,
			Retries:      2,
			RetryWait:    time.Second,
			MaxRetryWait: 5 * time.Second,
		})
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com", nil)
		response, err := transport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if attempts != 1 || time.Since(start) != 0 {
			t.Fatalf("attempts = %d elapsed = %v", attempts, time.Since(start))
		}
		if response.Header.Get("Retry-After") != "60" {
			t.Fatal("Retry-After hint lost")
		}
	})
}

func TestThrottleTransportLongRetryAfterCapsSharedCooldown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls []time.Duration
		start := time.Now()
		transport := NewThrottleTransport(ThrottleOptions{
			Base: offlineRoundTrip(func(*http.Request) (*http.Response, error) {
				calls = append(calls, time.Since(start))
				if len(calls) == 1 {
					return &http.Response{StatusCode: http.StatusTooManyRequests,
						Header: http.Header{"Retry-After": {"60"}}, Body: http.NoBody}, nil
				}
				return okResponse(), nil
			}),
			Timeout:      35 * time.Second,
			Retries:      2,
			RetryWait:    time.Second,
			MaxRetryWait: 5 * time.Second,
		})
		first, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com", nil)
		response, err := transport.RoundTrip(first)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		second, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com", nil)
		response, err = transport.RoundTrip(second)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if len(calls) != 2 || calls[0] != 0 || calls[1] != 5*time.Second {
			t.Fatalf("request times = %v", calls)
		}
	})
}

func TestThrottleTransportRetriesNonIdempotentOnlyFor429(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var bodies []string
		attempts := 0
		transport := NewThrottleTransport(ThrottleOptions{
			Base: offlineRoundTrip(func(req *http.Request) (*http.Response, error) {
				attempts++
				body, err := io.ReadAll(req.Body)
				if err != nil {
					t.Errorf("read body: %v", err)
				}
				bodies = append(bodies, string(body))
				if attempts == 1 {
					return &http.Response{StatusCode: http.StatusTooManyRequests,
						Header: make(http.Header), Body: http.NoBody}, nil
				}
				return okResponse(), nil
			}),
			Timeout:      35 * time.Second,
			Retries:      2,
			RetryWait:    10 * time.Millisecond,
			MaxRetryWait: 5 * time.Second,
		})
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://example.com", strings.NewReader("payload"))
		response, err := transport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if attempts != 2 || len(bodies) != 2 || bodies[0] != bodies[1] {
			t.Fatalf("attempts = %d bodies = %q", attempts, bodies)
		}
	})
}

func TestThrottleTransportDoesNotRetryNonIdempotent5xx(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		transport := NewThrottleTransport(ThrottleOptions{
			Base: offlineRoundTrip(func(*http.Request) (*http.Response, error) {
				attempts++
				return &http.Response{StatusCode: http.StatusServiceUnavailable,
					Header: make(http.Header), Body: http.NoBody}, nil
			}),
			Timeout:      35 * time.Second,
			Retries:      2,
			RetryWait:    10 * time.Millisecond,
			MaxRetryWait: 5 * time.Second,
		})
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://example.com", strings.NewReader("payload"))
		response, err := transport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if attempts != 1 {
			t.Fatalf("attempts = %d", attempts)
		}
	})
}

func TestThrottleTransportSkipsRetryForUnreplayableBody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		transport := NewThrottleTransport(ThrottleOptions{
			Base: offlineRoundTrip(func(*http.Request) (*http.Response, error) {
				attempts++
				return &http.Response{StatusCode: http.StatusTooManyRequests,
					Header: make(http.Header), Body: http.NoBody}, nil
			}),
			Timeout:      35 * time.Second,
			Retries:      2,
			RetryWait:    10 * time.Millisecond,
			MaxRetryWait: 5 * time.Second,
		})
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://example.com",
			io.NopCloser(strings.NewReader("payload")))
		response, err := transport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if attempts != 1 {
			t.Fatalf("attempts = %d", attempts)
		}
	})
}

func TestThrottleTransportStillBoundsHeadersAndBody(t *testing.T) {
	for _, stage := range []string{"headers", "body"} {
		t.Run(stage, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var body *blockedResponseBody
				attempts := 0
				start := time.Now()
				transport := NewThrottleTransport(ThrottleOptions{
					Base: offlineRoundTrip(func(req *http.Request) (*http.Response, error) {
						attempts++
						if stage == "headers" {
							<-req.Context().Done()
							return nil, req.Context().Err()
						}
						body = &blockedResponseBody{ctx: req.Context()}
						return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: body}, nil
					}),
					Timeout: 35 * time.Second,
					Retries: 2,
				})
				req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://example.com", nil)
				response, err := transport.RoundTrip(req)
				if stage == "headers" {
					if !errors.Is(err, context.DeadlineExceeded) || attempts != 1 || time.Since(start) != 35*time.Second {
						t.Fatalf("attempts = %d elapsed = %v err = %v", attempts, time.Since(start), err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				_, err = io.ReadAll(response.Body)
				response.Body.Close()
				if !errors.Is(err, context.DeadlineExceeded) || attempts != 1 || time.Since(start) != 35*time.Second {
					t.Fatalf("attempts = %d elapsed = %v err = %v", attempts, time.Since(start), err)
				}
				if body == nil || !body.closed {
					t.Fatal("timed out body not closed")
				}
			})
		})
	}
}

func TestThrottleTransportResponseDeadlineEndsAtEOFOrClose(t *testing.T) {
	for _, read := range []bool{false, true} {
		t.Run(map[bool]string{true: "read", false: "close"}[read], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var networkCtx context.Context
				transport := NewThrottleTransport(ThrottleOptions{
					Base: offlineRoundTrip(func(req *http.Request) (*http.Response, error) {
						networkCtx = req.Context()
						return okResponse(), nil
					}),
					Limiter:     rate.NewLimiter(rate.Inf, 1),
					MaxInFlight: 1,
					Timeout:     35 * time.Second,
				})
				req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com", nil)
				response, err := transport.RoundTrip(req)
				if err != nil {
					t.Fatal(err)
				}
				if networkCtx.Err() != nil {
					t.Fatal("deadline canceled before body consumption")
				}
				if read {
					if _, err := io.ReadAll(response.Body); err != nil {
						t.Fatal(err)
					}
				} else {
					response.Body.Close()
				}
				if !errors.Is(networkCtx.Err(), context.Canceled) {
					t.Fatal("finished response retained its timer")
				}
				response.Body.Close()
			})
		})
	}
}
