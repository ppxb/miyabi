package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/playback"
)

type playbackStub struct {
	PlayManager
	response *http.Response
	versions []domain.PlaybackProgressVersion
}

func (s *playbackStub) SaveProgress(_ context.Context, _ int, _ string, _, _ float64, _ *domain.PlaybackSettings, versions ...domain.PlaybackProgressVersion) error {
	s.versions = versions
	return nil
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

func TestPlayProgressVersionBinding(t *testing.T) {
	for _, tc := range []struct {
		name, version string
		want          int
	}{
		{"legacy", "", http.StatusNoContent},
		{"versioned", `,"version":{"generation":"01900000-0000-7000-8000-000000000001","sequence":3}`, http.StatusNoContent},
		{"invalid sequence", `,"version":{"generation":"01900000-0000-7000-8000-000000000001","sequence":0}`, http.StatusBadRequest},
		{"invalid generation", `,"version":{"generation":"bad","sequence":1}`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &playbackStub{}
			recorder := httptest.NewRecorder()
			body := `{"movie_id":1,"file_id":"f1","position":10,"duration":100` + tc.version + `}`
			request := httptest.NewRequest(http.MethodPost, "/api/play/progress", strings.NewReader(body))
			request.Header.Set("Content-Type", "application/json")
			playbackRouter(stub).ServeHTTP(recorder, request)
			if recorder.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", recorder.Code, tc.want, recorder.Body.String())
			}
			if tc.name == "versioned" && (len(stub.versions) != 1 || stub.versions[0].Sequence != 3) {
				t.Fatalf("version not forwarded: %+v", stub.versions)
			}
		})
	}
}
