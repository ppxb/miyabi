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
	data []byte
	err  error
}

func (stub *actorAvatarStub) FetchAvatar(context.Context, int) ([]byte, error) {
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
