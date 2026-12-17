package catalogue

import (
	"container/list"
	"context"
	"errors"
	"sync"
	"time"
)

// ErrDoNotCache indicates the loaded value should be returned to waiters
// but not stored in the cache (e.g. on partial upstream failure).
var ErrDoNotCache = errors.New("do not cache")

// failedRefreshBackoff keeps a stale value usable briefly after a background
// refresh fails, so an unhealthy upstream is not retried on every read.
const failedRefreshBackoff = 5 * time.Second

// responseCache holds immutable upstream models, never projected library/task state.
// Expired entries are served stale while a single background load refreshes them.
// Pending cold loads are shared; the last departing caller cancels the upstream request.
type responseCache[T any] struct {
	mu       sync.Mutex
	capacity int
	ttl      time.Duration
	entries  map[string]*list.Element
	recent   list.List
	pending  map[string]*cacheLoad[T]
}

type cacheEntry[T any] struct {
	key     string
	value   T
	expires time.Time
}

type cacheLoad[T any] struct {
	ctx     context.Context
	cancel  context.CancelFunc
	waiters int
	done    chan struct{}
	value   T
	err     error
}

func newResponseCache[T any](capacity int, ttl time.Duration) *responseCache[T] {
	return &responseCache[T]{
		capacity: capacity, ttl: ttl,
		entries: make(map[string]*list.Element),
		pending: make(map[string]*cacheLoad[T]),
	}
}

// get returns the cached value for key, loading it on a miss. An expired entry
// is returned immediately while a single background load refreshes it. A load
// may return a positive TTL to expire this value sooner than the cache default.
func (cache *responseCache[T]) get(ctx context.Context, key string, load func(context.Context) (T, time.Duration, error)) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	cache.mu.Lock()
	if element, ok := cache.entries[key]; ok {
		entry := element.Value.(cacheEntry[T])
		cache.recent.MoveToFront(element)
		if time.Now().Before(entry.expires) {
			cache.mu.Unlock()
			return entry.value, nil
		}
		if _, pending := cache.pending[key]; !pending {
			cache.startLoadLocked(key, ctx, load)
		}
		cache.mu.Unlock()
		return entry.value, nil
	}
	call, exists := cache.pending[key]
	if !exists {
		call = cache.startLoadLocked(key, ctx, load)
	}
	call.waiters++
	cache.mu.Unlock()
	defer cache.release(key, call)

	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-call.done:
		return call.value, call.err
	}
}

// startLoadLocked starts a detached shared load. The caller must hold cache.mu.
func (cache *responseCache[T]) startLoadLocked(key string, ctx context.Context, load func(context.Context) (T, time.Duration, error)) *cacheLoad[T] {
	shared, cancel := context.WithCancel(context.WithoutCancel(ctx))
	call := &cacheLoad[T]{ctx: shared, cancel: cancel, done: make(chan struct{})}
	cache.pending[key] = call
	go cache.load(key, call, load)
	return call
}

func (cache *responseCache[T]) load(key string, call *cacheLoad[T], load func(context.Context) (T, time.Duration, error)) {
	value, ttl, err := load(call.ctx)
	cache.mu.Lock()
	defer cache.mu.Unlock()
	call.value, call.err = value, err
	if cache.pending[key] == call {
		delete(cache.pending, key)
		switch {
		case err == nil:
			if ttl <= 0 {
				ttl = cache.ttl
			}
			entry := cacheEntry[T]{key: key, value: value, expires: time.Now().Add(ttl)}
			if element, ok := cache.entries[key]; ok {
				element.Value = entry
				cache.recent.MoveToFront(element)
			} else {
				if len(cache.entries) == cache.capacity {
					cache.remove(cache.recent.Back())
				}
				cache.entries[key] = cache.recent.PushFront(entry)
			}
		default:
			// Keep serving the stale value and postpone the next attempt.
			if element, ok := cache.entries[key]; ok {
				entry := element.Value.(cacheEntry[T])
				if retryAt := time.Now().Add(failedRefreshBackoff); entry.expires.Before(retryAt) {
					entry.expires = retryAt
					element.Value = entry
				}
			}
		}
	}
	if errors.Is(call.err, ErrDoNotCache) {
		call.err = nil
	}
	close(call.done)
	call.cancel()
}

func (cache *responseCache[T]) release(key string, call *cacheLoad[T]) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	call.waiters--
	if call.waiters == 0 && cache.pending[key] == call {
		delete(cache.pending, key)
		call.cancel()
	}
}

func (cache *responseCache[T]) remove(element *list.Element) {
	delete(cache.entries, element.Value.(cacheEntry[T]).key)
	cache.recent.Remove(element)
}

// invalidate lets a refresh replace one entry without an older load overwriting it
// and cancels any in-flight load for that key.
func (cache *responseCache[T]) invalidate(key string) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if element := cache.entries[key]; element != nil {
		cache.remove(element)
	}
	if call := cache.pending[key]; call != nil {
		delete(cache.pending, key)
		call.cancel()
	}
}

// reset drops every cached entry and cancels in-flight loads; detached loads
// finish without being stored.
func (cache *responseCache[T]) reset() {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	for key, call := range cache.pending {
		delete(cache.pending, key)
		call.cancel()
	}
	cache.entries = make(map[string]*list.Element)
	cache.recent.Init()
}
