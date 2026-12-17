package providers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/metadata"
)

func mediaHeaderClient(server *httptest.Server) *client {
	// Route the portless media URL to the test listener without bypassing mediaTarget.
	httpClient := server.Client()
	httpClient.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	return &client{fetch: testHTTPClient(httpClient), hosts: []string{"127.0.0.1"}}
}

func TestMediaHeaderStreamsPrefixAndReportsCompleteness(t *testing.T) {
	large := bytes.Repeat([]byte("x"), mediaHeaderBytes+1)
	ranges := make(chan string, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ranges <- r.Header.Get("Range")
		_, _ = w.Write(large)
	}))
	defer server.Close()

	media, complete, err := mediaHeaderClient(server).MediaHeader(t.Context(), "https://127.0.0.1/cover.jpg")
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

	media, complete, err := mediaHeaderClient(server).MediaHeader(t.Context(), "https://127.0.0.1/cover.jpg")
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

			media, complete, err := mediaHeaderClient(server).MediaHeader(t.Context(), "https://127.0.0.1/cover.jpg")
			if err != nil || complete != tc.complete || string(media.Body) != tc.body {
				t.Fatalf("body=%q complete=%v err=%v", media.Body, complete, err)
			}
		})
	}
}

func TestMediaHeaderMapsNotFound(t *testing.T) {
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()

	_, _, err := mediaHeaderClient(server).MediaHeader(t.Context(), "https://127.0.0.1/missing.jpg")
	if !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("err = %v, want metadata.ErrNotFound", err)
	}
}

func TestMediaHostAndPortRules(t *testing.T) {
	c := client{hosts: []string{"fc2.com"}}
	for _, test := range []struct {
		target  string
		allowed bool
	}{
		{"https://fc2.com/image.jpg", true},
		{"https://CDN.FC2.COM/image.jpg", true},
		{"https://otherfc2.com/image.jpg", false},
		{"https://fc2.com.example/image.jpg", false},
		{"https://fc2.com:443/image.jpg", false},
		{"https://fc2.com:/image.jpg", false},
		{"http://fc2.com/image.jpg", false},
	} {
		if ok := c.mediaTarget(test.target) == nil; ok != test.allowed {
			t.Errorf("mediaTarget(%q) allowed=%t", test.target, ok)
		}
		if ok := fc2MediaURL("https://fc2.com/", test.target) != ""; ok != test.allowed {
			t.Errorf("fc2MediaURL(%q) allowed=%t", test.target, ok)
		}
	}
	if fc2dbImage("https://fc2db.net/", "https://fc2db.net:8443/image.jpg") != "" || h0930Image("https://h0930.com/", "//cdn.h0930.com:443/image.jpg", "h0930.com") != "" {
		t.Fatal("explicit media port accepted")
	}
}

func TestProviderClientOmitsEmptyCookieAndRejectsChallengePage(t *testing.T) {
	var sawCookie bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, sawCookie = r.Header["Cookie"]
		_, _ = w.Write([]byte(`<html><title>Just a moment...</title></html>`))
	}))
	defer server.Close()
	c := testProviderClient(server.Client(), server.URL+"/")
	defer c.Close()
	if _, err := c.getHTML(t.Context(), server.URL+"/page"); !errors.Is(err, domain.ErrBlocked) {
		t.Fatalf("error = %v, want blocked challenge", err)
	}
	if sawCookie {
		t.Fatal("empty Cookie header was sent")
	}
}
