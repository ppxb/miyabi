package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
)

type actorRebuildStub struct {
	ActorManager
	profiles int
	err      error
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
