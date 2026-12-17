package providers

import (
	"errors"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/ppxb/miyabi/internal/metadata"
)

func TestR18ContentIDs(t *testing.T) {
	if got, want := r18ContentIDs("SSIS-001"), []string{"ssis00001", "ssis001"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("content ids = %v, want %v", got, want)
	}
}

func TestParseR18Fixture(t *testing.T) {
	body, err := os.ReadFile("testdata/r18_ssis00001.json")
	if err != nil {
		t.Fatal(err)
	}
	result, err := parseR18JSON(body, "SSIS-001", "ssis00001")
	if err != nil {
		t.Fatal(err)
	}
	movie := result.Detail.Movie
	if movie.Code != "SSIS-001" || movie.ReleaseDate != "2021-02-19" || movie.Duration != 147 {
		t.Fatalf("scalars = %+v", movie)
	}
	if !strings.Contains(movie.Title, "After Abstaining") {
		t.Fatalf("title = %q", movie.Title)
	}
	if movie.Cover != "https://pics.dmm.co.jp/digital/video/ssis00001/ssis00001pl.jpg" || movie.Thumbnail != movie.Cover {
		t.Fatalf("cover = %q", movie.Cover)
	}
	if len(movie.Actors) != 2 || movie.Actors[0].Name != "Tsukasa Aoi" {
		t.Fatalf("actors = %+v", movie.Actors)
	}
	if len(movie.Tags) != 5 {
		t.Fatalf("tags = %+v", movie.Tags)
	}
	if movie.Maker == nil || movie.Maker.Name != "S1 NO.1 STYLE" {
		t.Fatalf("maker = %+v", movie.Maker)
	}
	if movie.Series != nil {
		t.Fatalf("unexpected series = %+v", movie.Series)
	}
	if len(result.Images) != 11 || result.Images[0].Role != "cover" || result.Images[0].URL != movie.Cover {
		t.Fatalf("images = %d", len(result.Images))
	}
	for _, image := range result.Images[1:] {
		if image.Role != "preview" || !strings.HasPrefix(image.URL, "https://pics.dmm.co.jp/digital/video/ssis00001/") {
			t.Errorf("unexpected preview: %+v", image)
		}
	}
}

type providerTransport func(*http.Request) (*http.Response, error)

func (transport providerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func TestR18CachedMedia(t *testing.T) {
	provider := NewR18(nil)
	defer provider.client.Close()
	const oldURL = "https://pics.r18.com/digital/video/abc/abcpl.jpg?size=large"
	const wantURL = "https://pics.dmm.co.jp/digital/video/abc/abcpl.jpg?size=large"
	var ranges []string
	provider.client.fetch = testHTTPClient(&http.Client{Transport: providerTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != wantURL {
			t.Fatalf("unexpected media URL: %s", req.URL)
		}
		ranges = append(ranges, req.Header.Get("Range"))
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("image"))}, nil
	})})
	if _, _, err := provider.MediaHeader(t.Context(), oldURL); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Media(t.Context(), oldURL); err != nil {
		t.Fatal(err)
	}
	if len(ranges) != 2 || ranges[0] == "" || ranges[1] != "" {
		t.Fatalf("media ranges = %q", ranges)
	}
	for _, raw := range []string{"http://pics.r18.com/a.jpg", "https://pics.r18.com.example.org/a.jpg", "https://other.dmm.co.jp/a.jpg"} {
		if provider.client.mediaTarget(r18ImageURL(raw)) == nil {
			t.Errorf("accepted unexpected URL %s", raw)
		}
	}
}

func TestR18MismatchedDVDID(t *testing.T) {
	body, err := os.ReadFile("testdata/r18_ssis00001.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseR18JSON(body, "SSIS-002", "ssis00001"); err == nil {
		t.Fatal("expected not found for mismatched dvd id")
	}
}

func TestOnePondoSupportsDateSeparators(t *testing.T) {
	provider := NewOnePondo(nil)
	defer provider.Close()
	if !provider.Supports("050826_001") || !provider.Supports("050826-001") || provider.Supports("050826_01") {
		t.Fatal("unexpected OnePondo date routing")
	}
}

func TestParseOnePondoFixture(t *testing.T) {
	body, err := os.ReadFile("testdata/onepondo_050826_001.json")
	if err != nil {
		t.Fatal(err)
	}
	result, err := parsePondoMovieJSON(body, "1PONDO-050826-001", "050826_001", "onepondo", 2470)
	if err != nil {
		t.Fatal(err)
	}
	movie := result.Detail.Movie
	if movie.Code != "1PONDO-050826-001" || movie.ReleaseDate != "2026-05-08" || movie.Duration != 61 {
		t.Fatalf("scalars = %+v", movie)
	}
	if len(movie.Actors) == 0 || len(movie.Tags) == 0 {
		t.Fatalf("movie entities = %+v", movie)
	}
	if movie.Series == nil || movie.Series.Name == "" {
		t.Fatalf("series = %+v", movie.Series)
	}
	if !strings.Contains(movie.Cover, "/moviepages/050826_001/") {
		t.Fatalf("cover = %q", movie.Cover)
	}
	if len(result.Images) != 1 || result.Images[0].Role != "cover" {
		t.Fatalf("images = %+v", result.Images)
	}
}

// TestParseOnePondoRejectsMismatchedResponse guards the shared identity checks:
// a wrong site, wrong movie or empty title must be treated as not found.
func TestParseOnePondoRejectsMismatchedResponse(t *testing.T) {
	for _, body := range []string{
		`{"MovieID":"050826_001","SiteID":2471,"Title":"x"}`,
		`{"MovieID":"999999_999","SiteID":2470,"Title":"x"}`,
		`{"MovieID":"050826_001","SiteID":2470}`,
	} {
		if _, err := parsePondoMovieJSON([]byte(body), "1PONDO-050826-001", "050826_001", "onepondo", 2470); !errors.Is(err, metadata.ErrNotFound) {
			t.Fatalf("body %s accepted: %v", body, err)
		}
	}
}
