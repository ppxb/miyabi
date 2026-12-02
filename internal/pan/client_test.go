package pan

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/netx"
)

func TestPanClientRetryAfterUsesSharedTransport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := New()
		defer client.Close()
		transport := client.http.GetClient().Transport.(*netx.ThrottleTransport)
		attempts := 0
		start := time.Now()
		transport.Base = offlineRoundTrip(func(*http.Request) (*http.Response, error) {
			attempts++
			if attempts == 1 {
				return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"5"}}, Body: http.NoBody}, nil
			}
			if time.Since(start) != 5*time.Second {
				t.Errorf("retry delay=%v", time.Since(start))
			}
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: http.NoBody}, nil
		})
		if _, err := client.request(client.http.R().SetContext(t.Context()), http.MethodGet, "http://example.com"); err != nil {
			t.Fatal(err)
		}
		if attempts != 2 {
			t.Fatalf("attempts=%d", attempts)
		}
	})
}

func TestPanClientLongRetryAfterReturnsHintWithoutInlineWait(t *testing.T) {
	for _, seconds := range []int{60, 120} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			t.Run(fmt.Sprintf("%s/%d", method, seconds), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					client := New()
					defer client.Close()
					transport := client.http.GetClient().Transport.(*netx.ThrottleTransport)
					attempts := 0
					start := time.Now()
					transport.Base = offlineRoundTrip(func(*http.Request) (*http.Response, error) {
						attempts++
						return &http.Response{StatusCode: 429,
							Header: http.Header{"Retry-After": {fmt.Sprint(seconds)}}, Body: http.NoBody}, nil
					})
					_, err := client.request(client.http.R().SetContext(t.Context()), method, "http://example.com")
					var upstream *domain.HTTPError
					if !errors.As(err, &upstream) || upstream.StatusCode != 429 ||
						upstream.RetryAfter != time.Duration(seconds)*time.Second {
						t.Fatalf("err=%v", err)
					}
					if attempts != 1 || time.Since(start) != 0 {
						t.Fatalf("attempts=%d elapsed=%s", attempts, time.Since(start))
					}
				})
			})
		}
	}
}

func TestPanClientRetriesPostWithReplayedBody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := New()
		defer client.Close()
		transport := client.http.GetClient().Transport.(*netx.ThrottleTransport)
		var bodies []string
		attempts := 0
		transport.Base = offlineRoundTrip(func(req *http.Request) (*http.Response, error) {
			attempts++
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Errorf("read attempt body: %v", err)
			}
			bodies = append(bodies, string(body))
			if attempts == 1 {
				return &http.Response{StatusCode: 429, Header: make(http.Header), Body: http.NoBody}, nil
			}
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: http.NoBody}, nil
		})
		request := client.http.R().SetContext(t.Context()).SetBody(map[string]string{"album": "ABC-123"})
		if _, err := client.request(request, http.MethodPost, "http://example.com"); err != nil {
			t.Fatal(err)
		}
		if attempts != 2 || len(bodies) != 2 || bodies[0] != bodies[1] ||
			!strings.Contains(bodies[0], "ABC-123") {
			t.Fatalf("attempts=%d bodies=%q", attempts, bodies)
		}
	})
}

type blockedResponseBody struct {
	ctx    context.Context
	closed bool
}

func (b *blockedResponseBody) Read([]byte) (int, error) { <-b.ctx.Done(); return 0, b.ctx.Err() }
func (b *blockedResponseBody) Close() error             { b.closed = true; return nil }

func TestPanClientStillBoundsHeadersAndBody(t *testing.T) {
	for _, stage := range []string{"headers", "body"} {
		t.Run(stage, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := New()
				defer client.Close()
				transport := client.http.GetClient().Transport.(*netx.ThrottleTransport)
				var body *blockedResponseBody
				attempts := 0
				start := time.Now()
				transport.Base = offlineRoundTrip(func(req *http.Request) (*http.Response, error) {
					attempts++
					if stage == "headers" {
						<-req.Context().Done()
						return nil, req.Context().Err()
					}
					body = &blockedResponseBody{ctx: req.Context()}
					return &http.Response{StatusCode: 200, Header: make(http.Header), Body: body}, nil
				})
				_, err := client.request(client.http.R().SetContext(t.Context()), http.MethodPost, "http://example.com")
				if !errors.Is(err, context.DeadlineExceeded) || attempts != 1 || time.Since(start) != requestTimeout {
					t.Fatalf("attempts=%d elapsed=%s err=%v", attempts, time.Since(start), err)
				}
				if body != nil && !body.closed {
					t.Fatal("timed out body not closed")
				}
			})
		})
	}
}
