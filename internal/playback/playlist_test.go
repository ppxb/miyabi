package playback

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
)

func TestRewritePlaylistRegistersEveryResource(t *testing.T) {
	base, err := url.Parse("https://cdn.example/path/master.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	var resources []string
	register := func(target *url.URL, playlist bool) (string, error) {
		resources = append(resources, target.String())
		return fmt.Sprintf("/api/play/session/stream/%d", len(resources)-1), nil
	}
	body := []byte(`#EXTM3U
#EXT-X-STREAM-INF:BANDWIDTH=1000
variant.m3u8
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="aud",NAME="zh",URI="audio.m3u8"
#EXTINF:4,
segment-1.ts
`)
	got, err := rewritePlaylist(body, base, register)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"https://cdn.example/path/variant.m3u8",
		"https://cdn.example/path/audio.m3u8",
		"https://cdn.example/path/segment-1.ts",
	}
	if len(resources) != len(want) {
		t.Fatalf("resources = %v, want %v", resources, want)
	}
	for i := range want {
		if resources[i] != want[i] {
			t.Fatalf("resource[%d] = %q, want %q", i, resources[i], want[i])
		}
	}
	for i := range want {
		local := fmt.Sprintf("/api/play/session/stream/%d", i)
		if !strings.Contains(got, local) {
			t.Fatalf("rewritten playlist missing %q:\n%s", local, got)
		}
	}
	if !strings.Contains(got, `URI="/api/play/session/stream/1"`) {
		t.Fatalf("URI attribute not rewritten:\n%s", got)
	}
}

func TestRewritePlaylistPreservesInlineMedia(t *testing.T) {
	base, _ := url.Parse("https://cdn.example/path/media.m3u8")
	body := `#EXTM3U
#EXT-X-MAP:URI="data:video/mp4;base64,AAAAEGZ0eXBpc29tAAAAAA=="
#EXTINF:4,
data:video/mp4;base64,AQID
#EXTINF:4,
next.m4s
`
	const local = "/api/play/session/stream/0"
	register := func(target *url.URL, playlist bool) (string, error) {
		if playlist || target.String() != "https://cdn.example/path/next.m4s" {
			return "", fmt.Errorf("unexpected resource %q (playlist=%t)", target, playlist)
		}
		return local, nil
	}
	got, err := rewritePlaylist([]byte(body), base, register)
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Replace(body, "next.m4s", local, 1); got != want {
		t.Fatalf("rewritten playlist = %q, want %q", got, want)
	}
}

func TestRewritePlaylistValidatesInlineChildPlaylist(t *testing.T) {
	base, _ := url.Parse("https://cdn.example/master.m3u8")
	body := []byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1000\ndata:application/vnd.apple.mpegurl,%23EXTM3U\n")
	rejected := fmt.Errorf("unsupported playlist URI")
	register := func(*url.URL, bool) (string, error) { return "", rejected }
	if _, err := rewritePlaylist(body, base, register); err != rejected {
		t.Fatalf("got %v, want registration error %v", err, rejected)
	}
}

func TestRewritePlaylistRejectsInvalidURI(t *testing.T) {
	base, _ := url.Parse("https://cdn.example/master.m3u8")
	register := func(*url.URL, bool) (string, error) { return "", nil }
	if _, err := rewritePlaylist([]byte("#EXTM3U\nhttp://[::1\n"), base, register); err == nil {
		t.Fatal("expected invalid URI error")
	}
}
