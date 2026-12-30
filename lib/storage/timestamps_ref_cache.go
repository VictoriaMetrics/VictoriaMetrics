package storage

import (
	"sync"
	"unsafe"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/blockcache"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/memory"
)

// refTimestampsCache contains recently decoded timestamps blocks, which are used as a reference by other blocks during queries.
//
// Multiple time series refer to the same blocks. These series are usually queried together, for example, when building a graph
// for all the metrics from the same device. So the cache avoids decoding the same reference blocks per every time series.
//
// The cache isn't used during the merge, since the merge reads every block only once, while timestampsRefReader
// already remembers a few recently used blocks.
var refTimestampsCache = blockcache.NewCache(getMaxRefTimestampsCacheSize)

func getMaxRefTimestampsCacheSize() int {
	maxRefTimestampsCacheSizeOnce.Do(func() {
		maxRefTimestampsCacheSize = int(0.02 * float64(memory.Allowed()))
	})
	return maxRefTimestampsCacheSize
}

var (
	maxRefTimestampsCacheSize     int
	maxRefTimestampsCacheSizeOnce sync.Once
)

// refTimestamps is an entry in refTimestampsCache.
type refTimestamps struct {
	// rb is the block the timestamps belong to.
	//
	// The cache is keyed only by the block offset. This isn't enough for identifying timestamps - see timestampsRefCacheEntry.
	rb timestampsRefBlock

	// timestamps mustn't be modified, since they are shared among concurrently running goroutines.
	timestamps []int64
}

// SizeBytes implements blockcache.Block interface.
func (rt *refTimestamps) SizeBytes() int {
	return int(unsafe.Sizeof(*rt)) + cap(rt.timestamps)*int(unsafe.Sizeof(int64(0)))
}

// getCachedRefTimestamps returns timestamps for the block rb from the given part p. It returns nil if they are missing in the cache.
//
// The caller mustn't modify the returned timestamps.
func getCachedRefTimestamps(p *part, rb *timestampsRefBlock) []int64 {
	b := refTimestampsCache.GetBlock(blockcache.Key{
		Part:   p,
		Offset: rb.offset,
	})
	if b == nil {
		return nil
	}
	rt := b.(*refTimestamps)
	if rt.rb != *rb {
		return nil
	}
	return rt.timestamps
}

// cacheRefTimestamps puts timestamps for the block rb from the given part p into the cache.
//
// It returns true if timestamps are put into the cache. The caller mustn't modify timestamps in this case.
func cacheRefTimestamps(p *part, rb *timestampsRefBlock, timestamps []int64) bool {
	rt := &refTimestamps{
		rb:         *rb,
		timestamps: timestamps,
	}
	return refTimestampsCache.TryPutBlock(blockcache.Key{
		Part:   p,
		Offset: rb.offset,
	}, rt)
}
