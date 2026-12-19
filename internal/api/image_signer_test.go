package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ppxb/miyabi/internal/actors"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/monitor"
)

func fixedImageSigner() *ImageSigner {
	signer, err := NewImageSigner(bytes.Repeat([]byte{0x2a}, imageSignerKeySize))
	if err != nil {
		panic(err)
	}
	return signer
}

func TestImageSignerRoundTripAndRejectsTampering(t *testing.T) {
	signer := fixedImageSigner()
	source := "https://cdn.example/cover.jpg?sign=1"
	signed := signer.SignedURL(source)
	if !strings.HasPrefix(signed, "/api/image?t=") {
		t.Fatalf("signed URL = %q", signed)
	}
	token := strings.TrimPrefix(signed, "/api/image?t=")
	got, err := signer.Verify(token)
	if err != nil || got != source {
		t.Fatalf("verify = %q, %v; want %q", got, err, source)
	}

	payload, signature, _ := strings.Cut(token, ".")
	for _, bad := range []string{
		"",
		"missing-dot",
		"AAA." + signature,
		payload + ".AAAA",
		token + "x",
		token + ".extra",
		"x" + token,
	} {
		if _, err := signer.Verify(bad); err == nil {
			t.Errorf("tampered token %q accepted", bad)
		}
	}
}

func TestImageSignerLeavesLocalAndNonHTTPSourcesUntouched(t *testing.T) {
	signer := fixedImageSigner()
	for _, source := range []string{
		"",
		"/api/library/artwork/aa.jpg",
		"data:image/png;base64,AAAA",
		"http://cdn.example/cover.jpg",
	} {
		if got := signer.SignedURL(source); got != source {
			t.Errorf("SignedURL(%q) = %q, want unchanged", source, got)
		}
	}
}

func TestLoadImageSignerPersistsKey(t *testing.T) {
	dir := t.TempDir()
	first, err := LoadImageSigner(dir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := LoadImageSigner(dir)
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimPrefix(first.SignedURL("https://cdn.example/cover.jpg"), "/api/image?t=")
	if _, err := second.Verify(token); err != nil {
		t.Fatalf("reloaded signer rejected token: %v", err)
	}
}

func TestDiscoverResponsesExposeVerifiableSignedImageURLs(t *testing.T) {
	router := NewRouter(Dependencies{
		Access:      NewAccessGateService("", ""),
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Catalogue:   goldenDiscover{},
		Library:     goldenLibrary{},
		ImageSigner: fixedImageSigner(),
	})
	request := httptest.NewRequest(http.MethodGet, "/api/discover/movies/movie-exact", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", response.Code, response.Body)
	}
	var detail map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	signed, ok := detail["cover"].(string)
	if !ok || !strings.HasPrefix(signed, "/api/image?t=") {
		t.Fatalf("cover = %#v, want signed proxy URL", detail["cover"])
	}
	source, err := fixedImageSigner().Verify(strings.TrimPrefix(signed, "/api/image?t="))
	if err != nil || source != "https://media.example/cover.jpg" {
		t.Fatalf("cover token = %q, %v", source, err)
	}
	if detail["preview_video"] != "https://media.example/preview.m3u8" {
		t.Fatalf("preview_video = %#v, want unchanged", detail["preview_video"])
	}
}

func TestSignResponseCoversActorMonitorAndHistoryImages(t *testing.T) {
	signer := fixedImageSigner()
	source := "https://media.example/actor.jpg"
	assertSigned := func(name, value string) {
		t.Helper()
		if !strings.HasPrefix(value, "/api/image?t=") {
			t.Fatalf("%s = %q, want signed URL", name, value)
		}
		if got, err := signer.Verify(strings.TrimPrefix(value, "/api/image?t=")); err != nil || got != source {
			t.Fatalf("%s verifies to %q, %v; want %q", name, got, err, source)
		}
	}

	actorPage := actors.Page{Actors: []actors.Summary{{Avatar: source, Sources: []actors.Source{{Avatar: source}}}}}
	signedPage := signer.signResponse(actorPage).(actors.Page)
	assertSigned("actor avatar", signedPage.Actors[0].Avatar)
	assertSigned("actor source avatar", signedPage.Actors[0].Sources[0].Avatar)
	if actorPage.Actors[0].Avatar != source {
		t.Fatal("actor page input was mutated")
	}

	item := signer.signResponse(monitor.Item{Cover: source}).(monitor.Item)
	assertSigned("monitor item cover", item.Cover)
	targets := signer.signResponse([]monitor.TargetItem{{Cover: source}}).([]monitor.TargetItem)
	assertSigned("monitor target cover", targets[0].Cover)
	feed := signer.signResponse(monitor.ItemPage{Items: []monitor.Item{{Cover: source}}}).(monitor.ItemPage)
	assertSigned("monitor feed cover", feed.Items[0].Cover)

	cover, poster := source, source
	history := signer.signResponse(domain.WatchHistoryPage{Items: []domain.WatchHistoryItem{{
		Cover: &cover, Poster: &poster, Actors: []domain.Actor{{Avatar: source}},
	}}}).(domain.WatchHistoryPage)
	assertSigned("history cover", *history.Items[0].Cover)
	assertSigned("history poster", *history.Items[0].Poster)
	assertSigned("history actor avatar", history.Items[0].Actors[0].Avatar)
	if cover != source || poster != source {
		t.Fatal("history input was mutated")
	}

	worksPage := actors.WorksPage{Works: []actors.Work{{Code: "OFJE-688", Cover: source}}}
	signedWorks := signer.signResponse(worksPage).(actors.WorksPage)
	assertSigned("actor work cover", signedWorks.Works[0].Cover)
	if worksPage.Works[0].Cover != source {
		t.Fatal("actor works input was mutated")
	}
}
