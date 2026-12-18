package pan

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPlayURLDecodesOfficialResponses(t *testing.T) {
	for _, test := range []struct {
		name    string
		body    string
		wantErr bool
	}{
		{name: "hls without extension", body: `{"state":true,"code":0,"data":{"video_url":[{"url":"http://cdn.example/m3u8/fixture?definition=4","height":1080,"width":1920,"definition":4,"title":1080}]}}`},
		{name: "transcode pending", body: `{"state":true,"code":0,"data":{"video_url":[]}}`, wantErr: true},
		{name: "missing hls URL", body: `{"state":true,"code":0,"data":{"video_url":[{"height":1080}]}}`, wantErr: true},
		{name: "missing height", body: `{"state":true,"code":0,"data":{"video_url":[{"url":"https://cdn.example/video"}]}}`, wantErr: true},
		{name: "wrong wire type", body: `{"state":true,"code":0,"data":{"video_url":{"url":"https://cdn.example/video"}}}`, wantErr: true},
		{name: "api rejection", body: `{"state":false,"code":500001,"message":"fixture failure"}`, wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := New()
			defer client.Close()
			calls := 0
			client.http.SetTransport(offlineRoundTrip(func(request *http.Request) (*http.Response, error) {
				calls++
				if request.UserAgent() != MediaUserAgent || request.Header.Get("Authorization") != "Bearer fixture-token" {
					t.Error("play URL request must use the media UA and OAuth token")
				}
				if request.Method != http.MethodGet || request.URL.Path != "/open/video/play" || request.URL.Query().Get("pick_code") != "fixture-pick" {
					t.Errorf("unexpected HLS request: %s %s", request.Method, request.URL.Path)
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(test.body)), Request: request}, nil
			}))
			sources, err := client.PlayURL(t.Context(), "fixture-token", "fixture-pick", MediaUserAgent)
			if (err != nil) != test.wantErr {
				t.Fatalf("PlayURL error = %v, want error = %t", err, test.wantErr)
			}
			if !test.wantErr && (len(sources) != 1 || sources[0].URL == "" || sources[0].Height != 1080) {
				t.Fatalf("sources = %#v", sources)
			}
			if calls != 1 {
				t.Fatalf("sent %d API calls for one source request", calls)
			}
		})
	}
}

func TestDownloadURLDecodesMetadataSources(t *testing.T) {
	for _, test := range []struct {
		name         string
		body         string
		wantErr      bool
		wantSentinel error
	}{
		{name: "metadata", body: `{"state":true,"code":0,"data":{"42":{"url":{"url":"https://cdn.example/sidecar?sign=fixture"}}}}`},
		{name: "missing download", body: `{"state":true,"code":0,"data":{}}`, wantErr: true, wantSentinel: ErrDownloadUnavailable},
		{name: "empty download URL", body: `{"state":true,"code":0,"data":{"42":{"url":{"url":""}}}}`, wantErr: true, wantSentinel: ErrDownloadUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := New()
			defer client.Close()
			client.http.SetTransport(offlineRoundTrip(func(request *http.Request) (*http.Response, error) {
				if err := request.ParseForm(); err != nil {
					t.Fatal(err)
				}
				if request.Method != http.MethodPost || request.URL.Path != "/open/ufile/downurl" || request.PostForm.Get("pick_code") != "fixture-pick" {
					t.Errorf("unexpected download URL request: %s %s", request.Method, request.URL.Path)
				}
				if request.UserAgent() != MediaUserAgent || request.Header.Get("Authorization") != "Bearer fixture-token" {
					t.Error("download URL request must use the media UA and OAuth token")
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(test.body)), Request: request}, nil
			}))
			address, err := client.DownloadURL(t.Context(), "fixture-token", "fixture-pick", MediaUserAgent)
			if (err != nil) != test.wantErr {
				t.Fatalf("DownloadURL error = %v, want error = %t", err, test.wantErr)
			}
			if test.wantSentinel != nil && !errors.Is(err, test.wantSentinel) {
				t.Fatalf("DownloadURL error = %v, want sentinel %v", err, test.wantSentinel)
			}
			if !test.wantErr && address != "https://cdn.example/sidecar?sign=fixture" {
				t.Fatalf("download URL = %q", address)
			}
		})
	}
}

func TestDownloadURLRespectsCallerUserAgent(t *testing.T) {
	for _, tc := range []struct {
		name    string
		inputUA string
		wantUA  string
	}{
		{name: "custom UA", inputUA: "VidHub/1.8.0", wantUA: "VidHub/1.8.0"},
		{name: "empty UA", inputUA: "", wantUA: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := New()
			defer client.Close()
			client.http.SetTransport(offlineRoundTrip(func(request *http.Request) (*http.Response, error) {
				if request.UserAgent() != tc.wantUA {
					t.Errorf("got User-Agent %q, want %q", request.UserAgent(), tc.wantUA)
				}
				body := `{"state":true,"code":0,"data":{"42":{"url":{"url":"https://cdn.example/video.mp4"}}}}`
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
			}))
			address, err := client.DownloadURL(t.Context(), "token", "pick", tc.inputUA)
			if err != nil || address != "https://cdn.example/video.mp4" {
				t.Fatalf("DownloadURL with UA %q = %q, %v", tc.inputUA, address, err)
			}
		})
	}
}

func TestPlayURLRespectsCallerUserAgent(t *testing.T) {
	for _, tc := range []struct {
		name    string
		inputUA string
		wantUA  string
	}{
		{name: "custom UA", inputUA: "VidHub/1.8.0", wantUA: "VidHub/1.8.0"},
		{name: "empty UA is preserved", inputUA: "", wantUA: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := New()
			defer client.Close()
			client.http.SetTransport(offlineRoundTrip(func(request *http.Request) (*http.Response, error) {
				if request.UserAgent() != tc.wantUA {
					t.Errorf("got User-Agent %q, want %q", request.UserAgent(), tc.wantUA)
				}
				body := `{"state":true,"code":0,"data":{"video_url":[{"url":"https://cdn.example/video.m3u8","height":1080}]}}`
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
			}))
			sources, err := client.PlayURL(t.Context(), "token", "pick", tc.inputUA)
			if err != nil || len(sources) != 1 || sources[0].URL != "https://cdn.example/video.m3u8" {
				t.Fatalf("PlayURL with UA %q = %#v, %v", tc.inputUA, sources, err)
			}
		})
	}
}

type observedMediaBody struct {
	io.Reader
	reads  int
	closed bool
}

func (body *observedMediaBody) Read(buffer []byte) (int, error) {
	body.reads++
	return body.Reader.Read(buffer)
}

func (body *observedMediaBody) Close() error {
	body.closed = true
	return nil
}

func TestOpenMediaStreamsRangeAndHeadWithoutCredentials(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		t.Run(method, func(t *testing.T) {
			client := New()
			defer client.Close()
			body := &observedMediaBody{Reader: strings.NewReader("fixture video")}
			client.media.Transport = offlineRoundTrip(func(request *http.Request) (*http.Response, error) {
				if request.Method != method || request.UserAgent() != "" || request.Header.Get("Range") != "bytes=2-5" || request.Header.Get("If-Range") != `"fixture-etag"` {
					t.Errorf("method or media headers were lost: %s %#v", request.Method, request.Header)
				}
				if request.Header.Get("Accept-Encoding") != "identity" || len(request.Header) != 4 {
					t.Error("expected only the four media headers with identity encoding")
				}
				if request.Header.Get("Authorization") != "" || request.Header.Get("Cookie") != "" {
					t.Error("browser credentials were forwarded to the CDN")
				}
				return &http.Response{StatusCode: http.StatusPartialContent, Header: http.Header{"Content-Range": {"bytes 2-5/13"}}, Body: body, Request: request}, nil
			})
			response, err := client.OpenMedia(t.Context(), method, "https://cdn.example/video?sign=fixture", http.Header{
				"Range": {"bytes=2-5"}, "If-Range": {`"fixture-etag"`}, "Authorization": {"Bearer private"}, "Cookie": {"private=value"},
			})
			if err != nil {
				t.Fatal(err)
			}
			if body.reads != 0 || response.StatusCode != http.StatusPartialContent || response.Header.Get("Content-Range") != "bytes 2-5/13" {
				t.Fatal("OpenMedia buffered the response or lost its range status")
			}
			if client.media.Timeout != 0 {
				t.Fatal("long video transfers must not inherit the API total timeout")
			}
			response.Body.Close()
			if !body.closed {
				t.Fatal("caller could not close the upstream body")
			}
		})
	}
}

func TestMediaClientWithCustomDefaultTransport(t *testing.T) {
	previous := http.DefaultTransport
	defer func() { http.DefaultTransport = previous }()
	http.DefaultTransport = offlineRoundTrip(func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected default transport call")
		return nil, nil
	})
	api, media := NewHTTPClients(nil)
	defer api.CloseIdleConnections()
	defer media.CloseIdleConnections()
	transport, ok := media.Transport.(*http.Transport)
	if !ok || transport.Proxy != nil || transport.ResponseHeaderTimeout != requestTimeout || media.Timeout != 0 {
		t.Fatal("expected direct streaming transport with header timeout only")
	}
}

func TestMediaRequestErrorRedactsURLAndPreservesCancellation(t *testing.T) {
	client := New()
	defer client.Close()
	client.media.Transport = offlineRoundTrip(func(*http.Request) (*http.Response, error) {
		return nil, context.Canceled
	})
	_, err := client.OpenMedia(t.Context(), http.MethodGet, "https://cdn.example/video?secret=fixture", nil)
	if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "cdn.example") {
		t.Fatalf("unsafe or unrecognizable media error: %v", err)
	}
}

func TestMediaRequestRedactsMalformedRedirect(t *testing.T) {
	client := New()
	defer client.Close()
	client.media.Transport = offlineRoundTrip(func(request *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusFound, Request: request, Body: http.NoBody,
			Header: http.Header{"Location": {"https://cdn.example/%zz?sign=fixture"}},
		}, nil
	})
	_, err := client.OpenMedia(t.Context(), http.MethodGet, "https://origin.example/video", nil)
	if err == nil || strings.Contains(err.Error(), "example") || strings.Contains(err.Error(), "fixture") {
		t.Fatal("malformed redirect must fail without exposing either URL")
	}
}

func TestOpenMediaPreservesEmptyUserAgentOnWire(t *testing.T) {
	for _, ua := range []string{"", "Player/1.0"} {
		t.Run(ua, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.UserAgent() != ua {
					t.Errorf("wire UA=%q want %q", r.UserAgent(), ua)
				}
				w.WriteHeader(http.StatusOK)
			}))
			defer server.Close()
			client := New()
			defer client.Close()
			response, err := client.OpenMedia(t.Context(), http.MethodHead, server.URL, http.Header{"User-Agent": {ua}})
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
		})
	}
}
