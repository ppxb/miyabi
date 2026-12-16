package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/metadata"
	"github.com/ppxb/miyabi/internal/netx"
	"golang.org/x/time/rate"
)

const heyzoPage = `<!DOCTYPE html><html><head>
<link rel="canonical" href="https://www.heyzo.com/movie/1234"/>
<meta property="og:image" content="https://www.heyzo.com/contents/3000/1234/images/player_thumbnail.jpg"/>
</head><body><div class="Movie_movieInfo__P1QoM"><h1>Official &amp; title</h1>
<div class="Movie_item__5i6St"><span>出演</span><span><a href="/listpages/actor_580_1?sort=pop">Actor</a><a href="/listpages/actor_580_1">Actor</a></span></div>
<div class="Movie_item__5i6St"><span>配信日</span>2026年3月15日</div>
<div class="Movie_item__5i6St"><span>シリーズ</span><a href="/listpages/series_12_1">Series</a></div>
<div class="Movie_item__5i6St"><span>タグ</span><div class="Movie_tags__5D_UT"><a href="/listpages/category_22_1?sort=pop">Category</a><a href="/listpages/category_22_1">Category</a><a href="/search/Keyword/1.html">Keyword</a><a href="https://foreign.example/listpages/category_23_1">Foreign</a></div></div>
<div class="Movie_item__5i6St Movie_ratingItem__vqKoT"><span>評価</span><span role="img" aria-label="4.5 Stars" class="MuiRating-root Movie_rating__9ozY4"></span></div>
</div><p class="Movie_memo__Oq_R5">Synopsis</p>
<section><div class="Movie_galleryContainer__LIKsj grid-auto w100">
<div><button><img alt="1" src="/_next/image?url=https%3A%2F%2Fwww.heyzo.com%2Fcontents%2F3000%2F1234%2Fgallery%2Fthumbnail_001.jpg&amp;w=256&amp;q=75"/></button></div>
<div><button><img alt="2" src="/_next/image?url=https%3A%2F%2Fwww.heyzo.com%2Fcontents%2F3000%2F1234%2Fgallery%2Fthumbnail_002.jpg&amp;w=256&amp;q=75"/></button></div>
<div class="Movie_guestBlurredThumbnail__qQHB4"><button class="Movie_guestLockedThumbnail__9cpd9"><img alt="3" src="/_next/image?url=https%3A%2F%2Fwww.heyzo.com%2Fcontents%2F3000%2F1234%2Fgallery%2Fthumbnail_003.jpg&amp;w=256&amp;q=75"/></button></div>
<div><button><img alt="duplicate" src="/_next/image?url=https%3A%2F%2Fwww.heyzo.com%2Fcontents%2F3000%2F1234%2Fgallery%2Fthumbnail_001.jpg&amp;w=96&amp;q=75"/></button></div>
<div><button><img alt="foreign" src="https://foreign.example/contents/3000/1234/gallery/thumbnail_004.jpg"/></button></div>
<div><button><img alt="other film" src="https://www.heyzo.com/contents/3000/4321/gallery/thumbnail_005.jpg"/></button></div>
<div><button><img alt="6" src="/_next/image?url=https%3A%2F%2Fwww.heyzo.com%2Fcontents%2F3000%2F1234%2Fgallery%2Fthumbnail_006.jpg&amp;w=256&amp;q=75"/></button></div>
</div></section>
<script>self.__next_f.push([1,"{\"movie\":{\"movie_seq\":1246,\"movie_id\":\"1234\",\"monthly_start_date\":\"$D2026-03-14T00:00:00.000Z\",\"download\":{\"whole\":[{\"duration\":\"01:01:31\"}]}}}"])</script>
</body></html>`

func TestHEYZOParsesIdentityMetadataAndPublicOriginals(t *testing.T) {
	m, err := parseHEYZO(heyzoPage, "https://www.heyzo.com/", "1234")
	if err != nil {
		t.Fatal(err)
	}
	d := m.Detail
	if d.ID != "" || d.Code != "HEYZO-1234" || d.Title != "Official & title" || d.OriginTitle != d.Title || d.Zone != domain.ZoneUncensored ||
		!reflect.DeepEqual(d.Sources, []domain.SourceID{{Provider: "heyzo", ID: "1234"}}) {
		t.Fatalf("wrong identity: %+v", d)
	}
	if d.ReleaseDate != "2026-03-15" || d.Duration != 61 || d.Rating != 4.5 || d.RatingMax != 5 || d.RatingSource != "heyzo" {
		t.Fatalf("wrong metadata: %+v", d)
	}
	if len(d.Actors) != 1 || d.Actors[0].Provider != "heyzo" || d.Actors[0].ID != "580" || d.Actors[0].Name != "Actor" ||
		d.Maker == nil || d.Maker.Name != "HEYZO" || d.Series == nil || d.Series.ID != "12" {
		t.Fatalf("wrong entities: %+v", d)
	}
	wantTags := []domain.Tag{{Provider: "heyzo", ID: "category:22", Name: "Category"}, {Provider: "heyzo", ID: "keyword:Keyword", Name: "Keyword"}}
	if !reflect.DeepEqual(d.Tags, wantTags) {
		t.Fatalf("wrong tags: %+v", d.Tags)
	}
	const prefix = "https://www.heyzo.com/contents/3000/1234/"
	wantImages := []domain.ImageCandidate{
		{Provider: "heyzo", Role: "cover", URL: prefix + "images/player_thumbnail.jpg", Layout: domain.CoverSingle},
		{Provider: "heyzo", Role: "preview", URL: prefix + "gallery/001.jpg"},
		{Provider: "heyzo", Role: "preview", URL: prefix + "gallery/002.jpg"},
		{Provider: "heyzo", Role: "preview", URL: prefix + "gallery/006.jpg"},
	}
	if !reflect.DeepEqual(m.Images, wantImages) || d.Cover != wantImages[0].URL || d.Thumbnail != d.Cover {
		t.Fatalf("wrong artwork: %+v", m)
	}
	if d.Plot != "Synopsis" {
		t.Fatalf("plot = %q", d.Plot)
	}
	encoded, err := json.Marshal(m)
	if err != nil || !bytes.Contains(encoded, []byte("Synopsis")) {
		t.Fatal("expected synopsis or serialization error")
	}
}

func TestHEYZORejectsUnconfirmedIdentity(t *testing.T) {
	for _, identity := range []string{
		"",
		"https://www.heyzo.com/movie/4321",
		"https://foreign.example/movie/1234",
		"https://www.heyzo.com/moviepages/1234/index.html",
	} {
		t.Run(identity, func(t *testing.T) {
			body := strings.Replace(heyzoPage, `<link rel="canonical" href="https://www.heyzo.com/movie/1234"/>`, `<link rel="canonical" href="`+identity+`"/>`, 1)
			if _, err := parseHEYZO(body, "https://www.heyzo.com/", "1234"); err == nil {
				t.Fatal("unconfirmed page accepted")
			}
		})
	}
	body := strings.Replace(heyzoPage, "<h1>Official &amp; title</h1>", "", 1)
	if _, err := parseHEYZO(body, "https://www.heyzo.com/", "1234"); err == nil {
		t.Fatal("page without a movie title accepted")
	}
}

func TestHEYZOOptionalFieldsAndCoverOwnership(t *testing.T) {
	for _, cover := range []string{"", "https://foreign.example/contents/3000/1234/images/player_thumbnail.jpg", "https://www.heyzo.com/contents/3000/4321/images/player_thumbnail.jpg"} {
		body := `<link rel="canonical" href="https://www.heyzo.com/movie/1234"><meta property="og:image" content="` + cover + `"><div class="Movie_movieInfo__x"><h1>Title</h1></div>`
		m, err := parseHEYZO(body, "https://www.heyzo.com/", "1234")
		if err != nil || m.Detail.Title != "Title" || m.Detail.Cover != "" || len(m.Images) != 0 {
			t.Fatalf("optional fields or cover ownership: %+v %v", m, err)
		}
	}
	body := strings.Replace(heyzoPage, "<span>配信日</span>2026年3月15日", "", 1)
	m, err := parseHEYZO(body, "https://www.heyzo.com/", "1234")
	if err != nil || m.Detail.ReleaseDate != "2026-03-14" {
		t.Fatalf("structured release date not used: %+v %v", m.Detail, err)
	}
}

func TestHEYZODurationFallsBackToFullAttribute(t *testing.T) {
	body := `<link rel="canonical" href="https://www.heyzo.com/movie/1234"/><div class="Movie_movieInfo__x"><h1>Title</h1></div>
<script>self.__next_f.push([1,"{\"movie\":{\"movie_id\":\"1234\",\"download\":{\"whole\":[{\"duration\":\"00:00:00\"}]},\"attributes\":[{\"movie_seq\":1,\"attribute_id\":19,\"attribute_value\":\"{\\\"full\\\":\\\"01:01:31\\\"}\"}]}}"])</script>`
	m, err := parseHEYZO(body, "https://www.heyzo.com/", "1234")
	if err != nil || m.Detail.Duration != 61 {
		t.Fatalf("full duration fallback failed: %d %v", m.Detail.Duration, err)
	}
}

func TestHEYZOFetchAndRouting(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodGet || r.Header.Get("User-Agent") == "" || r.Header.Get("Referer") == "" || r.Header.Get("Accept") != "text/html" {
			t.Error("incorrect source request")
		}
		switch r.URL.Path {
		case "/movie/1234":
			_, _ = w.Write([]byte(heyzoPage))
		case "/movie/9999":
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()
	s := NewHEYZO(nil)
	s.base, s.http, s.limiter = server.URL+"/", server.Client(), rate.NewLimiter(rate.Inf, 1)
	defer s.Close()
	fanza := &FANZA{}
	if s.ID() != "heyzo" || !s.Supports("HEYZO-1234") || !s.Supports("HEYZO-0001") || fanza.Supports("HEYZO-1234") ||
		fanza.Supports("FC2-123456") || !fanza.Supports("ABP-123") {
		t.Fatal("HEYZO source routing failed")
	}
	for _, code := range []string{"ABP-123", "HEYDOUGA-1234-123", "HEYZO-1234A", "HEYZO-1234-2", "HEYZO-../1234", "HEYZO-"} {
		if s.Supports(code) {
			t.Fatalf("unsupported code %s", code)
		}
		if _, err := s.Fetch(t.Context(), domain.MovieRef{Code: code}); !errors.Is(err, metadata.ErrNotFound) {
			t.Fatalf("invalid code fetched: %s %v", code, err)
		}
	}
	if calls != 0 {
		t.Fatal("invalid codes caused requests")
	}
	m, err := s.Fetch(t.Context(), domain.MovieRef{Code: " heyzo-1234 "})
	if err != nil || m.Detail.Code != "HEYZO-1234" {
		t.Fatalf("fetch failed: %+v %v", m, err)
	}
	if _, err := s.Fetch(t.Context(), domain.MovieRef{Code: "HEYZO-9999"}); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("404 not mapped to source miss: %v", err)
	}
	if calls != 2 {
		t.Fatalf("unexpected requests: %d", calls)
	}
}

func TestHEYZOLive(t *testing.T) {
	codes := os.Getenv("MIYABI_TEST_HEYZO_CODES")
	if codes == "" {
		t.Skip("set MIYABI_TEST_HEYZO_CODES for live verification; images are decoded in memory")
	}
	proxy, err := netx.NewProxyManager(netx.ProxyConfig{Enabled: os.Getenv("MIYABI_TEST_PROXY") != "", URL: os.Getenv("MIYABI_TEST_PROXY")})
	if err != nil {
		t.Fatal(err)
	}
	s := NewHEYZO(proxy)
	defer s.Close()
	for _, code := range strings.Split(codes, ",") {
		t.Run(code, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
			defer cancel()
			m, err := s.Fetch(ctx, domain.MovieRef{Code: code})
			if err != nil {
				t.Fatal(err)
			}
			if m.Detail.Code != code || m.Detail.ID != "" || m.Detail.Title == "" || m.Detail.Duration == 0 || m.Detail.ReleaseDate == "" || len(m.Images) == 0 {
				t.Fatal("missing identity or core metadata")
			}
			t.Logf("%s: %d public previews", code, len(previewCandidates(m)))
			for _, candidate := range m.Images {
				media, err := s.Media(ctx, candidate.URL)
				if err != nil {
					t.Fatal(err)
				}
				decoded, _, err := image.Decode(bytes.NewReader(media.Body))
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("%s %s: %dx%d", candidate.Role, candidate.URL, decoded.Bounds().Dx(), decoded.Bounds().Dy())
			}
		})
	}
}
