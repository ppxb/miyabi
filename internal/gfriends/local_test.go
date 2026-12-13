package gfriends

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
)

func TestLocalImagesReadsDiskCacheWithoutDownloading(t *testing.T) {
	dir := t.TempDir()
	tree := `{"Content":{"B":{"Alice.jpg":"b.jpg"},"A":{"Alice.jpg":"a.jpg","alice.png":"a.jpg"}}}`
	if err := os.WriteFile(filepath.Join(dir, "gfriends_tree.json"), []byte(tree), 0o644); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	client := New(dir, &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		requests.Add(1)
		return nil, http.ErrHandlerTimeout
	})})

	got := client.LocalImages("Alice")
	want := []string{"Content/A/a.jpg", "Content/B/b.jpg"}
	if !slices.Equal(got, want) {
		t.Fatalf("LocalImages = %v, want %v", got, want)
	}
	got[0] = "mutated"
	if again := client.LocalImages("Alice"); !slices.Equal(again, want) {
		t.Fatalf("LocalImages leaked the shared index slice: %v", again)
	}
	if requests.Load() != 0 {
		t.Fatalf("LocalImages made %d network requests", requests.Load())
	}
}

func TestLocalImagesWithoutIndexReturnsNothing(t *testing.T) {
	var requests atomic.Int32
	client := New(t.TempDir(), &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		requests.Add(1)
		return nil, http.ErrHandlerTimeout
	})})
	if got := client.LocalImages("Alice"); len(got) != 0 {
		t.Fatalf("LocalImages = %v, want none", got)
	}
	if requests.Load() != 0 {
		t.Fatalf("LocalImages made %d network requests", requests.Load())
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
