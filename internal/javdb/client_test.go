package javdb

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
)

func TestClientRequiresDeviceUUID(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Fatal("missing device UUID accepted")
	}
}

func TestClientBrowseUsesFixedHost(t *testing.T) {
	body := fixtureFile(t, "browse.json")
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_, _ = w.Write(body)
	}))
	defer server.Close()

	previous := apiBaseURL
	apiBaseURL = server.URL
	defer func() { apiBaseURL = previous }()

	client, err := New(Options{
		DeviceUUID: "00000000-0000-4000-8000-000000000000",
		Device:     DeviceCredentials{DeviceID: "device-1", DeviceSecret: "device-secret-1"},
		Timeout:    5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	movies, err := client.Browse(context.Background(), domain.BrowseOptions{
		Main: []string{"m"}, Sort: "update", Order: "desc", Page: 1, Limit: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/api/v1/movies/tags" || len(movies) != 1 || movies[0].Code != "SONE-001" {
		t.Fatalf("path=%q movies=%+v", gotPath, movies)
	}
}
