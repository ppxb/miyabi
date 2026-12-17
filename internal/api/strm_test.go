package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type strmRelayStub struct {
	streamURL   string
	streamErr   error
	headHeaders http.Header
	headStatus  int
	headErr     error
	probeCalls  int
	probeFileID string
}

func (s *strmRelayStub) StreamURL(ctx context.Context, fileID, userAgent string) (string, error) {
	if s.streamErr != nil {
		return "", s.streamErr
	}
	return s.streamURL, nil
}

func (s *strmRelayStub) MPVTargets(ctx context.Context, fileID, provider string, local bool, base, token, userAgent string) (string, string) {
	if local {
		return withToken(base+"/api/play-local/"+fileID, token), ""
	}
	relayURL := withToken(base+"/api/strm/play/"+fileID, token)
	if provider == "guangya" {
		if direct, err := s.StreamURL(ctx, fileID, userAgent); err == nil && direct != "" {
			return direct, relayURL
		}
	}
	return relayURL, relayURL
}

func (s *strmRelayStub) Probe(ctx context.Context, fileID, address string, headers http.Header) (*http.Response, error) {
	s.probeCalls++
	s.probeFileID = fileID
	if s.headErr != nil {
		return nil, s.headErr
	}
	res := &http.Response{
		StatusCode: s.headStatus,
		Header:     s.headHeaders,
		Body:       io.NopCloser(strings.NewReader("")),
	}
	if res.StatusCode == 0 {
		res.StatusCode = http.StatusOK
	}
	return res, nil
}

type localFilePlayStub struct {
	PlayManager
	path string
}

func (s localFilePlayStub) LocalStream(context.Context, string) (string, string, error) {
	return s.path, "", nil
}

type localTargetPlayStub struct {
	PlayManager
	target string
}

func (s localTargetPlayStub) LocalStream(context.Context, string) (string, string, error) {
	return "", s.target, nil
}

func TestPlayLocalRedirectsSTRMTarget(t *testing.T) {
	const target = "https://cdn.example/wrapped.mp4"
	router := NewRouter(Dependencies{
		Access: NewAccessGateService("", ""),
		Play:   localTargetPlayStub{target: target},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/play-local/local-abc", nil))
	if response.Code != http.StatusFound || response.Header().Get("Location") != target {
		t.Fatalf("status=%d location=%q", response.Code, response.Header().Get("Location"))
	}
}

// Exported .strm files of local videos use the STRM route with a local file ID;
// those are streamed from disk instead of the 115 relay.
func TestSTRMLocalFileIDStreamsFromDisk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ABP-123.mp4")
	if err := os.WriteFile(path, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	relay := &strmRelayStub{streamErr: errors.New("relay must not be used")}
	router := NewRouter(Dependencies{
		Access:    NewAccessGateService("", ""),
		STRM:      relay,
		Play:      localFilePlayStub{path: path},
		STRMToken: "secret",
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	request := httptest.NewRequest(http.MethodGet, "/api/strm/play/local-abc?token=secret", nil)
	request.Header.Set("Range", "bytes=2-4")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusPartialContent || response.Body.String() != "234" {
		t.Fatalf("status=%d body=%q", response.Code, response.Body.String())
	}

	anonymous := httptest.NewRecorder()
	router.ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, "/api/strm/play/local-abc", nil))
	if anonymous.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status=%d", anonymous.Code)
	}
}

func TestSTRMRangeRequestsRedirectWithoutProbing(t *testing.T) {
	stub := &strmRelayStub{streamURL: "https://cdn.115.com/video.mp4?sign=a%2Bb&t=1700003600"}
	router := NewRouter(Dependencies{
		Access: NewAccessGateService("", ""),
		STRM:   stub,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	request := httptest.NewRequest(http.MethodGet, "/api/strm/play/12345", nil)
	request.Header.Set("Range", "bytes=1000-2000")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusFound || response.Header().Get("Location") != stub.streamURL || stub.probeCalls != 0 {
		t.Fatalf("status=%d location=%q probes=%d", response.Code, response.Header().Get("Location"), stub.probeCalls)
	}
}

func TestSTRMStreamHandlerRedirectsGET(t *testing.T) {
	stub := &strmRelayStub{
		streamURL: "https://cdn.115.com/video/original.mp4?token=sig",
	}
	router := NewRouter(Dependencies{
		Access: NewAccessGateService("", ""),
		STRM:   stub,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/strm/play/12345", nil)
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("expected status 302 Found, got %d", rec.Code)
	}
	if location := rec.Header().Get("Location"); location != "https://cdn.115.com/video/original.mp4?token=sig" {
		t.Fatalf("expected Location %s, got %s", stub.streamURL, location)
	}
}

func TestSTRMStreamHandlerForwardsHEAD(t *testing.T) {
	headers := make(http.Header)
	headers.Set("Content-Type", "video/mp4")
	headers.Set("Content-Length", "104857600")
	headers.Set("Accept-Ranges", "bytes")

	stub := &strmRelayStub{
		streamURL:   "https://cdn.115.com/video/original.mp4",
		headHeaders: headers,
		headStatus:  http.StatusOK,
	}
	router := NewRouter(Dependencies{
		Access: NewAccessGateService("", ""),
		STRM:   stub,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodHead, "/api/strm/play/12345", nil)
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200 OK, got %d", rec.Code)
	}
	if rec.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("expected Content-Type video/mp4, got %s", rec.Header().Get("Content-Type"))
	}
	if rec.Header().Get("Content-Length") != "104857600" {
		t.Fatalf("expected Content-Length 104857600, got %s", rec.Header().Get("Content-Length"))
	}
	if rec.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatalf("expected Accept-Ranges bytes, got %s", rec.Header().Get("Accept-Ranges"))
	}
	if stub.probeFileID != "12345" {
		t.Fatalf("probe file ID = %q, want the request file ID", stub.probeFileID)
	}
}

func TestSTRMStreamHandlerTokenAuthentication(t *testing.T) {
	stub := &strmRelayStub{
		streamURL: "https://cdn.115.com/video/original.mp4",
	}
	router := NewRouter(Dependencies{
		Access:    NewAccessGateService("", ""),
		STRM:      stub,
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		STRMToken: "secret123",
	})

	// Missing token
	{
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/strm/play/12345", nil)
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for missing token, got %d", rec.Code)
		}
	}

	// Wrong token
	{
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/strm/play/12345?token=wrong", nil)
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for wrong token, got %d", rec.Code)
		}
	}

	// Correct token
	{
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/strm/play/12345?token=secret123", nil)
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusFound {
			t.Fatalf("expected 302 for valid token, got %d", rec.Code)
		}
		if location := rec.Header().Get("Location"); location != stub.streamURL {
			t.Fatalf("expected Location %s, got %s", stub.streamURL, location)
		}
	}
}

func TestSTRMStreamHandlerAcceptsSignedInSessionsBehindTheAccessGate(t *testing.T) {
	stub := &strmRelayStub{streamURL: "https://cdn.115.com/video/original.mp4"}
	gate := NewAccessGateService("password", "secret")
	router := NewRouter(Dependencies{
		STRM:      stub,
		Access:    gate,
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		STRMToken: "secret123",
	})
	session, _, err := gate.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []struct {
		name, path, cookie string
		status             int
	}{
		{name: "anonymous", path: "/api/strm/play/12345", status: http.StatusUnauthorized},
		{name: "strm token", path: "/api/strm/play/12345?token=secret123", status: http.StatusFound},
		{name: "signed in", path: "/api/strm/play/12345", cookie: session, status: http.StatusFound},
		{name: "forged session", path: "/api/strm/play/12345", cookie: "forged", status: http.StatusUnauthorized},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, scenario.path, nil)
			if scenario.cookie != "" {
				request.AddCookie(&http.Cookie{Name: cookieAuthToken, Value: scenario.cookie})
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != scenario.status {
				t.Fatalf("status = %d, want %d", response.Code, scenario.status)
			}
		})
	}
}

func TestSTRMStreamHandlerLogsHEADProbeFailure(t *testing.T) {
	stub := &strmRelayStub{
		streamURL: "https://cdn.115.com/video.mp4",
		headErr:   errors.New("probe failed"),
	}
	router := NewRouter(Dependencies{
		Access: NewAccessGateService("", ""),
		STRM:   stub,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/api/strm/play/12345", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != stub.streamURL {
		t.Fatalf("status=%d location=%q", rec.Code, rec.Header().Get("Location"))
	}
	if !strings.Contains(logs.String(), "probe upstream stream failed") || !strings.Contains(logs.String(), "probe failed") {
		t.Fatalf("probe failure not logged: %q", logs.String())
	}
}

func TestPlayLocalMissingFileReturnsNotFound(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.mp4")
	router := NewRouter(Dependencies{
		Access: NewAccessGateService("", ""),
		Play:   localFilePlayStub{path: missing},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/play-local/local-abc", nil))
	if response.Code != http.StatusNotFound || !strings.Contains(response.Body.String(), "本地视频文件不存在") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}
