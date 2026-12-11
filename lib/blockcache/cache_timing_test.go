package blockcache

import (
	"fmt"
	"sync/atomic"
	"testing"
)

var (
	benchSeed atomic.Uint64
	benchSink atomic.Uint64
)

func BenchmarkKeyHashUint64(b *testing.B) {
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		var hSum uint64
		var k Key
		for pb.Next() {
			k.Offset++
			h := k.hashUint64()
			hSum += h
		}
		benchSink.Add(hSum)
	})
}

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
	b.ResetTimer()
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

// BenchmarkCacheGetPut measures the cache under working sets of different sizes relative to the cache size.
//
// workingSetPercent is the working set size in percent of the cache size.
// The cache must evict blocks when workingSetPercent exceeds 100.
func BenchmarkCacheGetPut(b *testing.B) {
	f := func(workingSetPercent int) {
		b.Run(fmt.Sprintf("workingSet=%d%%", workingSetPercent), func(b *testing.B) {
			const blocksCount = 10000
			c := NewCache(func() int {
				return blocksCount * 100 / workingSetPercent
			})
			defer c.MustStop()
			blocks := make([]*testBlock, blocksCount)
			for i := range blocksCount {
				blocks[i] = &testBlock{sizeBytes: 1}
			}
			b.ReportAllocs()
			b.SetBytes(blocksCount)
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				var k Key
				// Use distinct seeds per goroutine, so goroutines do not replay the same access sequence in lockstep
				// and a put made by one goroutine is not served to the identical next access of every other goroutine.
				x := benchSeed.Add(1)
				for pb.Next() {
					for range blocksCount {
						// Skewed access pattern: the lower offsets are accessed more frequently.
						x = x*6364136223846793005 + 1442695040888963407
						i := (x >> 33) % blocksCount
						i = i * i / blocksCount
						k.Offset = i
						if c.GetBlock(k) == nil {
							c.TryPutBlock(k, blocks[i])
						}
					}
				}
			})
			b.ReportMetric(float64(c.Misses())/float64(c.Requests())*100, "miss%")
		})
	}

	f(50)
	f(90)
	f(110)
	f(150)
}
