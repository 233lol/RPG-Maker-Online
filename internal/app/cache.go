package app

import (
	"container/list"
	"sync"
	"time"
)

// CacheStats is a JSON-friendly snapshot of one in-process cache.
type CacheStats struct {
	Entries     int64 `json:"entries"`
	Bytes       int64 `json:"bytes"`
	Hits        int64 `json:"hits"`
	Misses      int64 `json:"misses"`
	Evictions   int64 `json:"evictions"`
	Expirations int64 `json:"expirations"`
}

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

type lruItem[K comparable, V any] struct {
	key       K
	value     V
	size      int64
	expiresAt time.Time
}

// lruCache is a small thread-safe LRU/TTL cache used for the boot payload and
// save summary caches. maxEntries <= 0 disables the entry-count limit;
// maxBytes <= 0 disables the byte limit; ttl <= 0 disables expiration.
type lruCache[K comparable, V any] struct {
	mu          sync.Mutex
	maxEntries  int
	maxBytes    int64
	ttl         time.Duration
	now         func() time.Time
	ll          *list.List
	items       map[K]*list.Element
	bytes       int64
	hits        int64
	misses      int64
	evictions   int64
	expirations int64
	// onRemove, when set, is called for every value leaving the cache
	// (expiration, eviction, delete, overwrite, clear). It is invoked while
	// the cache lock is held, so it must be quick and must not call back into
	// the cache.
	onRemove func(V)
}

func newLRUCache[K comparable, V any](maxEntries int, maxBytes int64, ttl time.Duration) *lruCache[K, V] {
	return &lruCache[K, V]{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		ttl:        ttl,
		now:        time.Now,
		ll:         list.New(),
		items:      make(map[K]*list.Element),
	}
}

func (c *lruCache[K, V]) currentTime() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *lruCache[K, V]) removeElement(el *list.Element) {
	item := el.Value.(*lruItem[K, V])
	delete(c.items, item.key)
	c.bytes -= item.size
	c.ll.Remove(el)
	if c.onRemove != nil {
		c.onRemove(item.value)
	}
}

func (c *lruCache[K, V]) Get(key K) (V, bool) {
	var zero V
	if c == nil {
		return zero, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		c.misses++
		return zero, false
	}
	item := el.Value.(*lruItem[K, V])
	if !item.expiresAt.IsZero() && !c.currentTime().Before(item.expiresAt) {
		c.removeElement(el)
		c.expirations++
		c.misses++
		return zero, false
	}
	c.ll.MoveToFront(el)
	c.hits++
	return item.value, true
}

func (c *lruCache[K, V]) Put(key K, value V, size int64) bool {
	if c == nil {
		return false
	}
	if size < 0 {
		size = 0
	}
	if c.maxBytes > 0 && size > c.maxBytes {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var expiresAt time.Time
	if c.ttl > 0 {
		expiresAt = c.currentTime().Add(c.ttl)
	}
	if el, ok := c.items[key]; ok {
		item := el.Value.(*lruItem[K, V])
		old := item.value
		c.bytes -= item.size
		item.value = value
		item.size = size
		item.expiresAt = expiresAt
		c.bytes += size
		c.ll.MoveToFront(el)
		if c.onRemove != nil {
			c.onRemove(old)
		}
	} else {
		item := &lruItem[K, V]{key: key, value: value, size: size, expiresAt: expiresAt}
		el := c.ll.PushFront(item)
		c.items[key] = el
		c.bytes += size
	}
	for {
		overCount := c.maxEntries > 0 && len(c.items) > c.maxEntries
		overBytes := c.maxBytes > 0 && c.bytes > c.maxBytes
		if !overCount && !overBytes {
			break
		}
		back := c.ll.Back()
		if back == nil {
			break
		}
		c.removeElement(back)
		c.evictions++
	}
	return true
}

func (c *lruCache[K, V]) Delete(key K) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.removeElement(el)
	}
}

func (c *lruCache[K, V]) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.onRemove != nil {
		for _, el := range c.items {
			c.onRemove(el.Value.(*lruItem[K, V]).value)
		}
	}
	c.items = make(map[K]*list.Element)
	c.ll.Init()
	c.bytes = 0
}

// DeleteFunc removes every entry whose key matches the predicate.
func (c *lruCache[K, V]) DeleteFunc(match func(K) bool) {
	if c == nil || match == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, el := range c.items {
		if match(k) {
			c.removeElement(el)
		}
	}
}

func (c *lruCache[K, V]) Stats() CacheStats {
	if c == nil {
		return CacheStats{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return CacheStats{
		Entries:     int64(len(c.items)),
		Bytes:       c.bytes,
		Hits:        c.hits,
		Misses:      c.misses,
		Evictions:   c.evictions,
		Expirations: c.expirations,
	}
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
