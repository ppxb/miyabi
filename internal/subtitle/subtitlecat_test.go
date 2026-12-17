package subtitle

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-resty/resty/v2"
)

// Detail pages are fetched together; a failing page must not hide the others,
// and results keep the search order.
func TestSubtitleCatFetchesDetailPagesConcurrently(t *testing.T) {
	var started atomic.Int32
	var serial atomic.Bool
	release := make(chan struct{})
	var once sync.Once
	detail := func(w http.ResponseWriter, r *http.Request) {
		if started.Add(1) == 3 {
			once.Do(func() { close(release) })
		}
		select {
		case <-release:
		case <-time.After(time.Second):
			serial.Store(true)
		}
		if strings.HasSuffix(r.URL.Path, "/1/movie.html") {
			// Finish after entry 3 so completion order differs from search order.
			time.Sleep(50 * time.Millisecond)
		}
		if strings.HasSuffix(r.URL.Path, "/2/movie.html") {
			http.Error(w, "unavailable", http.StatusBadGateway)
			return
		}
		fmt.Fprintf(w, `<div class="sub-single"><img class="flag" alt="zh-CN" /><a class="green-link" href="/download%s.srt">Download</a></div>`, r.URL.Path)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/subs/") {
			detail(w, r)
			return
		}
		fmt.Fprint(w, `<a href="/subs/1/movie.html">SSIS-589 One</a><a href="/subs/2/movie.html">SSIS-589 Two</a><a href="/subs/3/movie.html">SSIS-589 Three</a>`)
	}))
	defer server.Close()

	provider := &SubtitleCatProvider{origin: server.URL, client: resty.New()}
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	candidates, err := provider.Search(t.Context(), "SSIS-589")
	if err != nil {
		t.Fatal(err)
	}
	if serial.Load() {
		t.Fatal("detail pages were fetched serially")
	}
	if started.Load() != 3 {
		t.Fatalf("detail requests = %d, want 3", started.Load())
	}
	want := []string{server.URL + "/download/subs/1/movie.html.srt", server.URL + "/download/subs/3/movie.html.srt"}
	if len(candidates) != len(want) {
		t.Fatalf("candidates = %+v", candidates)
	}
	for i := range want {
		if candidates[i].URL != want[i] {
			t.Fatalf("candidate %d URL = %q, want %q", i, candidates[i].URL, want[i])
		}
	}
	if !strings.Contains(logs.String(), "subtitlecat detail pages partially failed") {
		t.Fatalf("partial detail failure not logged: %q", logs.String())
	}
}

func TestSubtitleCatReportsAllDetailFailures(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/subs/") {
			http.Error(w, "unavailable", http.StatusBadGateway)
			return
		}
		fmt.Fprint(w, `<a href="/subs/1/movie.html">ABP-123 One</a><a href="/subs/2/movie.html">ABP-123 Two</a>`)
	}))
	defer server.Close()
	provider := &SubtitleCatProvider{origin: server.URL, client: resty.New()}
	candidates, err := provider.Search(t.Context(), "ABP-123")
	if err == nil || candidates != nil || !strings.Contains(err.Error(), "subtitlecat detail pages failed") {
		t.Fatalf("candidates=%+v err=%v", candidates, err)
	}
}
