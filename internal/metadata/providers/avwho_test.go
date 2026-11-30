package providers

import (
	"errors"
	"slices"
	"testing"

	"github.com/ppxb/miyabi/internal/metadata"
)

const avwhoProductFixture = `<!doctype html>
<html><head><title>テスト作品 | avwho</title></head><body>
<script type="application/ld+json">
{"@context":"https://schema.org","@graph":[{"@type":"Movie","name":"テスト作品","identifier":"RCTD-00772","datePublished":"2026-11-05","image":"https://pics.dmm.co.jp/digital/video/1rctd00772/1rctd00772pl.jpg","actor":[{"@type":"Person","name":"紗々原ゆり","url":"https://avwho.com/actress/x"},{"@type":"Person","name":"蒼いおり","url":"https://avwho.com/actress/y"}],"productionCompany":{"@type":"Organization","name":"ROCKET"}},{"@type":"BreadcrumbList"}]}
</script>
<a class="genre-tag" href="/genre/4K">4K</a>
<a class="genre-tag" href="/genre/%E5%B7%A8%E5%B0%BB">巨尻</a>
<a class="genre-tag" href="/genre/4K">4K</a>
<img src="https://pics.dmm.co.jp/digital/video/1rctd00772/1rctd00772jp-1.jpg" alt="テスト作品 サンプル 1"/>
<img src="https://pics.dmm.co.jp/digital/video/1rctd00772/1rctd00772jp-1.jpg" alt="テスト作品 サンプル 1"/>
<img src="https://pics.dmm.co.jp/digital/video/1rctd00772/1rctd00772jp-2.jpg" alt="テスト作品 サンプル 2"/>
</body></html>`

func TestParseAvwhoProduct(t *testing.T) {
	result, err := parseAvwhoProduct([]byte(avwhoProductFixture), "RCTD-772", avwhoBaseURL)
	if err != nil {
		t.Fatal(err)
	}
	detail := result.Detail
	if detail.Code != "RCTD-772" || detail.Title != "テスト作品" || detail.OriginTitle != "テスト作品" {
		t.Fatalf("detail = %+v", detail.Movie)
	}
	if detail.ReleaseDate != "2026-11-05" {
		t.Fatalf("release date = %q", detail.ReleaseDate)
	}
	if detail.Cover != "https://pics.dmm.co.jp/digital/video/1rctd00772/1rctd00772pl.jpg" || detail.Thumbnail != detail.Cover {
		t.Fatalf("cover = %q, thumbnail = %q", detail.Cover, detail.Thumbnail)
	}
	if detail.Maker == nil || detail.Maker.Name != "ROCKET" {
		t.Fatalf("maker = %+v", detail.Maker)
	}
	if len(detail.Sources) != 1 || detail.Sources[0].Provider != "avwho" || detail.Sources[0].ID != "RCTD-00772" {
		t.Fatalf("sources = %+v", detail.Sources)
	}
	if len(detail.Actors) != 2 {
		t.Fatalf("actors = %+v", detail.Actors)
	}
	for i, person := range []struct{ name, id string }{
		{"紗々原ゆり", "https://avwho.com/actress/x"},
		{"蒼いおり", "https://avwho.com/actress/y"},
	} {
		actor := detail.Actors[i]
		if actor.Provider != "avwho" || actor.ID != person.id || actor.Name != person.name || actor.Gender != "female" {
			t.Fatalf("actor[%d] = %+v", i, actor)
		}
	}
	if !slices.Equal(result.FemaleCast, []string{"紗々原ゆり", "蒼いおり"}) {
		t.Fatalf("female cast = %v", result.FemaleCast)
	}
	if len(detail.Tags) != 2 || detail.Tags[0].Name != "4K" || detail.Tags[1].Name != "巨尻" {
		t.Fatalf("tags = %+v", detail.Tags)
	}
	if len(result.Images) != 3 {
		t.Fatalf("images = %+v", result.Images)
	}
	if result.Images[0].Role != "cover" || result.Images[1].Role != "preview" || result.Images[2].Role != "preview" {
		t.Fatalf("image roles = %+v", result.Images)
	}
}

func TestParseAvwhoProductNotFoundPage(t *testing.T) {
	_, err := parseAvwhoProduct([]byte(`<html><head><title>ページが見つかりません | avwho</title></head></html>`), "RCTD-772", avwhoBaseURL)
	if !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestParseAvwhoProductRejectsOtherCode(t *testing.T) {
	_, err := parseAvwhoProduct([]byte(avwhoProductFixture), "SSIS-123", avwhoBaseURL)
	if !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestParseAvwhoProductWithoutMovieDataIsAnError(t *testing.T) {
	_, err := parseAvwhoProduct([]byte(`<html><body>challenge</body></html>`), "RCTD-772", avwhoBaseURL)
	if err == nil || errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("err = %v, want a retryable parse error", err)
	}
}

func TestParseAvwhoProductSkipsMalformedJSONLD(t *testing.T) {
	body := `<html><head><title>テスト</title></head><body>
<script type="application/ld+json">{not json}</script>
<script type="application/ld+json">{"@graph":[{"@type":"Movie","name":"テスト","identifier":"RCTD-00772","actor":[]}]}</script>
</body></html>`
	result, err := parseAvwhoProduct([]byte(body), "RCTD-772", avwhoBaseURL)
	if err != nil || result.Detail.Title != "テスト" {
		t.Fatalf("result=%+v err=%v; a malformed block hid the movie data", result, err)
	}
}
