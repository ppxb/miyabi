package netx

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRequestWindowLimitsAndHonorsContext(t *testing.T) {
	window := newRequestWindow(2, time.Hour)
	ctx := t.Context()
	if err := window.acquire(ctx); err != nil {
		t.Fatal(err)
	}
	if err := window.acquire(ctx); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	if err := window.acquire(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("third acquire = %v, want context deadline", err)
	}
}
