package core

import (
	"container/list"
	"strings"
	"sync"
)

type cacheEntry struct {
	key   string
	value string
}

// LRUCache is a thread-safe fixed-capacity LRU cache for translated strings.
type LRUCache struct {
	mu       sync.Mutex
	capacity int
	ll       *list.List
	items    map[string]*list.Element
}

func NewLRUCache(capacity int) *LRUCache {
	if capacity <= 0 {
		capacity = 512
	}
	return &LRUCache{
		capacity: capacity,
		ll:       list.New(),
		items:    make(map[string]*list.Element, capacity),
	}
}

func makeCacheKey(sourceLang, targetLang, text string) string {
	normalized := strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	return sourceLang + "->" + targetLang + "|" + normalized
}

func (c *LRUCache) Get(sourceLang, targetLang, text string) (string, bool) {
	key := makeCacheKey(sourceLang, targetLang, text)
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[key]; ok {
		c.ll.MoveToFront(elem)
		return elem.Value.(*cacheEntry).value, true
	}
	return "", false
}

func (c *LRUCache) Set(sourceLang, targetLang, text, translated string) {
	key := makeCacheKey(sourceLang, targetLang, text)
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[key]; ok {
		c.ll.MoveToFront(elem)
		elem.Value.(*cacheEntry).value = translated
		return
	}
	elem := c.ll.PushFront(&cacheEntry{key: key, value: translated})
	c.items[key] = elem
	if c.ll.Len() > c.capacity {
		oldest := c.ll.Back()
		if oldest != nil {
			c.ll.Remove(oldest)
			delete(c.items, oldest.Value.(*cacheEntry).key)
		}
	}
}

func (c *LRUCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ll.Init()
	c.items = make(map[string]*list.Element, c.capacity)
}
