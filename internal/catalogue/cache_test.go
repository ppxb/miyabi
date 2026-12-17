package catalogue

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestResponseCacheSharesLoadsWithoutSharingCallerCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := newResponseCache[int](2, time.Minute)
		var calls atomic.Int32
		finish := make(chan struct{})
		load := func(ctx context.Context) (int, time.Duration, error) {
			calls.Add(1)
			select {
			case <-finish:
				return 42, 0, nil
			case <-ctx.Done():
				return 0, 0, ctx.Err()
			}
		}
		first, cancel := context.WithCancel(t.Context())
		firstResult := make(chan error, 1)
		go func() {
			_, err := cache.get(first, "same", load)
			firstResult <- err
		}()
		synctest.Wait()
		secondResult := make(chan int, 1)
		go func() {
			value, err := cache.get(t.Context(), "same", load)
			if err != nil {
				t.Error(err)
			}
			secondResult <- value
		}()
		synctest.Wait()
		cancel()
		if err := <-firstResult; !errors.Is(err, context.Canceled) {
			t.Fatalf("first caller error = %v", err)
		}
		close(finish)
		if got := <-secondResult; got != 42 || calls.Load() != 1 {
			t.Fatalf("second caller = %d, upstream calls = %d", got, calls.Load())
		}
	})
}

func TestResponseCacheServesStaleWhileRefreshing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := newResponseCache[string](2, time.Minute)
		var calls atomic.Int32
		release := make(chan struct{})
		load := func(context.Context) (string, time.Duration, error) {
			if calls.Add(1) == 1 {
				return "old", time.Minute, nil
			}
			<-release
			return "fresh", time.Minute, nil
		}
		if got, err := cache.get(t.Context(), "key", load); err != nil || got != "old" {
			t.Fatalf("seed = %q, %v", got, err)
		}
		time.Sleep(time.Minute + time.Second)
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if got, err := cache.get(t.Context(), "key", load); err != nil || got != "old" {
					t.Errorf("stale read = %q, %v", got, err)
				}
			}()
		}
		wg.Wait()
		synctest.Wait()
		if calls.Load() != 2 {
			t.Fatalf("refresh calls = %d, want 2", calls.Load())
		}
		close(release)
		synctest.Wait()
		if got, err := cache.get(t.Context(), "key", load); err != nil || got != "fresh" {
			t.Fatalf("refreshed read = %q, %v", got, err)
		}
		if calls.Load() != 2 {
			t.Fatalf("fresh read reloaded, calls = %d", calls.Load())
		}
		if len(cache.entries) != 1 || cache.recent.Len() != 1 {
			t.Fatalf("refresh duplicated entry: entries=%d lru=%d", len(cache.entries), cache.recent.Len())
		}
	})
}

func TestResponseCacheRefreshFailureKeepsStale(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := newResponseCache[string](2, time.Minute)
		var calls atomic.Int32
		load := func(context.Context) (string, time.Duration, error) {
			switch calls.Add(1) {
			case 1:
				return "old", time.Minute, nil
			case 2:
				return "", 0, errors.New("upstream down")
			default:
				return "new", time.Minute, nil
			}
		}
		if got, err := cache.get(t.Context(), "key", load); err != nil || got != "old" {
			t.Fatalf("seed = %q, %v", got, err)
		}
		time.Sleep(time.Minute + time.Second)
		if got, err := cache.get(t.Context(), "key", load); err != nil || got != "old" {
			t.Fatalf("stale after failure = %q, %v", got, err)
		}
		synctest.Wait()
		if calls.Load() != 2 {
			t.Fatalf("failed refresh calls = %d, want 2", calls.Load())
		}
		if got, err := cache.get(t.Context(), "key", load); err != nil || got != "old" {
			t.Fatalf("stale after failed refresh = %q, %v", got, err)
		}
		synctest.Wait()
		if calls.Load() != 2 {
			t.Fatalf("refresh retried during backoff, calls = %d", calls.Load())
		}
		time.Sleep(failedRefreshBackoff + time.Second)
		if got, err := cache.get(t.Context(), "key", load); err != nil || got != "old" {
			t.Fatalf("stale after backoff = %q, %v", got, err)
		}
		synctest.Wait()
		if calls.Load() != 3 {
			t.Fatalf("retry calls = %d, want 3", calls.Load())
		}
		if got, err := cache.get(t.Context(), "key", load); err != nil || got != "new" {
			t.Fatalf("retried refresh = %q, %v", got, err)
		}
	})
}

func TestResponseCacheCancelsAbandonedLoad(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := newResponseCache[int](2, time.Minute)
		ctx, cancel := context.WithCancel(t.Context())
		upstreamCanceled := make(chan struct{})
		finishOldLoad := make(chan struct{})
		finished := make(chan struct{})
		go func() {
			_, _ = cache.get(ctx, "abandon", func(callCtx context.Context) (int, time.Duration, error) {
				defer close(finished)
				select {
				case <-callCtx.Done():
					close(upstreamCanceled)
					<-finishOldLoad
					return 0, 0, callCtx.Err()
				}
			})
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case <-upstreamCanceled:
		default:
			t.Fatal("abandoned upstream request was not canceled")
		}
		close(finishOldLoad)
		<-finished
	})
}

func TestResponseCacheEvictsLeastRecentlyUsedAtCapacity(t *testing.T) {
	cache := newResponseCache[string](2, time.Hour)
	ctx := t.Context()
	load := func(val string) func(context.Context) (string, time.Duration, error) {
		return func(context.Context) (string, time.Duration, error) { return val, 0, nil }
	}
	_, _ = cache.get(ctx, "a", load("val-a"))
	_, _ = cache.get(ctx, "b", load("val-b"))
	// Access "a" so "b" becomes the least recently used
	_, _ = cache.get(ctx, "a", load("val-a"))
	// Insert "c", which should evict "b"
	_, _ = cache.get(ctx, "c", load("val-c"))

	var reloadedB bool
	_, _ = cache.get(ctx, "b", func(context.Context) (string, time.Duration, error) {
		reloadedB = true
		return "reloaded-b", 0, nil
	})
	if !reloadedB {
		t.Fatal("b was not evicted")
	}
}

func TestResponseCacheRefreshDetachesOlderLoad(t *testing.T) {
	cache := newResponseCache[string](2, time.Hour)
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		_, _ = cache.get(t.Context(), "movie", func(context.Context) (string, time.Duration, error) {
			close(started)
			<-release
			return "old", 0, nil
		})
	}()
	<-started
	cache.invalidate("movie")
	_, err := cache.get(t.Context(), "movie", func(context.Context) (string, time.Duration, error) { return "fresh", 0, nil })
	close(release)
	<-done
	if err != nil {
		t.Fatal(err)
	}
	got, err := cache.get(t.Context(), "movie", func(context.Context) (string, time.Duration, error) { t.Error("fresh cache lost"); return "", 0, nil })
	if err != nil || got != "fresh" {
		t.Fatalf("older load overwrote refresh: %s %v", got, err)
	}
	cache.invalidate("movie")
	got, err = cache.get(t.Context(), "movie", func(context.Context) (string, time.Duration, error) { return "newer", 0, nil })
	if err != nil || got != "newer" {
		t.Fatalf("completed cache not invalidated: %s %v", got, err)
	}
}

func TestResponseCacheDoNotCacheBypassesStorage(t *testing.T) {
	cache := newResponseCache[string](2, time.Hour)
	ctx := t.Context()
	var loadCalls int
	load := func(context.Context) (string, time.Duration, error) {
		loadCalls++
		return "partial-val", 0, ErrDoNotCache
	}

	val, err := cache.get(ctx, "partial", load)
	if err != nil {
		t.Fatalf("expected nil error for caller, got %v", err)
	}
	if val != "partial-val" {
		t.Fatalf("expected partial-val, got %s", val)
	}
	if len(cache.entries) != 0 {
		t.Fatalf("cache should not store entries when ErrDoNotCache is returned, got %d", len(cache.entries))
	}

	// Subsequent request should invoke load again
	val2, err := cache.get(ctx, "partial", load)
	if err != nil || val2 != "partial-val" || loadCalls != 2 {
		t.Fatalf("expected second load call, loadCalls=%d val2=%s err=%v", loadCalls, val2, err)
	}
}

func TestResponseCachePerValueTTLExpiresSooner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := newResponseCache[string](2, time.Hour)
		var shortCalls, defaultCalls int
		short := func(context.Context) (string, time.Duration, error) {
			shortCalls++
			return fmt.Sprintf("short-%d", shortCalls), 5 * time.Minute, nil
		}
		defaultTTL := func(context.Context) (string, time.Duration, error) {
			defaultCalls++
			return "default", 0, nil
		}
		for range 2 {
			if _, err := cache.get(t.Context(), "short", short); err != nil {
				t.Fatal(err)
			}
			if _, err := cache.get(t.Context(), "default", defaultTTL); err != nil {
				t.Fatal(err)
			}
		}
		if shortCalls != 1 || defaultCalls != 1 {
			t.Fatalf("values were not cached within their TTLs, loads = %d/%d", shortCalls, defaultCalls)
		}
		time.Sleep(5*time.Minute + time.Second)
		if got, err := cache.get(t.Context(), "short", short); err != nil || got != "short-1" {
			t.Fatalf("expired read = %q, %v; want stale short-1", got, err)
		}
		if got, err := cache.get(t.Context(), "default", defaultTTL); err != nil || got != "default" {
			t.Fatalf("default read = %q, %v", got, err)
		}
		synctest.Wait()
		if shortCalls != 2 {
			t.Fatalf("value outlived its per-value TTL, loads = %d", shortCalls)
		}
		if got, err := cache.get(t.Context(), "short", short); err != nil || got != "short-2" {
			t.Fatalf("refreshed read = %q, %v; want short-2", got, err)
		}
		if defaultCalls != 1 {
			t.Fatalf("default-TTL entry expired with the shorter one, loads = %d", defaultCalls)
		}
	})
}

func TestResponseCacheResetDropsInFlightLoads(t *testing.T) {
	cache := newResponseCache[string](2, time.Hour)
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		_, _ = cache.get(t.Context(), "movie", func(context.Context) (string, time.Duration, error) {
			close(started)
			<-release
			return "old", 0, nil
		})
	}()
	<-started
	cache.reset()
	_, err := cache.get(t.Context(), "movie", func(context.Context) (string, time.Duration, error) { return "fresh", 0, nil })
	close(release)
	<-done
	if err != nil {
		t.Fatal(err)
	}
	got, err := cache.get(t.Context(), "movie", func(context.Context) (string, time.Duration, error) {
		t.Error("in-flight load overwrote reset")
		return "", 0, nil
	})
	if err != nil || got != "fresh" {
		t.Fatalf("reset result = %s, err = %v", got, err)
	}
}

func TestResponseCacheInvalidateAndResetCancelInFlightLoads(t *testing.T) {
	for _, operation := range []struct {
		name string
		run  func(*responseCache[string])
	}{
		{name: "invalidate", run: func(cache *responseCache[string]) { cache.invalidate("movie") }},
		{name: "reset", run: func(cache *responseCache[string]) { cache.reset() }},
	} {
		t.Run(operation.name, func(t *testing.T) {
			cache := newResponseCache[string](2, time.Hour)
			started, canceled, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
			go func() {
				defer close(finished)
				_, _ = cache.get(t.Context(), "movie", func(ctx context.Context) (string, time.Duration, error) {
					close(started)
					<-ctx.Done()
					close(canceled)
					return "", 0, ctx.Err()
				})
			}()
			<-started
			operation.run(cache)
			select {
			case <-canceled:
			case <-time.After(time.Second):
				t.Fatal("in-flight load context was not canceled")
			}
			got, err := cache.get(t.Context(), "movie", func(context.Context) (string, time.Duration, error) {
				return "fresh", 0, nil
			})
			if err != nil || got != "fresh" {
				t.Fatalf("fresh get = %q, %v", got, err)
			}
			<-finished
		})
	}
}
