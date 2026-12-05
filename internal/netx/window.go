package netx

import (
	"context"
	"sync"
	"time"
)

// requestWindow is a sliding-window request counter. It admits at most limit
// requests in any window and waits until the oldest admission expires.
type requestWindow struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	times  []time.Time
	head   int
}

func newRequestWindow(limit int, window time.Duration) *requestWindow {
	return &requestWindow{limit: limit, window: window}
}

func (w *requestWindow) acquire(ctx context.Context) error {
	for {
		w.mu.Lock()
		now := time.Now()
		cutoff := now.Add(-w.window)
		for w.head < len(w.times) && !w.times[w.head].After(cutoff) {
			w.head++
		}
		if w.head > 1024 && w.head*2 > len(w.times) {
			w.times = append([]time.Time(nil), w.times[w.head:]...)
			w.head = 0
		}
		if len(w.times)-w.head < w.limit {
			w.times = append(w.times, now)
			w.mu.Unlock()
			return nil
		}
		wait := time.Until(w.times[w.head].Add(w.window))
		w.mu.Unlock()
		if wait <= 0 {
			continue
		}
		if !sleep(ctx, wait) {
			return ctx.Err()
		}
	}
}
