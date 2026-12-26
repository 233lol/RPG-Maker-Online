package app

import (
	"time"

	"rpgmaker-online/internal/lrucache"
)

// CacheStats is a JSON-friendly snapshot of one in-process cache.
type CacheStats = lrucache.Stats

type PackCacheStats struct {
	Indexes        CacheStats `json:"indexes"`
	Files          CacheStats `json:"files"`
	Blocks         CacheStats `json:"blocks"`
	BlockSkip      CacheStats `json:"block_skip"`
	SourceVersions CacheStats `json:"source_versions"`
	Decoders       int        `json:"decoders"`
}

type RuntimeCacheStats struct {
	Summary CacheStats      `json:"summary"`
	Boot    CacheStats      `json:"boot"`
	Pack    *PackCacheStats `json:"pack,omitempty"`
}

// lruCache and newLRUCache keep the short in-package names used by callers;
// the implementation lives in internal/lrucache with its own tests.
type lruCache[K comparable, V any] = lrucache.Cache[K, V]

func newLRUCache[K comparable, V any](maxEntries int, maxBytes int64, ttl time.Duration) *lruCache[K, V] {
	return lrucache.New[K, V](maxEntries, maxBytes, ttl)
}

func (a *App) cacheStats() RuntimeCacheStats {
	stats := RuntimeCacheStats{
		Summary: a.summaryCache.Stats(),
		Boot:    a.bootCache.Stats(),
	}
	if a.packCache != nil {
		stats.Pack = a.packCache.stats()
	}
	return stats
}
