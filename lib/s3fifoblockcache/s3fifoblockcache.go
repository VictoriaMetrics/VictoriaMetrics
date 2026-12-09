// Package s3fifoblockcache implements a block cache with S3-FIFO eviction policy.
//
// See https://dl.acm.org/doi/10.1145/3600006.3613147
//
// The cache has the same API as lib/blockcache, so it can be used as a drop-in replacement.
package s3fifoblockcache

import (
	"flag"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/cespare/xxhash/v2"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/atomicutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/cgroup"
)

// The flag is kept for backwards compatibility after switching from lib/blockcache,
// since S3-FIFO prevents one-time accessed blocks from evicting frequently accessed blocks without counting cache misses.
var _ = flag.Int("blockcache.missesBeforeCaching", 2, "Deprecated: this flag does nothing")

// maxFreq is the maximum value for entry.freq.
const maxFreq = 3

// minHitsForMain is the minimum number of hits for the entry in the small queue for moving it to the main queue.
//
// Rarely executed heavy queries may read the same block twice in a row, and then never access it again.
// Entries with a single hit are evicted from the small queue in order to prevent from flooding the main queue with such blocks.
// See https://github.com/VictoriaMetrics/VictoriaMetrics/commit/010dc15d16
const minHitsForMain = 2

// stripesPerShard is the number of index stripes per shard.
//
// It must be a power of two.
const stripesPerShard = 4

// Cache caches Block entries.
//
// Call NewCache() for creating new Cache.
type Cache struct {
	// shards contains independent S3-FIFO caches. A key is stored in the shard selected by the key hash.
	//
	// A single set of queues for the whole cache doesn't scale, since cache misses on all the CPU cores
	// would contend on a single mutex when adding blocks to the cache.
	shards     []shard
	shardsMask uint64
}

// shard is S3-FIFO cache.
//
// Cache hits take only the lock on the index stripe for the given key. sync.Mutex is used instead of sync.RWMutex,
// since insertions and evictions lock the stripes frequently, and readers of sync.RWMutex sleep instead of spinning
// while a writer waits for the lock.
//
// Insertions and evictions are serialized by shard.mu.
type shard struct {
	stripes [stripesPerShard]indexStripe

	// sizeBytes is the total size of entries stored in the shard.
	sizeBytes atomic.Int64

	// getMaxSizeBytes() is a callback, which returns the maximum allowed shard size in bytes.
	getMaxSizeBytes func() int

	// mu protects all the fields below and entry fields, which aren't accessed by getBlock.
	mu sync.Mutex

	// small is the probationary queue for newly added entries.
	small entryQueue

	// smallSizeBytes is the total size of entries in small.
	smallSizeBytes int

	// main contains entries with at least minHitsForMain hits while being in small, and entries found in ghost on insertion.
	main entryQueue

	// ghost contains hashes for keys, which were recently evicted from small with less than minHitsForMain hits.
	ghost ghostQueue

	// parts contains the head of the list of entries per Key.Part. It is used by removeBlocksForPart.
	parts map[any]*entry

	// entriesCount is the number of entries in the shard.
	entriesCount int

	// The padding prevents false sharing between shards.
	_ [atomicutil.CacheLineSize]byte
}

type indexStripeNopad struct {
	mu sync.Mutex

	// m maps Key hash to entry.
	m map[uint64]*entry

	requests atomic.Uint64
	misses   atomic.Uint64
}

type indexStripe struct {
	indexStripeNopad

	// The padding prevents false sharing between stripes.
	_ [atomicutil.CacheLineSize - unsafe.Sizeof(indexStripeNopad{})%atomicutil.CacheLineSize]byte
}

// Key represents a key, which uniquely identifies the Block.
type Key struct {
	// Part must contain a pointer to part structure where the block belongs to.
	Part any

	// Offset is the offset of the block in the part.
	Offset uint64
}

func (k *Key) hashUint64() uint64 {
	buf := (*[unsafe.Sizeof(*k)]byte)(unsafe.Pointer(k))
	return xxhash.Sum64(buf[:])
}

// Block is an item, which may be cached in the Cache.
type Block interface {
	// SizeBytes must return the approximate size of the given block in bytes.
	//
	// The returned size must not change while the block is in the cache.
	SizeBytes() int
}

type entry struct {
	k Key

	// h is the hash of k.
	h uint64

	// b is the cached block. It is protected by the index stripe mutex.
	b Block

	sizeBytes int

	// freq is the number of hits for the entry, up to maxFreq.
	// It is updated by getBlock without holding shard.mu.
	freq atomic.Uint32

	// inMain is set to true when the entry is in shard.main. Otherwise it is in shard.small.
	inMain bool

	// removed is set to true when the entry is removed by removeBlocksForPart while it is still in a queue.
	removed bool

	// partPrev and partNext link entries with the same k.Part.
	partPrev *entry
	partNext *entry
}

// NewCache creates new cache.
//
// Cache size in bytes is limited by the value returned by getMaxSizeBytes() callback.
// Call MustStop() in order to free up resources occupied by Cache.
func NewCache(getMaxSizeBytes func() int) *Cache {
	shardsCount := 1
	for shardsCount < cgroup.AvailableCPUs() {
		shardsCount *= 2
	}
	return newCache(getMaxSizeBytes, shardsCount)
}

func newCache(getMaxSizeBytes func() int, shardsCount int) *Cache {
	if shardsCount <= 0 || shardsCount&(shardsCount-1) != 0 {
		panic("BUG: shardsCount must be a power of two")
	}
	getMaxShardBytes := func() int {
		return getMaxSizeBytes() / shardsCount
	}
	c := &Cache{
		shards:     make([]shard, shardsCount),
		shardsMask: uint64(shardsCount - 1),
	}
	for i := range c.shards {
		c.shards[i].init(getMaxShardBytes)
	}
	return c
}

// MustStop frees up resources occupied by c.
func (c *Cache) MustStop() {
	for i := range c.shards {
		c.shards[i].reset()
	}
}

// GetBlock returns a block for the given key k from c.
//
// It returns nil if the block is missing in c.
func (c *Cache) GetBlock(k Key) Block {
	h := k.hashUint64()
	return c.shards[h&c.shardsMask].getBlock(k, h)
}

// TryPutBlock puts the given block b under the given key k into c.
//
// It returns true if b has been added to c or if c already contains a block for k.
// It returns false if b is bigger than the cache shard size or if c contains another key with the same hash.
func (c *Cache) TryPutBlock(k Key, b Block) bool {
	h := k.hashUint64()
	return c.shards[h&c.shardsMask].tryPutBlock(k, h, b)
}

// RemoveBlocksForPart removes all the blocks for the given part from the cache.
func (c *Cache) RemoveBlocksForPart(p any) {
	for i := range c.shards {
		c.shards[i].removeBlocksForPart(p)
	}
}

// Len returns the number of blocks in the cache c.
func (c *Cache) Len() int {
	n := 0
	for i := range c.shards {
		s := &c.shards[i]
		s.mu.Lock()
		n += s.entriesCount
		s.mu.Unlock()
	}
	return n
}

// SizeBytes returns an approximate size in bytes of all the blocks stored in the cache c.
func (c *Cache) SizeBytes() int {
	n := 0
	for i := range c.shards {
		n += int(c.shards[i].sizeBytes.Load())
	}
	return n
}

// SizeMaxBytes returns the max allowed size in bytes for c.
func (c *Cache) SizeMaxBytes() int {
	n := 0
	for i := range c.shards {
		n += c.shards[i].getMaxSizeBytes()
	}
	return n
}

// Requests returns the number of requests served by c.
func (c *Cache) Requests() uint64 {
	n := uint64(0)
	for i := range c.shards {
		for j := range c.shards[i].stripes {
			n += c.shards[i].stripes[j].requests.Load()
		}
	}
	return n
}

// Misses returns the number of cache misses for c.
func (c *Cache) Misses() uint64 {
	n := uint64(0)
	for i := range c.shards {
		for j := range c.shards[i].stripes {
			n += c.shards[i].stripes[j].misses.Load()
		}
	}
	return n
}

func (s *shard) init(getMaxSizeBytes func() int) {
	s.getMaxSizeBytes = getMaxSizeBytes
	for i := range s.stripes {
		s.stripes[i].m = make(map[uint64]*entry)
	}
	s.parts = make(map[any]*entry)
	s.ghost.init()
}

func (s *shard) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i := range s.stripes {
		st := &s.stripes[i]
		st.mu.Lock()
		st.m = make(map[uint64]*entry)
		st.mu.Unlock()
	}
	s.small = entryQueue{}
	s.smallSizeBytes = 0
	s.main = entryQueue{}
	s.ghost.init()
	s.parts = make(map[any]*entry)
	s.entriesCount = 0
	s.sizeBytes.Store(0)
}

// getStripe returns the index stripe for the key hash h.
//
// The lower bits of h are used for selecting the shard, so use the upper bits here.
func (s *shard) getStripe(h uint64) *indexStripe {
	return &s.stripes[(h>>32)&(stripesPerShard-1)]
}

func (s *shard) getBlock(k Key, h uint64) Block {
	st := s.getStripe(h)
	st.requests.Add(1)

	var b Block
	st.mu.Lock()
	e := st.m[h]
	if e != nil && e.k == k {
		b = e.b
	}
	st.mu.Unlock()

	if b == nil {
		st.misses.Add(1)
		return nil
	}

	// Do not write to the entry when freq already reached the limit,
	// in order to avoid cache line bouncing between CPU cores for frequently accessed entries.
	// Concurrent hits may push freq a bit over maxFreq. This is harmless, since the eviction caps it.
	if e.freq.Load() < maxFreq {
		e.freq.Add(1)
	}
	return b
}

func (s *shard) tryPutBlock(k Key, h uint64, b Block) bool {
	sizeBytes := b.SizeBytes()
	maxSizeBytes := s.getMaxSizeBytes()
	if sizeBytes > maxSizeBytes {
		return false
	}

	// Do not wait for the lock if it is held by a concurrent goroutine. Skip caching the block instead.
	// It will be cached on one of the next cache misses. Waiting for the lock doesn't scale,
	// since cache misses on all the CPU cores would contend on a few shard mutexes.
	if !s.mu.TryLock() {
		return false
	}
	defer s.mu.Unlock()

	st := s.getStripe(h)

	// It is safe to release the stripe lock before adding the entry below,
	// since entries are added and removed only under s.mu.
	st.mu.Lock()
	eExisting := st.m[h]
	st.mu.Unlock()
	if eExisting != nil {
		// Either a concurrent goroutine has already added the block,
		// or another key with the same hash is in the cache. Hash collisions are extremely rare,
		// so do not bother storing colliding keys.
		return eExisting.k == k
	}

	for int(s.sizeBytes.Load())+sizeBytes > maxSizeBytes {
		if !s.evict(maxSizeBytes) {
			break
		}
	}

	e := &entry{
		k:         k,
		h:         h,
		b:         b,
		sizeBytes: sizeBytes,
	}
	if s.ghost.remove(h) {
		// The key has been evicted from small recently, so it is accessed again.
		e.inMain = true
		s.main.push(e)
	} else {
		s.small.push(e)
		s.smallSizeBytes += sizeBytes
	}
	s.addToPart(e)
	s.entriesCount++
	s.sizeBytes.Add(int64(sizeBytes))

	st.mu.Lock()
	st.m[h] = e
	st.mu.Unlock()

	return true
}

func (s *shard) removeBlocksForPart(p any) {
	s.mu.Lock()
	defer s.mu.Unlock()

	e := s.parts[p]
	if e == nil {
		return
	}
	delete(s.parts, p)

	for e != nil {
		next := e.partNext
		e.partPrev = nil
		e.partNext = nil

		// Entries cannot be removed from the middle of the queues,
		// so mark them as removed. They are dropped when they reach the queue head
		// or when the queue is compacted.
		e.removed = true
		if e.inMain {
			s.main.removedCount++
		} else {
			s.small.removedCount++
			s.smallSizeBytes -= e.sizeBytes
		}
		s.unindex(e)

		e = next
	}

	s.small.compactIfNeeded()
	s.main.compactIfNeeded()
}

// evict removes a single entry from s.
//
// It returns false if s is empty.
func (s *shard) evict(maxSizeBytes int) bool {
	if s.smallSizeBytes >= maxSizeBytes/10 {
		if s.evictSmall() {
			return true
		}
	}
	if s.evictMain() {
		return true
	}
	// main is empty. evictSmall may move all the entries from small to main, so try main again after that.
	if s.evictSmall() {
		return true
	}
	return s.evictMain()
}

// evictSmall removes the first entry with less than minHitsForMain hits from s.small.
//
// Entries with at least minHitsForMain hits are moved to s.main. It returns false if s.small becomes empty.
func (s *shard) evictSmall() bool {
	for {
		e := s.small.pop()
		if e == nil {
			return false
		}
		if e.removed {
			s.small.removedCount--
			continue
		}

		s.smallSizeBytes -= e.sizeBytes
		if e.freq.Load() >= minHitsForMain {
			e.freq.Store(0)
			e.inMain = true
			s.main.push(e)
			continue
		}

		s.removeEntry(e)
		// Use the number of entries in the shard as ghost size, so recently evicted keys
		// could be recognized even if s.main is still small after the start.
		s.ghost.add(e.h, s.entriesCount)
		return true
	}
}

// evictMain removes the first entry without hits from s.main.
//
// Entries with hits are moved to the end of s.main with decremented freq. It returns false if s.main is empty.
func (s *shard) evictMain() bool {
	// Limit the number of re-insertions, since concurrent getBlock calls may increase freq while the loop runs.
	maxReinserts := (maxFreq + 1) * s.main.n
	for {
		e := s.main.pop()
		if e == nil {
			return false
		}
		if e.removed {
			s.main.removedCount--
			continue
		}

		if f := e.freq.Load(); f > 0 && maxReinserts > 0 {
			maxReinserts--
			e.freq.Store(min(f, maxFreq) - 1)
			s.main.push(e)
			continue
		}

		s.removeEntry(e)
		return true
	}
}

// removeEntry removes e, which has been already popped from a queue, from s.
func (s *shard) removeEntry(e *entry) {
	s.removeFromPart(e)
	s.unindex(e)
}

// unindex removes e from the index, so it is no longer visible to getBlock.
func (s *shard) unindex(e *entry) {
	st := s.getStripe(e.h)
	st.mu.Lock()
	delete(st.m, e.h)
	// Release the block memory, since e may stay in a queue until it is dropped from there.
	e.b = nil
	st.mu.Unlock()

	s.entriesCount--
	s.sizeBytes.Add(-int64(e.sizeBytes))
}

func (s *shard) addToPart(e *entry) {
	head := s.parts[e.k.Part]
	if head != nil {
		head.partPrev = e
		e.partNext = head
	}
	s.parts[e.k.Part] = e
}

func (s *shard) removeFromPart(e *entry) {
	prev := e.partPrev
	next := e.partNext
	if next != nil {
		next.partPrev = prev
	}
	if prev != nil {
		prev.partNext = next
	} else if next != nil {
		s.parts[e.k.Part] = next
	} else {
		// Remove the reference to the part, so Go GC could free up memory occupied by it.
		delete(s.parts, e.k.Part)
	}
	e.partPrev = nil
	e.partNext = nil
}
