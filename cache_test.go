package main

import (
	"sync"
	"testing"
	"time"
)

func TestLRUCacheEvictionAndStats(t *testing.T) {
	c := newLRUCache[string, int](2, 0, 0)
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

	byteCache := newLRUCache[string, int](0, 10, 0)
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

func TestLRUCacheTTLExpiration(t *testing.T) {
	c := newLRUCache[string, int](10, 0, time.Hour)
	now := time.Unix(1000, 0)
	c.now = func() time.Time { return now }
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

func TestLRUCacheConcurrentAccess(t *testing.T) {
	c := newLRUCache[string, int](64, 0, time.Minute)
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

func TestAppCacheStatsAndClear(t *testing.T) {
	env := newTestEnv(t)
	env.app.putCachedSummary("test-key", SaveSummary{Kind: "slot"})
	if got, ok := env.app.getCachedSummary("test-key"); !ok || got.Kind != "slot" {
		t.Fatalf("cached summary = %+v, %v", got, ok)
	}
	stats := env.app.cacheStats()
	if stats.Summary.Entries != 1 || stats.Summary.Hits != 1 {
		t.Fatalf("cache stats = %+v", stats)
	}
	if stats.Pack == nil {
		t.Fatal("pack cache stats missing")
	}
	_ = stats.Pack.Decoders
	if stats.Pack.Indexes.Entries < 0 || stats.Pack.Files.Entries < 0 {
		t.Fatalf("unexpected pack cache stats: %+v", stats.Pack)
	}
	env.app.clearCaches()
	if stats := env.app.cacheStats(); stats.Summary.Entries != 0 || stats.Boot.Entries != 0 {
		t.Fatalf("cleared cache stats = %+v", stats)
	}
}
