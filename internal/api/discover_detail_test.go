package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ppxb/miyabi/internal/catalogue"
)

type recordingCatalogue struct {
	CatalogueManager
	id, code string
}

func (stub *recordingCatalogue) DetailWithRecommendations(_ context.Context, id, code string) (catalogue.MovieDetail, error) {
	stub.id, stub.code = id, code
	return catalogue.MovieDetail{}, nil
}

func TestDiscoverMovieHandlerPassesPathAndQueryCode(t *testing.T) {
	stub := &recordingCatalogue{}
	router := NewRouter(Dependencies{
		Access:    NewAccessGateService("", ""),
		Catalogue: stub,
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/discover/movies/movie-exact?code=SSIS-001", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", response.Code, response.Body)
	}
	if stub.id != "movie-exact" || stub.code != "SSIS-001" {
		t.Fatalf("detail args = id %q code %q", stub.id, stub.code)
	}
}
