// Package ttlcache provides a small in-process TTL cache shared by scrapers
// that reuse one fetched page across calls.
package ttlcache

import (
	"sync"
	"time"
)

// Cache is a concurrency-safe TTL cache with an optional entry limit. Expired
// entries are reclaimed on access and periodically on writes. A full cache
// evicts the earliest expiry. A non-positive TTL disables storage.
type Cache[K comparable, V any] struct {
	mu      sync.Mutex
	ttl     time.Duration
	limit   int
	entries map[K]entry[V]
	sweepAt time.Time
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
	if !ok {
		return zero, false
	}
	if !time.Now().Before(e.expires) {
		delete(c.entries, key)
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
	now := time.Now()
	_, exists := c.entries[key]
	full := !exists && c.limit > 0 && len(c.entries) >= c.limit
	if full || !now.Before(c.sweepAt) {
		var oldest K
		var earliest time.Time
		for k, e := range c.entries {
			if !now.Before(e.expires) {
				delete(c.entries, k)
			} else if full && (earliest.IsZero() || e.expires.Before(earliest)) {
				oldest, earliest = k, e.expires
			}
		}
		if full && len(c.entries) >= c.limit {
			delete(c.entries, oldest)
		}
		c.sweepAt = now.Add(c.ttl)
	}
	c.entries[key] = entry[V]{value: value, expires: now.Add(c.ttl)}
}
