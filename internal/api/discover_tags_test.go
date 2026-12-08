package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
)

type tagsStub struct {
	CatalogueManager
	categories []domain.TagCategory
	zone       domain.Zone
}

func (s *tagsStub) Tags(_ context.Context, zone domain.Zone) ([]domain.TagCategory, error) {
	s.zone = zone
	return s.categories, nil
}

func TestDiscoverTagsRejectsInvalidZone(t *testing.T) {
	stub := &tagsStub{}
	router := NewRouter(Dependencies{Access: NewAccessGateService("", ""), Catalogue: stub, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})

	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/discover/tags?zone=invalid", nil))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d: %s", response.Code, response.Body)
	}
}

func TestDiscoverTagsDefaultsToCensored(t *testing.T) {
	stub := &tagsStub{}
	router := NewRouter(Dependencies{Access: NewAccessGateService("", ""), Catalogue: stub, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})

	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/discover/tags", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", response.Code, response.Body)
	}
	if stub.zone != domain.ZoneCensored {
		t.Fatalf("zone = %q, want censored", stub.zone)
	}
}

func TestDiscoverTagsReturnsTaxonomy(t *testing.T) {
	stub := &tagsStub{categories: []domain.TagCategory{{
		ID: "category-1", Name: "身材",
		Tags: []domain.TagOption{{ID: "tag-1", Name: "高挑"}},
	}}}
	router := NewRouter(Dependencies{Access: NewAccessGateService("", ""), Catalogue: stub, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})

	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/discover/tags?zone=uncensored", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", response.Code, response.Body)
	}
	var categories []domain.TagCategory
	if err := json.Unmarshal(response.Body.Bytes(), &categories); err != nil {
		t.Fatal(err)
	}
	if len(categories) != 1 || categories[0].Tags[0].Name != "高挑" || stub.zone != domain.ZoneUncensored {
		t.Fatalf("categories = %#v zone=%q", categories, stub.zone)
	}
}
