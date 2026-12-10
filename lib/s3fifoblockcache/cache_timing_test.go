package s3fifoblockcache

import (
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/cespare/xxhash/v2"
)

func BenchmarkCacheGet(b *testing.B) {
	c := NewCache(func() int {
		return 1024 * 1024 * 16
	})
	defer c.MustStop()
	const blocksCount = 10000
	blocks := make([]*testBlock, blocksCount)
	for i := range blocksCount {
		blocks[i] = &testBlock{}
		c.TryPutBlock(Key{Offset: uint64(i)}, blocks[i])
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(blocks)))
	b.RunParallel(func(pb *testing.PB) {
		var k Key
		for pb.Next() {
			for i := range blocksCount {
				k.Offset = uint64(i)
				b := c.GetBlock(k)
				if b != blocks[i] {
					panic(fmt.Errorf("unexpected block obtained from the cache; got %v; want %v", b, blocks[i]))
				}
			}
		}
	})
}

// BenchmarkCacheGetPut measures the cache under a working set, which is twice bigger than the cache.
func BenchmarkCacheGetPut(b *testing.B) {
	benchmarkCacheGetPut(b, 0)
}

// BenchmarkCacheGetPutMissPenalty is like BenchmarkCacheGetPut, but it simulates the cost of reading
// and decoding the block on cache miss.
func BenchmarkCacheGetPutMissPenalty(b *testing.B) {
	benchmarkCacheGetPut(b, 16*1024)
}

func benchmarkCacheGetPut(b *testing.B, missPenaltyBytes int) {
	const blocksCount = 10000
	c := NewCache(func() int {
		return blocksCount / 2
	})
	defer c.MustStop()
	blocks := make([]*testBlock, blocksCount)
	for i := range blocksCount {
		blocks[i] = &testBlock{sizeBytes: 1}
	}
	b.ReportAllocs()
	b.SetBytes(blocksCount)
	b.RunParallel(func(pb *testing.PB) {
		var k Key
		// Use distinct seeds per goroutine, so goroutines do not hit the blocks just added by each other.
		x := benchSeed.Add(1)
		buf := make([]byte, missPenaltyBytes)
		var sum uint64
		for pb.Next() {
			for range blocksCount {
				// Skewed access pattern: the lower offsets are accessed more frequently.
				x = x*6364136223846793005 + 1442695040888963407
				i := (x >> 33) % blocksCount
				i = i * i / blocksCount
				k.Offset = i
				if c.GetBlock(k) == nil {
					sum += xxhash.Sum64(buf)
					c.TryPutBlock(k, blocks[i])
				}
			}
		}
		benchSink.Add(sum)
	})
	b.ReportMetric(float64(c.Misses())/float64(c.Requests())*100, "miss%")
}

// BenchmarkCacheScan measures how scans over blocks, which aren't accessed again, affect the cache misses
// for frequently accessed blocks. Such scans are performed by rarely executed heavy queries.
//
// scanReads is the number of reads in a row per scanned block. Heavy queries may read the same block twice in a row.
// See https://github.com/VictoriaMetrics/VictoriaMetrics/commit/010dc15d16
//
// Run it with -benchtime=Nx, since the reported hotMiss% depends on the number of loops.
func BenchmarkCacheScan(b *testing.B) {
	for _, scanReads := range []int{0, 1, 2} {
		b.Run(fmt.Sprintf("scanReads=%d", scanReads), func(b *testing.B) {
			benchmarkCacheHot(b, scanReads, 0)
		})
	}
}

// BenchmarkCacheNewParts measures cache misses for frequently accessed blocks when background merges
// replace parts with new ones. Blocks of a new part have new keys, so they must be cached again.
//
// Every merge replaces 1/benchHotParts of the frequently accessed blocks.
//
// Run it with -benchtime=Nx, since the reported hotMiss% depends on the number of loops.
func BenchmarkCacheNewParts(b *testing.B) {
	for _, mergesPerLoop := range []int{0, 4, 16, 64} {
		b.Run(fmt.Sprintf("mergesPerLoop=%d", mergesPerLoop), func(b *testing.B) {
			benchmarkCacheHot(b, 0, mergesPerLoop)
		})
	}
}

const benchHotParts = 8

func benchmarkCacheHot(b *testing.B, scanReads, mergesPerLoop int) {
	const (
		cacheBlocks = 20000
		hotBlocks   = 30000
		scanBlocks  = 2 * cacheBlocks

		hotRequestsPerLoop = 10 * cacheBlocks
		scanStart          = hotRequestsPerLoop / 4
	)
	c := NewCache(func() int {
		return cacheBlocks
	})
	defer c.MustStop()

	blk := &benchBlock{}
	access := func(k Key) bool {
		if c.GetBlock(k) != nil {
			return true
		}
		c.TryPutBlock(k, blk)
		return false
	}

	// Hot blocks are spread among benchHotParts parts.
	var parts [benchHotParts]*benchPart
	for i := range parts {
		parts[i] = &benchPart{}
	}
	scanPart := &benchPart{}

	x := uint64(1)
	scanOffset := uint64(0)
	mergesCount := 0
	var hotRequests, hotMisses uint64
	loop := func() {
		for j := range hotRequestsPerLoop {
			// Skewed access pattern: the lower offsets are accessed more frequently.
			x = x*6364136223846793005 + 1442695040888963407
			i := (x >> 33) % hotBlocks
			i = i * i / hotBlocks
			hotRequests++
			if !access(Key{Part: parts[i%benchHotParts], Offset: i}) {
				hotMisses++
			}

			// Scan new blocks concurrently with a part of hot requests.
			if j >= scanStart && j < scanStart+scanBlocks {
				k := Key{Part: scanPart, Offset: scanOffset}
				for range scanReads {
					access(k)
				}
				scanOffset++
			}

			// Replace a part with a new one in the same way as part.MustClose does after the merge.
			if mergesPerLoop > 0 && j%(hotRequestsPerLoop/mergesPerLoop) == 0 {
				n := mergesCount % benchHotParts
				c.RemoveBlocksForPart(parts[n])
				parts[n] = &benchPart{}
				mergesCount++
			}
		}
	}

	// Warm up the cache. Do not count misses for the initial cache filling.
	loop()
	hotRequests = 0
	hotMisses = 0

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		loop()
	}
	b.ReportMetric(float64(hotMisses)/float64(hotRequests)*100, "hotMiss%")
}

type benchBlock struct{}

func (bb *benchBlock) SizeBytes() int {
	return 1
}

type benchPart struct {
	// The field is needed, since pointers to zero-size structs may be equal.
	_ int
}

var (
	benchSeed atomic.Uint64
	benchSink atomic.Uint64
)
