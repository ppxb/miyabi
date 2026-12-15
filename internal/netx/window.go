package netx

import "time"

// requestWindow is a sliding-window request counter. It admits at most limit
// requests in any window. ThrottleTransport.mu protects all windows together.
type requestWindow struct {
	limit  int
	window time.Duration
	times  []time.Time
	head   int
}

func newRequestWindow(limit int, window time.Duration) *requestWindow {
	return &requestWindow{limit: limit, window: window}
}

func (w *requestWindow) waitDuration(now time.Time) time.Duration {
	cutoff := now.Add(-w.window)
	for w.head < len(w.times) && !w.times[w.head].After(cutoff) {
		w.head++
	}
	if w.head > 1024 && w.head*2 > len(w.times) {
		w.times = append([]time.Time(nil), w.times[w.head:]...)
		w.head = 0
	}
	if len(w.times)-w.head < w.limit {
		return 0
	}
	return w.times[w.head].Add(w.window).Sub(now)
}

func (w *requestWindow) record(now time.Time) {
	w.times = append(w.times, now)
}
