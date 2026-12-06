package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ppxb/miyabi/internal/playback"
)

type playbackStub struct {
	PlayManager
	response *http.Response
}

func (s *playbackStub) StartMovie(context.Context, int, string) (playback.Playback, error) {
	return playback.Playback{}, nil
}

func (s *playbackStub) Stream(context.Context, string, int, string, http.Header) (*http.Response, error) {
	return s.response, nil
}

func playbackRouter(stub *playbackStub) http.Handler {
	return NewRouter(Dependencies{
		Access: NewAccessGateService("", ""),
		Play:   stub,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
}

func TestPlayStreamCacheControl(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      int
		contentType string
		want        string
	}{
		{name: "segment", status: http.StatusOK, contentType: "video/mp2t", want: "private, max-age=60"},
		{name: "partial segment", status: http.StatusPartialContent, contentType: "video/mp2t", want: "private, max-age=60"},
		{name: "playlist", status: http.StatusOK, contentType: "application/vnd.apple.mpegurl", want: "no-store"},
		{name: "direct redirect", status: http.StatusFound, want: "no-store"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := &http.Response{
				StatusCode: tc.status,
				Header:     http.Header{"Content-Type": {tc.contentType}},
				Body:       io.NopCloser(strings.NewReader("media")),
			}
			stub := &playbackStub{response: response}
			recorder := httptest.NewRecorder()
			playbackRouter(stub).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/play/11111111-1111-1111-1111-111111111111/stream/1", nil))

			if recorder.Code != tc.status {
				t.Fatalf("status = %d, want %d", recorder.Code, tc.status)
			}
			if got := recorder.Header().Get("Cache-Control"); got != tc.want {
				t.Fatalf("Cache-Control = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPlayControlRoutesRemainNoStore(t *testing.T) {
	recorder := httptest.NewRecorder()
	playbackRouter(&playbackStub{}).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/play/start?movie_id=1", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}
	if got := recorder.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
}
