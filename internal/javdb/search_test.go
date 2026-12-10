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
	if params.Get("q") != "ABP-123" || params.Get("type") != "movie" {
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

func TestSearchUsesSearchEndpoint(t *testing.T) {
	transport := &fixtureTransport{responses: map[string][]byte{
		"/api/v2/search": fixtureFile(t, "search.json"),
	}}
	client := clientWithTransport(transport)
	client.RestoreSession("tok-123", time.Time{})

	movies, err := client.Search(context.Background(), " ABP-123 ", domain.SearchOptions{Page: 2, Limit: 20})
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
	if call.path != "/api/v2/search" || call.params.Get("q") != "ABP-123" ||
		call.params.Get("page") != "2" || call.params.Get("type") != "movie" ||
		call.params.Get("limit") != "20" {
		t.Fatalf("path=%q params=%v", call.path, call.params)
	}
}
