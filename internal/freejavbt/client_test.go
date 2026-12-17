package freejavbt

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/netx"
	"github.com/ppxb/miyabi/internal/ttlcache"
	"golang.org/x/time/rate"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

func newTestClient(body string) *Client {
	client := &Client{
		fetch: netx.NewStdWithHTTP(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		})}, freejavbtFetchConfig(rate.NewLimiter(rate.Inf, 0))),
		base:    defaultBaseURL,
		timeout: defaultTimeout,
		// Zero TTL keeps the old zero-value client behavior: storage disabled.
		cache: ttlcache.New[string, detail](0, 0),
	}
	return client
}

func TestFetchMetadata(t *testing.T) {
	client := newTestClient(sampleHTML)
	defer client.Close()

	result, err := client.Fetch(context.Background(), domain.MovieRef{Code: "SONE-001"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Detail.Title != "SONE-001 テスト" || len(result.Detail.Actors) != 2 || result.Detail.ReleaseDate != "2024-01-02" {
		t.Fatalf("metadata = %+v", result.Detail.Movie)
	}
	if len(result.Images) != 3 {
		t.Fatalf("images = %d", len(result.Images))
	}
}

func TestFindMagnets(t *testing.T) {
	client := newTestClient(sampleHTML)
	defer client.Close()

	magnets, err := client.Find(context.Background(), domain.MovieRef{Code: "SONE-001"})
	if err != nil {
		t.Fatal(err)
	}
	if len(magnets) != 1 || magnets[0].Sources[0] != domain.MagnetSourceFreeJavBT || !magnets[0].HasSubtitle {
		t.Fatalf("magnets = %+v", magnets)
	}
}

func TestFindSkipsEmptyCode(t *testing.T) {
	client := newTestClient(sampleHTML)
	defer client.Close()
	magnets, err := client.Find(context.Background(), domain.MovieRef{Code: ""})
	if err != nil || len(magnets) != 0 {
		t.Fatalf("magnets = %v err = %v", magnets, err)
	}
}

func TestDetailCacheSharesOneFetch(t *testing.T) {
	calls := 0
	client := &Client{
		fetch: netx.NewStdWithHTTP(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sampleHTML)), Header: make(http.Header)}, nil
		})}, freejavbtFetchConfig(rate.NewLimiter(rate.Inf, 0))),
		base:    defaultBaseURL,
		timeout: defaultTimeout,
		cache:   ttlcache.New[string, detail](time.Minute, 16),
	}
	defer client.Close()

	if _, err := client.Fetch(context.Background(), domain.MovieRef{Code: "SONE-001"}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Find(context.Background(), domain.MovieRef{Code: "SONE-001"}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("http calls = %d, want 1 (cached)", calls)
	}
}

func TestDetailCallerDeadlineKeepsSharedFetchAlive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			calls.Add(1)
			select {
			case <-req.Context().Done():
				return nil, req.Context().Err()
			case <-time.After(10 * time.Second):
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(sampleHTML))}, nil
			}
		})
		client, err := New(Options{Client: &http.Client{Transport: transport}})
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		ref := domain.MovieRef{Code: "SONE-001"}
		start := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		if _, err := client.Find(ctx, ref); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 8*time.Second {
			t.Fatalf("Find returned after %v with %v", time.Since(start), err)
		}
		result, err := client.Fetch(t.Context(), ref)
		if err != nil || result.Detail.Title != "SONE-001 テスト" || calls.Load() != 1 {
			t.Fatalf("shared fetch: title = %q, err = %v, calls = %d", result.Detail.Title, err, calls.Load())
		}
	})
}

func TestDetailSharedRequestTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			select {
			case <-req.Context().Done():
				return nil, req.Context().Err()
			case <-time.After(time.Minute):
				return nil, errors.New("shared request did not time out")
			}
		})
		client, err := New(Options{Client: &http.Client{Transport: transport}, Timeout: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		start := time.Now()
		_, err = client.Find(t.Context(), domain.MovieRef{Code: "SONE-001"})
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != time.Second {
			t.Fatalf("shared request returned after %v with %v", time.Since(start), err)
		}
	})
}

// TestMediaHostAllowlist ensures the image host check matches whole domains
// rather than bare suffixes, so spoofed hosts like evil-jdbstatic.com are
// rejected while real subdomains stay allowed.
func TestMediaHostAllowlist(t *testing.T) {
	client := newTestClient("img")
	defer client.Close()

	for _, target := range []string{
		"https://jdbstatic.com/covers/a.jpg",
		"https://c0.jdbstatic.com/covers/a.jpg",
		"https://666.9989641.xyz/covers/a.jpg",
	} {
		if _, err := client.Media(context.Background(), target); err != nil {
			t.Errorf("valid host %q rejected: %v", target, err)
		}
	}

	for _, target := range []string{
		"https://evil-jdbstatic.com/covers/a.jpg",
		"https://notjdbstatic.com/covers/a.jpg",
		"https://jdbstatic.com.evil.com/covers/a.jpg",
	} {
		if _, err := client.Media(context.Background(), target); err == nil {
			t.Errorf("spoofed host %q accepted", target)
		}
	}
}
