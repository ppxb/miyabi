package javdb

import (
	"errors"
	"net/http"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
)

func TestJavDBImageURLNormalizesMllshMirror(t *testing.T) {
	cases := map[string]string{
		"https://tp.mllsh.com/rhe951l4q/covers/gz/GZ63KD.jpg":       "https://c0.jdbstatic.com/covers/gz/GZ63KD.jpg",
		"https://tp.mllsh.com/rhe951l4q/small_covers/gz/GZ63KD.jpg": "https://c0.jdbstatic.com/covers/gz/GZ63KD.jpg",
		"https://tp.mllsh.com/rhe951l4q/samples/p9/P9Yvzv_l_0.jpg":  "https://c0.jdbstatic.com/samples/p9/P9Yvzv_l_0.jpg",
		"https://c0.jdbstatic.com/covers/gz/GZ63KD.jpg":             "https://c0.jdbstatic.com/covers/gz/GZ63KD.jpg",
		"https://media.example/cover.jpg":                           "https://media.example/cover.jpg",
		"https://tp.mllsh.com/other/covers/gz/GZ63KD.jpg":           "https://tp.mllsh.com/other/covers/gz/GZ63KD.jpg",
		"": "",
	}
	for input, want := range cases {
		if got := javdbImageURL(input); got != want {
			t.Errorf("javdbImageURL(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestMovieFromWireNormalizesMirrorImages(t *testing.T) {
	gender := 0
	movie, err := movieFromWire(t.Context(), wireMovie{
		ID:       "abc123",
		Number:   "SONE-001",
		ThumbURL: "https://tp.mllsh.com/rhe951l4q/small_covers/ab/abc123.jpg",
		CoverURL: "https://tp.mllsh.com/rhe951l4q/covers/ab/abc123.jpg",
		PreviewImages: []wirePreviewImage{{
			ThumbURL: "https://tp.mllsh.com/rhe951l4q/samples/ab/abc123_l_0.jpg",
			LargeURL: "https://tp.mllsh.com/rhe951l4q/samples/ab/abc123_l_0.jpg",
		}},
		Actors: []wireActor{{
			ID:        "1",
			Name:      "Actor",
			Gender:    &gender,
			AvatarURL: "https://tp.mllsh.com/rhe951l4q/actors/1.jpg",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if movie.Thumbnail != "https://c0.jdbstatic.com/covers/ab/abc123.jpg" ||
		movie.Cover != "https://c0.jdbstatic.com/covers/ab/abc123.jpg" {
		t.Fatalf("cover = %q thumbnail = %q", movie.Cover, movie.Thumbnail)
	}
	if len(movie.PreviewImages) != 1 ||
		movie.PreviewImages[0].Original != "https://c0.jdbstatic.com/samples/ab/abc123_l_0.jpg" ||
		movie.PreviewImages[0].Thumbnail != "https://c0.jdbstatic.com/samples/ab/abc123_l_0.jpg" {
		t.Fatalf("previews = %+v", movie.PreviewImages)
	}
	if len(movie.Actors) != 1 || movie.Actors[0].Avatar != "https://c0.jdbstatic.com/actors/1.jpg" {
		t.Fatalf("actors = %+v", movie.Actors)
	}
}

func TestFetchMediaNormalizesMllshURL(t *testing.T) {
	client := newMediaTestClient(t, mediaRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "c0.jdbstatic.com" || req.URL.Path != "/covers/gz/GZ63KD.jpg" {
			t.Errorf("unexpected request URL %s", req.URL)
		}
		return mediaResponse(req, http.StatusOK, mediaFixture(t, wrappedPNG)), nil
	}))
	media, err := client.FetchMedia(t.Context(), "https://tp.mllsh.com/rhe951l4q/covers/gz/GZ63KD.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if media.ContentType != "image/png" {
		t.Fatalf("content type = %q", media.ContentType)
	}
}

func TestFetchMediaRetriesTransientFailure(t *testing.T) {
	calls := 0
	client := newMediaTestClient(t, mediaRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return mediaResponse(req, http.StatusServiceUnavailable, nil), nil
		}
		return mediaResponse(req, http.StatusOK, mediaFixture(t, wrappedPNG)), nil
	}))
	if _, err := client.FetchMedia(t.Context(), "https://c0.jdbstatic.com/covers/a.jpg"); err != nil {
		t.Fatalf("FetchMedia: %v", err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
}

func TestFetchMediaDoesNotRetryNotFound(t *testing.T) {
	calls := 0
	client := newMediaTestClient(t, mediaRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		return mediaResponse(req, http.StatusNotFound, nil), nil
	}))
	_, err := client.FetchMedia(t.Context(), "https://c0.jdbstatic.com/covers/missing.jpg")
	var httpError *HTTPError
	if !errors.As(err, &httpError) || httpError.StatusCode != http.StatusNotFound {
		t.Fatalf("error = %v, want HTTP 404", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}

func TestFetchMediaSkipsNowPrintingPlaceholder(t *testing.T) {
	called := false
	client := newMediaTestClient(t, mediaRoundTripFunc(func(*http.Request) (*http.Response, error) {
		called = true
		return nil, errors.New("unexpected request")
	}))
	_, err := client.FetchMedia(t.Context(), "https://pics.dmm.com/mono/movie/n/now_printing/now_printing.jpg")
	if !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("error = %v, want KindNotFound", err)
	}
	if called {
		t.Fatal("transport was called for placeholder image")
	}
}
