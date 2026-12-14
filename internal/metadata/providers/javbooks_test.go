package providers

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/metadata"
	"github.com/ppxb/miyabi/internal/netx"
	"golang.org/x/net/html"
)

func parseJavBooksHTML(t *testing.T, body string) *html.Node {
	t.Helper()
	root, err := html.Parse(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestJavBooksSeriesLink(t *testing.T) {
	root := parseJavBooksHTML(t, `<div class="infobox"><b>系列：</b><a href="https://javbooks.com/serchinfo_censored/5633/seriesbt_1.htm">〇〇シリーズ</a></div>`)
	name, id := javbooksInfoLink(root, "系列：", "seriesbt")
	if name != "〇〇シリーズ" || id != "5633" {
		t.Fatalf("series link = %q, %q", name, id)
	}
}

// The site appends the full cast after the title, so a title that ends with an
// actor name must keep its own copy.
func TestJavBooksTitleRemovesAppendedCastOnly(t *testing.T) {
	root := parseJavBooksHTML(t, `<div id="title"><b>専属NO.1 STYLE 葵つかさ 葵つかさ</b></div>
<div class="av_performer_cg_box"><div class="av_performer_name_box"><a href="https://javbooks.com/serchinfo_censored/3237/performerbt_1.htm">葵つかさ</a></div></div>`)
	actors := javbooksActors(root)
	if len(actors) != 1 {
		t.Fatalf("actors = %+v", actors)
	}
	if title := javbooksTitle(root, actors); title != "専属NO.1 STYLE 葵つかさ" {
		t.Fatalf("title = %q", title)
	}
}

func javbooksFixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestJavBooksDetailParsesFixture(t *testing.T) {
	result, err := javbooksDetail(javbooksFixture(t, "javbooks_ssis-001.html"), "SSIS-001")
	if err != nil {
		t.Fatal(err)
	}
	movie := result.Detail.Movie
	if movie.Code != "SSIS-001" || movie.ReleaseDate != "2021-02-18" || movie.Duration != 147 {
		t.Fatalf("scalar fields = %+v", movie)
	}
	if movie.Title != "新人 NO.1 STYLE 葵つかさ AVデビュー" {
		t.Fatalf("title = %q", movie.Title)
	}
	if movie.Cover != "https://pics.dmm.co.jp/digital/video/ssis001/ssis001pl.jpg" {
		t.Fatalf("cover = %q", movie.Cover)
	}
	if len(movie.Actors) != 2 || movie.Actors[0].Name != "葵つかさ" || movie.Actors[0].ID != "3237" {
		t.Fatalf("actors = %+v", movie.Actors)
	}
	if movie.Actors[0].Avatar != "https://pics.dmm.co.jp/mono/actjpgs/aoi_tukasa.jpg" {
		t.Fatalf("actor avatar = %q", movie.Actors[0].Avatar)
	}
	if len(movie.Tags) != 3 || movie.Tags[0].Name != "高画質" || movie.Tags[0].ID != "210" {
		t.Fatalf("tags = %+v", movie.Tags)
	}
	if movie.Maker == nil || movie.Maker.Name != "S1 NO.1 STYLE" || movie.Maker.ID != "195" {
		t.Fatalf("maker = %+v", movie.Maker)
	}
	if movie.Director == nil || movie.Director.Name != "苺原" || movie.Director.ID != "8" {
		t.Fatalf("director = %+v", movie.Director)
	}
	if movie.Series != nil {
		t.Fatalf("unexpected series = %+v", movie.Series)
	}
	if len(result.Images) != 3 || result.Images[0].Role != "cover" || result.Images[1].Role != "preview" {
		t.Fatalf("images = %+v", result.Images)
	}
	if result.Images[1].URL != "https://pics.dmm.co.jp/digital/video/ssis001/ssis001jp-1.jpg" ||
		result.Images[1].Thumbnail != "https://pics.dmm.co.jp/digital/video/ssis001/ssis001-1.jpg" {
		t.Fatalf("preview image = %+v", result.Images[1])
	}
}

func TestJavBooksDetailAcceptsEquivalentCode(t *testing.T) {
	result, err := javbooksDetail(javbooksFixture(t, "javbooks_ssis-001.html"), "SSIS-1")
	if err != nil || result.Detail.Code != "SSIS-1" {
		t.Fatalf("equivalent code: %q %v", result.Detail.Code, err)
	}
}

func TestJavBooksDetailRejectsMismatchedCode(t *testing.T) {
	if _, err := javbooksDetail(javbooksFixture(t, "javbooks_ssis-001.html"), "SSIS-002"); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("err = %v, want not found", err)
	}
}

func TestJavBooksResultIDs(t *testing.T) {
	ids := javbooksResultIDs(javbooksFixture(t, "javbooks_search_ssis-001.html"))
	if len(ids) != 1 || ids[0] != "261483" {
		t.Fatalf("ids = %v", ids)
	}
}

func TestJavBooksLive(t *testing.T) {
	codes := os.Getenv("MIYABI_TEST_JAVBOOKS_CODES")
	if codes == "" {
		t.Skip("set MIYABI_TEST_JAVBOOKS_CODES for live verification")
	}
	proxy, err := netx.NewProxyManager(netx.ProxyConfig{Enabled: os.Getenv("MIYABI_TEST_PROXY") != "", URL: os.Getenv("MIYABI_TEST_PROXY")})
	if err != nil {
		t.Fatal(err)
	}
	s := NewJavBooks(proxy)
	for _, code := range strings.Split(codes, ",") {
		t.Run(code, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
			defer cancel()
			m, err := s.Fetch(ctx, domain.MovieRef{Code: code})
			if err != nil {
				t.Fatal(err)
			}
			if m.Detail.Code == "" || m.Detail.Title == "" || m.Detail.Cover == "" || len(m.Images) == 0 {
				t.Fatalf("missing core metadata: %+v", m.Detail)
			}
			t.Logf("%s: title %q, release %q, dur %d, actors %d, images %d", code, m.Detail.Title, m.Detail.ReleaseDate, m.Detail.Duration, len(m.Detail.Actors), len(m.Images))
		})
	}
}

func TestJavBooksSupports(t *testing.T) {
	provider := NewJavBooks(nil)
	for code, want := range map[string]bool{
		"SSIS-001":  true,
		"ssis001":   true,
		"FC2-PPV-1": false,
		"HEYZO-1":   false,
		"":          false,
	} {
		if got := provider.Supports(code); got != want {
			t.Fatalf("Supports(%q) = %v, want %v", code, got, want)
		}
	}
}
