package emby

import (
	"context"
	"fmt"
	"log/slog"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const (
	warmProbeTimeout = 2 * time.Minute

	warmStartupDelay = 15 * time.Second
	warmNotifyDelay  = 15 * time.Second
	warmScanInterval = 10 * time.Minute
)

type warmRun struct {
	cancel context.CancelFunc
}

// warmWorker probes exported STRM items that the media server has not inspected
// yet, so PlaybackInfo does not run ffprobe synchronously on the first play.
func (s *Service) warmWorker(ctx context.Context) {
	defer s.wg.Done()
	timer := time.NewTimer(warmStartupDelay)
	defer timer.Stop()
	nextAt := time.Now().Add(warmStartupDelay)
	schedule := func(delay time.Duration) {
		when := time.Now().Add(delay)
		if !when.Before(nextAt) {
			return
		}
		nextAt = when
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(delay)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			s.warmMissing(ctx)
			nextAt = time.Now().Add(warmScanInterval)
			timer.Reset(warmScanInterval)
		case <-s.wakeWarm:
			schedule(warmNotifyDelay)
		}
	}
}

func (s *Service) requestWarm() {
	if s.wakeWarm == nil {
		return
	}
	select {
	case s.wakeWarm <- struct{}{}:
	default:
	}
}

func (s *Service) cancelWarm() {
	s.mu.Lock()
	run := s.warmRun
	s.warmRun = nil
	s.mu.Unlock()
	if run != nil {
		run.cancel()
	}
}

// warmMissing probes every exported STRM item missing MediaStreams serially.
// A failed probe is retried by the next periodic or notification-triggered pass.
func (s *Service) warmMissing(ctx context.Context) {
	runCtx, cancel := context.WithCancel(ctx)
	run := &warmRun{cancel: cancel}
	s.mu.Lock()
	cfg := s.cfg
	if !cfg.ready() || !cfg.WarmMedia {
		s.mu.Unlock()
		cancel()
		return
	}
	previous := s.warmRun
	s.warmRun = run
	s.mu.Unlock()
	if previous != nil {
		previous.cancel()
	}
	defer func() {
		cancel()
		s.mu.Lock()
		if s.warmRun == run {
			s.warmRun = nil
		}
		s.mu.Unlock()
	}()

	started := time.Now()
	userID, err := s.client.adminUserID(runCtx, cfg)
	if err != nil {
		if runCtx.Err() == nil {
			slog.WarnContext(ctx, fmt.Sprintf("%s media warmup skipped", s.serverLabel()), "error", err)
		}
		return
	}
	items, err := s.client.warmItems(runCtx, cfg, userID)
	if err != nil {
		if runCtx.Err() == nil {
			slog.WarnContext(ctx, fmt.Sprintf("%s media warmup items failed", s.serverLabel()), "error", err)
		}
		return
	}
	root := cfg.MediaPath
	if strings.TrimSpace(root) == "" {
		root = filepath.ToSlash(cfg.LocalDir)
	}
	pending := warmCandidates(items, root)
	if len(pending) == 0 {
		return
	}
	slog.InfoContext(ctx, fmt.Sprintf("%s media warmup started", s.serverLabel()), "pending", len(pending))
	warmed, failed := 0, 0
	for _, item := range pending {
		if runCtx.Err() != nil {
			break
		}
		if err := s.client.probeItem(runCtx, cfg, userID, item.ID); err != nil {
			if runCtx.Err() != nil {
				break
			}
			failed++
			slog.WarnContext(ctx, fmt.Sprintf("%s media warmup failed", s.serverLabel()), "item_id", item.ID, "error", err)
			continue
		}
		warmed++
	}
	if runCtx.Err() != nil {
		return
	}
	slog.InfoContext(ctx, fmt.Sprintf("%s media warmup finished", s.serverLabel()), "warmed", warmed, "failed", failed, "duration", time.Since(started))
}

func warmCandidates(items []warmItem, mediaPath string) []warmItem {
	root := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(mediaPath), "\\", "/"), "/")
	result := make([]warmItem, 0)
	if root == "" {
		return result
	}
	prefix := root + "/"
	for _, item := range items {
		if item.ID == "" || len(item.MediaStreams) > 0 {
			continue
		}
		itemPath := strings.ReplaceAll(strings.TrimSpace(item.Path), "\\", "/")
		if !strings.EqualFold(path.Ext(itemPath), ".strm") {
			continue
		}
		if len(itemPath) <= len(prefix) || !strings.EqualFold(itemPath[:len(prefix)], prefix) {
			continue
		}
		result = append(result, item)
	}
	return result
}
