package strm

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/pan"
)

func TestStreamURLScopesDuplicateFileIDsAndUsesRawProviderID(t *testing.T) {
	relay, client := relayFixture(t, "")
	ctx := t.Context()
	relay.database.File.Create().SetAccountID("other").SetRootID("10").SetFileID("101").
		SetName("other.mp4").SetSize(1024).ExecX(ctx)
	if _, err := relay.StreamURL(ctx, "101", ""); domain.KindOf(err) != domain.KindConflict {
		t.Fatalf("ambiguous legacy link: %v", err)
	}
	client.info = func(_ context.Context, _, id string) (pan.FileInfo, error) {
		if id != "101" {
			t.Errorf("provider received a qualified reference instead of its file ID")
		}
		return pan.FileInfo{File: pan.File{ID: id, Name: "ABC-001.mp4", PickCode: "first"}}, nil
	}
	client.playURL = func(_ context.Context, _, pickCode, _ string) ([]pan.PlaySource, error) {
		if pickCode != "first" {
			t.Error("unexpected source")
		}
		return []pan.PlaySource{{URL: "https://cdn.example/a.mp4"}}, nil
	}
	if got, err := relay.StreamURL(ctx, domain.FileReference("100", "101"), ""); err != nil || got != "https://cdn.example/a.mp4" {
		t.Fatalf("scoped relay: %v", err)
	}
}

func TestStreamURLPrefersOriginalQuality(t *testing.T) {
	relay, client := relayFixture(t, "pick-101")
	client.playURL = func(_ context.Context, _, pickCode, userAgent string) ([]pan.PlaySource, error) {
		if pickCode != "pick-101" {
			t.Fatalf("unexpected pick code: %s", pickCode)
		}
		if userAgent != "" {
			t.Fatalf("expected empty user agent, got %q", userAgent)
		}
		return []pan.PlaySource{
			{URL: "https://cdn.example/1080p.m3u8", Height: 1080, Definition: 3},
			{URL: "https://cdn.example/original.mp4", Height: 720, Definition: 100},
			{URL: "https://cdn.example/480p.m3u8", Height: 480, Definition: 2},
		}, nil
	}
	got, err := relay.StreamURL(t.Context(), "101", "")
	if err != nil || got != "https://cdn.example/original.mp4" {
		t.Fatalf("StreamURL = %q, %v; want the original stream", got, err)
	}
}

func TestStreamURLAsks115WhenThePickCodeWasNotIndexed(t *testing.T) {
	relay, client := relayFixture(t, "")
	client.info = func(_ context.Context, _, id string) (pan.FileInfo, error) {
		return pan.FileInfo{File: pan.File{ID: id, Name: "ABP-001.mp4", PickCode: "info-pick"}}, nil
	}
	client.playURL = func(_ context.Context, _, pickCode, userAgent string) ([]pan.PlaySource, error) {
		if pickCode != "info-pick" {
			t.Fatalf("unexpected pick code: %s", pickCode)
		}
		return []pan.PlaySource{{URL: "https://cdn.example/video.m3u8", Height: 1080, Definition: 3}}, nil
	}
	got, err := relay.StreamURL(t.Context(), "101", "")
	if err != nil || got != "https://cdn.example/video.m3u8" {
		t.Fatalf("StreamURL = %q, %v", got, err)
	}
}

func TestStreamURLReportsPlaybackErrors(t *testing.T) {
	relay, client := relayFixture(t, "pick-101")
	upstreamErr := errors.New("115 returned incomplete playback source")
	client.playURL = func(context.Context, string, string, string) ([]pan.PlaySource, error) {
		return nil, upstreamErr
	}
	if _, err := relay.StreamURL(t.Context(), "101", ""); !errors.Is(err, upstreamErr) {
		t.Fatalf("playback error = %v, want %v", err, upstreamErr)
	}
	client.playURL = func(context.Context, string, string, string) ([]pan.PlaySource, error) {
		return nil, pan.ErrTranscodeUnavailable
	}
	if _, err := relay.StreamURL(t.Context(), "101", ""); !errors.Is(err, drive.ErrTranscodeUnavailable) {
		t.Fatalf("missing transcodes = %v, want drive.ErrTranscodeUnavailable", err)
	}
}

func TestStreamURLPrefersHighestResolutionWithoutOriginal(t *testing.T) {
	relay, client := relayFixture(t, "pick-101")
	client.playURL = func(context.Context, string, string, string) ([]pan.PlaySource, error) {
		return []pan.PlaySource{
			{URL: "https://cdn.example/480p.m3u8", Height: 480, Definition: 2},
			{URL: "https://cdn.example/1080p.m3u8", Height: 1080, Definition: 4},
			{URL: "https://cdn.example/720p.m3u8", Height: 720, Definition: 3},
		}, nil
	}
	got, err := relay.StreamURL(t.Context(), "101", "")
	if err != nil || got != "https://cdn.example/1080p.m3u8" {
		t.Fatalf("StreamURL = %q, %v; want the highest resolution", got, err)
	}
}

func TestMPVTargets(t *testing.T) {
	ctx := t.Context()
	const base = "https://miyabi.example"
	if video, relayURL := (&Relay{}).MPVTargets(ctx, "local-1", "", true, base, "a b&c", "UA"); video != base+"/api/play-local/local-1?token=a+b%26c" || relayURL != "" {
		t.Fatalf("local targets = %q, %q", video, relayURL)
	}

	relay, client := relayFixture(t, "pick-101")
	wantRelay := base + "/api/strm/play/101?token=tok"
	video, relayURL := relay.MPVTargets(ctx, "101", "115", false, base, "tok", "UA")
	if video != wantRelay || relayURL != wantRelay {
		t.Fatalf("115 targets = %q, %q", video, relayURL)
	}
	if video, _ := relay.MPVTargets(ctx, "101", "115", false, base, "", ""); video != base+"/api/strm/play/101" {
		t.Fatalf("untokened relay URL = %q", video)
	}

	client.downloadURL = func(context.Context, string, string, string) (string, error) {
		return "https://cdn.example/direct.mp4", nil
	}
	video, relayURL = relay.MPVTargets(ctx, "101", "guangya", false, base, "tok", "UA")
	if video != "https://cdn.example/direct.mp4" || relayURL != wantRelay {
		t.Fatalf("guangya targets = %q, %q", video, relayURL)
	}

	client.downloadURL = func(context.Context, string, string, string) (string, error) {
		return "", nil
	}
	client.playURL = func(context.Context, string, string, string) ([]pan.PlaySource, error) {
		return nil, nil
	}
	video, relayURL = relay.MPVTargets(ctx, "101", "guangya", false, base, "tok", "empty-UA")
	if video != wantRelay || relayURL != wantRelay {
		t.Fatalf("empty direct URL fallback = %q, %q", video, relayURL)
	}

	wantMissing := base + "/api/strm/play/missing?token=tok"
	video, relayURL = relay.MPVTargets(ctx, "missing", "guangya", false, base, "tok", "UA")
	if video != wantMissing || relayURL != wantMissing {
		t.Fatalf("guangya fallback = %q, %q", video, relayURL)
	}
}

func TestProbeSendsHEADToTheCDN(t *testing.T) {
	relay, client := relayFixture(t, "pick-101")
	client.openMedia = func(_ context.Context, method, address string, headers http.Header) (*http.Response, error) {
		if method != http.MethodHead || address != "https://cdn.example/video.mp4" || headers.Get("Range") != "bytes=0-1" {
			t.Fatalf("unexpected probe: %s %s %v", method, address, headers)
		}
		header := http.Header{"Content-Type": {"video/mp4"}}
		return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	response, err := relay.Probe(t.Context(), "101", "https://cdn.example/video.mp4", http.Header{"Range": {"bytes=0-1"}})
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != "video/mp4" {
		t.Fatalf("unexpected probe response: %+v", response)
	}
}

func TestProbeRequiresIndexedFile(t *testing.T) {
	relay, client := relayFixture(t, "pick-101")
	client.openMedia = func(context.Context, string, string, http.Header) (*http.Response, error) {
		t.Fatal("probed without an indexed file")
		return nil, nil
	}
	_, err := relay.Probe(t.Context(), "missing", "https://cdn.example/video.mp4", http.Header{})
	if !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("probe missing file = %v, want NotFound", err)
	}
}

func TestStreamURLPrefersDownloadURL(t *testing.T) {
	relay, client := relayFixture(t, "pick-101")
	client.downloadURL = func(_ context.Context, _, pickCode, userAgent string) (string, error) {
		if pickCode != "pick-101" {
			t.Fatalf("unexpected pick code: %s", pickCode)
		}
		if userAgent != "VidHub/1.0" {
			t.Fatalf("unexpected userAgent: %s", userAgent)
		}
		return "https://cdn.example/raw-download.mp4", nil
	}
	client.playURL = func(context.Context, string, string, string) ([]pan.PlaySource, error) {
		t.Fatal("PlayURL should not be called when DownloadURL succeeds")
		return nil, nil
	}
	got, err := relay.StreamURL(t.Context(), "101", "VidHub/1.0")
	if err != nil || got != "https://cdn.example/raw-download.mp4" {
		t.Fatalf("StreamURL = %q, %v; want raw download URL", got, err)
	}
}

func TestStreamURLAndProbeConsistentUserAgent(t *testing.T) {
	// Case 1: Empty UA in StreamURL and Probe both preserve the empty user agent
	relay, client := relayFixture(t, "pick-101")
	var capturedDownloadUA string
	client.downloadURL = func(_ context.Context, _, _, userAgent string) (string, error) {
		capturedDownloadUA = userAgent
		return "https://cdn.example/video.mp4", nil
	}
	var capturedProbeUA string
	client.openMedia = func(_ context.Context, _, _ string, headers http.Header) (*http.Response, error) {
		capturedProbeUA = headers.Get("User-Agent")
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
	}

	url, err := relay.StreamURL(t.Context(), "101", "")
	if err != nil || url != "https://cdn.example/video.mp4" {
		t.Fatalf("StreamURL failed: %v", err)
	}
	if capturedDownloadUA != "" {
		t.Fatalf("StreamURL with empty UA must preserve %q, got %q", "", capturedDownloadUA)
	}

	resp, err := relay.Probe(t.Context(), "101", url, http.Header{})
	if err != nil {
		t.Fatalf("Probe failed: %v", err)
	}
	defer resp.Body.Close()
	if capturedProbeUA != "" {
		t.Fatalf("Probe with empty UA must preserve %q, got %q", "", capturedProbeUA)
	}

	// Case 2: Custom UA in StreamURL when DownloadURL fails is passed to PlayURL
	var capturedPlayUA string
	client.downloadURL = func(_ context.Context, _, _, _ string) (string, error) {
		return "", pan.ErrDownloadUnavailable
	}
	client.playURL = func(_ context.Context, _, _, userAgent string) ([]pan.PlaySource, error) {
		capturedPlayUA = userAgent
		return []pan.PlaySource{{URL: "https://cdn.example/fallback.m3u8", Height: 1080}}, nil
	}
	playURL, err := relay.StreamURL(t.Context(), "101", "Infuse/7.5")
	if err != nil || playURL != "https://cdn.example/fallback.m3u8" {
		t.Fatalf("StreamURL fallback failed: %v", err)
	}
	if capturedPlayUA != "Infuse/7.5" {
		t.Fatalf("PlayURL must receive custom UA %q, got %q", "Infuse/7.5", capturedPlayUA)
	}
}

func TestStreamURLDoesNotFallbackOnFatalErrors(t *testing.T) {
	fatalErrors := []struct {
		name string
		err  error
	}{
		{name: "unauthorized", err: pan.ErrUnauthorized},
		{name: "source changed", err: drive.ErrSourceChanged},
		{name: "context canceled", err: context.Canceled},
		{name: "unexpected error", err: errors.New("unexpected upstream error")},
	}

	for _, tc := range fatalErrors {
		t.Run(tc.name, func(t *testing.T) {
			relay, client := relayFixture(t, "pick-101")
			client.downloadURL = func(context.Context, string, string, string) (string, error) {
				return "", tc.err
			}
			client.playURL = func(context.Context, string, string, string) ([]pan.PlaySource, error) {
				t.Fatal("PlayURL must not be called when DownloadURL returns a fatal error")
				return nil, nil
			}

			_, err := relay.StreamURL(t.Context(), "101", "")
			if !errors.Is(err, tc.err) {
				t.Fatalf("StreamURL error = %v, want %v", err, tc.err)
			}
		})
	}
}

func TestMPVTargetsLogsDirectResolutionFailure(t *testing.T) {
	relay, _ := relayFixture(t, "pick-101")
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	const base = "https://miyabi.example"
	video, relayURL := relay.MPVTargets(t.Context(), "missing", "guangya", false, base, "tok", "UA")
	want := base + "/api/strm/play/missing?token=tok"
	if video != want || relayURL != want {
		t.Fatalf("guangya fallback = %q, %q", video, relayURL)
	}
	if !strings.Contains(logs.String(), "resolve direct playback url failed") || !strings.Contains(logs.String(), "missing") {
		t.Fatalf("direct resolution failure not logged: %q", logs.String())
	}
}
