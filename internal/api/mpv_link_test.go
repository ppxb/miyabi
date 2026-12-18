package api

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/subtitle"
)

type subtitleFileStub struct {
	SubtitleManager
	text subtitle.SubtitleText
}

func (stub *subtitleFileStub) Text(context.Context, int) (subtitle.SubtitleText, error) {
	return stub.text, nil
}

func TestMPVTargetsKeepURLShapesInTheAPI(t *testing.T) {
	stub := &strmRelayStub{streamURL: "https://cdn.example/direct.mp4"}
	ctx := context.Background()
	const base = "https://miyabi.example"
	const token = "a b&c"

	video, relay := mpvTargets(ctx, stub, "file-1", drive.ProviderGuangya, false, base, token, "UA")
	if video != "https://cdn.example/direct.mp4" || relay != base+"/api/strm/play/file-1?token=a+b%26c" {
		t.Fatalf("direct targets = %q, %q", video, relay)
	}
	if stub.resolveCalls != 1 {
		t.Fatalf("resolve calls = %d, want 1", stub.resolveCalls)
	}

	stub.streamURL = ""
	video, relay = mpvTargets(ctx, stub, "file-2", drive.ProviderGuangya, false, base, "tok", "UA")
	wantRelay := base + "/api/strm/play/file-2?token=tok"
	if video != wantRelay || relay != wantRelay {
		t.Fatalf("empty direct URL fallback = %q, %q", video, relay)
	}

	stub.streamErr = errors.New("no stream")
	video, relay = mpvTargets(ctx, stub, "file-3", drive.ProviderPikPak, false, base, "", "UA")
	if video != base+"/api/strm/play/file-3" || relay != video {
		t.Fatalf("relay targets = %q, %q", video, relay)
	}

	stub.streamErr = nil
	video, relay = mpvTargets(ctx, stub, "file-4", drive.Provider115, false, base, "", "UA")
	if video != base+"/api/strm/play/file-4" || relay != video {
		t.Fatalf("115 targets = %q, %q", video, relay)
	}
	if stub.resolveCalls != 3 {
		t.Fatalf("115 provider should not resolve eagerly, calls = %d", stub.resolveCalls)
	}

	video, relay = mpvTargets(ctx, stub, "local-1", "", true, base, token, "UA")
	if video != base+"/api/play-local/local-1?token=a+b%26c" || relay != "" {
		t.Fatalf("local targets = %q, %q", video, relay)
	}
}

func TestMPVTargetsLogsDirectResolutionFailure(t *testing.T) {
	stub := &strmRelayStub{streamErr: errors.New("missing")}
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	const base = "https://miyabi.example"
	video, relayURL := mpvTargets(context.Background(), stub, "missing", drive.ProviderGuangya, false, base, "tok", "UA")
	want := base + "/api/strm/play/missing?token=tok"
	if video != want || relayURL != want {
		t.Fatalf("guangya fallback = %q, %q", video, relayURL)
	}
	if !strings.Contains(logs.String(), "resolve direct playback url failed") || !strings.Contains(logs.String(), "missing") {
		t.Fatalf("direct resolution failure not logged: %q", logs.String())
	}
}

func TestSubtitleFileEncodesContentDispositionFilename(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, name := range []string{`中文 "字幕".srt`, `my "best" sub.srt`} {
		router := gin.New()
		router.GET("/subtitle-file/:trackID",
			subtitleFileHandler(&subtitleFileStub{text: subtitle.SubtitleText{Name: name, Text: "body"}}))

		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/subtitle-file/9", nil))

		if response.Code != http.StatusOK {
			t.Fatalf("%q: status = %d", name, response.Code)
		}
		disposition := response.Header().Get("Content-Disposition")
		mediaType, params, err := mime.ParseMediaType(disposition)
		if err != nil {
			t.Fatalf("%q: parse Content-Disposition %q: %v", name, disposition, err)
		}
		if mediaType != "inline" || params["filename"] != name {
			t.Fatalf("%q: parsed media type %q filename %q", name, mediaType, params["filename"])
		}
	}
}
