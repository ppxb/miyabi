package javdb

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/netx"
	"github.com/ppxb/miyabi/internal/ttlcache"
)

var webAuthRequiredEnvelope = []byte(`{"success":0,"action":"JWTVerificationError","message":"請登錄帳號","data":null}`)

func webFixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestParseWebMovieDetail(t *testing.T) {
	detail, err := parseWebMovieDetail(webFixture(t, "web_movie.html"), "QD3n9")
	if err != nil {
		t.Fatal(err)
	}
	if detail.ID != "QD3n9" || detail.Code != "IPX-811" || detail.Title != "嗑藥做愛住同房NTR姦  田中柠檬" {
		t.Fatalf("identity = %#v", detail.Movie)
	}
	if detail.ReleaseDate != "2022-02-08" || detail.Duration != 110 || detail.Rating != 4.71 {
		t.Fatalf("stats = %#v", detail.Movie)
	}
	if detail.Cover != "https://c0.jdbstatic.com/covers/qd/QD3n9.jpg" || detail.Thumbnail != detail.Cover {
		t.Fatalf("cover = %q thumbnail = %q", detail.Cover, detail.Thumbnail)
	}
	if detail.Maker == nil || detail.Maker.ID != "ZXX" || detail.Maker.Name != "IDEA POCKET" {
		t.Fatalf("maker = %#v", detail.Maker)
	}
	if detail.Series == nil || detail.Series.ID != "eAb" || detail.Series.Name != "キメセク" {
		t.Fatalf("series = %#v", detail.Series)
	}
	if detail.Director == nil || detail.Director.ID != "65e0" {
		t.Fatalf("director = %#v", detail.Director)
	}
	if len(detail.Actors) != 2 || detail.Actors[0].ID != "kzx6" || detail.Actors[0].Gender != "female" || detail.Actors[1].Gender != "unknown" {
		t.Fatalf("actors = %#v", detail.Actors)
	}
	if len(detail.Tags) != 3 || detail.Tags[0].Name != "戲劇" ||
		detail.Tags[0].ID != "11" || detail.Tags[0].CategoryID != "7" {
		t.Fatalf("tags = %#v", detail.Tags)
	}
	if len(detail.PreviewImages) != 2 || detail.PreviewImages[0].Original != "https://c0.jdbstatic.com/samples/qd/QD3n9_l_0.jpg" ||
		detail.PreviewImages[0].Thumbnail != "https://c0.jdbstatic.com/samples/qd/QD3n9_s_0.jpg" || !detail.HasPreview {
		t.Fatalf("previews = %#v", detail.PreviewImages)
	}
	if len(detail.ActorMovies) != 2 || detail.ActorMovies[0].ID != "O7MZO" || detail.ActorMovies[0].Code != "IPX-484" {
		t.Fatalf("actor movies = %#v", detail.ActorMovies)
	}
	if len(detail.RelatedMovies) != 1 || detail.RelatedMovies[0].Code != "IPX-018" {
		t.Fatalf("related movies = %#v", detail.RelatedMovies)
	}
}

func TestRequiresWebFallback(t *testing.T) {
	if !requiresWebFallback(&APIError{Action: "JWTVerificationError", Message: "請登錄帳號"}) {
		t.Fatal("JWT verification error must fall back")
	}
	if !requiresWebFallback(&HTTPError{StatusCode: http.StatusForbidden}) {
		t.Fatal("HTTP 403 must fall back")
	}
	if requiresWebFallback(&APIError{Action: "NotFound", Message: "missing"}) {
		t.Fatal("ordinary API error must not fall back")
	}
	if requiresWebFallback(nil) {
		t.Fatal("nil error must not fall back")
	}
}

func TestMagnetsReadFromWebDetail(t *testing.T) {
	page := []byte(`<html><body>
<h2 class="title"><strong class="current-title">IPX-811</strong></h2>
<div class="panel-block"><strong>番號:</strong><span class="value">IPX-811</span></div>
<div class="magnet-links">
  <div class="item" data-size="1024" data-files="1" data-date="20261204">
    <div class="magnet-name">
      <a href="magnet:?xt=urn:btih:5E88C346525CDB57DD5DA8D58D9B725FF09C27AE"><span class="name">IPX-811-C</span>
        <div class="tags"><span class="tag">字幕</span></div>
      </a>
    </div>
  </div>
</div>
</body></html>`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v/QD3n9" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(page)
	}))
	defer server.Close()

	previousBase := webBaseURL
	webBaseURL = server.URL
	defer func() { webBaseURL = previousBase }()

	fingerprint, err := netx.NewProxiedFingerprintClient(nil, netx.FingerprintOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer fingerprint.Close()

	transport := &fixtureTransport{responses: map[string][]byte{}}
	client := clientWithTransport(transport)
	client.fingerprint = fingerprint

	magnets, err := client.Magnets(context.Background(), "QD3n9")
	if err != nil {
		t.Fatal(err)
	}
	if len(magnets) != 1 || magnets[0].Hash != "5e88c346525cdb57dd5da8d58d9b725ff09c27ae" ||
		magnets[0].Name != "IPX-811-C" || !magnets[0].HasSubtitle {
		t.Fatalf("magnets = %+v", magnets)
	}
	if len(transport.calls) != 0 {
		t.Fatalf("magnets used the retired API: %+v", transport.calls)
	}
}

func TestDetailFallsBackToWeb(t *testing.T) {
	movieHTML := webFixture(t, "web_movie.html")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v/QD3n9" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(movieHTML)
	}))
	defer server.Close()

	previousBase := webBaseURL
	webBaseURL = server.URL
	defer func() { webBaseURL = previousBase }()

	fingerprint, err := netx.NewProxiedFingerprintClient(nil, netx.FingerprintOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer fingerprint.Close()

	transport := &fixtureTransport{responses: map[string][]byte{
		"/api/v4/movies/QD3n9": webAuthRequiredEnvelope,
	}}
	client := clientWithTransport(transport)
	client.fingerprint = fingerprint
	client.webDetails = ttlcache.New[string, domain.MovieDetail](time.Minute, 1)
	client.webDetails.Set("QD3n9", domain.MovieDetail{Movie: domain.Movie{Code: "STALE", Title: "Stale"}})

	// Detail keeps working anonymously through the public page and must not
	// serve a stale page from the magnet-sharing cache.
	detail, err := client.MovieDetail(context.Background(), "QD3n9")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Code != "IPX-811" || len(detail.ActorMovies) != 2 {
		t.Fatalf("web detail = %#v", detail)
	}
	if len(transport.calls) != 1 {
		t.Fatalf("detail API calls = %d, want 1", len(transport.calls))
	}
}
