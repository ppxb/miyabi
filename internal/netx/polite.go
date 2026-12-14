package netx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"golang.org/x/time/rate"
)

// ErrBodyTooLarge marks a response whose body exceeded the client's MaxBody.
var ErrBodyTooLarge = errors.New("response body exceeds limit")

// PoliteClient performs one request with an optional rate limiter, a bounded
// response body and one status mapping. The scrapers previously open-coded
// these steps with drifting semantics; this is their shared form.
type PoliteClient struct {
	HTTP    *http.Client
	Limiter *rate.Limiter
	MaxBody int64
	Source  string
	// Status maps a non-200 response to the caller's error. Nil falls back to
	// a domain.HTTPError carrying Source and the parsed Retry-After header.
	Status func(*http.Response) error
}

// Do sends req (whose context bounds the whole call) and returns the body.
// Transport and read errors are returned unchanged so each caller keeps its
// own wrapping and cooldown rules; non-200 responses never have their body
// read and are mapped by Status. A body larger than MaxBody yields
// ErrBodyTooLarge rather than a silently truncated page.
func (c *PoliteClient) Do(ctx context.Context, req *http.Request) ([]byte, error) {
	body, _, err := c.DoWithHeaders(ctx, req)
	return body, err
}

func (c *PoliteClient) DoWithHeaders(ctx context.Context, req *http.Request) ([]byte, http.Header, error) {
	if c.Limiter != nil {
		if err := c.Limiter.Wait(ctx); err != nil {
			return nil, nil, err
		}
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if c.Status != nil {
			return nil, nil, c.Status(resp)
		}
		return nil, nil, &domain.HTTPError{Source: c.Source, StatusCode: resp.StatusCode, RetryAfter: domain.ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now())}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, c.MaxBody+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(body)) > c.MaxBody {
		return nil, nil, fmt.Errorf("%w: %d > %d bytes", ErrBodyTooLarge, len(body), c.MaxBody)
	}
	return body, resp.Header, nil
}
