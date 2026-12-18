package emby

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/embynotification"
	"github.com/ppxb/miyabi/internal/export"
)

func TestTargetsFanOutNotificationsPerServer(t *testing.T) {
	type received struct {
		server string
		path   string
	}
	updates := make(chan received, 4)
	serve := func(name string, wantAuth func(*http.Request) bool) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/Library/Media/Updated" || r.Method != http.MethodPost {
				t.Errorf("%s unexpected request: %s %s", name, r.Method, r.URL.Path)
				http.NotFound(w, r)
				return
			}
			if !wantAuth(r) {
				t.Errorf("%s unexpected auth headers: %v", name, r.Header)
			}
			var body mediaUpdateRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("%s decode: %v", name, err)
			}
			for _, update := range body.Updates {
				updates <- received{server: name, path: update.Path}
			}
			w.WriteHeader(http.StatusNoContent)
		}))
	}
	embyServer := serve("emby", func(r *http.Request) bool {
		return r.Header.Get("X-Emby-Token") == "emby-key" && r.Header.Get("Authorization") == ""
	})
	defer embyServer.Close()
	jellyfinServer := serve("jellyfin", func(r *http.Request) bool {
		return r.Header.Get("Authorization") == `MediaBrowser Token="jellyfin-key"` && r.Header.Get("X-Emby-Token") == ""
	})
	defer jellyfinServer.Close()

	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	localDir := t.TempDir()
	embySvc, err := NewService(t.Context(), store.Client, Config{
		Enabled: true, ServerURL: embyServer.URL, APIKey: "emby-key", LocalDir: localDir, MediaPath: "/emby-media",
	}, Dependencies{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(embySvc.Close)
	jellyfinSvc, err := NewServerService(t.Context(), TypeJellyfin, store.Client, Config{
		Enabled: true, ServerURL: jellyfinServer.URL, APIKey: "jellyfin-key", LocalDir: localDir, MediaPath: "/jellyfin-media",
	}, Dependencies{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(jellyfinSvc.Close)
	targets := NewTargets(embySvc, jellyfinSvc)
	path := filepath.Join(localDir, "ABC", "ABC-123")
	if err := ent.WithTx(t.Context(), store.Client, func(tx *ent.Tx) error {
		return targets.NotifyUpdatedTx(t.Context(), tx, path)
	}); err != nil {
		t.Fatal(err)
	}
	got := make(map[string]string, 2)
	timeout := time.After(5 * time.Second)
	for len(got) < 2 {
		select {
		case update := <-updates:
			got[update.server] = update.path
		case <-timeout:
			t.Fatal("timed out waiting for media server notifications")
		}
	}
	if got["emby"] != "/emby-media/ABC/ABC-123" || got["jellyfin"] != "/jellyfin-media/ABC/ABC-123" {
		t.Fatalf("translated paths = %+v", got)
	}
	deadline := time.Now().Add(3 * time.Second)
	for store.Client.EmbyNotification.Query().CountX(t.Context()) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("delivered notifications were not cleared")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTargetsNotificationFailureIsIsolated(t *testing.T) {
	var healthyCalls atomic.Int32
	healthyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		healthyCalls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer healthyServer.Close()
	var failing = atomic.Bool{}
	failing.Store(true)
	failingServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failing.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer failingServer.Close()

	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	localDir := t.TempDir()
	embySvc, err := NewService(t.Context(), store.Client, Config{
		Enabled: true, ServerURL: healthyServer.URL, APIKey: "emby-key", LocalDir: localDir,
	}, Dependencies{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(embySvc.Close)
	jellyfinSvc, err := NewServerService(t.Context(), TypeJellyfin, store.Client, Config{
		Enabled: true, ServerURL: failingServer.URL, APIKey: "jellyfin-key", LocalDir: localDir,
	}, Dependencies{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(jellyfinSvc.Close)
	targets := NewTargets(embySvc, jellyfinSvc)
	path := filepath.Join(localDir, "ABC", "ABC-123")
	if err := targets.NotifyUpdated(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for healthyCalls.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("healthy server was not notified")
		}
		time.Sleep(10 * time.Millisecond)
	}
	for time.Now().Before(deadline) {
		rows := store.Client.EmbyNotification.Query().AllX(t.Context())
		if len(rows) == 1 && rows[0].Target == TypeJellyfin && rows[0].LastError != "" && rows[0].Attempts == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	rows := store.Client.EmbyNotification.Query().AllX(t.Context())
	if len(rows) != 1 || rows[0].Target != TypeJellyfin || rows[0].LastError == "" {
		t.Fatalf("failed target queue = %+v", rows)
	}
	if embyPending := store.Client.EmbyNotification.Query().Where(embynotification.TargetEQ(TypeEmby)).CountX(t.Context()); embyPending != 0 {
		t.Fatalf("emby rows = %d", embyPending)
	}
	failing.Store(false)
	if err := targets.RetryPending(t.Context()); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for store.Client.EmbyNotification.Query().CountX(t.Context()) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("retry did not drain failed target")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTargetsKeepLocalDirInSyncAndSettingsSeparate(t *testing.T) {
	ctx := context.Background()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	oldDir, newDir := t.TempDir(), t.TempDir()
	if err := database.SaveSetting(ctx, store.Client, SettingKey, Config{
		Enabled: true, ServerURL: "http://emby.example", APIKey: "emby-key", LocalDir: oldDir,
	}); err != nil {
		t.Fatal(err)
	}
	embySvc, err := NewService(ctx, store.Client, Config{LocalDir: oldDir}, Dependencies{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(embySvc.Close)
	jellyfinSvc, err := NewServerService(ctx, TypeJellyfin, store.Client, Config{LocalDir: oldDir}, Dependencies{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(jellyfinSvc.Close)
	targets := NewTargets(embySvc, jellyfinSvc)
	jfCfg, err := targets.Config(ctx, TypeJellyfin)
	if err != nil || jfCfg.Enabled || jfCfg.ServerURL != "" {
		t.Fatalf("jellyfin config = %+v, err=%v", jfCfg, err)
	}
	if err := targets.UpdateConfig(ctx, TypeJellyfin, Config{
		Enabled: true, ServerURL: "http://jellyfin.example", APIKey: "jellyfin-key",
	}); err != nil {
		t.Fatal(err)
	}
	embyCfg, err := targets.Config(ctx, TypeEmby)
	if err != nil || embyCfg.ServerURL != "http://emby.example" {
		t.Fatalf("emby config changed: %+v, err=%v", embyCfg, err)
	}
	jfCfg, err = targets.Config(ctx, TypeJellyfin)
	if err != nil || jfCfg.ServerURL != "http://jellyfin.example" {
		t.Fatalf("jellyfin config = %+v, err=%v", jfCfg, err)
	}
	if err := targets.UpdateConfig(ctx, TypeEmby, Config{
		Enabled: true, ServerURL: "http://emby.example", APIKey: "emby-key", LocalDir: newDir,
	}); err != nil {
		t.Fatal(err)
	}
	if got := jellyfinSvc.currentConfig().LocalDir; got != newDir {
		t.Fatalf("jellyfin local dir = %q, want %q", got, newDir)
	}
	if err := targets.UpdateConfig(ctx, TypeJellyfin, Config{
		Enabled: true, ServerURL: "http://jellyfin.example", APIKey: "jellyfin-key", LocalDir: t.TempDir(),
	}); err != nil {
		t.Fatal(err)
	}
	if got := jellyfinSvc.currentConfig().LocalDir; got != newDir {
		t.Fatalf("jellyfin accepted its own local dir: %q", got)
	}
	if got := embySvc.currentConfig().LocalDir; got != newDir {
		t.Fatalf("emby local dir changed by jellyfin update: %q", got)
	}
}

func TestTargetsSyncsLocalDirAfterPostSaveFailure(t *testing.T) {
	ctx := context.Background()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	oldDir, newDir := t.TempDir(), t.TempDir()
	embySvc, err := NewService(ctx, store.Client, Config{LocalDir: oldDir}, Dependencies{
		ScheduleLocalScan: func(context.Context) error { return errors.New("scan busy") },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(embySvc.Close)
	jellyfinSvc, err := NewServerService(ctx, TypeJellyfin, store.Client, Config{LocalDir: oldDir}, Dependencies{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(jellyfinSvc.Close)
	targets := NewTargets(embySvc, jellyfinSvc)
	err = targets.UpdateConfig(ctx, TypeEmby, Config{
		Enabled: true, ServerURL: "http://emby.example", APIKey: "emby-key", LocalDir: newDir,
	})
	if err == nil {
		t.Fatal("expected scan enqueue failure after saving config")
	}
	if got := embySvc.currentConfig().LocalDir; got != newDir {
		t.Fatalf("emby local dir = %q, want %q", got, newDir)
	}
	if got := jellyfinSvc.currentConfig().LocalDir; got != newDir {
		t.Fatalf("jellyfin local dir = %q, want %q", got, newDir)
	}
}

func TestTargetsRewriteNotifiesEveryConfiguredServer(t *testing.T) {
	ctx := context.Background()
	updates := make(chan string, 2)
	jellyfinServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/Library/Media/Updated" || r.Method != http.MethodPost {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var body mediaUpdateRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
		}
		for _, update := range body.Updates {
			updates <- update.Path
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer jellyfinServer.Close()

	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	root := t.TempDir()
	mgr := export.NewManager(export.Config{EmbyDir: root, PublicURL: "http://old.example", STRMToken: "current"})
	// Emby is disabled: the rewrite runs on the primary service and must still
	// notify the other configured target.
	embySvc, err := NewService(ctx, store.Client, Config{LocalDir: root}, Dependencies{ExportManager: mgr})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(embySvc.Close)
	jellyfinSvc, err := NewServerService(ctx, TypeJellyfin, store.Client, Config{
		Enabled: true, ServerURL: jellyfinServer.URL, APIKey: "jellyfin-key", LocalDir: root,
	}, Dependencies{ExportManager: mgr})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(jellyfinSvc.Close)
	targets := NewTargets(embySvc, jellyfinSvc)

	stale := export.STRMContent("http://older.example", "123", "old")
	strmFile := filepath.Join(root, "ABC-123.strm")
	if err := os.WriteFile(strmFile, stale, 0600); err != nil {
		t.Fatal(err)
	}
	effective, err := targets.UpdatePublicURL(ctx, "http://new.example")
	if err != nil || effective != "http://new.example" {
		t.Fatalf("public url = %q, err = %v", effective, err)
	}
	if targets.PublicURL() != "http://new.example" || jellyfinSvc.PublicURL() != "http://new.example" {
		t.Fatalf("public urls: targets=%q jellyfin=%q", targets.PublicURL(), jellyfinSvc.PublicURL())
	}
	select {
	case path := <-updates:
		if path != filepath.Clean(root) {
			t.Fatalf("notified path = %q, want %q", path, filepath.Clean(root))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("jellyfin was not notified after STRM rewrite")
	}
	got, err := os.ReadFile(strmFile)
	if want := export.STRMContent("http://new.example", "123", "current"); err != nil || string(got) != string(want) {
		t.Fatalf("rewritten STRM = %q, err = %v", got, err)
	}
}

func TestTargetsSyncsLocalDirBeforeRewriteNotification(t *testing.T) {
	ctx := context.Background()
	updates := make(chan string, 2)
	embyNotified := make(chan struct{}, 1)
	newServer := func(paths chan string, signal chan struct{}) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/Library/Media/Updated" || r.Method != http.MethodPost {
				t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				http.NotFound(w, r)
				return
			}
			var body mediaUpdateRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode: %v", err)
			}
			for _, update := range body.Updates {
				if paths != nil {
					paths <- update.Path
				}
				if signal != nil {
					select {
					case signal <- struct{}{}:
					default:
					}
				}
			}
			w.WriteHeader(http.StatusNoContent)
		}))
	}
	jellyfinServer := newServer(updates, nil)
	defer jellyfinServer.Close()
	embyServer := newServer(nil, embyNotified)
	defer embyServer.Close()

	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	oldDir, newDir := t.TempDir(), t.TempDir()
	mgr := export.NewManager(export.Config{EmbyDir: oldDir, PublicURL: "http://current.example", STRMToken: "current"})
	// Block the post-save scan hook until the rewrite notification finishes:
	// before the fix the peer LocalDir was only synced after UpdateConfig
	// returned, so Jellyfin deterministically missed the notification.
	embySvc, err := NewService(ctx, store.Client, Config{LocalDir: oldDir}, Dependencies{
		ExportManager: mgr,
		ScheduleLocalScan: func(ctx context.Context) error {
			select {
			case <-embyNotified:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(5 * time.Second):
				return errors.New("rewrite notification was not delivered")
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(embySvc.Close)
	jellyfinSvc, err := NewServerService(ctx, TypeJellyfin, store.Client, Config{
		Enabled: true, ServerURL: jellyfinServer.URL, APIKey: "jellyfin-key", LocalDir: oldDir,
	}, Dependencies{ExportManager: mgr})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(jellyfinSvc.Close)
	targets := NewTargets(embySvc, jellyfinSvc)

	stale := export.STRMContent("http://older.example", "123", "old")
	strmFile := filepath.Join(newDir, "ABC-123.strm")
	if err := os.WriteFile(strmFile, stale, 0600); err != nil {
		t.Fatal(err)
	}
	syncActors := false
	if err := targets.UpdateConfig(ctx, TypeEmby, Config{
		Enabled: true, ServerURL: embyServer.URL, APIKey: "emby-key", LocalDir: newDir, SyncActors: &syncActors,
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case path := <-updates:
		if path != filepath.Clean(newDir) {
			t.Fatalf("notified path = %q, want %q", path, filepath.Clean(newDir))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("jellyfin missed the rewrite notification after local_dir changed")
	}
	got, err := os.ReadFile(strmFile)
	if want := export.STRMContent("http://current.example", "123", "current"); err != nil || string(got) != string(want) {
		t.Fatalf("rewritten STRM = %q, err = %v", got, err)
	}
}
