package providers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/metadata"
)

type stubJavBus struct {
	body string
}

func (s stubJavBus) MoviePage(context.Context, string) (string, error) {
	return s.body, nil
}

func javbusFixture(t *testing.T) string {
	t.Helper()
	body, err := os.ReadFile("../../javbus/testdata/detail_ssis-001.html")
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestJavBusFetchParsesDetailFixture(t *testing.T) {
	provider := NewJavBus(stubJavBus{body: javbusFixture(t)}, nil)
	result, err := provider.Fetch(t.Context(), domain.MovieRef{Code: "SSIS-001"})
	if err != nil {
		t.Fatal(err)
	}
	movie := result.Detail.Movie
	if movie.Code != "SSIS-001" || movie.ReleaseDate != "2021-02-18" || movie.Duration != 150 {
		t.Fatalf("scalar fields = %+v", movie)
	}
	if movie.Cover != "https://www.javbus.com/pics/cover/83ie_b.jpg" {
		t.Fatalf("cover = %q", movie.Cover)
	}
	if len(movie.Actors) != 2 || movie.Actors[0].Name == "" {
		t.Fatalf("actors = %+v", movie.Actors)
	}
	if len(movie.Tags) == 0 {
		t.Fatalf("tags empty")
	}
	if movie.Maker == nil || movie.Maker.Name != "エスワン ナンバーワンスタイル" {
		t.Fatalf("maker = %+v", movie.Maker)
	}
	if movie.Series != nil {
		t.Fatalf("unexpected series = %+v", movie.Series)
	}
	if len(result.Images) == 0 || result.Images[0].Role != "cover" {
		t.Fatalf("images = %+v", result.Images)
	}
}

func TestJavBusDirectMediaAndEquivalentCode(t *testing.T) {
	provider := NewJavBus(stubJavBus{body: javbusFixture(t)}, nil)
	defer provider.Close()
	result, err := provider.Fetch(t.Context(), domain.MovieRef{Code: "SSIS-1"})
	if err != nil || result.Detail.Code != "SSIS-1" || strings.HasPrefix(result.Detail.Title, "SSIS-001") {
		t.Fatalf("equivalent code: %q %q %v", result.Detail.Code, result.Detail.Title, err)
	}
	provider.media.fetch = testHTTPClient(&http.Client{Transport: providerTransport(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("image"))}, nil
	})})
	if _, err := provider.Media(t.Context(), result.Detail.Cover); err != nil {
		t.Fatal(err)
	}
	if _, _, err := provider.MediaHeader(t.Context(), result.Detail.Cover); err != nil {
		t.Fatal(err)
	}
}

func TestJavBusTitleWithLowercasePageCode(t *testing.T) {
	page := `<h3>SSIS-001 Example</h3><div class="info"><p><span class="header">識別碼:</span> ssis-001</p></div>`
	provider := NewJavBus(stubJavBus{body: page}, nil)
	defer provider.Close()
	result, err := provider.Fetch(t.Context(), domain.MovieRef{Code: "SSIS-001"})
	if err != nil || result.Detail.Title != "Example" {
		t.Fatalf("title = %q, %v", result.Detail.Title, err)
	}
}

func TestJavBusFetchRejectsMismatchedCode(t *testing.T) {
	provider := NewJavBus(stubJavBus{body: javbusFixture(t)}, nil)
	if _, err := provider.Fetch(t.Context(), domain.MovieRef{Code: "SSIS-002"}); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("err = %v, want not found", err)
	}
}

func TestJavBusFetchMissingPage(t *testing.T) {
	provider := NewJavBus(stubJavBus{body: ""}, nil)
	if _, err := provider.Fetch(t.Context(), domain.MovieRef{Code: "SSIS-001"}); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("err = %v, want not found", err)
	}
}
