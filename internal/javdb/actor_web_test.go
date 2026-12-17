package javdb

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/netx"
)

func TestParseActorWorksPage(t *testing.T) {
	movies, hasMore, err := parseActorWorksPage(webFixture(t, "actor_page.html"), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(movies) != 1 {
		t.Fatalf("movies = %d, want the one item with a catalogue number", len(movies))
	}
	movie := movies[0]
	if movie.ID != "RkZeDD" || movie.Code != "IPOK-046" ||
		movie.Title != "美人のザーメン顔でシコるの気持ちよすぎ！" ||
		movie.Cover != "https://c0.jdbstatic.com/covers/rk/RkZeDD.jpg" ||
		movie.ReleaseDate != "2026-12-29" {
		t.Fatalf("movie = %#v", movie)
	}
	if len(movie.Sources) != 1 || movie.Sources[0].Provider != "javdb" || movie.Sources[0].ID != "RkZeDD" {
		t.Fatalf("movie sources = %#v", movie.Sources)
	}
	if !hasMore {
		t.Fatal("page with pagination-next must report more pages")
	}
}

func TestParseActorWorksPageLastPage(t *testing.T) {
	movies, hasMore, err := parseActorWorksPage(webFixture(t, "actor_page_last.html"), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(movies) != 1 || movies[0].Code != "IDPC-036" {
		t.Fatalf("movies = %#v", movies)
	}
	if hasMore {
		t.Fatal("page without pagination-next must not report more pages")
	}
}

func TestParseActorWorksPageRejectsUnexpectedLayout(t *testing.T) {
	if _, _, err := parseActorWorksPage([]byte("<html><body>changed</body></html>"), 1); err == nil {
		t.Fatal("a page without a movie list must surface a layout error")
	}
}

func TestParseActorWorksPageRejectsCardsWithoutBoxes(t *testing.T) {
	body := []byte(`<html><body><div class="movie-list"><div class="item">
		<span>changed</span>
	</div></div></body></html>`)
	if _, _, err := parseActorWorksPage(body, 1); err == nil {
		t.Fatal("cards without movie boxes must surface a layout error")
	}
}

func TestParseActorWorksPageRejectsCardsWithoutMovieLinks(t *testing.T) {
	body := []byte(`<html><body><div class="movie-list"><div class="item">
		<a class="box" href="/actors/other"><div class="video-title"><strong>ABC-001</strong> Wrong link</div></a>
	</div></div></body></html>`)
	if _, _, err := parseActorWorksPage(body, 1); err == nil {
		t.Fatal("cards without /v/ links must surface a layout error")
	}
}

func TestParseActorWorksPageSkipsCodeLessOnlyPage(t *testing.T) {
	body := []byte(`<html><body><div class="movie-list"><div class="item">
		<a href="/v/noCode" class="box" title="No code"><div class="video-title">No code</div></a>
	</div></div></body></html>`)
	movies, hasMore, err := parseActorWorksPage(body, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(movies) != 0 || hasMore {
		t.Fatalf("movies = %#v hasMore = %v, want an empty page", movies, hasMore)
	}
}

func TestParseActorWorksPageIgnoresDisabledNextLink(t *testing.T) {
	body := []byte(`<html><body><div class="movie-list"><div class="item">
		<a href="/v/RkZeDD" class="box" title="T"><div class="video-title"><strong>IPOK-046</strong> T</div></a>
	</div></div>
	<a class="pagination-next" disabled href="/actors/kzx6?page=2">下一頁</a>
	</body></html>`)
	movies, hasMore, err := parseActorWorksPage(body, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(movies) != 1 || hasMore {
		t.Fatalf("movies = %d hasMore = %v, want a finished last page", len(movies), hasMore)
	}
}

func TestWebMovieIDRequiresMoviePath(t *testing.T) {
	for _, test := range []struct {
		href string
		want string
	}{
		{"/v/RkZeDD", "RkZeDD"},
		{"https://javdb.com/v/RkZeDD?x=1", "RkZeDD"},
		{"/actors/other", ""},
		{"/v/", ""},
		{"/v/RkZeDD/", ""},
	} {
		if got := webMovieID(test.href); got != test.want {
			t.Fatalf("webMovieID(%q) = %q, want %q", test.href, got, test.want)
		}
	}
}

func TestActorWorksPageRejectsInvalidActorID(t *testing.T) {
	if _, _, err := (&Client{}).ActorWorksPage(context.Background(), "../other", 1); err == nil {
		t.Fatal("an invalid actor id must be rejected before fetching")
	}
}

func TestActorWorksPageFetchesWebPage(t *testing.T) {
	page := webFixture(t, "actor_page_last.html")
	var gotPath, gotPage string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotPage = r.URL.Query().Get("page")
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
	client := clientWithTransport(&fixtureTransport{responses: map[string][]byte{}})
	client.fetch = fingerprintFetchClient(fingerprint)

	movies, hasMore, err := client.ActorWorksPage(context.Background(), "kzx6", 2)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/actors/kzx6" || gotPage != "2" {
		t.Fatalf("request = %s?page=%s", gotPath, gotPage)
	}
	if len(movies) != 1 || hasMore {
		t.Fatalf("movies = %d hasMore = %v", len(movies), hasMore)
	}
}
