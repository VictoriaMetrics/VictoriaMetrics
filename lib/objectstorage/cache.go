package objectstorage

import (
	"container/list"
	"errors"
	"fmt"
	"io"
	stdfs "io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/VictoriaMetrics/metrics"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fs"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
)

var (
	cacheHitsTotal      = metrics.NewCounter(`vm_objectstorage_cache_hits_total`)
	cacheMissesTotal    = metrics.NewCounter(`vm_objectstorage_cache_misses_total`)
	cacheEvictionsTotal = metrics.NewCounter(`vm_objectstorage_cache_evictions_total`)
)

type CacheOptions struct {
	// MaxDiskSpaceUsageBytes is an optional maximum disk space cache can use.
	// The least recently used entries are dropped if the disk space usage exceeds this limit.
	// 0 means no limit.
	MaxDiskSpaceUsageBytes int64
	// Path is a directory for the cache.
	Path string
}

// cache is an on-disk LRU cache of byte entries keyed by strings.
//
// Entries are expected to never change, so there is no protection against concurrent put and remove calls.
// The caller must call remove after modifying the corresponding data.
type cache struct {
	dir     string
	maxSize int64

	mu   sync.Mutex
	size int64
	// lru holds *cacheEntry values; the most recently used entry is at the front.
	lru     *list.List
	entries map[string]*list.Element
}

type cacheEntry struct {
	key  string
	size int64
}

const entryFileSuffix = ".chunk"

func openCache(cfg CacheOptions) *cache {
	if cfg.Path == "" {
		logger.Fatalf("cache path is not set")
	}
	if cfg.MaxDiskSpaceUsageBytes < 0 {
		logger.Fatalf("max disk space usage bytes must be >= 0; got %d", cfg.MaxDiskSpaceUsageBytes)
	}
	c := &cache{
		dir:     cfg.Path,
		maxSize: cfg.MaxDiskSpaceUsageBytes,
		lru:     list.New(),
		entries: make(map[string]*list.Element),
	}
	fs.MustMkdirIfNotExist(c.dir)
	c.mustLoad()
	return c
}

// get returns the value for key and reports whether the entry was found.
//
// A negative wantSize disables the entry size check.
func (c *cache) get(key string, wantSize int64) ([]byte, bool) {
	f, ok := c.getInternal(key, wantSize)
	if !ok {
		return nil, false
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		c.remove(key)
		return nil, false
	}
	return data, true
}

// getRange reads up to len(buf) bytes into buf from the entry for key starting at offset.
//
// It returns the number of bytes read and whether the entry was found.
func (c *cache) getRange(key string, buf []byte, offset int64, wantSize int64) (int, bool) {
	f, ok := c.getInternal(key, wantSize)
	if !ok {
		return 0, false
	}
	defer f.Close()
	n, err := f.ReadAt(buf, offset)
	if err != nil && err != io.EOF {
		c.remove(key)
		return 0, false
	}
	return n, true
}

func (c *cache) getInternal(key string, wantSize int64) (*os.File, bool) {
	c.mu.Lock()
	elem := c.entries[key]
	if elem != nil {
		if wantSize >= 0 && elem.Value.(*cacheEntry).size != wantSize {
			c.removeLocked(elem)
			elem = nil
		} else {
			c.lru.MoveToFront(elem)
		}
	}
	c.mu.Unlock()
	if elem == nil {
		cacheMissesTotal.Inc()
		return nil, false
	}

	p := c.entryPath(key)
	f, err := os.Open(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// The entry file has been removed outside the cache, so drop the entry in order to allow storing it again.
			c.mu.Lock()
			if c.entries[key] == elem {
				c.removeLocked(elem)
			}
			c.mu.Unlock()
			cacheMissesTotal.Inc()
			return nil, false
		}
		c.remove(key)
		cacheMissesTotal.Inc()
		return nil, false
	}
	cacheHitsTotal.Inc()
	return f, true
}

// put stores data under the given key.
func (c *cache) put(key string, data []byte) {
	if c.maxSize > 0 && int64(len(data)) > c.maxSize {
		// The entry doesn't fit the cache, so caching it would only evict all the other entries.
		return
	}

	c.mu.Lock()
	_, exists := c.entries[key]
	c.mu.Unlock()
	if exists {
		return
	}

	p := c.entryPath(key)
	fs.MustMkdirIfNotExist(filepath.Dir(p))
	// The entry size is verified on reads, so the data isn't fsynced.
	if err := writeFile(p, data); err != nil {
		logger.Warnf("cannot store cache entry %q: %s", key, err)
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.entries[key]; ok {
		// The entry has been stored concurrently.
		return
	}
	e := &cacheEntry{
		key:  key,
		size: int64(len(data)),
	}
	c.entries[key] = c.lru.PushFront(e)
	c.size += e.size
	c.evictLocked()
}

func (c *cache) remove(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem := c.entries[key]; elem != nil {
		c.removeLocked(elem)
	}
}

func writeFile(path string, data []byte) error {
	tmpPath := fmt.Sprintf("%s.tmp.%d", path, tmpFileNum.Add(1))
	if err := os.WriteFile(tmpPath, data, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

var tmpFileNum atomic.Uint64

// removePrefix removes all the entries with keys starting with prefix.
func (c *cache) removePrefix(prefix string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, elem := range c.entries {
		if strings.HasPrefix(key, prefix) {
			c.removeLocked(elem)
		}
	}
}

// evictLocked removes the least recently used entries until the disk space usage fits the limit.
func (c *cache) evictLocked() {
	for c.maxSize > 0 && c.size > c.maxSize {
		elem := c.lru.Back()
		if elem == nil {
			return
		}
		c.removeLocked(elem)
		cacheEvictionsTotal.Inc()
	}
}

func (c *cache) removeLocked(elem *list.Element) {
	e := c.lru.Remove(elem).(*cacheEntry)
	delete(c.entries, e.key)
	c.size -= e.size
	mustRemoveFile(c.entryPath(e.key))
}

func mustRemoveFile(path string) {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		logger.Panicf("FATAL: cannot remove %s: %s", path, err)
	}
}

func (c *cache) mustLoad() {
	type entryFile struct {
		key   string
		size  int64
		mtime time.Time
	}
	var files []entryFile
	var dirs []string
	err := filepath.WalkDir(c.dir, func(p string, d stdfs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		if fs.IsTemporaryFileName(d.Name()) {
			// A temporary file left by an interrupted fs.MustWriteAtomic call.
			return os.Remove(p)
		}
		rel, err := filepath.Rel(c.dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		key, ok := strings.CutSuffix(filepath.ToSlash(rel), entryFileSuffix)
		if !ok {
			// Not an entry file; leave it intact.
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		files = append(files, entryFile{
			key:   key,
			size:  info.Size(),
			mtime: info.ModTime(),
		})
		return nil
	})
	if err != nil {
		logger.Panicf("FATAL: cannot load cache from %s: %s", c.dir, err)
	}

	// Remove empty dirs left after removed entries. Nested dirs go first;
	// os.Remove doesn't remove non-empty dirs. dirs[0] is the cache dir itself.
	for i := len(dirs) - 1; i > 0; i-- {
		_ = os.Remove(dirs[i])
	}

	// Less recently written entries are evicted first.
	sort.Slice(files, func(i, j int) bool {
		return files[i].mtime.Before(files[j].mtime)
	})
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, f := range files {
		e := &cacheEntry{
			key:  f.key,
			size: f.size,
		}
		c.entries[f.key] = c.lru.PushFront(e)
		c.size += f.size
	}
	// The cache size limit may be reduced since the previous start.
	c.evictLocked()
	if len(c.entries) > 0 {
		logger.Infof("cache: restored %d entries (%.1f MiB) from %s", len(c.entries), float64(c.size)/(1<<20), c.dir)
	}
}

func (c *cache) entryPath(key string) string {
	return filepath.Join(c.dir, key) + entryFileSuffix
}
