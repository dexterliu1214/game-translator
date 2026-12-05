package core

import "testing"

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
