package javdb

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"testing"

	"github.com/ppxb/miyabi/internal/netx"
)

// Fixed 2x3 synthetic PNG and its CDN envelope, with no online artwork.
const plainPNG = "iVBORw0KGgoAAAANSUhEUgAAAAIAAAADCAYAAAC56t6BAAAAAXNSR0IArs4c6QAAAARnQU1BAACxjwv8YQUAAAAJcEhZcwAADsMAAA7DAcdvqGQAAAAQSURBVBhXY2BgaPjPgBUAACMEAYD1gidoAAAAAElFTkSuQmCC"
const wrappedPNG = "ePEoNj91cmJyeHh4dTEwPCp4eHh6eHh4e3B+eHh4wZKm+Xh4eHkLKj86eNa2ZJF4eHh8Hzk1OXh4yfdzhBl9eHh4cQgwIQt4eHa7eHh2u3m/F9AceHh4aDE8OSxgLxsYGBCAt/hteHhbfHn4jfpfEHh4eHgxPTY81joY+g=="

type mediaRoundTripFunc func(*http.Request) (*http.Response, error)

func (f mediaRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func newMediaTestClient(t *testing.T, transport http.RoundTripper) *Client {
	t.Helper()
	client, err := New(Options{DeviceUUID: "00000000-0000-4000-8000-000000000001"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	client.media = netx.NewStdWithHTTP(&http.Client{Transport: transport}, mediaConfig())
	return client
}

func mediaResponse(req *http.Request, status int, body []byte) *http.Response {
	return &http.Response{
		StatusCode: status,
		Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header:     make(http.Header),
		Body:       io.NopCloser(bytes.NewReader(body)),
		Request:    req,
	}
}

func mediaFixture(t *testing.T, encoded string) []byte {
	t.Helper()
	body, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestDecodeImagePayload(t *testing.T) {
	for _, test := range []struct {
		name    string
		encoded string
	}{
		{name: "plain PNG", encoded: plainPNG},
		{name: "XOR-wrapped PNG", encoded: wrappedPNG},
	} {
		t.Run(test.name, func(t *testing.T) {
			media, err := decodeImagePayload(mediaFixture(t, test.encoded))
			if err != nil {
				t.Fatal(err)
			}
			if media.ContentType != "image/png" || !bytes.Equal(media.Body, mediaFixture(t, plainPNG)) {
				t.Fatalf("decoded media = %s, %x", media.ContentType, media.Body)
			}
			decoded, err := png.Decode(bytes.NewReader(media.Body))
			if err != nil {
				t.Fatal(err)
			}
			if bounds := decoded.Bounds(); bounds.Dx() != 2 || bounds.Dy() != 3 {
				t.Fatalf("image bounds = %v, want 2x3", bounds)
			}
		})
	}
}

func TestDecodeImagePayloadRejectsNonImages(t *testing.T) {
	for _, raw := range [][]byte{nil, {0x78}, []byte("<html>CDN error</html>"), {0x78, 0x00, 0x01}} {
		if _, err := decodeImagePayload(raw); err == nil {
			t.Errorf("accepted non-image payload %x", raw)
		}
	}
}

func TestValidateMediaURL(t *testing.T) {
	for _, target := range []string{
		"https://jdbstatic.com/cover.jpg",
		"https://c0.jdbstatic.com/covers/a.jpg",
		"https://media.example/cover.jpg",
	} {
		if _, err := validateMediaURL(target); err != nil {
			t.Errorf("allowed URL %s rejected: %v", target, err)
		}
	}
	for _, target := range []string{
		"/relative.jpg",
		"http://c0.jdbstatic.com/cover.jpg",
		"ftp://c0.jdbstatic.com/cover.jpg",
		"https:///no-host",
		"https://c0.jdbstatic.com:8443/cover.jpg",
		"https://user:pass@c0.jdbstatic.com/cover.jpg",
	} {
		if _, err := validateMediaURL(target); err == nil {
			t.Errorf("disallowed URL %s accepted", target)
		}
	}
}

func TestFetchMediaRejectsInvalidURLBeforeRequest(t *testing.T) {
	called := false
	client := newMediaTestClient(t, mediaRoundTripFunc(func(*http.Request) (*http.Response, error) {
		called = true
		return nil, errors.New("unexpected request")
	}))
	if _, err := client.FetchMedia(t.Context(), "http://cdn.example/cover.jpg"); err == nil {
		t.Fatal("non-https media URL was accepted")
	}
	if called {
		t.Fatal("transport was called for an invalid media URL")
	}
}

func TestFetchMediaRejectsOversizedResponse(t *testing.T) {
	client := newMediaTestClient(t, mediaRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return mediaResponse(req, http.StatusOK, bytes.Repeat([]byte{0x78}, mediaMaxBodyBytes+1)), nil
	}))
	if _, err := client.FetchMedia(t.Context(), "https://c0.jdbstatic.com/cover.jpg"); err == nil {
		t.Fatal("oversized image response was accepted")
	}
}

func TestFetchMediaRejectsRedirect(t *testing.T) {
	calls := 0
	client := newMediaTestClient(t, mediaRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		response := mediaResponse(req, http.StatusFound, nil)
		response.Header.Set("Location", "https://c0.jdbstatic.com/other.jpg")
		return response, nil
	}))
	_, err := client.FetchMedia(t.Context(), "https://c0.jdbstatic.com/cover.jpg")
	var responseError *HTTPError
	if !errors.As(err, &responseError) || responseError.StatusCode != http.StatusFound {
		t.Fatalf("error = %v, want HTTP %d", err, http.StatusFound)
	}
	if calls != 1 {
		t.Fatalf("transport calls = %d, want 1", calls)
	}
}

func TestFetchMediaUsesImageTransportWithoutAPIClient(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusNotFound} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			client := newMediaTestClient(t, mediaRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host != "c0.jdbstatic.com" || req.URL.Path != "/cover.jpg" || req.URL.RawQuery != "" ||
					req.Header.Get("jdsignature") != "" || req.Header.Get("User-Agent") != userAgent {
					t.Errorf("unexpected image request: %s, headers %v", req.URL, req.Header)
				}
				return mediaResponse(req, status, mediaFixture(t, wrappedPNG)), nil
			}))

			media, err := client.FetchMedia(t.Context(), "https://c0.jdbstatic.com/cover.jpg")
			if status != http.StatusOK {
				var responseError *HTTPError
				if !errors.As(err, &responseError) || responseError.StatusCode != status {
					t.Fatalf("error = %v, want HTTP %d", err, status)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if media.ContentType != "image/png" || !bytes.Equal(media.Body, mediaFixture(t, plainPNG)) {
				t.Fatalf("downloaded media = %s, %x", media.ContentType, media.Body)
			}
		})
	}
}
