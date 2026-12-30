package storage

import (
	"math/bits"
	"slices"
	"sort"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/bytesutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
)

const (
	// minTimestampsRefBlockSize is the minimum size in bytes of the regular timestamps block, which is worth replacing with a reference.
	//
	// The reference itself needs up to 30 bytes per reference block, while it slows down reading the block.
	minTimestampsRefBlockSize = 1024

	// maxTimestampsRefSeries is the maximum number of time series, which can be used as a reference at any given time.
	//
	// Bigger values increase CPU usage for searching the best reference.
	//
	// Series are sorted by metric name in the part, so series for the same device may be far away from each other.
	// So this limit must exceed the typical number of devices.
	maxTimestampsRefSeries = 4096

	// maxTimestampsRefCandidates is the number of series with the best sketches to check in depth when searching for the best reference.
	maxTimestampsRefCandidates = 4

	// maxTimestampsRefIndexBlocks is the maximum number of remembered timestamps blocks across all the series.
	//
	// Every block needs around 600 bytes of memory.
	maxTimestampsRefIndexBlocks = 16 * 1024

	// timestampsRefIndexCacheSize is the maximum number of decoded reference blocks to cache.
	//
	// The cache avoids decoding the same blocks when searching for the best reference for multiple time series.
	// Every block needs up to 64KiB of memory.
	timestampsRefIndexCacheSize = 64

	// timestampsRefDropSamples is the number of random series to check when searching for the series to drop.
	timestampsRefDropSamples = 2

	// maxTimestampsRefSamples is the number of timestamps per block to check when searching for the best reference.
	maxTimestampsRefSamples = 64

	// maxTimestampsRefMisses is the number of adjacent unsuccessful searches for the reference, before switching to the cheaper search.
	maxTimestampsRefMisses = 16

	// maxTimestampsRefFailures is the number of adjacent blocks without a suitable reference, before switching to rare searches.
	//
	// The reference is searched only for every maxTimestampsRefFailures-th block after that until it is found.
	// This saves CPU time for time series with unique timestamps, while a temporary mismatch doesn't influence the remaining blocks.
	maxTimestampsRefFailures = 8
)

// timestampsRefIndex remembers recently written regular timestamps blocks, so they could be used as a reference for the next blocks.
//
// See timestamps_ref.go for details on the encoding.
//
// The index is needed only during the write. The reader doesn't depend on its limits.
//
// timestampsRefIndex cannot be used from concurrently running goroutines.
type timestampsRefIndex struct {
	// series contains time series with regular timestamps blocks sorted by the last use. The most recently used series is the last one.
	series []*timestampsRefSeries

	// blocksCount is the summary number of blocks across all the series.
	blocksCount int

	// r is used for reading the already written timestamps blocks.
	r writtenDataReader

	// buf is a buffer for marshaled timestamps read from r.
	buf []byte

	// randState is the state for the pseudo-random generator. It is reset for every part, so the results are reproducible.
	randState uint64

	// misses is the number of the last searches for the reference without results across all the series.
	misses int

	// tsid is the current time series. The remaining fields below are related to it.
	tsid TSID

	// curr contains regular blocks for the current time series. It is nil if the current time series has no such blocks yet.
	//
	// It is always present in series, since series are dropped only when adding a block to curr.
	curr *timestampsRefSeries

	// ref is the last used reference for the current time series. It is nil if there is no such reference.
	//
	// The next block of the same series most likely needs the same reference, so there is no need in searching for it again.
	ref *timestampsRefSeries

	// bytesPerRow is the size of the last seen regular block for the current time series divided by the number of rows.
	//
	// It is used for deciding whether the reference is good enough without spending CPU time on creating the regular block.
	bytesPerRow float64

	// failures is the number of the last adjacent blocks for the current series without a suitable reference.
	failures int

	// cache contains recently decoded reference blocks.
	cache timestampsRefCache

	// The fields below are temporary buffers. They are used for reducing memory allocations.
	refBlocks     []timestampsRefBlock
	refTimestamps []int64
	timestamps    []int64
	candidates    []*timestampsRefSeries
	sketch        timestampsSketch
	result        []byte
}

// timestampsRefSeries contains regular timestamps blocks for a single time series.
type timestampsRefSeries struct {
	tsid   TSID
	blocks []timestampsRefSeriesBlock

	// isDropped is set when the series is dropped from the index.
	isDropped bool
}

type timestampsRefSeriesBlock struct {
	timestampsRefBlock

	maxTimestamp int64

	// sketch is used for fast search of blocks with similar timestamps.
	sketch timestampsSketch
}

func (ri *timestampsRefIndex) reset() {
	clear(ri.series)
	ri.series = ri.series[:0]
	ri.blocksCount = 0
	ri.r = nil
	ri.randState = 0
	clear(ri.candidates[:cap(ri.candidates)])
	ri.cache.reset()
	ri.misses = 0
	ri.startSeries(&TSID{})
}

// startSeries prepares ri for processing blocks for the series with the given tsid.
func (ri *timestampsRefIndex) startSeries(tsid *TSID) {
	ri.tsid = *tsid
	ri.curr = nil
	ri.ref = nil
	ri.bytesPerRow = 0
	ri.failures = 0
}

// add registers the regular block with the given timestamps, which is written to the part according to bh.
func (ri *timestampsRefIndex) add(bh *blockHeader, timestamps []int64) {
	rs := ri.curr
	if rs != nil {
		// References used by the current series could be moved after rs. Move rs back to the end, so it isn't dropped below.
		ri.markAsUsed(rs)
	} else {
		rs = &timestampsRefSeries{
			tsid: bh.TSID,
		}
		ri.series = append(ri.series, rs)
		ri.curr = rs
	}
	rs.blocks = append(rs.blocks, timestampsRefSeriesBlock{
		timestampsRefBlock: newTimestampsRefBlock(bh),
		maxTimestamp:       bh.MaxTimestamp,
	})
	rs.blocks[len(rs.blocks)-1].sketch.init(timestamps)
	ri.blocksCount++

	// Drop the least recently used series among a few random series if the index becomes too big. Always leave the last series, since it is in use.
	//
	// Do not drop the least recently used series among all the series, since the same devices are usually processed in the same order for every metric.
	// If all the devices do not fit the index, then every series would be dropped just before it is needed.
	for len(ri.series) > 1 && (len(ri.series) > maxTimestampsRefSeries || ri.blocksCount > maxTimestampsRefIndexBlocks) {
		n := len(ri.series) - 2
		for range timestampsRefDropSamples {
			// ri.series is sorted by the last use.
			ri.randState = ri.randState*6364136223846793005 + 1442695040888963407
			n = min(n, int((ri.randState>>33)%uint64(len(ri.series)-1)))
		}
		ri.blocksCount -= len(ri.series[n].blocks)
		// Free up the memory occupied by blocks, since the series itself may be still referred from timestampsRefCopier.
		ri.series[n].blocks = nil
		ri.series[n].isDropped = true
		ri.series = slices.Delete(ri.series, n, n+1)
	}
}

func newTimestampsRefBlock(bh *blockHeader) timestampsRefBlock {
	return timestampsRefBlock{
		offset:       bh.TimestampsBlockOffset,
		size:         bh.TimestampsBlockSize,
		marshalType:  bh.TimestampsMarshalType,
		minTimestamp: bh.MinTimestamp,
		rowsCount:    bh.RowsCount,
	}
}

// markAsUsed moves rs to the end of ri.series, so it is dropped last.
func (ri *timestampsRefIndex) markAsUsed(rs *timestampsRefSeries) {
	n := slices.Index(ri.series, rs)
	if n < 0 {
		logger.Panicf("BUG: the series with metricID=%d is missing in the index", rs.tsid.MetricID)
	}
	if n == len(ri.series)-1 {
		return
	}
	copy(ri.series[n:], ri.series[n+1:])
	ri.series[len(ri.series)-1] = rs
}

// encode encodes timestamps as a difference to timestamps from rs.
//
// It returns nil data if rs has no suitable blocks.
// It returns non-nil exactBlock if timestamps are identical to the timestamps in this block.
//
// The returned data is valid until the next call to encode.
func (ri *timestampsRefIndex) encode(rs *timestampsRefSeries, timestamps []int64) (data []byte, exactBlock *timestampsRefBlock) {
	refTimestamps := ri.getRefTimestamps(rs, timestamps[0], timestamps[len(timestamps)-1])
	if len(refTimestamps) == 0 {
		return nil, nil
	}
	var isExact bool
	ri.result, isExact = marshalTimestampsRef(ri.result[:0], ri.refBlocks, refTimestamps, timestamps)
	if isExact && len(ri.refBlocks) == 1 {
		return ri.result, &ri.refBlocks[0]
	}
	return ri.result, nil
}

// getRefTimestamps returns timestamps from rs for the given time range and stores the corresponding blocks into ri.refBlocks.
//
// It returns nil if rs has no suitable blocks. The returned timestamps are valid until the next call.
func (ri *timestampsRefIndex) getRefTimestamps(rs *timestampsRefSeries, minTimestamp, maxTimestamp int64) []int64 {
	blocks := rs.getBlocks(minTimestamp, maxTimestamp)
	if len(blocks) == 0 {
		return nil
	}
	ri.refBlocks = ri.refBlocks[:0]
	ri.refTimestamps = ri.refTimestamps[:0]
	for i := range blocks {
		rb := &blocks[i]
		timestamps := ri.cache.get(&rb.timestampsRefBlock)
		if timestamps == nil {
			ri.buf = bytesutil.ResizeNoCopyMayOverallocate(ri.buf, int(rb.size))
			ri.r.MustReadAt(ri.buf, int64(rb.offset))
			var err error
			timestamps, err = ri.cache.add(&rb.timestampsRefBlock, ri.buf, timestampsRefIndexCacheSize)
			if err != nil {
				logger.Panicf("FATAL: cannot decode timestamps, which have been just written: %s", err)
			}
		}
		if len(blocks) == 1 {
			// Fast path - avoid copying timestamps.
			ri.refBlocks = append(ri.refBlocks, rb.timestampsRefBlock)
			return timestamps
		}
		ri.refBlocks = append(ri.refBlocks, rb.timestampsRefBlock)
		ri.refTimestamps = append(ri.refTimestamps, timestamps...)
	}
	sortRefTimestamps(ri.refTimestamps)
	return ri.refTimestamps
}

// getBlocks returns up to maxTimestampsRefBlocks adjacent blocks, which cover the most of the given time range.
//
// It returns nil if there are no such blocks or if there are too many such blocks.
// The returned blocks may overlap if samples were ingested out of order.
func (rs *timestampsRefSeries) getBlocks(minTimestamp, maxTimestamp int64) []timestampsRefSeriesBlock {
	blocks := rs.blocks
	// Blocks are sorted by minTimestamp. Find the first block, which starts after minTimestamp.
	n := sort.Search(len(blocks), func(i int) bool {
		return blocks[i].minTimestamp > minTimestamp
	})
	// Add the previous blocks, which end after minTimestamp. There is usually a single such block, since blocks do not overlap in most cases.
	start := n
	for i := n - 1; i >= 0 && i >= n-maxTimestampsRefBlocks; i-- {
		if blocks[i].maxTimestamp >= minTimestamp {
			start = i
		}
	}
	end := n
	for end < len(blocks) && blocks[end].minTimestamp <= maxTimestamp {
		end++
	}
	if end-start > maxTimestampsRefBlocks {
		return nil
	}
	return blocks[start:end]
}

// findBestSeries returns the series with timestamps, which are the most similar to the given timestamps.
//
// maxBitsPerRow must contain the number of bits per timestamp in the regular block.
// The function returns nil if there are no series, which would need less bits.
//
// The search consists of two steps, so it scales to big number of series:
//
//  1. Compare sketches for all the series. This is cheap, since it doesn't need decoding timestamps.
//  2. Compare timestamps for a few of the most promising series.
func (ri *timestampsRefIndex) findBestSeries(timestamps []int64, maxBitsPerRow float64) *timestampsRefSeries {
	minTimestamp := timestamps[0]
	maxTimestamp := timestamps[len(timestamps)-1]
	ri.sketch.init(timestamps)

	// Collect series with the best sketches, sorted by bits.
	type candidate struct {
		rs   *timestampsRefSeries
		bits float64
	}
	var best [maxTimestampsRefCandidates]candidate
	n := 0
	for _, rs := range ri.series {
		if rs.tsid.MetricID == ri.tsid.MetricID {
			// Do not refer to the same series.
			continue
		}
		bits, ok := ri.sketch.getDiffBits(rs.getBlocks(minTimestamp, maxTimestamp))
		if !ok || bits >= maxBitsPerRow {
			continue
		}
		if n == len(best) {
			if bits >= best[n-1].bits {
				continue
			}
			n--
		}
		j := n
		for j > 0 && best[j-1].bits > bits {
			best[j] = best[j-1]
			j--
		}
		best[j] = candidate{
			rs:   rs,
			bits: bits,
		}
		n++
	}
	candidates := ri.candidates[:0]
	for _, c := range best[:n] {
		candidates = append(candidates, c.rs)
	}
	if ri.failures < 2 && (ri.misses < maxTimestampsRefMisses || ri.misses%maxTimestampsRefMisses == 0) {
		// Sketches do not work if series have different density of samples.
		// So additionally check the most recently used series and a series from the same target,
		// unless this didn't help for the previous blocks.
		add := func(rs *timestampsRefSeries) {
			if rs.tsid.MetricID != ri.tsid.MetricID && !slices.Contains(candidates, rs) {
				candidates = append(candidates, rs)
			}
		}
		for i := len(ri.series) - 1; i >= 0; i-- {
			if rs := ri.series[i]; rs.tsid.InstanceID == ri.tsid.InstanceID && rs.tsid.JobID == ri.tsid.JobID && rs.tsid.MetricID != ri.tsid.MetricID {
				add(rs)
				break
			}
		}
		for i := len(ri.series) - 1; i >= 0 && i >= len(ri.series)-maxTimestampsRefCandidates; i-- {
			add(ri.series[i])
		}
	}
	// Drop references to series from the previous search, so they can be freed by Go GC after they are dropped from the index.
	clear(candidates[len(candidates):cap(candidates)])
	ri.candidates = candidates

	var rsBest *timestampsRefSeries
	bitsBest := maxBitsPerRow
	for _, rs := range candidates {
		refTimestamps := ri.getRefTimestamps(rs, minTimestamp, maxTimestamp)
		if len(refTimestamps) == 0 {
			continue
		}
		bits := getTimestampsRefBits(refTimestamps, timestamps)
		if bits < bitsBest {
			bitsBest = bits
			rsBest = rs
			if bits <= 1 {
				// It is unlikely that a much better series can be found, so save CPU time on checking the remaining series.
				break
			}
		}
	}
	if rsBest == nil {
		ri.misses++
	} else {
		ri.misses = 0
	}
	return rsBest
}

// getTimestampsRefBits returns the approximate number of bits per timestamp needed for storing the difference between timestamps and refTimestamps.
//
// It checks only a few evenly distributed timestamps in order to save CPU time.
func getTimestampsRefBits(refTimestamps, timestamps []int64) float64 {
	samplesCount := min(len(timestamps), maxTimestampsRefSamples)
	var de diffBitsEstimator
	for i := range samplesCount {
		ts := timestamps[i*len(timestamps)/samplesCount]
		n, _ := slices.BinarySearch(refTimestamps, ts)
		if n == len(refTimestamps) || n > 0 && absDiff(refTimestamps[n-1], ts) < absDiff(refTimestamps[n], ts) {
			n--
		}
		de.add(ts - refTimestamps[n])
	}
	return de.bitsPerRow()
}

// diffBitsEstimator estimates the number of bits needed for storing differences between timestamps and reference timestamps.
//
// Constant difference doesn't need additional bits, so it takes into account only changes in the difference.
type diffBitsEstimator struct {
	prev int64
	bits int
	n    int
}

func (de *diffBitsEstimator) add(diff int64) {
	if de.n > 0 {
		de.bits += bits.Len64(uint64(absDiff(diff, de.prev)))
	}
	de.prev = diff
	de.n++
}

func (de *diffBitsEstimator) bitsPerRow() float64 {
	return float64(de.bits) / float64(max(de.n-1, 1))
}

// timestampsSketch is a small fingerprint of timestamps, which allows estimating the similarity of two blocks without decoding them.
//
// The time is split into intervals of 2^level milliseconds. The sketch contains the first timestamp for every interval.
// Interval bounds do not depend on the block, so sketches for blocks with different time ranges are comparable.
// Intervals are nested, so sketches with different levels are comparable too.
type timestampsSketch struct {
	level uint8

	// count is the number of used items in marks
	count uint8

	// firstMark is the number of the first interval, e.g. it starts at firstMark<<level milliseconds.
	firstMark int64

	// marks[i] is the first timestamp, which isn't smaller than (firstMark+i)<<level.
	marks [timestampsSketchSize]int64
}

// timestampsSketchSize is the maximum number of timestamps per sketch.
const timestampsSketchSize = 64

func (ts *timestampsSketch) init(timestamps []int64) {
	minTimestamp := timestamps[0]
	maxTimestamp := timestamps[len(timestamps)-1]
	// Choose the level, so the time range is covered by up to timestampsSketchSize intervals.
	level := max(0, bits.Len64(uint64(maxTimestamp-minTimestamp))-bits.Len(timestampsSketchSize-1))
	ts.level = uint8(level)
	ts.firstMark = (minTimestamp + (1 << level) - 1) >> level
	ts.count = 0
	idx := 0
	for i := range int64(timestampsSketchSize) {
		start := (ts.firstMark + i) << level
		if start > maxTimestamp {
			break
		}
		n, _ := slices.BinarySearch(timestamps[idx:], start)
		idx += n
		ts.marks[i] = timestamps[idx]
		ts.count++
	}
}

// getDiffBits returns the approximate number of bits per timestamp needed for storing the difference
// between the block for ts and the given blocks.
//
// It returns false if there is not enough information for the estimation.
func (ts *timestampsSketch) getDiffBits(blocks []timestampsRefSeriesBlock) (float64, bool) {
	var de diffBitsEstimator
	for i := range blocks {
		ref := &blocks[i].sketch
		// Use the biggest interval among both sketches.
		level := max(ts.level, ref.level)
		tsShift := level - ts.level
		refShift := level - ref.level
		mark := max((ts.firstMark+(1<<tsShift)-1)>>tsShift, (ref.firstMark+(1<<refShift)-1)>>refShift)
		for {
			tsIdx := mark<<tsShift - ts.firstMark
			refIdx := mark<<refShift - ref.firstMark
			if tsIdx >= int64(ts.count) || refIdx >= int64(ref.count) {
				break
			}
			de.add(ts.marks[tsIdx] - ref.marks[refIdx])
			mark++
		}
	}
	return de.bitsPerRow(), de.n >= minTimestampsSketchMatches
}

// minTimestampsSketchMatches is the minimum number of common intervals needed for comparing sketches.
const minTimestampsSketchMatches = 4
