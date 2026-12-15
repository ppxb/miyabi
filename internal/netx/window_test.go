package netx

import (
	"testing"
	"time"
)

func TestRequestWindowCountsOnlyRecordedAttempts(t *testing.T) {
	window := newRequestWindow(2, time.Hour)
	start := time.Now()
	window.record(start)
	for range 2 {
		if wait := window.waitDuration(start); wait != 0 {
			t.Fatalf("checking availability consumed quota: wait = %v", wait)
		}
	}
	window.record(start.Add(time.Minute))
	if wait := window.waitDuration(start.Add(time.Minute)); wait != 59*time.Minute {
		t.Fatalf("full window wait = %v, want 59m", wait)
	}
	if wait := window.waitDuration(start.Add(time.Hour)); wait != 0 {
		t.Fatalf("wait after oldest admission expired = %v", wait)
	}
}
