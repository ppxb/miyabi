package javdb

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
)

func TestBuildSearchParams(t *testing.T) {
	params, err := buildSearchParams("  ABP-123  ", domain.SearchOptions{Page: 2, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if params.Get("q") != "ABP-123" {
		t.Fatalf("params = %v", params)
	}
	if params.Get("page") != "2" || params.Get("limit") != "20" {
		t.Fatalf("params = %v", params)
	}

	defaulted, err := buildSearchParams("ABP-123", domain.SearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if defaulted.Get("page") != "1" || defaulted.Get("limit") != "" {
		t.Fatalf("default params = %v", defaulted)
	}

	if _, err := buildSearchParams("   ", domain.SearchOptions{}); err == nil {
		t.Fatal("blank keyword should fail")
	}
}

func TestSearchRequiresAccount(t *testing.T) {
	client := &Client{}
	_, err := client.Search(context.Background(), "ABP-123", domain.SearchOptions{Page: 1, Limit: 20})
	if !errors.Is(err, ErrLoginRequired) {
		t.Fatalf("error = %v, want ErrLoginRequired", err)
	}

	client.SetCredentials("user", "pass")
	_, err = client.Search(context.Background(), "ABP-123", domain.SearchOptions{Page: 1, Limit: 20})
	if !errors.Is(err, ErrCaptchaRequired) {
		t.Fatalf("error = %v, want ErrCaptchaRequired", err)
	}
}

func TestSearchSelectsEndpointByKeywordLength(t *testing.T) {
	response := fixtureFile(t, "search.json")
	for _, tc := range []struct {
		keyword string
		path    string
	}{
		{"母", "/api/v1/advanced_search"},
		{"あ", "/api/v1/advanced_search"},
		{"A", "/api/v1/advanced_search"},
		{"1", "/api/v1/advanced_search"},
		{"母親", "/api/v2/search"},
		{"FC2", "/api/v2/search"},
		{"fc2", "/api/v2/search"},
		{"FC2-3061625", "/api/v2/search"},
		{"ABP-123", "/api/v2/search"},
	} {
		t.Run(tc.keyword, func(t *testing.T) {
			transport := &fixtureTransport{responses: map[string][]byte{tc.path: response}}
			client := clientWithTransport(transport)
			client.RestoreSession("tok-123", time.Time{})

			movies, err := client.Search(t.Context(), " "+tc.keyword+" ", domain.SearchOptions{Page: 2, Limit: 20})
			if err != nil {
				t.Fatal(err)
			}
			if len(movies) != 2 || movies[1].ID != "movie-exact" {
				t.Fatalf("movies = %#v", movies)
			}
			if len(transport.calls) != 1 {
				t.Fatalf("calls = %#v", transport.calls)
			}
			call := transport.calls[0]
			if call.path != tc.path || call.params.Get("q") != tc.keyword ||
				call.params.Get("page") != "2" || call.params.Get("limit") != "20" {
				t.Fatalf("path=%q params=%v", call.path, call.params)
			}
		})
	}
}
