package providers

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ppxb/miyabi/internal/metadata"
	"golang.org/x/time/rate"
)

func mediaHeaderClient(server *httptest.Server) *client {
	return &client{http: server.Client(), limiter: rate.NewLimiter(rate.Inf, 1), hosts: []string{"127.0.0.1"}}
}

func TestMediaHeaderStreamsPrefixAndReportsCompleteness(t *testing.T) {
	large := bytes.Repeat([]byte("x"), mediaHeaderBytes+1)
	ranges := make(chan string, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ranges <- r.Header.Get("Range")
		_, _ = w.Write(large)
	}))
	defer server.Close()

	media, complete, err := mediaHeaderClient(server).MediaHeader(t.Context(), server.URL+"/cover.jpg")
	if err != nil || complete || len(media.Body) != mediaHeaderBytes {
		t.Fatalf("prefix = %d bytes, complete=%v, err=%v", len(media.Body), complete, err)
	}
	if got, want := <-ranges, fmt.Sprintf("bytes=0-%d", mediaHeaderBytes-1); got != want {
		t.Fatalf("range = %q, want %q", got, want)
	}
}

func TestMediaHeaderReportsSmallImagesComplete(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("small image"))
	}))
	defer server.Close()

	media, complete, err := mediaHeaderClient(server).MediaHeader(t.Context(), server.URL+"/cover.jpg")
	if err != nil || !complete || string(media.Body) != "small image" {
		t.Fatalf("media=%q complete=%v err=%v", media.Body, complete, err)
	}
}

func TestMediaHeaderReadsPartialContent(t *testing.T) {
	for _, tc := range []struct {
		name, contentRange, body string
		complete                 bool
	}{
		{"truncated image", "bytes 0-9/1000", "0123456789", false},
		{"complete image", "bytes 0-5/6", "small!", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Range", tc.contentRange)
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			media, complete, err := mediaHeaderClient(server).MediaHeader(t.Context(), server.URL+"/cover.jpg")
			if err != nil || complete != tc.complete || string(media.Body) != tc.body {
				t.Fatalf("body=%q complete=%v err=%v", media.Body, complete, err)
			}
		})
	}
}

func TestMediaHeaderMapsNotFound(t *testing.T) {
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()

	_, _, err := mediaHeaderClient(server).MediaHeader(t.Context(), server.URL+"/missing.jpg")
	if !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("err = %v, want metadata.ErrNotFound", err)
	}
}
