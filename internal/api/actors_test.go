package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ppxb/miyabi/internal/actors"
	"github.com/ppxb/miyabi/internal/domain"
)

type actorRebuildStub struct {
	ActorManager
	profiles int
	err      error
}

type actorAvatarStub struct {
	ActorManager
	data  []byte
	err   error
	width int
}

func (stub *actorAvatarStub) FetchAvatar(_ context.Context, _ int, width int) ([]byte, error) {
	stub.width = width
	return stub.data, stub.err
}

func TestActorAvatarCacheHeaders(t *testing.T) {
	for _, test := range []struct {
		name   string
		data   []byte
		err    error
		status int
		cache  string
	}{
		{"image", []byte("avatar bytes"), nil, http.StatusOK, "private, max-age=86400"},
		{"missing", nil, actors.ErrNotFound, http.StatusNotFound, "private, max-age=300"},
	} {
		router := NewRouter(Dependencies{
			Access: NewAccessGateService("", ""),
			Actors: &actorAvatarStub{data: test.data, err: test.err},
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/actors/1/avatar", nil))
		if response.Code != test.status || response.Header().Get("Cache-Control") != test.cache {
			t.Fatalf("%s: status=%d cache=%q body=%s", test.name, response.Code, response.Header().Get("Cache-Control"), response.Body)
		}
	}
}

func TestActorAvatarWidthVariants(t *testing.T) {
	for _, test := range []struct {
		query  string
		width  int
		status int
	}{
		{"", 0, http.StatusOK},
		{"?w=128", 128, http.StatusOK},
		{"?w=256", 256, http.StatusOK},
		{"?w=64", 0, http.StatusBadRequest},
		{"?w=abc", 0, http.StatusBadRequest},
	} {
		stub := &actorAvatarStub{data: []byte("avatar bytes")}
		router := NewRouter(Dependencies{
			Access: NewAccessGateService("", ""),
			Actors: stub,
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/actors/1/avatar"+test.query, nil))
		if response.Code != test.status {
			t.Fatalf("%q: status=%d body=%s", test.query, response.Code, response.Body)
		}
		if test.status == http.StatusOK && stub.width != test.width {
			t.Fatalf("%q: width=%d, want %d", test.query, stub.width, test.width)
		}
	}
}

func TestActorAvatarETagReturnsNotModified(t *testing.T) {
	stub := &actorAvatarStub{data: []byte("avatar bytes")}
	router := NewRouter(Dependencies{
		Access: NewAccessGateService("", ""),
		Actors: stub,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	first := httptest.NewRecorder()
	router.ServeHTTP(first, httptest.NewRequest(http.MethodGet, "/api/actors/1/avatar", nil))
	etag := first.Header().Get("ETag")
	if first.Code != http.StatusOK || etag == "" || first.Body.Len() == 0 {
		t.Fatalf("first response: status=%d etag=%q body=%q", first.Code, etag, first.Body.String())
	}
	for _, header := range []string{etag, "W/" + etag, `"other", ` + etag, "*"} {
		request := httptest.NewRequest(http.MethodGet, "/api/actors/1/avatar", nil)
		request.Header.Set("If-None-Match", header)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != http.StatusNotModified || response.Body.Len() != 0 {
			t.Fatalf("If-None-Match %q: status=%d body=%q", header, response.Code, response.Body.String())
		}
	}
	request := httptest.NewRequest(http.MethodGet, "/api/actors/1/avatar", nil)
	request.Header.Add("If-None-Match", `"other"`)
	request.Header.Add("If-None-Match", etag)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusNotModified {
		t.Fatalf("multi-line If-None-Match: status=%d", response.Code)
	}

	request = httptest.NewRequest(http.MethodGet, "/api/actors/1/avatar", nil)
	request.Header.Set("If-None-Match", `"other"`)
	response = httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("non-matching ETag: status=%d", response.Code)
	}
}

func (stub *actorRebuildStub) RebuildIdentities(context.Context) (int, error) {
	return stub.profiles, stub.err
}

func TestActorRebuildIdentityEndpoint(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
		want int
	}{
		{"success", nil, http.StatusOK},
		{"failure", domain.E(domain.KindConflict, "重建失败", nil), http.StatusConflict},
	} {
		router := NewRouter(Dependencies{
			Access: NewAccessGateService("", ""),
			Actors: &actorRebuildStub{profiles: 3, err: test.err},
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/actors/rebuild", nil))
		if response.Code != test.want {
			t.Fatalf("%s: status=%d body=%s", test.name, response.Code, response.Body)
		}
		if test.err == nil && !strings.Contains(response.Body.String(), `"profiles":3`) {
			t.Fatalf("%s: body=%s", test.name, response.Body)
		}
	}
}
