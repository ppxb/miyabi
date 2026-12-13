package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/monitor"
	"github.com/ppxb/miyabi/internal/tasks"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ppxb/miyabi/internal/ent/task"
	"golang.org/x/sync/singleflight"
)

// sseTaskStub is a TaskManager whose snapshot and revisions change when the
// test publishes an update, mirroring TaskService's coalesced notifications.
type sseTaskStub struct {
	TaskManager
	mu          sync.Mutex
	updates     chan struct{}
	revisions   tasks.TaskRevisions
	progress    int
	unsubscribe chan struct{}
}

func newSSETaskStub() *sseTaskStub {
	return &sseTaskStub{updates: make(chan struct{}, 1), unsubscribe: make(chan struct{}, 1)}
}

func (stub *sseTaskStub) Subscribe() (<-chan struct{}, func()) {
	return stub.updates, func() {
		select {
		case stub.unsubscribe <- struct{}{}:
		default:
		}
	}
}

func (stub *sseTaskStub) List(context.Context) ([]domain.TaskInfo, error) {
	stub.mu.Lock()
	defer stub.mu.Unlock()
	return []domain.TaskInfo{{ID: 1, Type: "scan", Status: string(task.StatusRunning), Progress: stub.progress,
		Scan: domain.ScanProgress{Stage: "scanning"}}}, nil
}

func (stub *sseTaskStub) Revisions() tasks.TaskRevisions {
	stub.mu.Lock()
	defer stub.mu.Unlock()
	return stub.revisions
}

func (stub *sseTaskStub) Instance() string { return "sse-test" }

func (stub *sseTaskStub) publish(progress int) {
	stub.mu.Lock()
	stub.progress = progress
	stub.revisions.Library++
	stub.mu.Unlock()
	select {
	case stub.updates <- struct{}{}:
	default:
	}
}

func (stub *sseTaskStub) publishSubscriptions() {
	stub.mu.Lock()
	stub.revisions.Subscriptions++
	stub.mu.Unlock()
	select {
	case stub.updates <- struct{}{}:
	default:
	}
}

type sseSubscriptionStub struct {
	SubscriptionManager
	mu      sync.Mutex
	targets []monitor.TargetItem
	calls   int
}

func (stub *sseSubscriptionStub) Targets(context.Context, string) ([]monitor.TargetItem, error) {
	stub.mu.Lock()
	stub.calls++
	stub.mu.Unlock()
	return stub.targets, nil
}

func (stub *sseSubscriptionStub) callCount() int {
	stub.mu.Lock()
	defer stub.mu.Unlock()
	return stub.calls
}

type sseEvent struct {
	name string
	data string
}

// readEvent parses one server-sent event; gin writes "event:" then "data:".
func readEvent(t *testing.T, reader *bufio.Reader) sseEvent {
	t.Helper()
	var event sseEvent
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read SSE stream: %v", err)
		}
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "":
			if event.name != "" {
				return event
			}
		case strings.HasPrefix(line, "event:"):
			event.name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			event.data += strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		}
	}
}

func TestTaskEventsStreamsSnapshotsAndRevisionsUntilTheClientLeaves(t *testing.T) {
	stub := newSSETaskStub()
	gate := NewAccessGateService("password", "secret")
	token, _, err := gate.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	subscriptions := &sseSubscriptionStub{targets: []monitor.TargetItem{{ID: 9, Kind: "actor", TargetID: "actor-9", Status: "active"}}}
	server := httptest.NewServer(NewRouter(Dependencies{
		Access:  gate,
		Tasks:   stub,
		Monitor: subscriptions,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/tasks/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.AddCookie(&http.Cookie{Name: cookieAuthToken, Value: token})
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("response = %d %s", response.StatusCode, response.Header.Get("Content-Type"))
	}
	if cacheControl := response.Header.Get("Cache-Control"); !strings.Contains(cacheControl, "no-cache") {
		t.Fatalf("Cache-Control = %q", cacheControl)
	}
	reader := bufio.NewReader(response.Body)

	expectSnapshot := func(progress int, revision uint64) {
		t.Helper()
		event := readEvent(t, reader)
		if event.name != "tasks" {
			t.Fatalf("event = %+v, want tasks", event)
		}
		var infos []domain.TaskInfo
		if err := json.Unmarshal([]byte(event.data), &infos); err != nil || len(infos) != 1 || infos[0].Progress != progress {
			t.Fatalf("tasks payload = %s (%v), want progress %d", event.data, err, progress)
		}
		changes := readEvent(t, reader)
		if changes.name != "changes" {
			t.Fatalf("event = %+v, want changes", changes)
		}
		var payload struct {
			tasks.TaskRevisions
			Instance            string               `json:"instance"`
			SubscriptionTargets []monitor.TargetItem `json:"subscription_targets"`
		}
		if err := json.Unmarshal([]byte(changes.data), &payload); err != nil || payload.Library != revision || payload.Instance != "sse-test" {
			t.Fatalf("changes payload = %s (%v), want library revision %d and instance sse-test", changes.data, err, revision)
		}
		if revision == 0 && (len(payload.SubscriptionTargets) != 1 || payload.SubscriptionTargets[0].TargetID != "actor-9") {
			t.Fatalf("initial changes payload = %s, want actor subscription targets", changes.data)
		}
	}
	// The stream opens with a snapshot even when nothing changed yet.
	expectSnapshot(0, 0)
	if subscriptions.callCount() != 1 {
		t.Fatalf("initial targets calls = %d, want 1", subscriptions.callCount())
	}
	stub.publishSubscriptions()
	expectSnapshot(0, 0)
	if subscriptions.callCount() != 2 {
		t.Fatalf("subscription targets calls = %d, want 2", subscriptions.callCount())
	}
	stub.publish(40)
	expectSnapshot(40, 1)
	if subscriptions.callCount() != 2 {
		t.Fatalf("library targets calls = %d, want 2", subscriptions.callCount())
	}
	sentAt := time.Now()
	// Coalesced notifications: two publishes within one interval yield one
	// fresh snapshot, never a stale intermediate one.
	stub.publish(60)
	stub.publish(80)
	expectSnapshot(80, 3)
	if gap := time.Since(sentAt); gap < taskEventInterval/2 {
		t.Fatalf("snapshots %v apart, want about %v", gap, taskEventInterval)
	}

	cancel()
	select {
	case <-stub.unsubscribe:
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not unsubscribe after the client left")
	}
}

func TestTaskEventsFailsBeforeStreamingWhenSnapshotIsUnavailable(t *testing.T) {
	stub := &sseFailingTasks{}
	router := NewRouter(Dependencies{Access: NewAccessGateService("", ""), Tasks: stub, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/tasks/events", nil))
	if response.Code != http.StatusInternalServerError || !strings.Contains(response.Body.String(), "内部服务错误") {
		t.Fatalf("response = %d %s", response.Code, response.Body)
	}
	if !stub.unsubscribed {
		t.Fatal("subscription leaked after the initial snapshot failed")
	}
}

type sseFailingTasks struct {
	TaskManager
	unsubscribed bool
}

func (stub *sseFailingTasks) Subscribe() (<-chan struct{}, func()) {
	return make(chan struct{}), func() { stub.unsubscribed = true }
}

func (*sseFailingTasks) List(context.Context) ([]domain.TaskInfo, error) {
	return nil, errors.New("database locked")
}

func (*sseFailingTasks) Revisions() tasks.TaskRevisions { return tasks.TaskRevisions{} }

func (*sseFailingTasks) Instance() string { return "" }

type blockedTargets struct {
	SubscriptionManager
	started chan struct{}
	release chan struct{}
}

func (s *blockedTargets) Targets(ctx context.Context, kind string) ([]monitor.TargetItem, error) {
	s.started <- struct{}{}
	select {
	case <-s.release:
		return []monitor.TargetItem{{TargetID: kind}}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestSubscriptionReadSurvivesOneStreamLeaving(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager := &blockedTargets{started: make(chan struct{}, 2), release: make(chan struct{})}
		var reads singleflight.Group
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		first := make(chan []monitor.TargetItem, 1)
		second := make(chan []monitor.TargetItem, 1)
		go func() { first <- loadSubscriptionTargets(ctx, &reads, manager, 1) }()
		<-manager.started
		go func() { second <- loadSubscriptionTargets(t.Context(), &reads, manager, 1) }()
		synctest.Wait()
		cancel()
		if <-first != nil {
			t.Error("canceled stream received targets")
		}
		close(manager.release)
		if got := <-second; len(got) != 1 || len(manager.started) != 0 {
			t.Fatal("concurrent streams did not share the active read")
		}
	})
}

func TestSubscriptionSnapshotRefreshesAfterActorMerge(t *testing.T) {
	var reads singleflight.Group
	manager := &sseSubscriptionStub{}
	for _, id := range []string{"old", "merged"} {
		manager.targets = []monitor.TargetItem{{TargetID: id}}
		got := loadSubscriptionTargets(t.Context(), &reads, manager, 0)
		if len(got) != 1 || got[0].TargetID != id {
			t.Fatalf("stale subscription targets: %v", got)
		}
	}
}

func TestTaskChangesEventEmbedsSubscriptionTargets(t *testing.T) {
	payload := taskChangesEvent(
		tasks.TaskRevisions{Library: 1, Offline: 2, Monitor: 3},
		"sse-test",
		[]monitor.TargetItem{
			{ID: 9, Kind: "actor", TargetID: "actor-9", Status: "active"},
		},
	)
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		tasks.TaskRevisions
		Instance            string               `json:"instance"`
		SubscriptionTargets []monitor.TargetItem `json:"subscription_targets"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Instance != "sse-test" || len(decoded.SubscriptionTargets) != 1 {
		t.Fatalf("changes payload = %s", data)
	}
	if got := decoded.SubscriptionTargets[0]; got.ID != 9 || got.TargetID != "actor-9" {
		t.Fatalf("subscription target = %+v", got)
	}
}
