package scan

import (
	"context"
	"testing"
)

// Drive transports already throttle every page request, so the walker must not
// add a second delay unless a caller explicitly opts in.
func TestScannerPacingIsOptIn(t *testing.T) {
	if scanner := New(nil, nil, nil, nil, nil, nil); scanner.pace != nil {
		t.Fatal("scanner paces pages by default; the transport already throttles")
	}
	scanner := New(nil, nil, nil, nil, nil, func(ctx context.Context) error { return ctx.Err() })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if scanner.pace == nil || scanner.pace(ctx) != context.Canceled {
		t.Fatal("scanner did not preserve the supplied pacing function")
	}
}
