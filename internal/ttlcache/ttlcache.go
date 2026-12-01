// Package ttlcache provides a small in-process TTL cache shared by scrapers
// that reuse one fetched page across calls.
package ttlcache

import (
	"sync"
	"time"
)

// Cache is a concurrency-safe TTL cache with an optional entry limit. Expired
// entries are reported as misses; inserting beyond the limit evicts one
// arbitrary entry. A non-positive TTL disables storage.
type Cache[K comparable, V any] struct {
	mu      sync.Mutex
	ttl     time.Duration
	limit   int
	entries map[K]entry[V]
}

type entry[V any] struct {
	value   V
	expires time.Time
}

// New creates a cache whose entries live for ttl. A positive limit caps the
// number of entries; zero or negative means unbounded.
func New[K comparable, V any](ttl time.Duration, limit int) *Cache[K, V] {
	return &Cache[K, V]{ttl: ttl, limit: limit, entries: make(map[K]entry[V])}
}

// Get returns the live value for key. It returns the zero value when the key
// is missing or expired.
func (c *Cache[K, V]) Get(key K) (V, bool) {
	var zero V
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || time.Now().After(e.expires) {
		return zero, false
	}
	return e.value, true
}

// Set stores value under key until the TTL expires. It does nothing when the
// TTL is not positive.
func (c *Cache[K, V]) Set(key K, value V) {
	if c.ttl <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[key]; !exists && c.limit > 0 && len(c.entries) >= c.limit {
		for k := range c.entries {
			delete(c.entries, k)
			break
		}
	}
	c.entries[key] = entry[V]{value: value, expires: time.Now().Add(c.ttl)}
}
