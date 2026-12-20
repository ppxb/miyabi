package emby

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/database"
)

func TestWarmMissingProbesOnlyMissingExportedSTRMItems(t *testing.T) {
	var mu sync.Mutex
	var probed []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != "key" {
			t.Errorf("missing API token on %s %s", r.Method, r.URL.Path)
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/Users":
			fmt.Fprint(w, `[{"Id":"normal"},{"Id":"user-1","Policy":{"IsAdministrator":true}}]`)
		case r.Method == http.MethodGet && r.URL.Path == "/Users/user-1/Items":
			query := r.URL.Query()
			if query.Get("Recursive") != "true" || query.Get("IncludeItemTypes") != "Movie" || query.Get("Fields") != "Path,MediaStreams" {
				t.Errorf("unexpected item query: %s", r.URL.RawQuery)
			}
			fmt.Fprint(w, `{"TotalRecordCount":6,"Items":[
				{"Id":"10","Path":"/media/miyabi/A/A.strm","MediaStreams":[]},
				{"Id":"11","Path":"/media/miyabi/B/B.strm","MediaStreams":[{"Type":"Video"}]},
				{"Id":"12","Path":"/media/miyabi/C/C.nfo","MediaStreams":[]},
				{"Id":"13","Path":"/other/D/D.strm","MediaStreams":[]},
				{"Id":"14","Path":"/media/miyabi/E/E.strm"},
				{"Id":"15","Path":"/media/miyabi/F/F.strm","MediaStreams":[]}
			]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/Items/14/PlaybackInfo":
			mu.Lock()
			probed = append(probed, "14")
			mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
		case r.Method == http.MethodPost && (r.URL.Path == "/Items/10/PlaybackInfo" || r.URL.Path == "/Items/15/PlaybackInfo"):
			itemID := r.URL.Path[len("/Items/") : len(r.URL.Path)-len("/PlaybackInfo")]
			mu.Lock()
			probed = append(probed, itemID)
			mu.Unlock()
			query := r.URL.Query()
			if query.Get("UserId") != "user-1" || query.Get("IsPlayback") != "true" || query.Get("AutoOpenLiveStream") != "true" {
				t.Errorf("unexpected playback query: %s", r.URL.RawQuery)
			}
			fmt.Fprint(w, `{"MediaSources":[]}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	s := &Service{
		cfg:    Config{Enabled: true, ServerURL: server.URL, APIKey: "key", MediaPath: "/media/miyabi", LocalDir: t.TempDir(), WarmMedia: true},
		client: newEmbyClient(),
	}
	s.warmMissing(t.Context())
	if len(probed) != 3 || probed[0] != "10" || probed[1] != "14" || probed[2] != "15" {
		t.Fatalf("probed items = %v, want [10 14 15]", probed)
	}
}

func TestWarmItemsPaginates(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/Users/user-1/Items" {
			t.Errorf("unexpected path %s", r.URL.Path)
			return
		}
		start := r.URL.Query().Get("StartIndex")
		switch start {
		case "0":
			fmt.Fprint(w, `{"TotalRecordCount":201,"Items":[`)
			for i := 0; i < 200; i++ {
				if i > 0 {
					fmt.Fprint(w, ",")
				}
				fmt.Fprintf(w, `{"Id":"%d","Path":"/media/miyabi/A/%d.strm"}`, i, i)
			}
			fmt.Fprint(w, `]}`)
		case "200":
			fmt.Fprint(w, `{"TotalRecordCount":201,"Items":[{"Id":"200","Path":"/media/miyabi/A/200.strm"}]}`)
		default:
			t.Errorf("unexpected StartIndex %s", start)
		}
	}))
	defer server.Close()
	client := newEmbyClient()
	items, err := client.warmItems(t.Context(), Config{ServerURL: server.URL, APIKey: "key"}, "user-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 201 || items[200].ID != "200" {
		t.Fatalf("items = %d, last=%+v", len(items), items[len(items)-1])
	}
}

func TestWarmItemsContinuesShortPagesWithTotal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("StartIndex") {
		case "0":
			fmt.Fprint(w, `{"TotalRecordCount":2,"Items":[{"Id":"0","Path":"/m/0.strm"}]}`)
		case "1":
			fmt.Fprint(w, `{"TotalRecordCount":2,"Items":[{"Id":"1","Path":"/m/1.strm"}]}`)
		default:
			t.Errorf("unexpected StartIndex %s", r.URL.Query().Get("StartIndex"))
		}
	}))
	defer server.Close()
	client := newEmbyClient()
	items, err := client.warmItems(t.Context(), Config{ServerURL: server.URL, APIKey: "key"}, "user-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[1].ID != "1" {
		t.Fatalf("items = %+v", items)
	}
}

func TestWarmCandidatesPathFiltering(t *testing.T) {
	items := []warmItem{
		{ID: "10", Path: `C:\Media\Miyabi\A\A.STRM`},
		{ID: "11", Path: "c:/media/miyabi/B/B.strm"},
		{ID: "12", Path: "/media/miyabi2/C/C.strm"},
		{ID: "13", Path: "/media/miyabi/D/D.nfo"},
		{ID: "14", Path: "/media/miyabi/E/E.strm", MediaStreams: []json.RawMessage{{}}},
		{ID: "15", Path: "/media/miyabi/F/F.strm"},
		{ID: "", Path: "/media/miyabi/G/G.strm"},
	}
	got := warmCandidates(items, `C:\Media\Miyabi`)
	if len(got) != 2 || got[0].ID != "10" || got[1].ID != "11" {
		t.Fatalf("candidates = %+v", got)
	}
	got = warmCandidates(items, "/media/miyabi")
	if len(got) != 1 || got[0].ID != "15" {
		t.Fatalf("candidates = %+v", got)
	}
	if len(warmCandidates(items, "")) != 0 {
		t.Fatal("empty media path must not warm unscoped items")
	}
}

func TestWarmMissingUsesLocalDirFallback(t *testing.T) {
	var probes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Users":
			fmt.Fprint(w, `[{"Id":"user-1","Policy":{"IsAdministrator":true}}]`)
		case "/Users/user-1/Items":
			fmt.Fprint(w, `{"TotalRecordCount":1,"Items":[{"Id":"10","Path":"/emby-root/A/A.strm"}]}`)
		case "/Items/10/PlaybackInfo":
			probes.Add(1)
			fmt.Fprint(w, `{"MediaSources":[]}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	s := &Service{
		cfg:    Config{Enabled: true, ServerURL: server.URL, APIKey: "key", LocalDir: "/emby-root", WarmMedia: true},
		client: newEmbyClient(),
	}
	s.warmMissing(t.Context())
	if got := probes.Load(); got != 1 {
		t.Fatalf("probes = %d, want 1", got)
	}
}

func TestWarmMissingStopsWhenCanceled(t *testing.T) {
	started := make(chan struct{})
	var once sync.Once
	var probes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Users":
			fmt.Fprint(w, `[{"Id":"user-1","Policy":{"IsAdministrator":true}}]`)
		case "/Users/user-1/Items":
			fmt.Fprint(w, `{"TotalRecordCount":2,"Items":[{"Id":"10","Path":"/media/A.strm"},{"Id":"11","Path":"/media/B.strm"}]}`)
		case "/Items/10/PlaybackInfo":
			probes.Add(1)
			once.Do(func() { close(started) })
			<-r.Context().Done()
		default:
			probes.Add(1)
			fmt.Fprint(w, `{"MediaSources":[]}`)
		}
	}))
	defer server.Close()
	s := &Service{
		cfg:    Config{Enabled: true, ServerURL: server.URL, APIKey: "key", MediaPath: "/media", WarmMedia: true},
		client: newEmbyClient(),
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.warmMissing(context.Background())
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("probe did not start")
	}
	s.cancelWarm()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("warmup did not stop after cancel")
	}
	if got := probes.Load(); got != 1 {
		t.Fatalf("probes = %d, want 1", got)
	}
}

func TestNotificationSuccessRequestsWarmup(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		warmMedia bool
		wantWake  bool
	}{
		{name: "success", status: http.StatusNoContent, warmMedia: true, wantWake: true},
		{name: "failure", status: http.StatusServiceUnavailable, warmMedia: true, wantWake: false},
		{name: "warm disabled", status: http.StatusNoContent, warmMedia: false, wantWake: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/Library/Media/Updated" {
					w.WriteHeader(tc.status)
					return
				}
				w.WriteHeader(http.StatusNotFound)
			}))
			defer server.Close()
			store, err := database.Open(t.Context(), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			localDir := t.TempDir()
			ctx, cancel := context.WithCancel(context.Background())
			s := &Service{
				db:                store.Client,
				cfg:               Config{Enabled: true, ServerURL: server.URL, APIKey: "key", LocalDir: localDir, WarmMedia: tc.warmMedia},
				client:            newEmbyClient(),
				ctx:               ctx,
				cancel:            cancel,
				wakeNotifications: make(chan struct{}, 1),
				wakeWarm:          make(chan struct{}, 1),
			}
			s.actors = newActorSync(store.Client, s.client, s.currentConfig, nil, nil, nil)
			t.Cleanup(s.Close)
			if err := s.NotifyUpdated(t.Context(), filepath.Join(localDir, "ABC-123")); err != nil {
				t.Fatal(err)
			}
			s.flushNotifications(t.Context())
			select {
			case <-s.wakeWarm:
				if !tc.wantWake {
					t.Fatal("warmup requested when not expected")
				}
			default:
				if tc.wantWake {
					t.Fatal("warmup not requested after successful notification")
				}
			}
		})
	}
}

func TestWarmMissingSkipsWhenDisabledOrWarmOff(t *testing.T) {
	for _, tc := range []struct {
		name    string
		enabled bool
		warm    bool
	}{
		{name: "server disabled", enabled: false, warm: true},
		{name: "warmup disabled", enabled: true, warm: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var called atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				called.Store(true)
			}))
			defer server.Close()
			s := &Service{
				cfg:    Config{Enabled: tc.enabled, ServerURL: server.URL, APIKey: "key", WarmMedia: tc.warm},
				client: newEmbyClient(),
			}
			s.warmMissing(t.Context())
			if called.Load() {
				t.Fatal("skipped warmup still sent requests")
			}
		})
	}
}
