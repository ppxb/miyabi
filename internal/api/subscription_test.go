package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ppxb/miyabi/internal/ent/subscription"
	"github.com/ppxb/miyabi/internal/monitor"
	"github.com/ppxb/miyabi/internal/settings"
)

type subscriptionStub struct {
	SubscriptionManager
	targetsCalledKind string
	actorFeedID       int
	actorFeedPage     int
	actorFeedLimit    int
	actorFeedCalls    int
	actorFeedItems    []monitor.Item
	actorFeedTotal    int
	addedActor        string
}

func (s *subscriptionStub) Targets(_ context.Context, kind string) ([]monitor.TargetItem, error) {
	s.targetsCalledKind = kind
	return []monitor.TargetItem{
		{ID: 1, Kind: "movie", TargetID: "m1", Status: subscription.StatusWaiting},
		{ID: 2, Kind: "actor", TargetID: "a1", Status: subscription.StatusActive},
	}, nil
}

func (s *subscriptionStub) ActorFeedPage(_ context.Context, actorID, page, limit int) (monitor.ItemPage, error) {
	s.actorFeedCalls++
	s.actorFeedID = actorID
	s.actorFeedPage = page
	s.actorFeedLimit = limit
	items := s.actorFeedItems
	if items == nil {
		items = []monitor.Item{{ID: 3, Kind: "movie", TargetID: "m-spawned", Title: "Spawned"}}
	}
	total := s.actorFeedTotal
	if total == 0 {
		total = len(items)
	}
	return monitor.ItemPage{Items: items, Total: total, Page: page, Limit: limit}, nil
}

func (s *subscriptionStub) AddActor(_ context.Context, actorKey string) (monitor.Item, error) {
	s.addedActor = actorKey
	return monitor.Item{ID: 4, Kind: "actor", TargetID: actorKey}, nil
}

func TestSubscriptionCreateOnlyAcceptsActors(t *testing.T) {
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{"kind":"actor","target_id":"a1"}`, http.StatusCreated},
		{`{"kind":"movie","target_id":"SSIS-001"}`, http.StatusBadRequest},
	} {
		stub := &subscriptionStub{}
		router := NewRouter(Dependencies{Access: NewAccessGateService("", ""), Monitor: stub, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
		request := httptest.NewRequest(http.MethodPost, "/api/subscriptions", bytes.NewReader([]byte(tc.body)))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != tc.status {
			t.Fatalf("%s: status=%d, want %d: %s", tc.body, response.Code, tc.status, response.Body)
		}
		if wantActor := map[bool]string{true: "a1"}[tc.status == http.StatusCreated]; stub.addedActor != wantActor {
			t.Fatalf("%s: added actor %q", tc.body, stub.addedActor)
		}
	}
}

type subscriptionSettingsStub struct{}

func (s *subscriptionSettingsStub) Subscription(context.Context) (settings.Subscription, error) {
	return settings.DefaultSubscription(), nil
}

func (s *subscriptionSettingsStub) UpdateSubscription(_ context.Context, cfg settings.Subscription) (settings.Subscription, error) {
	cfg = cfg.Normalized()
	if err := cfg.Validate(); err != nil {
		return settings.Subscription{}, err
	}
	return cfg, nil
}

func TestSubscriptionTargetsHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &subscriptionStub{}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/subscriptions/targets?kind=movie", nil)

	subscriptionTargetsHandler(stub)(c)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if stub.targetsCalledKind != "movie" {
		t.Fatalf("expected kind 'movie', got '%s'", stub.targetsCalledKind)
	}
	var items []monitor.TargetItem
	if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
}

func TestSubscriptionActorFeedEndpoint(t *testing.T) {
	for _, tc := range []struct {
		path            string
		status          int
		id, page, limit int
	}{
		{"/feed", http.StatusOK, 0, 1, 20},
		{"/feed?page=2&limit=20", http.StatusOK, 0, 2, 20},
		{"/42/feed", http.StatusOK, 42, 1, 20},
		{"/42/feed?page=3&limit=100", http.StatusOK, 42, 3, 100},
		{"/feed?kind=unused", http.StatusOK, 0, 1, 20},
		{"/42/feed?kind=unused", http.StatusOK, 42, 1, 20},
		{"/abc/feed", http.StatusBadRequest, 0, 0, 0},
		{"/0/feed", http.StatusBadRequest, 0, 0, 0},
		{"/-1/feed", http.StatusBadRequest, 0, 0, 0},
		{"/999999999999999999999999/feed", http.StatusBadRequest, 0, 0, 0},
		{"/feed?page=0", http.StatusBadRequest, 0, 0, 0},
		{"/42/feed?page=abc", http.StatusBadRequest, 0, 0, 0},
		{"/feed?limit=0", http.StatusBadRequest, 0, 0, 0},
		{"/42/feed?limit=101", http.StatusBadRequest, 0, 0, 0},
	} {
		t.Run(tc.path, func(t *testing.T) {
			stub := &subscriptionStub{}
			router := NewRouter(Dependencies{Access: NewAccessGateService("", ""), Monitor: stub, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/subscriptions/actors"+tc.path, nil))
			if response.Code != tc.status {
				t.Fatalf("status=%d, want %d: %s", response.Code, tc.status, response.Body)
			}
			if tc.status != http.StatusOK {
				if stub.actorFeedCalls != 0 {
					t.Fatal("invalid request reached actor feed service")
				}
				var body struct {
					Error string `json:"error"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.Error == "" {
					t.Fatalf("missing error response: %s (%v)", response.Body, err)
				}
				return
			}
			if stub.actorFeedCalls != 1 || stub.actorFeedID != tc.id || stub.actorFeedPage != tc.page || stub.actorFeedLimit != tc.limit {
				t.Fatalf("unexpected feed call: %+v", stub)
			}
			var page struct {
				Items []monitor.Item `json:"items"`
				Total int            `json:"total"`
				Page  int            `json:"page"`
				Limit int            `json:"limit"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || len(page.Items) != 1 || page.Items[0].ID != 3 ||
				page.Total != 1 || page.Page != tc.page || page.Limit != tc.limit {
				t.Fatalf("unexpected feed response: %s (%v)", response.Body, err)
			}
		})
	}
}

func TestSubscriptionActorFeedReportsServerTotal(t *testing.T) {
	stub := &subscriptionStub{
		actorFeedItems: []monitor.Item{
			{ID: 1, Kind: "movie", TargetID: "m-1", Title: "One"},
			{ID: 2, Kind: "movie", TargetID: "m-2", Title: "Two"},
		},
		actorFeedTotal: 5,
	}
	router := NewRouter(Dependencies{Access: NewAccessGateService("", ""), Monitor: stub, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/subscriptions/actors/feed?limit=2", nil))

	if response.Code != http.StatusOK {
		t.Fatalf("status=%d: %s", response.Code, response.Body)
	}
	var page struct {
		Items []monitor.Item `json:"items"`
		Total int            `json:"total"`
		Page  int            `json:"page"`
		Limit int            `json:"limit"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.Items[0].ID != 1 || page.Items[1].ID != 2 {
		t.Fatalf("unexpected items: %s", response.Body)
	}
	if page.Total != 5 || page.Page != 1 || page.Limit != 2 {
		t.Fatalf("expected total=5 page=1 limit=2: %s", response.Body)
	}
	if stub.actorFeedLimit != 2 {
		t.Fatalf("handler requested limit %d, want 2", stub.actorFeedLimit)
	}
}

func TestSubscriptionSettingsUpdateHandler_ReturnsNormalizedConfig(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &subscriptionSettingsStub{}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/settings/subscription", bytes.NewReader([]byte(`{"check_time":""}`)))
	c.Request.Header.Set("Content-Type", "application/json")

	subscriptionSettingsUpdateHandler(stub)(c)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var res settings.Subscription
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.CheckTime != "00:00" {
		t.Fatalf("expected normalized check_time '00:00', got %q", res.CheckTime)
	}
	if res.AutoDownload.Mode != settings.AutoDownloadOff {
		t.Fatalf("expected default auto download off, got %q", res.AutoDownload.Mode)
	}
}
