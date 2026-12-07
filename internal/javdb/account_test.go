package javdb

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/netx"
)

type authRetryTransport struct {
	calls   int
	success []byte
}

func (t *authRetryTransport) getJSON(_ context.Context, _ string, _ url.Values, destination any) error {
	t.calls++
	if t.calls == 1 {
		return decodeEnvelope([]byte(`{"success":0,"action":"JWTVerificationError","message":"login required"}`), destination)
	}
	return decodeEnvelope(t.success, destination)
}

func (*authRetryTransport) closeIdleConnections() {}

func TestTransportAddsBearerToken(t *testing.T) {
	transport := &transport{host: "https://api.example", deviceUUID: "device"}
	request, err := transport.newRequest(withAuthToken(context.Background(), "tok-123"), "/api/v1/startup", nil, 1700000000)
	if err != nil {
		t.Fatal(err)
	}
	if got := request.Header.Get("authorization"); got != "Bearer tok-123" {
		t.Fatalf("authorization = %q", got)
	}

	anonymous, err := transport.newRequest(context.Background(), "/api/v1/startup", nil, 1700000000)
	if err != nil {
		t.Fatal(err)
	}
	if got := anonymous.Header.Get("authorization"); got != "" {
		t.Fatalf("anonymous authorization = %q", got)
	}
}

func TestBrowseRefreshesRejectedToken(t *testing.T) {
	var credentials string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/sessions" {
			http.NotFound(w, r)
			return
		}
		_ = r.ParseForm()
		credentials = r.PostForm.Get("username") + ":" + r.PostForm.Get("password")
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"success":1,"data":{"token":"tok-abc","user":{"id":42,"name":"tester"}}}`))
	}))
	defer server.Close()

	previousBase := webBaseURL
	webBaseURL = server.URL
	defer func() { webBaseURL = previousBase }()

	fingerprint, err := netx.NewProxiedFingerprintClient(nil, netx.FingerprintOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer fingerprint.Close()

	transport := &authRetryTransport{success: fixtureFile(t, "browse.json")}
	client := clientWithTransport(transport)
	client.fingerprint = fingerprint
	client.deviceUUID = "00000000-0000-4000-8000-000000000000"
	client.SetCredentials("user1", "pass1")
	client.authMu.Lock()
	client.token = "stale-token"
	client.authMu.Unlock()

	movies, err := client.Browse(context.Background(), domain.BrowseOptions{
		UseAccount: true, Main: []string{"m"}, Sort: "update", Order: "desc", Page: 1, Limit: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(movies) != 1 || movies[0].Code != "SONE-001" {
		t.Fatalf("movies = %#v", movies)
	}
	if credentials != "user1:pass1" {
		t.Fatalf("login credentials = %q", credentials)
	}
	if transport.calls != 2 {
		t.Fatalf("API calls = %d, want 2", transport.calls)
	}
	if token := client.accessToken(); token != "tok-abc" {
		t.Fatalf("token = %q", token)
	}
}

func TestTagsParsesTaxonomy(t *testing.T) {
	transport := &fixtureTransport{responses: map[string][]byte{
		"/api/v2/tags": fixtureFile(t, "tags_zh.json"),
	}}
	client := clientWithTransport(transport)

	categories, err := client.Tags(context.Background(), domain.ZoneCensored)
	if err != nil {
		t.Fatal(err)
	}
	if len(categories) != 1 || categories[0].ID != "category-1" || len(categories[0].Tags) != 2 {
		t.Fatalf("categories = %#v", categories)
	}
	if categories[0].Tags[0].Name != "高挑" {
		t.Fatalf("first tag = %#v", categories[0].Tags[0])
	}
	if categories[0].Tags[1].Name != "纖細" {
		t.Fatalf("second tag = %#v", categories[0].Tags[1])
	}
}

func TestEntityBrowseDoesNotLogin(t *testing.T) {
	transport := &fixtureTransport{responses: map[string][]byte{
		"/api/v1/movies/tags": fixtureFile(t, "browse.json"),
	}}
	client := clientWithTransport(transport)
	client.SetCredentials("user", "pass")

	if _, err := client.Browse(context.Background(), domain.BrowseOptions{
		EntityType: domain.EntityActor, EntityID: "actor-1",
		Sort: "release", Order: "desc", Page: 1, Limit: 20,
	}); err != nil {
		t.Fatalf("entity browse should not require login: %v", err)
	}
}

func TestLoginInfoParsesUser(t *testing.T) {
	info := loginInfo("fallback", json.RawMessage(`{"id":42,"name":"tester"}`))
	if info.UserID != "42" || info.Username != "tester" {
		t.Fatalf("info = %#v", info)
	}
	if empty := loginInfo("fallback", nil); empty.Username != "fallback" || empty.UserID != "" {
		t.Fatalf("empty info = %#v", empty)
	}
}
