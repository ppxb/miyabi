package emby

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/ent"
)

// Exercise individual worker passes without a timer racing the test.
func notificationService(t *testing.T, db *ent.Client, cfg Config) *Service {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{db: db, cfg: cfg, client: newEmbyClient(), ctx: ctx, cancel: cancel, wakeNotifications: make(chan struct{}, 1)}
	s.actors = newActorSync(db, s.client, s.currentConfig, nil, nil, nil)
	t.Cleanup(s.Close)
	return s
}

func TestNotificationsPersistFailureBackoffAndRecoverAfterRestart(t *testing.T) {
	var calls atomic.Int32
	var healthy atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/Library/Media/Updated" {
			calls.Add(1)
			if !healthy.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	dir := t.TempDir()
	store, err := database.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Enabled: true, ServerURL: server.URL, APIKey: "key", LocalDir: t.TempDir()}
	s := notificationService(t, store.Client, cfg)
	for _, path := range []string{"A", "A", "B"} {
		if err := s.NotifyUpdated(t.Context(), filepath.Join(cfg.LocalDir, path)); err != nil {
			t.Fatal(err)
		}
	}
	if count := store.Client.EmbyNotification.Query().CountX(t.Context()); count != 2 {
		t.Fatalf("deduplicated count = %d", count)
	}
	s.flushNotifications(t.Context())
	for _, row := range store.Client.EmbyNotification.Query().AllX(t.Context()) {
		if row.Attempts != 1 || row.LastError == "" || time.Until(row.NextAttemptAt) <= 0 {
			t.Fatalf("missing failure/backoff: %+v", row)
		}
	}
	s.flushNotifications(t.Context())
	if calls.Load() != 1 {
		t.Fatal("retried before backoff elapsed")
	}
	s.Close()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = database.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if count := store.Client.EmbyNotification.Query().CountX(t.Context()); count != 2 {
		t.Fatalf("restart lost pending updates: %d", count)
	}
	resumed, err := NewService(t.Context(), store.Client, cfg, Dependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	healthy.Store(true)
	if err := resumed.RetryPending(t.Context()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for store.Client.EmbyNotification.Query().CountX(t.Context()) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("manual retry did not bypass backoff")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if calls.Load() != 2 {
		t.Fatalf("requests = %d", calls.Load())
	}
	if got := notificationBackoff(100); got != 5*time.Minute {
		t.Fatalf("backoff is unbounded: %s", got)
	}
}

func TestNotificationsOutsideLocalDirAreDropped(t *testing.T) {
	for _, mediaPath := range []string{"", "/media"} {
		t.Run("media path "+mediaPath, func(t *testing.T) {
			var sent []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/Library/Media/Updated" {
					var body mediaUpdateRequest
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					for _, update := range body.Updates {
						sent = append(sent, update.Path)
					}
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer server.Close()
			store, err := database.Open(t.Context(), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			root := t.TempDir()
			cfg := Config{Enabled: true, ServerURL: server.URL, APIKey: "key", MediaPath: mediaPath, LocalDir: filepath.Join(root, "emby")}
			s := notificationService(t, store.Client, cfg)
			outside := filepath.Join(root, "local-source", "ABC-123")
			if err := s.NotifyUpdated(t.Context(), outside); err != nil {
				t.Fatal(err)
			}
			if count := store.Client.EmbyNotification.Query().CountX(t.Context()); count != 0 {
				t.Fatalf("queued a path outside the Emby directory: %d", count)
			}
			// A row queued before the Emby directory moved can never be delivered.
			store.Client.EmbyNotification.Create().SetPath(outside).SetNextAttemptAt(time.Now()).SaveX(t.Context())
			if err := s.NotifyUpdated(t.Context(), filepath.Join(cfg.LocalDir, "ABC-123")); err != nil {
				t.Fatal(err)
			}
			s.flushNotifications(t.Context())
			if count := store.Client.EmbyNotification.Query().CountX(t.Context()); count != 0 {
				t.Fatalf("notifications left in queue: %d", count)
			}
			if len(sent) != 1 || strings.Contains(sent[0], "local-source") {
				t.Fatalf("sent to Emby = %v", sent)
			}
		})
	}
}

// A row written inside a transaction is invisible to the worker until commit,
// so the wake must be deferred to OnCommit instead of firing at enqueue time.
func TestNotifyUpdatedTxWakesAfterCommitOnly(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	localDir := t.TempDir()
	svc := &Service{
		db:                store.Client,
		cfg:               Config{Enabled: true, ServerURL: "http://127.0.0.1:1", APIKey: "key", LocalDir: localDir},
		wakeNotifications: make(chan struct{}, 1),
	}
	path := filepath.Join(localDir, "ABC-123")
	woke := func() bool {
		select {
		case <-svc.wakeNotifications:
			return true
		default:
			return false
		}
	}

	rolledBack, err := store.Client.Tx(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.NotifyUpdatedTx(t.Context(), rolledBack, path); err != nil {
		t.Fatal(err)
	}
	if woke() {
		t.Fatal("woke before commit")
	}
	if err := rolledBack.Rollback(); err != nil {
		t.Fatal(err)
	}
	if woke() {
		t.Fatal("woke after rollback")
	}

	committed, err := store.Client.Tx(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.NotifyUpdatedTx(t.Context(), committed, path); err != nil {
		t.Fatal(err)
	}
	if woke() {
		t.Fatal("woke before commit")
	}
	if err := committed.Commit(); err != nil {
		t.Fatal(err)
	}
	if !woke() {
		t.Fatal("did not wake after commit")
	}
}

func TestNotificationTransactionDeliversAfterCommit(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/Library/Media/Updated" {
			calls.Add(1)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	localDir := t.TempDir()
	svc, err := NewService(t.Context(), store.Client, Config{Enabled: true, ServerURL: server.URL, APIKey: "key", LocalDir: localDir}, Dependencies{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)

	tx, err := store.Client.Tx(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.NotifyUpdatedTx(t.Context(), tx, filepath.Join(localDir, "ABC-123")); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for calls.Load() == 0 || store.Client.EmbyNotification.Query().CountX(t.Context()) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("committed notification not delivered and removed: calls=%d", calls.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A full batch page must wake the worker again so a large backlog drains
// without waiting for the fallback ticker.
func TestNotificationBacklogDrainsWithoutWaitingForFallback(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/Library/Media/Updated" {
			calls.Add(1)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	localDir := t.TempDir()
	svc, err := NewService(t.Context(), store.Client, Config{Enabled: true, ServerURL: server.URL, APIKey: "key", LocalDir: localDir}, Dependencies{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)

	for i := 0; i < notificationPageSize+10; i++ {
		store.Client.EmbyNotification.Create().SetPath(filepath.Join(localDir, fmt.Sprintf("ABC-%03d", i))).
			SetNextAttemptAt(time.Now()).ExecX(t.Context())
	}
	if err := svc.RetryPending(t.Context()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		remaining := store.Client.EmbyNotification.Query().CountX(t.Context())
		if remaining == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("backlog not drained: %d left", remaining)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if calls.Load() == 0 {
		t.Fatal("no notification sent")
	}
}

func TestNotificationTransactionsAndConcurrentUpdates(t *testing.T) {
	for _, manual := range []bool{false, true} {
		for _, success := range []bool{true, false} {
			t.Run(map[bool]string{true: "old success", false: "old failure"}[success]+map[bool]string{false: " new update", true: " manual retry"}[manual], func(t *testing.T) {
				started, release := make(chan struct{}), make(chan struct{})
				var calls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/Library/Media/Updated" && calls.Add(1) == 1 {
						close(started)
						<-release
						if !success {
							w.WriteHeader(http.StatusServiceUnavailable)
							return
						}
					}
					w.WriteHeader(http.StatusNoContent)
				}))
				defer server.Close()
				store, err := database.Open(t.Context(), t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = store.Close() })
				path := t.TempDir()
				s := notificationService(t, store.Client, Config{Enabled: true, ServerURL: server.URL, APIKey: "key", LocalDir: path})
				tx, err := store.Client.Tx(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if err := s.NotifyUpdatedTx(t.Context(), tx, path); err != nil {
					t.Fatal(err)
				}
				if err := tx.Rollback(); err != nil {
					t.Fatal(err)
				}
				if store.Client.EmbyNotification.Query().CountX(t.Context()) != 0 {
					t.Fatal("rolled back scan left a notification")
				}
				if err := ent.WithTx(t.Context(), store.Client, func(tx *ent.Tx) error { return s.NotifyUpdatedTx(t.Context(), tx, path) }); err != nil {
					t.Fatal(err)
				}
				finished := make(chan struct{})
				go func() { defer close(finished); s.flushNotifications(t.Context()) }()
				<-started
				if manual {
					err = s.RetryPending(t.Context())
				} else {
					err = s.NotifyUpdated(t.Context(), path)
				}
				if err != nil {
					close(release)
					t.Fatal(err)
				}
				close(release)
				<-finished
				if manual && success {
					if count := store.Client.EmbyNotification.Query().CountX(t.Context()); count != 0 {
						t.Fatalf("manual retry resurrected a delivered notification: %d", count)
					}
					if calls.Load() != 1 {
						t.Fatalf("manual retry duplicated delivery: requests=%d", calls.Load())
					}
					return
				}
				row := store.Client.EmbyNotification.Query().OnlyX(t.Context())
				if manual {
					if row.Revision != 1 || row.Attempts != 1 || row.LastError == "" || !row.NextAttemptAt.After(time.Now()) {
						t.Fatalf("in-flight failure was not recorded: %+v", row)
					}
					if err := s.RetryPending(t.Context()); err != nil {
						t.Fatal(err)
					}
				} else if row.Revision != 2 || row.Attempts != 0 || row.LastError != "" {
					t.Fatalf("old request overwrote newer update: %+v", row)
				}
				s.flushNotifications(t.Context())
				if store.Client.EmbyNotification.Query().CountX(t.Context()) != 0 {
					t.Fatal("latest update was not delivered")
				}
			})
		}
	}
}

func TestRetryPendingKeepsRevisionAndBypassesBackoff(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	s := notificationService(t, store.Client, Config{})
	path := filepath.Join(t.TempDir(), "ABC-123")
	row := store.Client.EmbyNotification.Create().SetPath(path).SetRevision(3).SetAttempts(2).
		SetNextAttemptAt(time.Now().Add(time.Hour)).SetLastError("boom").SaveX(t.Context())
	if err := s.RetryPending(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := store.Client.EmbyNotification.GetX(t.Context(), row.ID)
	if got.Revision != 3 || got.Attempts != 2 || got.LastError != "boom" ||
		got.NextAttemptAt.After(time.Now().Add(time.Second)) {
		t.Fatalf("manual retry changed more than the due time: %+v", got)
	}
	select {
	case <-s.wakeNotifications:
	default:
		t.Fatal("manual retry did not wake the worker")
	}
}

func TestFailedFullPageDefersWithoutWakingWorker(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/Library/Media/Updated" {
			calls.Add(1)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	localDir := t.TempDir()
	s := notificationService(t, store.Client, Config{Enabled: true, ServerURL: server.URL, APIKey: "key", LocalDir: localDir})
	for i := 0; i < notificationPageSize; i++ {
		store.Client.EmbyNotification.Create().
			SetPath(filepath.Join(localDir, fmt.Sprintf("ABC-%03d", i))).
			SetNextAttemptAt(time.Now().Add(-time.Second)).ExecX(t.Context())
	}
	s.flushNotifications(t.Context())
	select {
	case <-s.wakeNotifications:
		t.Fatal("a failed full page woke the worker again")
	default:
	}
	if calls.Load() != 1 {
		t.Fatalf("requests = %d, want one batch", calls.Load())
	}
	for _, row := range store.Client.EmbyNotification.Query().AllX(t.Context()) {
		if row.Attempts != 1 || row.LastError == "" || !row.NextAttemptAt.After(time.Now()) {
			t.Fatalf("failed page missed backoff: %+v", row)
		}
	}
	s.flushNotifications(t.Context())
	if calls.Load() != 1 {
		t.Fatalf("backoff was bypassed: requests=%d", calls.Load())
	}
}
