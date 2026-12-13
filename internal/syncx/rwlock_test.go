package syncx

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestContextRWLockAllowsConcurrentReadersAndBlocksWriter(t *testing.T) {
	var lock ContextRWLock
	if err := lock.RLock(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := lock.RLock(t.Context()); err != nil {
		t.Fatal(err)
	}
	if lock.TryLock() {
		t.Fatal("TryLock succeeded while readers held the lock")
	}
	lock.RUnlock()
	if lock.TryLock() {
		t.Fatal("TryLock succeeded while one reader still held the lock")
	}
	lock.RUnlock()
	if !lock.TryLock() {
		t.Fatal("TryLock failed after all readers released the lock")
	}
	if lock.TryLock() {
		t.Fatal("TryLock succeeded while writer held the lock")
	}
	lock.Unlock()
}

func TestContextRWLockWakesWaitingReadersAndHonorsCancellation(t *testing.T) {
	var lock ContextRWLock
	if !lock.TryLock() {
		t.Fatal("TryLock failed on zero lock")
	}

	cancelCtx, cancel := context.WithCancel(t.Context())
	cancelled := make(chan error, 1)
	go func() {
		cancelled <- lock.RLock(cancelCtx)
	}()
	cancel()
	select {
	case err := <-cancelled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled RLock = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("RLock did not return after context cancellation")
	}

	var wg sync.WaitGroup
	const waiters = 4
	acquired := make(chan struct{}, waiters)
	for range waiters {
		wg.Go(func() {
			if err := lock.RLock(t.Context()); err != nil {
				t.Error(err)
				return
			}
			acquired <- struct{}{}
			lock.RUnlock()
		})
	}
	lock.Unlock()
	wg.Wait()
	if len(acquired) != waiters {
		t.Fatalf("acquired = %d, want %d", len(acquired), waiters)
	}
	if !lock.TryLock() {
		t.Fatal("TryLock failed after all awakened readers finished")
	}
	lock.Unlock()
}

func TestContextRWLockRejectsCanceledContextEvenWhenFree(t *testing.T) {
	var lock ContextRWLock
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := lock.RLock(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("RLock(canceled) = %v, want context.Canceled", err)
	}
	if !lock.TryLock() {
		t.Fatal("rejected RLock leaked a reader count")
	}
	lock.Unlock()
}

func TestContextRWLockPanicsOnMismatchedUnlock(t *testing.T) {
	t.Run("RUnlock", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic on RUnlock of unlocked lock")
			}
		}()
		var lock ContextRWLock
		lock.RUnlock()
	})
	t.Run("Unlock", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic on Unlock of unlocked lock")
			}
		}()
		var lock ContextRWLock
		lock.Unlock()
	})
}
