package storage

import (
	"fmt"
	"math/rand"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fs"
)

func BenchmarkMergeFilePartsIdenticalTimestamps(b *testing.B) {
	defer SetShareTimestampsBlocks(false)

	for _, targets := range []int{10, 300} {
		for _, enabled := range []bool{false, true} {
			b.Run(fmt.Sprintf("targets=%d/share=%v", targets, enabled), func(b *testing.B) {
				SetShareTimestampsBlocks(enabled)
				benchmarkMergeFileParts(b, targets, 0, maxRowsPerBlock)
			})
		}
	}
}

func BenchmarkMergeFilePartsSimilarTimestamps(b *testing.B) {
	defer SetShareTimestampsBlocks(false)
	defer SetUseTimestampsRef(false)

	SetShareTimestampsBlocks(true)
	for _, targets := range []int{10, 300} {
		for _, enabled := range []bool{false, true} {
			b.Run(fmt.Sprintf("targets=%d/ref=%v", targets, enabled), func(b *testing.B) {
				SetUseTimestampsRef(enabled)
				benchmarkMergeFileParts(b, targets, 1, maxRowsPerBlock)
			})
		}
	}
}

// BenchmarkMergeFilePartsSimilarTimestampsPartialBlocks is similar to BenchmarkMergeFilePartsSimilarTimestamps,
// but blocks in the source parts aren't full. So they are combined into bigger blocks during the merge and cannot be copied as is.
func BenchmarkMergeFilePartsSimilarTimestampsPartialBlocks(b *testing.B) {
	defer SetShareTimestampsBlocks(false)
	defer SetUseTimestampsRef(false)

	SetShareTimestampsBlocks(true)
	for _, targets := range []int{10, 300} {
		for _, enabled := range []bool{false, true} {
			b.Run(fmt.Sprintf("targets=%d/ref=%v", targets, enabled), func(b *testing.B) {
				SetUseTimestampsRef(enabled)
				benchmarkMergeFileParts(b, targets, 1, maxRowsPerBlock*3/4)
			})
		}
	}
}

// benchmarkMergeFileParts measures the merge of parts with time series pushed by the given number of targets.
//
// Every target pushes multiple metrics at irregular intervals. Timestamps for metrics from the same target
// differ by up to maxJitter milliseconds. They are identical if maxJitter is zero.
func benchmarkMergeFileParts(b *testing.B, targets int, maxJitter int64, rowsPerSeries int) {
	const partsCount = 4
	const metricsPerTarget = 5

	// Create source parts for adjacent time ranges.
	rng := rand.New(rand.NewSource(1))
	dir := b.TempDir()
	var paths []string
	rowsCount := uint64(0)
	lastTimestamps := make([]int64, targets)
	for i := range partsCount {
		timestamps := make([][]int64, targets)
		for target := range timestamps {
			ts := lastTimestamps[target]
			for range rowsPerSeries {
				ts += 10000 + rng.Int63n(100)
				timestamps[target] = append(timestamps[target], ts)
			}
			lastTimestamps[target] = ts
		}
		path := filepath.Join(dir, fmt.Sprintf("src_%d", i))
		var bsw blockStreamWriter
		bsw.MustInitFromFilePart(path, false, 1)
		var ph partHeader
		ph.Reset()
		values := make([]int64, rowsPerSeries)
		for metric := range metricsPerTarget {
			for target := range targets {
				for j := range values {
					values[j] = int64(rng.Intn(10))
				}
				tsid := TSID{
					MetricGroupID: uint64(metric),
					InstanceID:    uint32(target),
					MetricID:      uint64(metric*targets + target + 1),
				}
				blockTimestamps := timestamps[target]
				if maxJitter > 0 {
					blockTimestamps = make([]int64, len(blockTimestamps))
					for j, ts := range timestamps[target] {
						blockTimestamps[j] = ts + rng.Int63n(maxJitter+1)
					}
				}
				var block Block
				block.Init(&tsid, blockTimestamps, values, 0, 64)
				bsw.WriteExternalBlock(&block, &ph, &rowsCount)
			}
		}
		bsw.MustClose()
		ph.MustWriteMetadata(path)
		paths = append(paths, path)
	}

	b.ReportAllocs()
	b.SetBytes(int64(rowsCount))
	timestampsSize := uint64(0)
	n := 0
	for b.Loop() {
		bsrs := make([]*blockStreamReader, len(paths))
		for i, path := range paths {
			bsrs[i] = getBlockStreamReader()
			bsrs[i].MustInitFromFilePart(path)
		}
		bsw := getBlockStreamWriter()
		n++
		bsw.MustInitFromFilePart(filepath.Join(dir, fmt.Sprintf("dst_%d", n)), false, 1)
		var ph partHeader
		var rowsMerged, rowsDeleted atomic.Uint64
		if err := mergeBlockStreams(&ph, bsw, bsrs, nil, nil, 0, &rowsMerged, &rowsDeleted); err != nil {
			b.Fatalf("unexpected error: %s", err)
		}
		putBlockStreamWriter(bsw)
		for _, bsr := range bsrs {
			putBlockStreamReader(bsr)
		}
		b.StopTimer()
		dstPath := filepath.Join(dir, fmt.Sprintf("dst_%d", n))
		timestampsSize = fs.MustFileSize(filepath.Join(dstPath, timestampsFilename))
		fs.MustRemoveDir(dstPath)
		b.StartTimer()
	}
	b.ReportMetric(float64(timestampsSize)/float64(rowsCount), "timestamps-B/row")
}
