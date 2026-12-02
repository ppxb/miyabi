package scan

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

// Drive transports already throttle every page request, so the walker must not
// add a second delay unless a caller explicitly opts in.
func TestScannerPacingIsOptIn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		if scanner := New(nil, nil, nil, nil, nil, nil); scanner.pace != nil {
			t.Fatal("scanner paces pages by default; the transport already throttles")
		}
		start := time.Now()
		if err := DefaultPacing(t.Context()); err != nil {
			t.Fatal(err)
		}
		if !time.Now().After(start) {
			t.Fatal("DefaultPacing did not throttle")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := DefaultPacing(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("pacing cancellation: %v", err)
		}
		deadline, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer stop()
		if err := DefaultPacing(deadline); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("pacing deadline: %v", err)
		}
		fast := New(nil, nil, nil, nil, nil, func(context.Context) error { return nil })
		start = time.Now()
		if err := fast.pace(t.Context()); err != nil || time.Now() != start {
			t.Fatalf("explicit pacing override: %v", err)
		}
	})
}
