package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ppxb/miyabi/internal/catalogue"
	"github.com/ppxb/miyabi/internal/domain"
)

type browseStub struct {
	CatalogueManager
	pages      map[int][]catalogue.Movie
	limit      int
	page       int
	useAccount bool
}

func (s *browseStub) BrowsePage(_ context.Context, options domain.BrowseOptions) (catalogue.MoviePage, error) {
	s.limit = options.Limit
	s.page = options.Page
	s.useAccount = options.UseAccount
	_, hasMore := s.pages[options.Page+1]
	return catalogue.MoviePage{Movies: s.pages[options.Page], HasMore: hasMore}, nil
}

func TestDiscoverBrowseReturnsServerPage(t *testing.T) {
	stub := &browseStub{pages: map[int][]catalogue.Movie{
		1: {
			{Movie: domain.Movie{ID: "movie-1"}},
			{Movie: domain.Movie{ID: "movie-2"}},
		},
		2: {
			{Movie: domain.Movie{ID: "movie-3"}},
		},
	}}
	router := NewRouter(Dependencies{Access: NewAccessGateService("", ""), Catalogue: stub, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})

	for _, tc := range []struct {
		path    string
		page    int
		items   int
		hasMore bool
	}{
		{path: "/api/discover/movies?limit=2", page: 1, items: 2, hasMore: true},
		{path: "/api/discover/movies?page=2&limit=2", page: 2, items: 1, hasMore: false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			stub.page = 0
			stub.useAccount = false
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, tc.path, nil))

			if response.Code != http.StatusOK {
				t.Fatalf("status=%d: %s", response.Code, response.Body)
			}
			var page struct {
				Movies  []catalogue.Movie `json:"movies"`
				HasMore bool              `json:"has_more"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
				t.Fatal(err)
			}
			if len(page.Movies) != tc.items || page.HasMore != tc.hasMore {
				t.Fatalf("unexpected page: %s", response.Body)
			}
			if stub.limit != 2 || stub.page != tc.page || stub.useAccount {
				t.Fatalf("handler requested page=%d limit=%d useAccount=%t, want page=%d limit=2 anonymous", stub.page, stub.limit, stub.useAccount, tc.page)
			}
		})
	}
}

func TestDiscoverBrowseRejectsInvalidFilters(t *testing.T) {
	stub := &browseStub{pages: map[int][]catalogue.Movie{}}
	router := NewRouter(Dependencies{Access: NewAccessGateService("", ""), Catalogue: stub, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})

	for _, path := range []string{
		"/api/discover/movies?zone=invalid",
		"/api/discover/movies?main=x",
		"/api/discover/movies?main=",
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("%s: status=%d: %s", path, response.Code, response.Body)
		}
	}
}

func TestDiscoverBrowseUsesAccountOnlyForCategory(t *testing.T) {
	stub := &browseStub{pages: map[int][]catalogue.Movie{1: {{Movie: domain.Movie{ID: "movie-1"}}}}}
	router := NewRouter(Dependencies{Access: NewAccessGateService("", ""), Catalogue: stub, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})

	for _, tc := range []struct {
		path    string
		wantUse bool
	}{
		{"/api/discover/movies?zone=censored&tag_id=42", true},
		{"/api/discover/movies?main=m&sort=update", false},
		{"/api/discover/movies?entity_type=actor&entity_id=actor-1", false},
	} {
		stub.useAccount = false
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if response.Code != http.StatusOK {
			t.Fatalf("%s: status=%d: %s", tc.path, response.Code, response.Body)
		}
		if stub.useAccount != tc.wantUse {
			t.Fatalf("%s: useAccount=%t, want %t", tc.path, stub.useAccount, tc.wantUse)
		}
	}
}
