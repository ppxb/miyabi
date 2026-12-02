package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

type noContentPlayStub struct {
	PlayManager
	released string
}

func (stub *noContentPlayStub) Release(id string) { stub.released = id }

type noContentSubtitleStub struct {
	SubtitleManager
	movieID, trackID int
}

func (stub *noContentSubtitleStub) Delete(_ context.Context, movieID, trackID int) error {
	stub.movieID, stub.trackID = movieID, trackID
	return nil
}

func TestContentlessMutationsReturnNoContent(t *testing.T) {
	const session = "123e4567-e89b-12d3-a456-426614174000"
	play := &noContentPlayStub{}
	subtitles := &noContentSubtitleStub{}
	router := NewRouter(Dependencies{
		Access:    NewAccessGateService("", ""),
		Play:      play,
		Subtitles: subtitles,
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	for _, test := range []struct {
		name, path string
	}{
		{"play release", "/api/play/" + session},
		{"subtitle delete", "/api/library/movies/7/subtitles/9"},
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodDelete, test.path, nil))
		if response.Code != http.StatusNoContent || response.Body.Len() != 0 {
			t.Fatalf("%s: status = %d body = %q", test.name, response.Code, response.Body)
		}
	}
	if play.released != session || subtitles.movieID != 7 || subtitles.trackID != 9 {
		t.Fatalf("play released %q, subtitle %d/%d", play.released, subtitles.movieID, subtitles.trackID)
	}
}
