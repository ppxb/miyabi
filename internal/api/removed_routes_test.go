package api

import (
	"io"
	"log/slog"
	"testing"
)

func TestRemovedRoutesLeaveActiveWorkflowsRegistered(t *testing.T) {
	router := NewRouter(Dependencies{
		Access: NewAccessGateService("", ""),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	routes := make(map[string]bool)
	for _, route := range router.Routes() {
		routes[route.Method+" "+route.Path] = true
	}
	for _, route := range []string{
		"GET /api/health",
		"POST /api/auth/logout",
		"POST /api/library/scan/local",
		"POST /api/library/sync",
		"POST /api/history/remove",
		"GET /api/discover/movies/:id/offline",
		"GET /api/javdb/route",
		"PUT /api/javdb/route",
		"POST /api/javdb/reselect",
		"GET /api/play/files",
		"GET /api/play/:id",
	} {
		if routes[route] {
			t.Errorf("unused route still registered: %s", route)
		}
	}
	for _, route := range []string{
		"POST /api/auth/login",
		"POST /api/library/scan",
		"GET /api/library/scrape-failed",
		"POST /api/library/scrape-failed",
		"POST /api/discover/movies/:id/offline",
		"GET /api/offline/tasks",
		"GET /api/settings/logs",
	} {
		if !routes[route] {
			t.Errorf("active route removed: %s", route)
		}
	}
}
