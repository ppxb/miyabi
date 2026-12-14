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

func TestWritesReclaimExpiredKeysAndRespectRenewals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := New[string, int](time.Minute, 2)
		cache.Set("a", 1)
		cache.Set("b", 2)
		time.Sleep(time.Second)
		cache.Set("a", 3)
		cache.Set("c", 4)
		if _, ok := cache.Get("b"); ok {
			t.Fatal("earliest expiry survived eviction")
		}
		unlimited := New[string, int](time.Minute, 0)
		unlimited.Set("old", 1)
		time.Sleep(time.Minute)
		unlimited.Set("new", 2)
		if len(unlimited.entries) != 1 {
			t.Fatal("expired key retained after sweep")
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

func TestMixedLifetimesAndFullCache(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := New[string, int](time.Minute, 2)
		cache.Set("long", 1)
		cache.SetWithTTL("short", 2, 30*time.Second)
		if cache.TrySet("extra", 3) || cache.TrySet("long", 4) {
			t.Fatal("full cache accepted a write")
		}
		time.Sleep(30 * time.Second)
		if !cache.TrySet("extra", 3) {
			t.Fatal("expired entry still occupies capacity")
		}
		if v, ok := cache.Get("long"); !ok || v != 1 {
			t.Fatal("live entry changed")
		}
		if _, ok := cache.Get("short"); ok {
			t.Fatal("short entry survived expiration")
		}
	})
}

func TestSweepKeepsEarlierExpiryAfterLongWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := New[string, int](time.Minute, 0)
		c.SetWithTTL("first", 1, time.Second)
		c.SetWithTTL("second", 2, 2*time.Second)
		time.Sleep(time.Second)
		c.Set("long", 3)
		time.Sleep(time.Second)
		c.Set("later", 4)
		if len(c.entries) != 2 {
			t.Fatalf("retained %d entries, want 2", len(c.entries))
		}
	})
}
