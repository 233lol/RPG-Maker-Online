package app

import "testing"

func TestPruneRuntimeSessionCacheRemovesOnlyExpiredEntries(t *testing.T) {
	s := &Store{runtimeCache: map[runtimeSessionCacheKey]runtimeSessionCacheEntry{}}
	expired := runtimeSessionCacheKey{tokenHash: "expired", gameID: 1}
	valid := runtimeSessionCacheKey{tokenHash: "valid", gameID: 1}
	s.runtimeCache[expired] = runtimeSessionCacheEntry{expires: 100}
	s.runtimeCache[valid] = runtimeSessionCacheEntry{expires: 300}
	if n := s.pruneRuntimeSessionCache(200); n != 1 {
		t.Fatalf("pruned = %d, want 1", n)
	}
	if _, ok := s.runtimeCache[expired]; ok {
		t.Fatal("expired runtime cache entry was not removed")
	}
	if _, ok := s.runtimeCache[valid]; !ok {
		t.Fatal("valid runtime cache entry was removed")
	}
}

func TestRuntimeSessionCacheStaysBounded(t *testing.T) {
	s := &Store{runtimeCache: map[runtimeSessionCacheKey]runtimeSessionCacheEntry{}}
	ts := int64(1000)
	// Fill beyond the cap with entries that are still valid so the cache must
	// evict rather than wait for expiration.
	for i := 0; i < maxRuntimeSessionCacheEntries+50; i++ {
		key := runtimeSessionCacheKey{tokenHash: string(rune(i + 1)), gameID: 1}
		s.putRuntimeSessionCacheLocked(key, runtimeSessionCacheEntry{expires: ts + 3600}, ts)
	}
	if len(s.runtimeCache) > maxRuntimeSessionCacheEntries {
		t.Fatalf("runtime cache size = %d, want <= %d", len(s.runtimeCache), maxRuntimeSessionCacheEntries)
	}
}

func TestPutRuntimeSessionCachePrefersPruningExpiredEntries(t *testing.T) {
	s := &Store{runtimeCache: map[runtimeSessionCacheKey]runtimeSessionCacheEntry{}}
	ts := int64(1000)
	for i := 0; i < maxRuntimeSessionCacheEntries; i++ {
		key := runtimeSessionCacheKey{tokenHash: "old-" + string(rune(i+1)), gameID: 1}
		s.runtimeCache[key] = runtimeSessionCacheEntry{expires: ts - 10}
	}
	fresh := runtimeSessionCacheKey{tokenHash: "fresh", gameID: 1}
	s.putRuntimeSessionCacheLocked(fresh, runtimeSessionCacheEntry{expires: ts + 3600}, ts)
	if _, ok := s.runtimeCache[fresh]; !ok {
		t.Fatal("fresh entry missing")
	}
	if len(s.runtimeCache) != 1 {
		t.Fatalf("runtime cache size = %d, want 1 after pruning expired entries", len(s.runtimeCache))
	}
}
