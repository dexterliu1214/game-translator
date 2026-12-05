package core

import (
	"container/list"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	DefaultCacheCapacity = 5000
	DefaultCacheMaxBytes = 2 * 1024 * 1024 // Hard cap: 2 MB max on disk
	DefaultCacheTTL      = 30 * 24 * time.Hour
	saveDebounceDelay    = 2 * time.Second
)

type cacheEntry struct {
	Key      string `json:"k"`
	Value    string `json:"v"`
	LastUsed int64  `json:"t"`
}

type persistedCacheFile struct {
	Version int          `json:"version"`
	Entries []cacheEntry `json:"entries"` // Ordered MRU -> LRU
}

// LRUCache is a thread-safe, strictly bounded (count + byte size + TTL) LRU cache
// with debounced atomic disk persistence and OCR-noise-tolerant key normalization.
type LRUCache struct {
	mu       sync.Mutex
	capacity int
	maxBytes int
	ttl      time.Duration
	filePath string

	ll        *list.List
	items     map[string]*list.Element
	dirty     bool
	saveTimer *time.Timer
	nowFunc   func() time.Time
}

// DefaultCachePath returns the OS-standard cache file path:
// - Windows: %LOCALAPPDATA%\GameTranslator\cache.json
// - macOS:   ~/Library/Caches/GameTranslator/cache.json
// - Linux:   ~/.cache/GameTranslator/cache.json
func DefaultCachePath() string {
	dir, err := os.UserCacheDir()
	if err != nil || dir == "" {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "GameTranslator", "cache.json")
}

// NewLRUCache creates an in-memory-only LRU cache (useful for tests).
func NewLRUCache(capacity int) *LRUCache {
	return NewPersistentLRUCache("", capacity, DefaultCacheMaxBytes, DefaultCacheTTL)
}

// NewPersistentLRUCache creates a bounded LRU cache backed by filePath (if non-empty).
// It automatically loads existing non-expired entries from disk.
func NewPersistentLRUCache(filePath string, capacity, maxBytes int, ttl time.Duration) *LRUCache {
	if capacity <= 0 {
		capacity = DefaultCacheCapacity
	}
	if maxBytes <= 0 {
		maxBytes = DefaultCacheMaxBytes
	}
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}
	c := &LRUCache{
		capacity: capacity,
		maxBytes: maxBytes,
		ttl:      ttl,
		filePath: filePath,
		ll:       list.New(),
		items:    make(map[string]*list.Element, min(capacity, 512)),
		nowFunc:  time.Now,
	}
	if filePath != "" {
		c.loadFromDisk()
	}
	return c
}

var punctReplacer = strings.NewReplacer(
	"\u201c", "\"", "\u201d", "\"", // curly double quotes
	"\u2018", "'", "\u2019", "'", // curly single quotes
	"\u300c", "\"", "\u300d", "\"", // CJK corner brackets
	"\uff1a", ":", "\uff01", "!", "\uff1f", "?", "\uff0c", ",", "\u3002", ".",
	"\u2014", "-", "\u2013", "-", "\u2026", "...",
	"\u3000", " ", // full-width space
)

// NormalizeCacheText normalizes whitespace, common punctuation variants, case (for Latin),
// and trims stray leading/trailing OCR edge artifacts (bullets, borders, dots) while
// preserving all letters, CJK characters, and digits so numeric values never collide.
func NormalizeCacheText(text string) string {
	s := punctReplacer.Replace(strings.TrimSpace(text))
	s = strings.Join(strings.Fields(s), " ")
	s = strings.TrimFunc(s, isEdgeOCRNoise)
	s = strings.Join(strings.Fields(s), " ")
	return strings.ToLower(s)
}

func isEdgeOCRNoise(r rune) bool {
	if unicode.IsLetter(r) || unicode.IsDigit(r) {
		return false
	}
	if unicode.IsSpace(r) {
		return true
	}
	// Trim stray border/bullet/punctuation artifacts often picked up at the edges of game UI boxes.
	switch r {
	case '.', ',', ':', ';', '!', '?', '-', '_', '~', '|', '/', '\\',
		'\'', '"', '`', '*', '+', '=', '^',
		'•', '·', '▪', '▫', '▸', '▹', '►', '◄', '●', '○', '◆', '◇', '■', '□', '★', '☆', '※', '→', '←', '»', '«':
		return true
	}
	return false
}

func makeCacheKey(sourceLang, targetLang, text string) string {
	norm := NormalizeCacheText(text)
	if norm == "" {
		norm = strings.TrimSpace(text)
	}
	return sourceLang + "->" + targetLang + "|" + norm
}

func (c *LRUCache) Get(sourceLang, targetLang, text string) (string, bool) {
	key := makeCacheKey(sourceLang, targetLang, text)
	now := c.nowFunc().Unix()

	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[key]; ok {
		entry := elem.Value.(*cacheEntry)
		if c.isExpiredLocked(entry.LastUsed, now) {
			c.ll.Remove(elem)
			delete(c.items, key)
			c.markDirtyLocked()
			return "", false
		}
		entry.LastUsed = now
		c.ll.MoveToFront(elem)
		return entry.Value, true
	}
	return "", false
}

func (c *LRUCache) Set(sourceLang, targetLang, text, translated string) {
	if strings.TrimSpace(text) == "" || strings.TrimSpace(translated) == "" {
		return
	}
	// Skip storing abnormally huge OCR dumps to keep cache lean.
	if len(text) > 1024 || len(translated) > 2048 {
		return
	}

	key := makeCacheKey(sourceLang, targetLang, text)
	now := c.nowFunc().Unix()

	c.mu.Lock()
	defer c.mu.Unlock()

	if elem, ok := c.items[key]; ok {
		entry := elem.Value.(*cacheEntry)
		entry.Value = translated
		entry.LastUsed = now
		c.ll.MoveToFront(elem)
		c.markDirtyLocked()
		return
	}

	elem := c.ll.PushFront(&cacheEntry{
		Key:      key,
		Value:    translated,
		LastUsed: now,
	})
	c.items[key] = elem
	c.evictOverflowLocked(now)
	c.markDirtyLocked()
}

func (c *LRUCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len()
}

func (c *LRUCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ll.Init()
	c.items = make(map[string]*list.Element)
	c.markDirtyLocked()
}

// Flush immediately persists pending changes to disk (atomic write).
func (c *LRUCache) Flush() error {
	if c.filePath == "" {
		return nil
	}

	c.mu.Lock()
	if c.saveTimer != nil {
		c.saveTimer.Stop()
		c.saveTimer = nil
	}
	if !c.dirty {
		c.mu.Unlock()
		return nil
	}
	now := c.nowFunc().Unix()
	c.evictOverflowLocked(now)

	// Build bounded snapshot ordered MRU -> LRU, enforcing maxBytes hard cap.
	entries := make([]cacheEntry, 0, c.ll.Len())
	estBytes := 32 // JSON wrapper overhead
	for e := c.ll.Front(); e != nil; e = e.Next() {
		ent := *(e.Value.(*cacheEntry))
		if c.isExpiredLocked(ent.LastUsed, now) {
			continue
		}
		entrySize := len(ent.Key) + len(ent.Value) + 40
		if estBytes+entrySize > c.maxBytes && len(entries) > 0 {
			break
		}
		entries = append(entries, ent)
		estBytes += entrySize
	}
	c.dirty = false
	path := c.filePath
	c.mu.Unlock()

	return writeCacheAtomic(path, persistedCacheFile{
		Version: 1,
		Entries: entries,
	})
}

// Close flushes any pending changes to disk cleanly.
func (c *LRUCache) Close() {
	if err := c.Flush(); err != nil {
		log.Printf("[cache] flush error: %v", err)
	}
}

func (c *LRUCache) isExpiredLocked(lastUsed, now int64) bool {
	if c.ttl <= 0 || lastUsed <= 0 {
		return false
	}
	return (now - lastUsed) > int64(c.ttl.Seconds())
}

func (c *LRUCache) evictOverflowLocked(now int64) {
	// 1. Evict excess count from LRU tail.
	for c.ll.Len() > c.capacity {
		oldest := c.ll.Back()
		if oldest == nil {
			break
		}
		c.ll.Remove(oldest)
		delete(c.items, oldest.Value.(*cacheEntry).Key)
	}
	// 2. Evict expired entries from LRU tail.
	for {
		oldest := c.ll.Back()
		if oldest == nil {
			break
		}
		ent := oldest.Value.(*cacheEntry)
		if !c.isExpiredLocked(ent.LastUsed, now) {
			break
		}
		c.ll.Remove(oldest)
		delete(c.items, ent.Key)
	}
}

func (c *LRUCache) markDirtyLocked() {
	if c.filePath == "" {
		return
	}
	c.dirty = true
	if c.saveTimer == nil {
		c.saveTimer = time.AfterFunc(saveDebounceDelay, func() {
			if err := c.Flush(); err != nil {
				log.Printf("[cache] background save error: %v", err)
			}
		})
	} else {
		c.saveTimer.Reset(saveDebounceDelay)
	}
}

func (c *LRUCache) loadFromDisk() {
	data, err := os.ReadFile(c.filePath)
	if err != nil {
		return
	}
	var pf persistedCacheFile
	if err := json.Unmarshal(data, &pf); err != nil {
		log.Printf("[cache] ignoring corrupt cache file %s: %v", c.filePath, err)
		return
	}

	now := c.nowFunc().Unix()
	c.mu.Lock()
	defer c.mu.Unlock()

	// Entries on disk are ordered MRU -> LRU; push to back in order to preserve exact LRU rank.
	estBytes := 32
	for _, ent := range pf.Entries {
		if ent.Key == "" || ent.Value == "" {
			continue
		}
		if c.isExpiredLocked(ent.LastUsed, now) {
			continue
		}
		if _, dup := c.items[ent.Key]; dup {
			continue
		}
		if c.ll.Len() >= c.capacity {
			break
		}
		entrySize := len(ent.Key) + len(ent.Value) + 40
		if estBytes+entrySize > c.maxBytes && c.ll.Len() > 0 {
			break
		}
		cp := ent
		elem := c.ll.PushBack(&cp)
		c.items[cp.Key] = elem
		estBytes += entrySize
	}
	log.Printf("[cache] loaded %d entries from %s", c.ll.Len(), c.filePath)
}

func writeCacheAtomic(path string, pf persistedCacheFile) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	data, err := json.Marshal(pf)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
