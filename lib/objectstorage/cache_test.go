package objectstorage

import (
	"os"
	"testing"
)

func TestCacheSizeMismatchIsMiss(t *testing.T) {
	c := openCache(CacheOptions{Path: t.TempDir()})
	c.put("a", []byte("hello"))
	if v, ok := c.get("a", 5); !ok || string(v) != "hello" {
		t.Fatalf("unexpected get result: %q, %v", v, ok)
	}
	if _, ok := c.get("a", 7); ok {
		t.Fatalf("expecting miss on size mismatch")
	}
	if _, ok := c.get("a", -1); ok {
		t.Fatalf("mismatching entry must be dropped")
	}
}

func TestCacheCorruptedEntryIsMiss(t *testing.T) {
	dir := t.TempDir()
	c := openCache(CacheOptions{Path: dir})
	c.put("a", []byte("hello"))
	if err := os.Truncate(c.entryPath("a"), 2); err != nil {
		t.Fatal(err)
	}
	c2 := openCache(CacheOptions{Path: dir})
	if _, ok := c2.get("a", 5); ok {
		t.Fatalf("expecting miss for truncated entry")
	}
	c.put("b", []byte("x"))
	_ = os.Remove(c.entryPath("b"))
	if _, ok := c.get("b", 1); ok {
		t.Fatalf("expecting miss for removed file")
	}
}
