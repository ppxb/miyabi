// Package ttlcache provides a small in-process TTL cache for short-lived results.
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
	c.SetWithTTL(key, value, c.ttl)
}

// SetWithTTL overrides the lifetime of this entry only.
func (c *Cache[K, V]) SetWithTTL(key K, value V, ttl time.Duration) {
	c.store(key, value, ttl, true)
}

// TrySet declines all writes at capacity, including renewals of live entries.
func (c *Cache[K, V]) TrySet(key K, value V) bool {
	return c.store(key, value, c.ttl, false)
}

func (c *Cache[K, V]) store(key K, value V, ttl time.Duration, evict bool) bool {
	if ttl <= 0 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	_, exists := c.entries[key]
	full := c.limit > 0 && len(c.entries) >= c.limit && (!exists || !evict)
	if full || !now.Before(c.sweepAt) {
		var oldest K
		var earliest time.Time
		for k, e := range c.entries {
			if !now.Before(e.expires) {
				delete(c.entries, k)
			} else if earliest.IsZero() || e.expires.Before(earliest) {
				oldest, earliest = k, e.expires
			}
		}
		c.sweepAt = earliest
		if full && len(c.entries) >= c.limit {
			if !evict {
				return false
			}
			delete(c.entries, oldest)
		}
	}
	expires := now.Add(ttl)
	if c.sweepAt.IsZero() || expires.Before(c.sweepAt) {
		c.sweepAt = expires
	}
	c.entries[key] = entry[V]{value: value, expires: expires}
	return true
}
