package ttlcache

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestGetExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := New[string, int](time.Minute, 4)
		cache.Set("key", 7)
		if value, ok := cache.Get("key"); !ok || value != 7 {
			t.Fatalf("get before expiry = %d, %t", value, ok)
		}
		time.Sleep(time.Minute + time.Second)
		if value, ok := cache.Get("key"); ok || value != 0 {
			t.Fatalf("get after expiry = %d, %t", value, ok)
		}
	})
}

func TestSetEvictsAtLimit(t *testing.T) {
	cache := New[string, int](time.Minute, 2)
	cache.Set("a", 1)
	cache.Set("b", 2)
	cache.Set("c", 3)
	if _, ok := cache.Get("c"); !ok {
		t.Fatal("newest entry evicted")
	}
	live := 0
	for _, key := range []string{"a", "b"} {
		if _, ok := cache.Get(key); ok {
			live++
		}
	}
	if live != 1 {
		t.Fatalf("live earlier entries = %d, want 1", live)
	}
}

func TestSetRefreshesWithoutEvictingAtLimit(t *testing.T) {
	cache := New[string, int](time.Minute, 2)
	cache.Set("a", 1)
	cache.Set("b", 2)
	cache.Set("a", 3)
	if value, ok := cache.Get("a"); !ok || value != 3 {
		t.Fatalf("refreshed value = %d, %t", value, ok)
	}
	if _, ok := cache.Get("b"); !ok {
		t.Fatal("unrelated entry evicted on refresh")
	}
}

func TestNonPositiveTTLDisablesStorage(t *testing.T) {
	cache := New[string, int](0, 4)
	cache.Set("key", 7)
	if _, ok := cache.Get("key"); ok {
		t.Fatal("stored value with disabled TTL")
	}
}
