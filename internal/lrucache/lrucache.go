// Package lrucache is a small thread-safe LRU/TTL cache used for in-process
// caches such as boot payloads, save summaries and S3 object metadata.
package lrucache

import (
	"container/list"
	"sync"
	"time"
)

// Stats is a JSON-friendly snapshot of one cache.
type Stats struct {
	Entries     int64 `json:"entries"`
	Bytes       int64 `json:"bytes"`
	Hits        int64 `json:"hits"`
	Misses      int64 `json:"misses"`
	Evictions   int64 `json:"evictions"`
	Expirations int64 `json:"expirations"`
}

type item[K comparable, V any] struct {
	key       K
	value     V
	size      int64
	expiresAt time.Time
}

// Cache is a bounded LRU cache with optional byte-size accounting and TTL.
// maxEntries <= 0 disables the entry-count limit; maxBytes <= 0 disables the
// byte limit; ttl <= 0 disables expiration. A nil *Cache is safe to use.
type Cache[K comparable, V any] struct {
	mu          sync.Mutex
	maxEntries  int
	maxBytes    int64
	ttl         time.Duration
	ll          *list.List
	items       map[K]*list.Element
	bytes       int64
	hits        int64
	misses      int64
	evictions   int64
	expirations int64
	// Now is clock injection for tests; nil uses time.Now.
	Now func() time.Time
	// OnRemove, when set, is called for every value leaving the cache
	// (expiration, eviction, delete, overwrite, clear). It is invoked while
	// the cache lock is held, so it must be quick and must not call back into
	// the cache.
	OnRemove func(V)
	// Sliding extends an entry's TTL on every successful Get so frequently
	// requested entries stay warm instead of expiring after a fixed time.
	Sliding bool
}

// New creates a cache with the given limits.
func New[K comparable, V any](maxEntries int, maxBytes int64, ttl time.Duration) *Cache[K, V] {
	return &Cache[K, V]{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		ttl:        ttl,
		ll:         list.New(),
		items:      map[K]*list.Element{},
	}
}

func (c *Cache[K, V]) currentTime() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Cache[K, V]) removeElement(el *list.Element) {
	it := el.Value.(*item[K, V])
	delete(c.items, it.key)
	c.bytes -= it.size
	c.ll.Remove(el)
	if c.OnRemove != nil {
		c.OnRemove(it.value)
	}
}

// Get returns the cached value and whether it was present and unexpired.
func (c *Cache[K, V]) Get(key K) (V, bool) {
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
	it := el.Value.(*item[K, V])
	if !it.expiresAt.IsZero() && !c.currentTime().Before(it.expiresAt) {
		c.removeElement(el)
		c.expirations++
		c.misses++
		return zero, false
	}
	if c.Sliding && c.ttl > 0 {
		it.expiresAt = c.currentTime().Add(c.ttl)
	}
	c.ll.MoveToFront(el)
	c.hits++
	return it.value, true
}

// Put inserts or replaces key with value and size bytes. It reports false when
// the entry cannot fit because its size exceeds maxBytes or the cache is nil.
func (c *Cache[K, V]) Put(key K, value V, size int64) bool {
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
		it := el.Value.(*item[K, V])
		old := it.value
		c.bytes -= it.size
		it.value = value
		it.size = size
		it.expiresAt = expiresAt
		c.bytes += size
		c.ll.MoveToFront(el)
		if c.OnRemove != nil {
			c.OnRemove(old)
		}
	} else {
		it := &item[K, V]{key: key, value: value, size: size, expiresAt: expiresAt}
		el := c.ll.PushFront(it)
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

// Delete removes key if present.
func (c *Cache[K, V]) Delete(key K) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.removeElement(el)
	}
}

// Clear removes every entry.
func (c *Cache[K, V]) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.OnRemove != nil {
		for _, el := range c.items {
			c.OnRemove(el.Value.(*item[K, V]).value)
		}
	}
	c.items = map[K]*list.Element{}
	c.ll.Init()
	c.bytes = 0
}

// DeleteFunc removes every entry whose key matches the predicate.
func (c *Cache[K, V]) DeleteFunc(match func(K) bool) {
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

// Stats returns a snapshot of counters and current size.
func (c *Cache[K, V]) Stats() Stats {
	if c == nil {
		return Stats{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return Stats{
		Entries:     int64(len(c.items)),
		Bytes:       c.bytes,
		Hits:        c.hits,
		Misses:      c.misses,
		Evictions:   c.evictions,
		Expirations: c.expirations,
	}
}
