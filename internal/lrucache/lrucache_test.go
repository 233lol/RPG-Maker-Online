package lrucache

import (
	"sort"
	"sync"
	"testing"
	"time"
)

func TestEvictionByteLimitsAndStats(t *testing.T) {
	c := New[string, int](2, 0, 0)
	c.Put("a", 1, 1)
	c.Put("b", 2, 1)
	if _, ok := c.Get("a"); !ok {
		t.Fatal("expected a in cache")
	}
	c.Put("c", 3, 1) // evicts b, the least recently used entry
	if _, ok := c.Get("b"); ok {
		t.Fatal("expected b to be evicted")
	}
	if v, ok := c.Get("c"); !ok || v != 3 {
		t.Fatalf("c = %d, %v; want 3, true", v, ok)
	}
	stats := c.Stats()
	if stats.Entries != 2 || stats.Evictions != 1 || stats.Hits != 2 || stats.Misses != 1 {
		t.Fatalf("stats = %+v", stats)
	}

	byteCache := New[string, int](0, 10, 0)
	if !byteCache.Put("a", 1, 6) || !byteCache.Put("b", 2, 6) {
		t.Fatal("puts should succeed")
	}
	if _, ok := byteCache.Get("a"); ok {
		t.Fatal("expected a evicted by byte limit")
	}
	if stats := byteCache.Stats(); stats.Entries != 1 || stats.Bytes != 6 || stats.Evictions != 1 {
		t.Fatalf("byte cache stats = %+v", stats)
	}
	if byteCache.Put("huge", 3, 11) {
		t.Fatal("oversized entry should not be cached")
	}
	if stats := byteCache.Stats(); stats.Entries != 1 || stats.Bytes != 6 {
		t.Fatalf("oversized put changed stats: %+v", stats)
	}
	byteCache.Clear()
	if stats := byteCache.Stats(); stats.Entries != 0 || stats.Bytes != 0 {
		t.Fatalf("after clear stats = %+v", stats)
	}
}

func TestTTLExpirationAndClockInjection(t *testing.T) {
	c := New[string, int](10, 0, time.Hour)
	now := time.Unix(1000, 0)
	c.Now = func() time.Time { return now }
	c.Put("k", 7, 1)
	if v, ok := c.Get("k"); !ok || v != 7 {
		t.Fatalf("get = %d, %v", v, ok)
	}
	now = now.Add(2 * time.Hour)
	if _, ok := c.Get("k"); ok {
		t.Fatal("entry should expire after TTL")
	}
	stats := c.Stats()
	if stats.Entries != 0 || stats.Expirations != 1 || stats.Misses != 1 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestSlidingTTLRefreshesOnHit(t *testing.T) {
	c := New[string, int](10, 0, time.Hour)
	c.Sliding = true
	now := time.Unix(1000, 0)
	c.Now = func() time.Time { return now }
	c.Put("hot", 1, 1)
	c.Put("cold", 2, 1)
	for i := 0; i < 3; i++ {
		now = now.Add(40 * time.Minute)
		if v, ok := c.Get("hot"); !ok || v != 1 {
			t.Fatalf("hot entry expired on iteration %d", i)
		}
	}
	now = now.Add(40 * time.Minute)
	if _, ok := c.Get("cold"); ok {
		t.Fatal("untouched entry should expire")
	}
	if v, ok := c.Get("hot"); !ok || v != 1 {
		t.Fatal("sliding entry should still be warm")
	}
}

func TestDeleteDeleteFuncOnRemoveAndNilCache(t *testing.T) {
	c := New[string, int](0, 0, time.Minute)
	var removed []int
	c.OnRemove = func(v int) { removed = append(removed, v) }
	c.Put("a", 1, 1)
	c.Put("b", 2, 1)
	c.Put("c", 3, 1)
	c.Put("a", 10, 1) // overwrite reports the old value
	c.Delete("missing")
	c.DeleteFunc(func(k string) bool { return k == "b" })
	if _, ok := c.Get("b"); ok {
		t.Fatal("DeleteFunc did not remove b")
	}
	if v, ok := c.Get("a"); !ok || v != 10 {
		t.Fatalf("overwritten value = %d, %v", v, ok)
	}
	if len(removed) != 2 || removed[0] != 1 || removed[1] != 2 {
		t.Fatalf("OnRemove calls = %v, want [1 2]", removed)
	}
	c.Clear()
	sort.Ints(removed[2:])
	if len(removed) != 4 || removed[2] != 3 || removed[3] != 10 {
		t.Fatalf("Clear OnRemove calls = %v, want remaining values 3 and 10", removed)
	}

	var nilCache *Cache[string, int]
	nilCache.Delete("x")
	nilCache.DeleteFunc(func(string) bool { return true })
	nilCache.Clear()
	if nilCache.Put("x", 1, 1) {
		t.Fatal("nil cache accepted put")
	}
	if _, ok := nilCache.Get("x"); ok {
		t.Fatal("nil cache hit")
	}
	if stats := nilCache.Stats(); stats != (Stats{}) {
		t.Fatalf("nil stats = %+v", stats)
	}
}

func TestConcurrentAccess(t *testing.T) {
	c := New[string, int](64, 0, time.Minute)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			key := string(rune('a' + n%4))
			for j := 0; j < 200; j++ {
				c.Put(key, j, 1)
				_, _ = c.Get(key)
				_ = c.Stats()
			}
		}(i)
	}
	wg.Wait()
}
