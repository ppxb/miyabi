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
	"github.com/ppxb/miyabi/internal/javdb"
)

type searchStub struct {
	CatalogueManager
	keyword string
	page    int
	limit   int
	result  catalogue.MoviePage
	err     error
}

func (s *searchStub) SearchPage(_ context.Context, keyword string, options domain.SearchOptions) (catalogue.MoviePage, error) {
	s.keyword = keyword
	s.page = options.Page
	s.limit = options.Limit
	return s.result, s.err
}

func searchRouter(stub *searchStub) http.Handler {
	return NewRouter(Dependencies{
		Access:    NewAccessGateService("", ""),
		Catalogue: stub,
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
}

func TestDiscoverSearchPassesKeywordAndPage(t *testing.T) {
	stub := &searchStub{result: catalogue.MoviePage{
		Movies:  []catalogue.Movie{{Movie: domain.Movie{ID: "movie-1"}}},
		HasMore: true,
	}}
	response := httptest.NewRecorder()
	searchRouter(stub).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/discover/search?q=+ABP-123+&page=2&limit=20", nil))

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", response.Code, response.Body)
	}
	var page catalogue.MoviePage
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Movies) != 1 || !page.HasMore {
		t.Fatalf("page = %s", response.Body)
	}
	if stub.keyword != "ABP-123" || stub.page != 2 || stub.limit != 20 {
		t.Fatalf("search requested keyword=%q page=%d limit=%d", stub.keyword, stub.page, stub.limit)
	}
}

func TestDiscoverSearchDefaultsAndRejectsInvalidPaging(t *testing.T) {
	stub := &searchStub{}
	router := searchRouter(stub)

	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/discover/search?q=ABP-123", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", response.Code, response.Body)
	}
	if stub.page != 1 || stub.limit != 20 {
		t.Fatalf("defaults requested page=%d limit=%d", stub.page, stub.limit)
	}

	for _, path := range []string{
		"/api/discover/search?q=ABP-123&page=0",
		"/api/discover/search?q=ABP-123&limit=101",
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d: %s", path, response.Code, response.Body)
		}
	}
}

func TestDiscoverSearchRejectsBlankKeyword(t *testing.T) {
	response := httptest.NewRecorder()
	searchRouter(&searchStub{}).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/discover/search?q=+++", nil))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d: %s", response.Code, response.Body)
	}
}

func TestDiscoverSearchReportsLoginRequired(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{javdb.ErrLoginRequired, "JAVDB_LOGIN_REQUIRED"},
		{javdb.ErrCaptchaRequired, "JAVDB_CAPTCHA_REQUIRED"},
	} {
		stub := &searchStub{err: tc.err}
		response := httptest.NewRecorder()
		searchRouter(stub).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/discover/search?q=ABP-123", nil))

		if response.Code != http.StatusUnauthorized {
			t.Fatalf("%v: status = %d: %s", tc.err, response.Code, response.Body)
		}
		var payload struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Code != tc.code {
			t.Fatalf("code = %q, want %q: %s", payload.Code, tc.code, response.Body)
		}
	}
}
