package storage

import (
	"fmt"
	"math/rand"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/uint64set"
)

func TestTimestampsRefCopier(t *testing.T) {
	defer func() {
		SetShareTimestampsBlocks(false)
		SetUseTimestampsRef(false)
	}()

	const seriesCount = 6
	const partsCount = 3

	type mergeResult struct {
		// rows contains all the rows in the merged part
		timestamps []int64
		metricIDs  []uint64

		// refsCount is the number of blocks with timestamps stored as a difference to other blocks
		refsCount int

		// decodedRefs is set if some of these blocks were decoded during the merge
		decodedRefs bool
	}

	// f verifies that the merge of parts with references gives the same rows as the merge of regular parts.
	//
	// It returns the result for the merge of parts with references.
	f := func(name string, rowsPerPart func(rng *rand.Rand, series int) int, deletedMetricIDs []uint64, retentionDeadline int64, dstUseRef bool) *mergeResult {
		t.Helper()

		var results [2]*mergeResult
		for i, useRef := range []bool{false, true} {
			rng := rand.New(rand.NewSource(1))
			SetShareTimestampsBlocks(useRef)
			SetUseTimestampsRef(useRef)

			// Create source parts with adjacent time ranges.
			dir := t.TempDir()
			var paths []string
			ts := int64(0)
			for part := range partsCount {
				var timestamps []int64
				for range 3 * maxRowsPerBlock {
					ts += 5000 + rng.Int63n(3000)
					timestamps = append(timestamps, ts)
				}
				path := filepath.Join(dir, fmt.Sprintf("src_%d", part))
				bsw := getBlockStreamWriter()
				bsw.MustInitFromFilePart(path, false, 1)
				var ph partHeader
				ph.Reset()
				rowsMerged := uint64(0)
				for series := range seriesCount {
					blockTimestamps := slices.Clone(timestamps[:rowsPerPart(rng, series)])
					for j := range blockTimestamps {
						blockTimestamps[j] += rng.Int63n(3)
					}
					tsid := TSID{
						MetricID: uint64(series + 1),
					}
					for len(blockTimestamps) > 0 {
						n := min(len(blockTimestamps), maxRowsPerBlock)
						var b Block
						b.Init(&tsid, blockTimestamps[:n], make([]int64, n), 0, 64)
						bsw.WriteExternalBlock(&b, &ph, &rowsMerged)
						blockTimestamps = blockTimestamps[n:]
					}
				}
				bsw.MustClose()
				putBlockStreamWriter(bsw)
				ph.MustWriteMetadata(path)
				paths = append(paths, path)
			}

			// Merge the parts.
			SetShareTimestampsBlocks(dstUseRef)
			SetUseTimestampsRef(dstUseRef)
			bsrs := make([]*blockStreamReader, len(paths))
			for j, path := range paths {
				bsrs[j] = &blockStreamReader{}
				bsrs[j].MustInitFromFilePart(path)
			}
			dmis := &uint64set.Set{}
			dmis.AddMulti(deletedMetricIDs)
			dstPath := filepath.Join(dir, "dst")
			bsw := getBlockStreamWriter()
			bsw.MustInitFromFilePart(dstPath, false, 1)
			var ph partHeader
			var rowsMerged, rowsDeleted atomic.Uint64
			if err := mergeBlockStreams(&ph, bsw, bsrs, nil, dmis, retentionDeadline, &rowsMerged, &rowsDeleted); err != nil {
				t.Fatalf("%s: unexpected merge error: %s", name, err)
			}
			putBlockStreamWriter(bsw)
			ph.MustWriteMetadata(dstPath)
			var mr mergeResult
			for _, bsr := range bsrs {
				if len(bsr.timestampsRefReader.cache.entries) > 0 {
					mr.decodedRefs = true
				}
				bsr.MustClose()
			}

			// Read the merged part.
			var bsr blockStreamReader
			bsr.MustInitFromFilePart(dstPath)
			for bsr.NextBlock() {
				if bsr.Block.bh.TimestampsMarshalType == marshalTypeTimestampsRef {
					mr.refsCount++
				}
				if err := bsr.Block.UnmarshalData(); err != nil {
					t.Fatalf("%s: cannot unmarshal block: %s", name, err)
				}
				mr.timestamps = append(mr.timestamps, bsr.Block.timestamps...)
				for range bsr.Block.timestamps {
					mr.metricIDs = append(mr.metricIDs, bsr.Block.bh.TSID.MetricID)
				}
			}
			if err := bsr.Error(); err != nil {
				t.Fatalf("%s: cannot read the merged part: %s", name, err)
			}
			bsr.MustClose()
			results[i] = &mr
		}
		if len(results[0].timestamps) == 0 {
			t.Fatalf("%s: missing rows in the merged part", name)
		}
		if !slices.Equal(results[0].timestamps, results[1].timestamps) || !slices.Equal(results[0].metricIDs, results[1].metricIDs) {
			t.Fatalf("%s: unexpected rows after merging parts with references", name)
		}
		return results[1]
	}

	fullBlocks := func(_ *rand.Rand, _ int) int {
		return 2 * maxRowsPerBlock
	}
	partialBlocks := func(rng *rand.Rand, _ int) int {
		return 1000 + rng.Intn(2*maxRowsPerBlock)
	}

	// All the blocks are full, so references must be copied without decoding.
	mr := f("full blocks", fullBlocks, nil, 0, true)
	if mr.decodedRefs {
		t.Fatalf("references must be copied without decoding")
	}
	if n := (seriesCount - 1) * partsCount * 2; mr.refsCount != n {
		t.Fatalf("unexpected number of references; got %d; want %d", mr.refsCount, n)
	}

	// The series used as a reference is deleted, so the remaining series must be encoded again.
	mr = f("deleted reference", fullBlocks, []uint64{1}, 0, true)
	if !mr.decodedRefs {
		t.Fatalf("references to the deleted series must be decoded")
	}
	if n := (seriesCount - 2) * partsCount * 2; mr.refsCount != n {
		t.Fatalf("unexpected number of references after deleting the series; got %d; want %d", mr.refsCount, n)
	}

	// The deleted series isn't used as a reference, so it mustn't influence the remaining series.
	mr = f("deleted series", fullBlocks, []uint64{3}, 0, true)
	if mr.decodedRefs {
		t.Fatalf("references must be copied without decoding if unrelated series is deleted")
	}

	// References must be decoded if they are disabled in the destination part.
	mr = f("disabled references", fullBlocks, nil, 0, false)
	if mr.refsCount > 0 {
		t.Fatalf("unexpected references in the part created with disabled references: %d", mr.refsCount)
	}

	// Blocks are combined during the merge, so only a part of references may be copied.
	mr = f("partial blocks", partialBlocks, nil, 0, true)
	if mr.refsCount == 0 {
		t.Fatalf("missing references after merging partial blocks")
	}
	f("partial blocks with deleted reference", partialBlocks, []uint64{1, 4}, 0, true)

	// Some of blocks are dropped because of the retention.
	f("retention with full blocks", fullBlocks, nil, 7*6500*maxRowsPerBlock/2, true)
	f("retention with partial blocks", partialBlocks, nil, 7*6500*maxRowsPerBlock/2, true)
}

func TestTimestampsRefCopierLimit(t *testing.T) {
	var rc timestampsRefCopier
	var rr timestampsRefReader
	newSource := func(i int) *timestampsRefSource {
		return &timestampsRefSource{
			r: &rr,
			rb: timestampsRefBlock{
				offset: uint64(i),
			},
		}
	}
	const blocksCount = 5 * maxTimestampsRefCopierBlocks
	for i := range blocksCount {
		rc.add(newSource(i), timestampsRefBlock{offset: uint64(2 * i)}, nil)
		if n := len(rc.curr) + len(rc.prev); n > 2*maxTimestampsRefCopierBlocks {
			t.Fatalf("too many blocks: %d", n)
		}
	}
	// The recently added blocks must be available.
	for i := blocksCount - maxTimestampsRefCopierBlocks; i < blocksCount; i++ {
		d, ok := rc.get(newSource(i))
		if !ok || d.rb.offset != uint64(2*i) {
			t.Fatalf("unexpected location for block %d: %d, %v", i, d.rb.offset, ok)
		}
	}
	// Old blocks must be forgotten.
	if _, ok := rc.get(newSource(0)); ok {
		t.Fatalf("the oldest block must be forgotten")
	}
	// Blocks modified during the merge must be ignored.
	rc.reset()
	rc.add(&timestampsRefSource{}, timestampsRefBlock{}, nil)
	if _, ok := rc.get(&timestampsRefSource{}); ok {
		t.Fatalf("unexpected block found")
	}
}
