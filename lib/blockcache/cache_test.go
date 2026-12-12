package blockcache

import (
	"fmt"
	"sync"
	"testing"
)

type testBlock struct {
	sizeBytes int
}

func (tb *testBlock) SizeBytes() int {
	return tb.sizeBytes
}

type testPart struct {
	_ int
}

// TestCacheGetPut verifies basic get and put, a repeated put for the same key, the stats and rejection of too big blocks.
func TestCacheGetPut(t *testing.T) {
	const maxSizeBytes = 1024
	c := newCache(func() int { return maxSizeBytes }, 1)
	defer c.MustStop()

	p := &testPart{}
	k := Key{Part: p, Offset: 123}
	if b := c.GetBlock(k); b != nil {
		t.Fatalf("unexpected non-nil block for missing key: %v", b)
	}

	b := &testBlock{sizeBytes: 42}
	if !c.TryPutBlock(k, b) {
		t.Fatalf("cannot put block into the cache")
	}
	if b1 := c.GetBlock(k); b1 != b {
		t.Fatalf("unexpected block; got %v; want %v", b1, b)
	}
	// The second put for the same key must be no-op.
	if !c.TryPutBlock(k, &testBlock{sizeBytes: 1}) {
		t.Fatalf("unexpected false for putting the existing key")
	}
	if b1 := c.GetBlock(k); b1 != b {
		t.Fatalf("unexpected block after the second put; got %v; want %v", b1, b)
	}

	if n := c.Len(); n != 1 {
		t.Fatalf("unexpected Len(); got %d; want 1", n)
	}
	if n := c.SizeBytes(); n != 42 {
		t.Fatalf("unexpected SizeBytes(); got %d; want 42", n)
	}
	if n := c.SizeMaxBytes(); n != maxSizeBytes {
		t.Fatalf("unexpected SizeMaxBytes(); got %d; want %d", n, maxSizeBytes)
	}
	if n := c.Requests(); n != 3 {
		t.Fatalf("unexpected Requests(); got %d; want 3", n)
	}
	if n := c.Misses(); n != 1 {
		t.Fatalf("unexpected Misses(); got %d; want 1", n)
	}

	// Blocks bigger than the cache must not be cached.
	if c.TryPutBlock(Key{Part: p, Offset: 1}, &testBlock{sizeBytes: maxSizeBytes + 1}) {
		t.Fatalf("unexpected true for putting too big block")
	}
}

// TestCacheMaxSize verifies the cache size never exceeds the limit while many blocks are put into it.
func TestCacheMaxSize(t *testing.T) {
	const maxSizeBytes = 1000
	c := newCache(func() int { return maxSizeBytes }, 1)
	defer c.MustStop()

	p := &testPart{}
	for i := range 10000 {
		k := Key{Part: p, Offset: uint64(i)}
		if !c.TryPutBlock(k, &testBlock{sizeBytes: 1 + i%7}) {
			t.Fatalf("cannot put block #%d", i)
		}
		if i%3 == 0 {
			c.GetBlock(k)
		}
		if n := c.SizeBytes(); n > maxSizeBytes {
			t.Fatalf("cache size exceeds the limit after putting block #%d; got %d; want up to %d", i, n, maxSizeBytes)
		}
	}
	checkCacheConsistency(t, c)
}

// TestCacheScanResistance verifies a long scan of blocks, which are read once or twice, doesn't evict frequently accessed blocks.
func TestCacheScanResistance(t *testing.T) {
	f := func(scanReads int) {
		t.Helper()

		const maxSizeBytes = 1000
		c := newCache(func() int { return maxSizeBytes }, 1)
		defer c.MustStop()

		hotPart := &testPart{}
		const hotBlocksCount = 500
		for i := range hotBlocksCount {
			c.TryPutBlock(Key{Part: hotPart, Offset: uint64(i)}, &testBlock{sizeBytes: 1})
		}
		// Access hot blocks minHitsForMain times, so they move to main queue on eviction from small queue.
		for range minHitsForMain {
			for i := range hotBlocksCount {
				if c.GetBlock(Key{Part: hotPart, Offset: uint64(i)}) == nil {
					t.Fatalf("missing hot block #%d", i)
				}
			}
		}

		// Scan many blocks, which are read scanReads times in a row and are never accessed again.
		scanPart := &testPart{}
		for i := range 100 * maxSizeBytes {
			k := Key{Part: scanPart, Offset: uint64(i)}
			for range scanReads {
				if c.GetBlock(k) == nil {
					c.TryPutBlock(k, &testBlock{sizeBytes: 1})
				}
			}
		}

		for i := range hotBlocksCount {
			if c.GetBlock(Key{Part: hotPart, Offset: uint64(i)}) == nil {
				t.Fatalf("hot block #%d has been evicted by the scan with %d reads per block", i, scanReads)
			}
		}
		checkCacheConsistency(t, c)
	}

	f(1)
	f(2)
}

// TestCacheGhost verifies a block evicted from small queue goes straight to main queue when it is put again soon.
func TestCacheGhost(t *testing.T) {
	const maxSizeBytes = 100
	c := newCache(func() int { return maxSizeBytes }, 1)
	defer c.MustStop()

	p := &testPart{}
	k := Key{Part: p, Offset: 0}
	c.TryPutBlock(k, &testBlock{sizeBytes: 1})

	// Evict k from small queue without accessing it.
	// Do not put too many blocks, since this would drop k from ghost queue.
	for i := 1; i <= maxSizeBytes; i++ {
		c.TryPutBlock(Key{Part: p, Offset: uint64(i)}, &testBlock{sizeBytes: 1})
	}
	if c.GetBlock(k) != nil {
		t.Fatalf("the block must be evicted")
	}

	// The key must be put into main queue, since it is found in ghost queue.
	c.TryPutBlock(k, &testBlock{sizeBytes: 1})
	e := getEntry(c, k)
	if e == nil {
		t.Fatalf("missing the block after the second put")
	}
	if !e.inMain {
		t.Fatalf("the block must be in main queue after the second put")
	}
	checkCacheConsistency(t, c)
}

// TestCacheRemoveBlocksForPart verifies removing blocks of a part from both queues, and that the cache works after all the parts are removed.
func TestCacheRemoveBlocksForPart(t *testing.T) {
	const maxSizeBytes = 10000
	c := newCache(func() int { return maxSizeBytes }, 1)
	s := &c.shards[0]
	defer c.MustStop()

	parts := []*testPart{{}, {}, {}}
	for i := range 3000 {
		p := parts[i%len(parts)]
		k := Key{Part: p, Offset: uint64(i)}
		c.TryPutBlock(k, &testBlock{sizeBytes: 1})
		// Access every second block minHitsForMain times, so it moves to main queue on eviction from small queue.
		if i%2 == 0 {
			for range minHitsForMain {
				c.GetBlock(k)
			}
		}
	}
	// Move some blocks to main queue.
	for i := range 20000 {
		c.TryPutBlock(Key{Part: parts[0], Offset: uint64(3000 + i)}, &testBlock{sizeBytes: 1})
	}
	checkCacheConsistency(t, c)

	// Make sure the test removes blocks from main queue, so it doesn't pass just because the blocks have been evicted.
	if s.main.size == 0 {
		t.Fatalf("main queue must contain blocks before removing the part")
	}
	part1Blocks := 0
	for i := 1; i < 3000; i += len(parts) {
		if getEntry(c, Key{Part: parts[1], Offset: uint64(i)}) != nil {
			part1Blocks++
		}
	}
	if part1Blocks == 0 {
		t.Fatalf("the cache must contain blocks for the part before removing it")
	}

	c.RemoveBlocksForPart(parts[1])
	for i := 1; i < 3000; i += len(parts) {
		if c.GetBlock(Key{Part: parts[1], Offset: uint64(i)}) != nil {
			t.Fatalf("unexpected block #%d for the removed part", i)
		}
	}
	if _, ok := s.parts[parts[1]]; ok {
		t.Fatalf("the removed part must be missing in shard.parts")
	}
	checkCacheConsistency(t, c)

	c.RemoveBlocksForPart(parts[0])
	c.RemoveBlocksForPart(parts[2])
	if n := c.Len(); n != 0 {
		t.Fatalf("unexpected Len() after removing all the parts; got %d; want 0", n)
	}
	if n := c.SizeBytes(); n != 0 {
		t.Fatalf("unexpected SizeBytes() after removing all the parts; got %d; want 0", n)
	}
	if len(s.parts) != 0 {
		t.Fatalf("unexpected parts left after removing all the parts: %d", len(s.parts))
	}
	checkCacheConsistency(t, c)

	// The cache must work after removing all the parts.
	k := Key{Part: parts[0], Offset: 1}
	b := &testBlock{sizeBytes: 1}
	c.TryPutBlock(k, b)
	if b1 := c.GetBlock(k); b1 != b {
		t.Fatalf("unexpected block; got %v; want %v", b1, b)
	}
	checkCacheConsistency(t, c)
}

// TestCachePutGetReset verifies Reset removes all the blocks from the cache.
func TestCachePutGetReset(t *testing.T) {
	c := newCache(func() int { return 1 << 30 }, 4)
	defer c.MustStop()

	const blocksCount = 1000
	p := &testPart{}
	for i := range blocksCount {
		k := Key{Part: p, Offset: uint64(i)}
		b := &testBlock{sizeBytes: 1}
		if !c.TryPutBlock(k, b) {
			t.Fatalf("cannot put block #%d into the cache", i)
		}
		if b1 := c.GetBlock(k); b1 != b {
			t.Fatalf("unexpected block #%d; got %v; want %v", i, b1, b)
		}
	}
	if n := c.Len(); n != blocksCount {
		t.Fatalf("unexpected Len(); got %d; want %d", n, blocksCount)
	}
	checkCacheConsistency(t, c)

	c.Reset()
	if n := c.Len(); n != 0 {
		t.Fatalf("unexpected Len() after Reset(); got %d; want 0", n)
	}
	if n := c.SizeBytes(); n != 0 {
		t.Fatalf("unexpected SizeBytes() after Reset(); got %d; want 0", n)
	}
	for i := range blocksCount {
		if b := c.GetBlock(Key{Part: p, Offset: uint64(i)}); b != nil {
			t.Fatalf("unexpected block #%d after Reset(): %v", i, b)
		}
	}
	checkCacheConsistency(t, c)
}

// TestCacheRemoveBlocksForPartNotFull verifies removed entries don't pile up in the queues when the cache isn't full, so nothing is evicted.
func TestCacheRemoveBlocksForPartNotFull(t *testing.T) {
	c := newCache(func() int { return 1 << 30 }, 1)
	defer c.MustStop()
	s := &c.shards[0]

	// Removed entries must not accumulate in the queues when the cache isn't full, so nothing is evicted.
	for i := range 1000 {
		p := &testPart{}
		for j := range 100 {
			c.TryPutBlock(Key{Part: p, Offset: uint64(j)}, &testBlock{sizeBytes: 1})
		}
		c.RemoveBlocksForPart(p)
		if s.small.size > 2*100 {
			t.Fatalf("too many entries in small queue after %d iterations: %d", i, s.small.size)
		}
	}
	checkCacheConsistency(t, c)
}

// TestCacheConcurrent verifies concurrent gets, puts and part removals return correct blocks and keep the cache consistent.
func TestCacheConcurrent(t *testing.T) {
	const maxSizeBytes = 5000
	c := NewCache(func() int { return maxSizeBytes })
	defer c.MustStop()

	const workers = 8
	parts := make([]*testPart, 16)
	for i := range parts {
		parts[i] = &testPart{}
	}
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			for i := range 20000 {
				p := parts[(w+i)%len(parts)]
				k := Key{Part: p, Offset: uint64(i % 1000)}
				if b := c.GetBlock(k); b != nil {
					if b.SizeBytes() != 1+int(k.Offset%5) {
						panic(fmt.Errorf("BUG: unexpected block size for offset %d: %d", k.Offset, b.SizeBytes()))
					}
					continue
				}
				c.TryPutBlock(k, &testBlock{sizeBytes: 1 + int(k.Offset%5)})
				if i%5000 == 0 {
					c.RemoveBlocksForPart(p)
				}
			}
		})
	}
	wg.Wait()

	if n := c.SizeBytes(); n > maxSizeBytes {
		t.Fatalf("cache size exceeds the limit; got %d; want up to %d", n, maxSizeBytes)
	}
	checkCacheConsistency(t, c)
}

func getEntry(c *Cache, k Key) *entry {
	h := k.hashUint64()
	st := c.shards[h&c.mask].getStripe(h)
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.m[h]
}

// checkCacheConsistency verifies that the index, the queues, the per-part lists and the counters match each other.
func checkCacheConsistency(t *testing.T, c *Cache) {
	t.Helper()

	for i := range c.shards {
		checkShardConsistency(t, &c.shards[i])
	}
}

func checkShardConsistency(t *testing.T, s *shard) {
	t.Helper()

	s.mu.Lock()
	defer s.mu.Unlock()

	indexed := make(map[*entry]bool)
	for i := range s.stripes {
		st := &s.stripes[i]
		st.mu.Lock()
		for h, e := range st.m {
			if e.h != h {
				st.mu.Unlock()
				t.Fatalf("entry hash mismatch; got %d; want %d", e.h, h)
			}
			if s.getStripe(h) != st {
				st.mu.Unlock()
				t.Fatalf("entry is in the wrong index stripe")
			}
			if e.removed {
				st.mu.Unlock()
				t.Fatalf("removed entry is in the index")
			}
			indexed[e] = true
		}
		st.mu.Unlock()
	}

	sizeBytes := 0
	smallSizeBytes := 0
	queued := 0
	checkQueue := func(q *entryQueue, inMain bool) {
		removedCount := 0
		for i := range q.size {
			e := q.items[(q.head+i)&q.mask]
			if e.removed {
				removedCount++
				continue
			}
			if e.inMain != inMain {
				t.Fatalf("unexpected entry.inMain; got %v; want %v", e.inMain, inMain)
			}
			if !indexed[e] {
				t.Fatalf("queued entry is missing in the index")
			}
			queued++
			sizeBytes += e.sizeBytes
			if !inMain {
				smallSizeBytes += e.sizeBytes
			}
		}
		if removedCount != q.removedCount {
			t.Fatalf("unexpected removedCount; got %d; want %d", q.removedCount, removedCount)
		}
	}
	checkQueue(&s.small, false)
	checkQueue(&s.main, true)

	if queued != len(indexed) {
		t.Fatalf("the number of queued entries doesn't match the index; got %d; want %d", queued, len(indexed))
	}
	if s.entriesCount != len(indexed) {
		t.Fatalf("unexpected entriesCount; got %d; want %d", s.entriesCount, len(indexed))
	}
	if n := int(s.sizeBytes.Load()); n != sizeBytes {
		t.Fatalf("unexpected sizeBytes; got %d; want %d", n, sizeBytes)
	}
	if n := s.getMaxSizeBytes(); sizeBytes > n {
		t.Fatalf("shard size exceeds the limit; got %d; want up to %d", sizeBytes, n)
	}
	if s.smallSizeBytes != smallSizeBytes {
		t.Fatalf("unexpected smallSizeBytes; got %d; want %d", s.smallSizeBytes, smallSizeBytes)
	}

	inParts := 0
	for p, e := range s.parts {
		if e.partPrev != nil {
			t.Fatalf("the head of the part list must have nil partPrev")
		}
		for ; e != nil; e = e.partNext {
			if e.k.Part != p {
				t.Fatalf("entry is in the list for another part")
			}
			if e.partNext != nil && e.partNext.partPrev != e {
				t.Fatalf("broken part list")
			}
			if !indexed[e] {
				t.Fatalf("entry from the part list is missing in the index")
			}
			inParts++
		}
	}
	if inParts != len(indexed) {
		t.Fatalf("the number of entries in part lists doesn't match the index; got %d; want %d", inParts, len(indexed))
	}
}
