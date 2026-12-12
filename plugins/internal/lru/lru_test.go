package lru

import (
	"sync"
	"testing"
)

func TestCacheEvictsLeastRecentlyUsed(t *testing.T) {
	var c Cache[string, string]
	compute := func(key string) string { return key }
	c.Get("first", 2, compute)
	c.Get("second", 2, compute)
	c.Get("first", 2, compute)
	c.Get("third", 2, compute)

	if got := c.Get("first", 2, func(string) string { return "miss" }); got != "first" {
		t.Fatal("recent entry was evicted")
	}
	if got := c.Get("second", 2, func(string) string { return "reloaded" }); got != "reloaded" {
		t.Fatal("least recently used entry was retained")
	}
}

func TestCacheConcurrentReadsAndEviction(t *testing.T) {
	var c Cache[int, int]
	var wg sync.WaitGroup
	for worker := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 100 {
				key := (worker + i) % 12
				if got := c.Get(key, 4, func(k int) int { return k * k }); got != key*key {
					t.Errorf("Get(%d) = %d, want %d", key, got, key*key)
				}
			}
		}()
	}
	wg.Wait()
	if got := len(c.entries); got != 4 {
		t.Fatalf("cache has %d entries, want 4", got)
	}
}
