// Package lru provides a bounded cache for derived plugin settings and data.
package lru

import (
	"container/list"
	"sync"
)

type entry[K comparable, V any] struct {
	key   K
	value V
}

// Cache is safe for concurrent use. Cached values should be treated as immutable.
type Cache[K comparable, V any] struct {
	mu      sync.Mutex
	entries map[K]*list.Element
	order   list.List
}

// Get returns the cached value or computes it without holding the cache lock.
// Concurrent misses can compute the same value independently.
func (c *Cache[K, V]) Get(key K, limit int, compute func(K) V) V {
	c.mu.Lock()
	if elem := c.entries[key]; elem != nil {
		c.order.MoveToFront(elem)
		c.mu.Unlock()
		return elem.Value.(entry[K, V]).value
	}
	c.mu.Unlock()

	value := compute(key)
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem := c.entries[key]; elem != nil {
		c.order.MoveToFront(elem)
		return elem.Value.(entry[K, V]).value
	}
	if c.entries == nil {
		c.entries = make(map[K]*list.Element)
	}
	c.entries[key] = c.order.PushFront(entry[K, V]{key: key, value: value})
	if len(c.entries) > limit {
		old := c.order.Back()
		delete(c.entries, old.Value.(entry[K, V]).key)
		c.order.Remove(old)
	}
	return value
}
