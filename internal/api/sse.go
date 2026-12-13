package api

import (
	"context"
	"io"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ppxb/miyabi/internal/monitor"
	"github.com/ppxb/miyabi/internal/tasks"
	"golang.org/x/sync/singleflight"
)

// taskEventInterval is the minimum gap between task snapshots on one stream.
// Notifications arriving meanwhile coalesce in the subscription channel, so a
// burst of progress updates costs one snapshot read and write per interval.
const taskEventInterval = 300 * time.Millisecond

func taskEventsHandler(tasks TaskManager, subscriptions SubscriptionManager) gin.HandlerFunc {
	var targetsReads singleflight.Group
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
		targets := loadSubscriptionTargets(c.Request.Context(), &targetsReads, subscriptions, revisions.Subscriptions)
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
					targets = loadSubscriptionTargets(c.Request.Context(), &targetsReads, subscriptions, revisions.Subscriptions)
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

// Actor merges can move a follow without a subscription notification. Only
// coalesce concurrent reads so later connections always see a fresh snapshot.
func loadSubscriptionTargets(ctx context.Context, reads *singleflight.Group, subscriptions SubscriptionManager, revision uint64) []monitor.TargetItem {
	if subscriptions == nil {
		return nil
	}
	ready := reads.DoChan(strconv.FormatUint(revision, 10), func() (any, error) {
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return subscriptions.Targets(readCtx, "actor")
	})
	select {
	case <-ctx.Done():
		return nil
	case result := <-ready:
		if result.Err != nil {
			return nil
		}
		return result.Val.([]monitor.TargetItem)
	}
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
