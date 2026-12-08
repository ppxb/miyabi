package api

import (
	"context"
	"io"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ppxb/miyabi/internal/monitor"
	"github.com/ppxb/miyabi/internal/tasks"
)

// taskEventInterval is the minimum gap between task snapshots on one stream.
// Notifications arriving meanwhile coalesce in the subscription channel, so a
// burst of progress updates costs one snapshot read and write per interval.
const taskEventInterval = 300 * time.Millisecond

func taskEventsHandler(tasks TaskManager, subscriptions SubscriptionManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		// Subscribe before reading to avoid losing an update between the initial
		// snapshot and stream setup. Reconnection always starts with a snapshot.
		updates, unsubscribe := tasks.Subscribe()
		defer unsubscribe()
		snapshot, err := tasks.List(c.Request.Context())
		if err != nil {
			c.Error(err)
			return
		}
		revisions := tasks.Revisions()
		instance := tasks.Instance()
		targets := loadSubscriptionTargets(c.Request.Context(), subscriptions)
		c.Header("Content-Type", "text/event-stream")
		c.Header("Cache-Control", "no-cache, no-transform")
		c.Header("Connection", "keep-alive")
		c.Header("X-Accel-Buffering", "no")
		c.SSEvent("tasks", snapshot)
		c.SSEvent("changes", taskChangesEvent(revisions, instance, targets))
		c.Writer.Flush()
		lastSent := time.Now()
		lastSubscriptions := revisions.Subscriptions
		heartbeat := time.NewTicker(15 * time.Second)
		defer heartbeat.Stop()
		c.Stream(func(io.Writer) bool {
			select {
			case <-c.Request.Context().Done():
				return false
			case <-heartbeat.C:
				c.SSEvent("ping", nil)
			case <-updates:
				if wait := taskEventInterval - time.Since(lastSent); wait > 0 {
					select {
					case <-c.Request.Context().Done():
						return false
					case <-time.After(wait):
					}
				}
				snapshot, err := tasks.List(c.Request.Context())
				if err != nil {
					c.Error(err)
					return false
				}
				revisions := tasks.Revisions()
				var targets []monitor.TargetItem
				if revisions.Subscriptions != lastSubscriptions {
					targets = loadSubscriptionTargets(c.Request.Context(), subscriptions)
					lastSubscriptions = revisions.Subscriptions
				}
				c.SSEvent("tasks", snapshot)
				c.SSEvent("changes", taskChangesEvent(revisions, instance, targets))
				lastSent = time.Now()
			}
			return true
		})
	}
}

// loadSubscriptionTargets returns the actor follow state embedded in the
// changes event, so every client can update follow buttons without an HTTP
// round trip. A nil slice falls back to the client-side invalidation path.
func loadSubscriptionTargets(ctx context.Context, subscriptions SubscriptionManager) []monitor.TargetItem {
	if subscriptions == nil {
		return nil
	}
	targets, err := subscriptions.Targets(ctx, "actor")
	if err != nil {
		return nil
	}
	return targets
}

// taskChangesEvent carries the business revisions plus the process instance so
// clients can tell a real change from a restart that reset the counters.
func taskChangesEvent(revisions tasks.TaskRevisions, instance string, targets []monitor.TargetItem) any {
	return struct {
		tasks.TaskRevisions
		Instance            string               `json:"instance"`
		SubscriptionTargets []monitor.TargetItem `json:"subscription_targets"`
	}{revisions, instance, targets}
}
