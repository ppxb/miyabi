package api

import (
	"context"
	"encoding/json"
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

type actorDetailStub struct {
	ActorManager
	detail actors.Detail
	calls  int
}

func (stub *actorDetailStub) Detail(context.Context, int) (actors.Detail, error) {
	stub.calls++
	return stub.detail, nil
}

type actorWorksStub struct {
	ActorManager
	page   actors.WorksPage
	id     int
	pageNo int
	limit  int
	filter actors.WorksFilter
	calls  int
}

func (stub *actorWorksStub) Works(_ context.Context, id, page, limit int) (actors.WorksPage, error) {
	return stub.record(id, page, limit, actors.WorksFilterAll)
}

func (stub *actorWorksStub) WorksFiltered(_ context.Context, id, page, limit int, filter actors.WorksFilter) (actors.WorksPage, error) {
	return stub.record(id, page, limit, filter)
}

func (stub *actorWorksStub) record(id, page, limit int, filter actors.WorksFilter) (actors.WorksPage, error) {
	stub.calls++
	stub.id, stub.pageNo, stub.limit, stub.filter = id, page, limit, filter
	result := stub.page
	result.Page, result.Limit = page, limit
	return result, nil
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

func TestActorWorksPagination(t *testing.T) {
	for _, test := range []struct {
		name   string
		query  string
		page   int
		limit  int
		filter actors.WorksFilter
		code   int
	}{
		{"defaults", "", 1, 8, actors.WorksFilterAll, http.StatusOK},
		{"explicit", "?page=2&limit=8", 2, 8, actors.WorksFilterAll, http.StatusOK},
		{"in library", "?filter=in_library", 1, 8, actors.WorksFilterInLibrary, http.StatusOK},
		{"not in library", "?filter=not_in_library", 1, 8, actors.WorksFilterNotInLibrary, http.StatusOK},
		{"invalid filter", "?filter=other", 0, 0, "", http.StatusBadRequest},
		{"invalid page", "?page=0", 0, 0, "", http.StatusBadRequest},
		{"page overflow", "?page=9223372036854775807", 0, 0, "", http.StatusBadRequest},
		{"limit too large", "?limit=51", 0, 0, "", http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			stub := &actorWorksStub{page: actors.WorksPage{
				Works:             []actors.Work{{Code: "OFJE-688", Title: "Title", InLibrary: true}},
				Total:             289,
				InLibraryTotal:    12,
				NotInLibraryTotal: 277,
				Syncing:           true,
			}}
			router := NewRouter(Dependencies{
				Access: NewAccessGateService("", ""),
				Actors: stub,
				Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
			})
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/actors/7/works"+test.query, nil))
			if response.Code != test.code {
				t.Fatalf("status = %d body = %s", response.Code, response.Body)
			}
			if test.code != http.StatusOK {
				if stub.calls != 0 {
					t.Fatalf("invalid query called Works %d times", stub.calls)
				}
				return
			}
			if stub.calls != 1 || stub.id != 7 || stub.pageNo != test.page || stub.limit != test.limit || stub.filter != test.filter {
				t.Fatalf("works args = calls:%d id:%d page:%d limit:%d filter:%q", stub.calls, stub.id, stub.pageNo, stub.limit, stub.filter)
			}
			var body struct {
				Works []struct {
					Code      string `json:"code"`
					InLibrary bool   `json:"in_library"`
				} `json:"works"`
				Total             int  `json:"total"`
				InLibraryTotal    int  `json:"in_library_total"`
				NotInLibraryTotal int  `json:"not_in_library_total"`
				Page              int  `json:"page"`
				Limit             int  `json:"limit"`
				Syncing           bool `json:"syncing"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode body: %v (%s)", err, response.Body)
			}
			if body.Total != 289 || body.InLibraryTotal != 12 || body.NotInLibraryTotal != 277 || body.Page != test.page || body.Limit != test.limit || len(body.Works) != 1 || !body.Works[0].InLibrary || !body.Syncing {
				t.Fatalf("works = %+v", body)
			}
		})
	}
}

func TestActorDetailEndpoint(t *testing.T) {
	detail := &actorDetailStub{detail: actors.Detail{Names: []string{"name"}}}
	router := NewRouter(Dependencies{
		Access: NewAccessGateService("", ""),
		Actors: detail,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/actors/7", nil))
	if response.Code != http.StatusOK || detail.calls != 1 {
		t.Fatalf("status = %d calls = %d body = %s", response.Code, detail.calls, response.Body)
	}
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if _, ok := body["films"]; ok {
		t.Fatalf("actor detail still returns films: %v", body)
	}
	if enriched, ok := body["enriched"]; !ok || enriched != false {
		t.Fatalf("enriched field = %v (present=%v), want explicit false", enriched, ok)
	}
}
