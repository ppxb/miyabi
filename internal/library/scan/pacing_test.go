package scan

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestCooldownPacingWaitsAfterConfiguredPages(t *testing.T) {
	pacing := NewCooldownPacing(2, time.Minute, time.Minute)
	if err := pacing(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := pacing(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("pacing error = %v, want context canceled", err)
	}
}

func TestCooldownPacingDisabledForOrdinaryPages(t *testing.T) {
	pacing := NewCooldownPacing(100, time.Minute, 3*time.Minute)
	for range 99 {
		if err := pacing(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}
