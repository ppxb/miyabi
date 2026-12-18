package strm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/pan"
)

func streamURL(relay *Relay, ctx context.Context, fileID, userAgent string) (string, error) {
	stream, err := relay.Resolve(ctx, fileID, userAgent)
	if err != nil {
		return "", err
	}
	return stream.URL(), nil
}

func TestStreamURLScopesDuplicateFileIDsAndUsesRawProviderID(t *testing.T) {
	relay, client := relayFixture(t, "")
	ctx := t.Context()
	relay.database.File.Create().SetAccountID("other").SetRootID("10").SetFileID("101").
		SetName("other.mp4").SetSize(1024).ExecX(ctx)
	if _, err := streamURL(relay, ctx, "101", ""); domain.KindOf(err) != domain.KindConflict {
		t.Fatalf("ambiguous legacy link: %v", err)
	}
	client.info = func(_ context.Context, _, id string) (pan.FileInfo, error) {
		if id != "101" {
			t.Errorf("provider received a qualified reference instead of its file ID")
		}
		return pan.FileInfo{
			File: pan.File{ID: id, Name: "ABC-001.mp4", PickCode: "first"},
			Path: []pan.Directory{{ID: "10"}},
		}, nil
	}
	client.playURL = func(_ context.Context, _, pickCode, _ string) ([]pan.PlaySource, error) {
		if pickCode != "first" {
			t.Error("unexpected source")
		}
		return []pan.PlaySource{{URL: "https://cdn.example/a.mp4"}}, nil
	}
	if got, err := streamURL(relay, ctx, domain.FileReference("100", "101"), ""); err != nil || got != "https://cdn.example/a.mp4" {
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
	got, err := streamURL(relay, t.Context(), "101", "")
	if err != nil || got != "https://cdn.example/original.mp4" {
		t.Fatalf("StreamURL = %q, %v; want the original stream", got, err)
	}
}

func TestStreamURLAsks115WhenThePickCodeWasNotIndexed(t *testing.T) {
	relay, client := relayFixture(t, "")
	client.info = func(_ context.Context, _, id string) (pan.FileInfo, error) {
		return pan.FileInfo{
			File: pan.File{ID: id, Name: "ABP-001.mp4", PickCode: "info-pick"},
			Path: []pan.Directory{{ID: "10"}},
		}, nil
	}
	client.playURL = func(_ context.Context, _, pickCode, userAgent string) ([]pan.PlaySource, error) {
		if pickCode != "info-pick" {
			t.Fatalf("unexpected pick code: %s", pickCode)
		}
		return []pan.PlaySource{{URL: "https://cdn.example/video.m3u8", Height: 1080, Definition: 3}}, nil
	}
	got, err := streamURL(relay, t.Context(), "101", "")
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
	if _, err := streamURL(relay, t.Context(), "101", ""); !errors.Is(err, upstreamErr) {
		t.Fatalf("playback error = %v, want %v", err, upstreamErr)
	}
	client.playURL = func(context.Context, string, string, string) ([]pan.PlaySource, error) {
		return nil, pan.ErrTranscodeUnavailable
	}
	if _, err := streamURL(relay, t.Context(), "101", ""); !errors.Is(err, drive.ErrTranscodeUnavailable) {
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
	got, err := streamURL(relay, t.Context(), "101", "")
	if err != nil || got != "https://cdn.example/1080p.m3u8" {
		t.Fatalf("StreamURL = %q, %v; want the highest resolution", got, err)
	}
}

func TestProbeSendsHEADToTheCDN(t *testing.T) {
	relay, client := relayFixture(t, "pick-101")
	client.downloadURL = func(context.Context, string, string, string) (string, error) {
		return "https://cdn.example/video.mp4", nil
	}
	client.openMedia = func(_ context.Context, method, address string, headers http.Header) (*http.Response, error) {
		if method != http.MethodHead || address != "https://cdn.example/video.mp4" || headers.Get("Range") != "bytes=0-1" {
			t.Fatalf("unexpected probe: %s %s %v", method, address, headers)
		}
		header := http.Header{"Content-Type": {"video/mp4"}}
		return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	stream, err := relay.Resolve(t.Context(), "101", "")
	if err != nil {
		t.Fatal(err)
	}
	// Probing reuses the resolved account and URL without querying the index again.
	relay.database = nil
	response, err := stream.Probe(t.Context(), http.Header{"Range": {"bytes=0-1"}})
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
	_, err := relay.Resolve(t.Context(), "missing", "")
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
	got, err := streamURL(relay, t.Context(), "101", "VidHub/1.0")
	if err != nil || got != "https://cdn.example/raw-download.mp4" {
		t.Fatalf("StreamURL = %q, %v; want raw download URL", got, err)
	}
}

func TestStreamURLAndProbeConsistentUserAgent(t *testing.T) {
	// Case 1: Empty UA in Resolve and Probe both preserve the empty user agent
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

	stream, err := relay.Resolve(t.Context(), "101", "")
	if err != nil || stream.URL() != "https://cdn.example/video.mp4" {
		t.Fatalf("Resolve failed: %v", err)
	}
	if capturedDownloadUA != "" {
		t.Fatalf("Resolve with empty UA must preserve %q, got %q", "", capturedDownloadUA)
	}

	resp, err := stream.Probe(t.Context(), http.Header{})
	if err != nil {
		t.Fatalf("Probe failed: %v", err)
	}
	defer resp.Body.Close()
	if capturedProbeUA != "" {
		t.Fatalf("Probe with empty UA must preserve %q, got %q", "", capturedProbeUA)
	}

	// Case 2: Custom UA when DownloadURL fails is passed to PlayURL
	var capturedPlayUA string
	client.downloadURL = func(_ context.Context, _, _, _ string) (string, error) {
		return "", pan.ErrDownloadUnavailable
	}
	client.playURL = func(_ context.Context, _, _, userAgent string) ([]pan.PlaySource, error) {
		capturedPlayUA = userAgent
		return []pan.PlaySource{{URL: "https://cdn.example/fallback.m3u8", Height: 1080}}, nil
	}
	playURL, err := streamURL(relay, t.Context(), "101", "Infuse/7.5")
	if err != nil || playURL != "https://cdn.example/fallback.m3u8" {
		t.Fatalf("Resolve fallback failed: %v", err)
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

			_, err := streamURL(relay, t.Context(), "101", "")
			if !errors.Is(err, tc.err) {
				t.Fatalf("StreamURL error = %v, want %v", err, tc.err)
			}
		})
	}
}

func TestStreamAddressPrefersDirectURLThenOriginalStream(t *testing.T) {
	address, err := streamAddress(drive.Media{
		DownloadURL: "https://cdn.example/direct.mp4",
		Streams:     []pan.PlaySource{{URL: "https://cdn.example/stream.mp4", Height: 1080}},
	})
	if err != nil || address != "https://cdn.example/direct.mp4" {
		t.Fatalf("direct address = %q, %v", address, err)
	}

	address, err = streamAddress(drive.Media{Streams: []pan.PlaySource{
		{URL: "https://cdn.example/720.mp4", Height: 720},
		{URL: "https://cdn.example/original.mp4", Height: 480, Definition: originalDefinition},
	}})
	if err != nil || address != "https://cdn.example/original.mp4" {
		t.Fatalf("stream address = %q, %v", address, err)
	}

	address, err = streamAddress(drive.Media{Streams: []pan.PlaySource{
		{URL: "", Height: 1080},
		{URL: "https://cdn.example/720.mp4", Height: 720},
	}})
	if err != nil || address != "https://cdn.example/720.mp4" {
		t.Fatalf("stream address skipping empty URL = %q, %v", address, err)
	}
}

func TestResolveExpandsFolderPlaceholder(t *testing.T) {
	relay, client := relayFixture(t, "pick-101")
	ctx := t.Context()
	film := relay.database.Movie.Query().OnlyX(ctx)
	relay.database.File.Create().SetFileID("folder-1").SetName("ABP-002").SetIsFolder(true).
		SetAccountID("100").SetRootID("10").SetPath("/Movies/ABP-002").SetScanID("scan-1").
		SetSize(0).SetMovie(film).ExecX(ctx)
	client.list = func(_ context.Context, _, directoryID string, _, _ int) (pan.FilePage, error) {
		if directoryID != "folder-1" {
			t.Fatalf("unexpected directory %q", directoryID)
		}
		return pan.FilePage{
			Files: []pan.File{{
				ID: "video-1", ParentID: "folder-1", Name: "ABP-002.mp4",
				Size: domain.MinVideoSize, PickCode: "pick-folder",
			}},
			Path:  []pan.Directory{{ID: "0", Name: "Root"}, {ID: "10", Name: "Movies"}},
			Total: 1,
		}, nil
	}
	client.downloadURL = func(_ context.Context, _, pickCode, _ string) (string, error) {
		if pickCode != "pick-folder" {
			t.Fatalf("unexpected pick code: %s", pickCode)
		}
		return "https://cdn.example/folder.mp4", nil
	}
	got, err := streamURL(relay, ctx, "folder-1", "")
	if err != nil || got != "https://cdn.example/folder.mp4" {
		t.Fatalf("folder resolve = %q, %v", got, err)
	}
	if count := relay.database.File.Query().Where(file.FileIDEQ("video-1")).CountX(ctx); count != 1 {
		t.Fatalf("resolved video rows = %d, want 1", count)
	}
}

func TestStreamAddressRejectsEmptyStreams(t *testing.T) {
	for _, media := range []drive.Media{
		{},
		{Streams: []pan.PlaySource{{URL: "", Height: 1080}}},
	} {
		address, err := streamAddress(media)
		if !domain.IsKind(err, domain.KindUpstream) || address != "" {
			t.Fatalf("streamAddress(%+v) = %q, %v; want empty with KindUpstream", media, address, err)
		}
	}
}
