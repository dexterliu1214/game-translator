package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLRUCacheBasicAndEviction(t *testing.T) {
	c := NewLRUCache(2)
	c.Set("en", "zh-Hant", "Hello  World", "你好世界")
	if v, ok := c.Get("en", "zh-Hant", "  Hello World "); !ok || v != "你好世界" {
		t.Fatalf("expected cache hit with normalized whitespace, got (%q, %v)", v, ok)
	}

	c.Set("en", "zh-Hant", "Second", "第二")
	// Refresh first so Second becomes LRU.
	c.Get("en", "zh-Hant", "Hello World")
	c.Set("en", "zh-Hant", "Third", "第三")

	if _, ok := c.Get("en", "zh-Hant", "Second"); ok {
		t.Fatalf("expected 'Second' to be evicted")
	}
	if v, ok := c.Get("en", "zh-Hant", "Hello World"); !ok || v != "你好世界" {
		t.Fatalf("expected 'Hello World' to remain cached")
	}
}

func TestLRUCacheOCRNoiseToleranceAndDigitSafety(t *testing.T) {
	c := NewLRUCache(16)
	c.Set("en", "zh-Hant", "New Quest Unlocked!", "新任務解鎖")

	// Edge OCR artifacts (bullet, quotes, dots, casing) should hit the same cache entry.
	variants := []string{
		"► New Quest Unlocked...",
		"• new quest unlocked",
		"“New Quest Unlocked”",
		"  NEW QUEST UNLOCKED: ",
	}
	for _, q := range variants {
		if v, ok := c.Get("en", "zh-Hant", q); !ok || v != "新任務解鎖" {
			t.Fatalf("expected variant %q to hit cache, got (%q, %v)", q, v, ok)
		}
	}

	// Digits must NOT collide!
	c.Set("en", "zh-Hant", "HP 100", "生命值 100")
	if _, ok := c.Get("en", "zh-Hant", "HP 200"); ok {
		t.Fatalf("expected 'HP 200' NOT to collide with 'HP 100'")
	}
}

func TestPersistentCacheSaveLoadAndSizeCap(t *testing.T) {
	cachePath := filepath.Join(t.TempDir(), "cache.json")

	// Very tight 500-byte disk cap to verify automatic size pruning.
	c1 := NewPersistentLRUCache(cachePath, 100, 500, 30*24*time.Hour)
	for i := 0; i < 30; i++ {
		src := "Quest dialogue number " + strings.Repeat("A", 15) + string(rune('a'+(i%26)))
		c1.Set("en", "zh-Hant", src, "任務對話譯文內容")
	}
	if err := c1.Flush(); err != nil {
		t.Fatalf("Flush failed: %v", err)
	}

	st, err := os.Stat(cachePath)
	if err != nil {
		t.Fatalf("cache file missing: %v", err)
	}
	if st.Size() > 600 {
		t.Fatalf("expected cache file strictly bounded near 500 bytes, got %d bytes", st.Size())
	}

	// Reload into fresh instance and verify most-recent entry survived.
	c2 := NewPersistentLRUCache(cachePath, 100, 500, 30*24*time.Hour)
	latestKey := "Quest dialogue number " + strings.Repeat("A", 15) + string(rune('a'+(29%26)))
	if v, ok := c2.Get("en", "zh-Hant", latestKey); !ok || v != "任務對話譯文內容" {
		t.Fatalf("expected latest entry to survive reload, got (%q, %v)", v, ok)
	}
	if c2.Len() >= 30 {
		t.Fatalf("expected older entries to be pruned by maxBytes, got len=%d", c2.Len())
	}
}

func TestPersistentCacheTTLExpiration(t *testing.T) {
	cachePath := filepath.Join(t.TempDir(), "cache.json")
	baseTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	c1 := NewPersistentLRUCache(cachePath, 100, DefaultCacheMaxBytes, 7*24*time.Hour)
	c1.nowFunc = func() time.Time { return baseTime }
	c1.Set("en", "zh-Hant", "Old Dialog", "舊對話")
	if err := c1.Flush(); err != nil {
		t.Fatalf("Flush failed: %v", err)
	}

	// Simulate 10 days later (> 7 day TTL): entry should expire on load.
	c2 := NewPersistentLRUCache("", 100, DefaultCacheMaxBytes, 7*24*time.Hour)
	c2.filePath = cachePath
	c2.nowFunc = func() time.Time { return baseTime.Add(10 * 24 * time.Hour) }
	c2.loadFromDisk()

	if c2.Len() != 0 {
		t.Fatalf("expected expired entries to be purged on load, got len=%d", c2.Len())
	}
}
