package storage

import (
	"math"
	"math/rand"
	"path/filepath"
	"slices"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/chunkedbuffer"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/encoding"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fs"
)

func TestTimestampsRefMarshalUnmarshal(t *testing.T) {
	f := func(refs [][]int64, timestamps []int64, isExactExpected bool) {
		t.Helper()

		// Write reference blocks
		var file chunkedbuffer.Buffer
		file.MustWrite([]byte("some garbage before the first block"))
		var refBlocks []timestampsRefBlock
		var refTimestamps []int64
		for _, ref := range refs {
			data, mt, minTimestamp := encoding.MarshalTimestamps(nil, ref, 64)
			refBlocks = append(refBlocks, timestampsRefBlock{
				offset:       uint64(file.Len()),
				size:         uint32(len(data)),
				marshalType:  mt,
				minTimestamp: minTimestamp,
				rowsCount:    uint32(len(ref)),
			})
			refTimestamps = append(refTimestamps, ref...)
			file.MustWrite(data)
		}

		data, isExact := marshalTimestampsRef([]byte("foo"), refBlocks, refTimestamps, timestamps)
		if string(data[:3]) != "foo" {
			t.Fatalf("the prefix is lost")
		}
		data = data[3:]
		if isExact != isExactExpected {
			t.Fatalf("unexpected isExact; got %v; want %v", isExact, isExactExpected)
		}

		var rr timestampsRefReader
		rr.r = &file
		blockOffset := uint64(file.Len())
		// Read data multiple times in order to verify the cache
		for range 3 {
			result, err := rr.unmarshal([]int64{1, 2}, data, blockOffset, len(timestamps))
			if err != nil {
				t.Fatalf("unexpected error: %s", err)
			}
			if !slices.Equal(result[:2], []int64{1, 2}) {
				t.Fatalf("the prefix is lost")
			}
			if !slices.Equal(result[2:], timestamps) {
				t.Fatalf("unexpected timestamps\ngot\n%d\nwant\n%d", result[2:], timestamps)
			}
		}

		// Truncated data must return an error instead of panic
		for i := range min(len(data), 100) {
			if _, err := rr.unmarshal(nil, data[:i], blockOffset, len(timestamps)); err == nil {
				t.Fatalf("expecting non-nil error for data truncated to %d bytes", i)
			}
		}
		// The reference block cannot be located after the encoded block
		if _, err := rr.unmarshal(nil, data, refBlocks[len(refBlocks)-1].offset, len(timestamps)); err == nil && refBlocks[len(refBlocks)-1].size > 0 {
			t.Fatalf("expecting non-nil error for the reference block located after the encoded block")
		}
	}

	ref := []int64{1000, 1995, 3007, 4001, 4998, 6003}

	// Identical timestamps
	f([][]int64{ref}, ref, true)
	f([][]int64{ref[:3], ref[3:]}, ref, true)

	// A subset of timestamps
	f([][]int64{ref}, ref[1:], false)
	f([][]int64{ref}, ref[:5], false)
	f([][]int64{ref}, ref[2:3], false)

	// Small differences, constant offset, missing samples and duplicate samples
	f([][]int64{ref}, []int64{1000, 1995, 3008, 4001, 4998, 6003}, false)
	f([][]int64{ref}, []int64{1003, 1998, 3010, 4004, 5001, 6006}, false)
	f([][]int64{ref}, []int64{1000, 3007, 6003}, false)
	f([][]int64{ref}, []int64{1000, 1000, 1995, 1996, 3007, 3007, 3007}, false)
	f([][]int64{{1, 1, 5, 5, 9, 9, 9, 9}}, []int64{1, 1, 5, 5, 9, 9}, false)
	f([][]int64{{1, 1, 5, 5, 9, 9}}, []int64{1, 1, 5, 5, 9, 9}, true)

	// Timestamps outside the reference
	f([][]int64{ref}, []int64{1, 2, 3}, false)
	f([][]int64{ref}, []int64{1, 10000, 1e15}, false)
	f([][]int64{{5}}, []int64{1, 5, 6}, false)

	// Random timestamps
	rng := rand.New(rand.NewSource(1))
	for range 300 {
		refs := make([][]int64, 1+rng.Intn(maxTimestampsRefBlocks))
		ts := int64(1e12)
		var timestamps []int64
		for i := range refs {
			for range 1 + rng.Intn(2000) {
				ts += int64(rng.ExpFloat64() * 1000)
				refs[i] = append(refs[i], ts)
				for rng.Intn(10) > 1 {
					timestamps = append(timestamps, ts+rng.Int63n(100)-50)
				}
			}
		}
		if len(timestamps) == 0 {
			continue
		}
		slices.Sort(timestamps)
		f(refs, timestamps, false)
	}
}

func TestTimestampsRefPackedDiffs(t *testing.T) {
	f := func(diffs []int64, canPackExpected bool) {
		t.Helper()

		if canPack := canPackDiffs(diffs); canPack != canPackExpected {
			t.Fatalf("unexpected canPackDiffs(%d); got %v; want %v", diffs, canPack, canPackExpected)
		}

		// marshalPackedDiffs must work for arbitrary diffs independently of canPackDiffs.
		data := marshalPackedDiffs([]byte("foo"), diffs)
		if string(data[:3]) != "foo" {
			t.Fatalf("the prefix is lost")
		}
		data = data[3:]
		result := make([]int64, len(diffs))
		tail, err := unmarshalPackedDiffs(result, append(data, "bar"...))
		if err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		if string(tail) != "bar" {
			t.Fatalf("unexpected tail; got %q; want %q", tail, "bar")
		}
		if !slices.Equal(result, diffs) {
			t.Fatalf("unexpected diffs\ngot\n%d\nwant\n%d", result, diffs)
		}

		// Truncated data must return an error
		for i := range data {
			if _, err := unmarshalPackedDiffs(result, data[:i]); err == nil {
				t.Fatalf("expecting non-nil error for data truncated to %d bytes out of %d bytes", i, len(data))
			}
		}
	}

	f([]int64{}, true)
	f([]int64{0}, true)
	f([]int64{1}, true)
	f([]int64{-1}, true)
	f([]int64{2}, false)
	f([]int64{0, 1, -1, 0}, true)
	f([]int64{0, 1, -1, 0, 1}, true)
	f([]int64{0, 1, -1, 0, 1, 0, 0, -1000}, true)
	f([]int64{0, 1, -1, -2}, true)
	f([]int64{0, 1, -2, 2}, false)
	f([]int64{math.MaxInt64, math.MinInt64, -2, 2, 3, 0}, false)

	// Packed diffs must occupy less than a bit per diff after the compression if most of them are zeros.
	rng := rand.New(rand.NewSource(1))
	diffs := make([]int64, maxRowsPerBlock)
	for i := range diffs {
		if rng.Intn(20) == 0 {
			diffs[i] = int64(rng.Intn(2)*2 - 1)
		}
	}
	f(diffs, true)
	packed := encoding.CompressZSTDLevel(nil, marshalPackedDiffs(nil, diffs), timestampsRefCompressLevel)
	varints := encoding.CompressZSTDLevel(nil, encoding.MarshalVarInt64s(nil, diffs), timestampsRefCompressLevel)
	if len(packed) >= len(varints) || len(packed) >= len(diffs)/8 {
		t.Fatalf("too big packed diffs; got %d bytes; varints need %d bytes", len(packed), len(varints))
	}
}

func TestTimestampsRefBlockStream(t *testing.T) {
	defer func() {
		SetShareTimestampsBlocks(false)
		SetUseTimestampsRef(false)
	}()

	// Generate time series with similar timestamps
	rng := rand.New(rand.NewSource(1))
	var timestamps []int64
	ts := int64(1e12)
	for range 3 * maxRowsPerBlock {
		ts += 1000 + rng.Int63n(100)
		timestamps = append(timestamps, ts)
	}
	var rows []rawRow
	addSeries := func(metricID uint64, timestamps []int64) {
		for _, timestamp := range timestamps {
			rows = append(rows, rawRow{
				TSID:          TSID{MetricID: metricID},
				Timestamp:     timestamp,
				Value:         float64(rng.Intn(1000)),
				PrecisionBits: 64,
			})
		}
	}
	addSeries(1, timestamps)
	addSeries(2, timestamps) // Identical timestamps
	var a, b, c []int64
	for _, timestamp := range timestamps {
		a = append(a, timestamp+rng.Int63n(2))
		if rng.Intn(100) > 0 {
			b = append(b, timestamp+7)
		}
		c = append(c, timestamp, timestamp)
	}
	addSeries(3, a)            // Small difference
	addSeries(4, b)            // Constant offset and missing samples
	addSeries(5, c)            // Duplicate samples
	addSeries(6, a)            // Identical to the series, which is stored as a reference
	addSeries(7, a[1000:1010]) // Small number of samples
	addSeries(8, a[1000:1001])
	addSeries(9, a[5000:])

	var sizes [4]uint64
	for i := range sizes {
		SetShareTimestampsBlocks(i&1 != 0)
		SetUseTimestampsRef(i&2 != 0)

		var mp inmemoryPart
		mp.InitFromRows(rows)
		path1 := filepath.Join(t.TempDir(), "part1")
		var bsr blockStreamReader
		bsr.MustInitFromInmemoryPart(&mp)
		testMergeToFilePart(t, path1, &bsr)
		testCheckRowsInFilePart(t, path1, rows)

		// References must be properly updated during the subsequent merge
		path2 := filepath.Join(t.TempDir(), "part2")
		bsr.MustInitFromFilePart(path1)
		testMergeToFilePart(t, path2, &bsr)
		testCheckRowsInFilePart(t, path2, rows)
		sizes[i] = fs.MustFileSize(filepath.Join(path2, timestampsFilename))

		// The merge must work after disabling all the optimizations. The result mustn't contain references.
		SetShareTimestampsBlocks(false)
		SetUseTimestampsRef(false)
		path3 := filepath.Join(t.TempDir(), "part3")
		bsr.MustInitFromFilePart(path2)
		testMergeToFilePart(t, path3, &bsr)
		testCheckRowsInFilePart(t, path3, rows)
		bsr.MustInitFromFilePart(path3)
		for bsr.NextBlock() {
			if bsr.Block.bh.TimestampsMarshalType == marshalTypeTimestampsRef {
				t.Fatalf("unexpected reference in the part created with disabled references")
			}
		}
		if err := bsr.Error(); err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		bsr.MustClose()

		testCheckRowsViaQuery(t, path2, rows)
	}
	for i, size := range sizes[2:] {
		if 3*size > sizes[i] {
			t.Fatalf("too big timestamps for combination %d; got %d bytes; want at least 3x less than %d bytes", 2+i, size, sizes[i])
		}
	}
}

func TestTimestampsRefSimilarSeries(t *testing.T) {
	SetShareTimestampsBlocks(true)
	SetUseTimestampsRef(true)
	defer func() {
		SetShareTimestampsBlocks(false)
		SetUseTimestampsRef(false)
	}()

	// f generates 2 metrics for the given number of devices. Every device has unique timestamps for the first metric.
	// Timestamps for the second metric are generated from the timestamps for the first metric via getTimestamp.
	f := func(name string, devices, rowsPerSeries int, maxRatio float64, getTimestamp func(rng *rand.Rand, i int, timestamp int64) int64) {
		t.Helper()

		rng := rand.New(rand.NewSource(1))
		var rows []rawRow
		timestamps := make([][]int64, devices)
		for metric := range 2 {
			for device := range devices {
				if metric == 0 {
					ts := int64(1e12)
					for range rowsPerSeries {
						ts += 5000 + rng.Int63n(3000)
						timestamps[device] = append(timestamps[device], ts)
					}
				} else {
					for i, ts := range timestamps[device] {
						timestamps[device][i] = getTimestamp(rng, i, ts)
					}
					slices.Sort(timestamps[device])
				}
				for _, ts := range timestamps[device] {
					rows = append(rows, rawRow{
						TSID: TSID{
							MetricGroupID: uint64(metric + 1),
							InstanceID:    uint32(device + 1),
							MetricID:      uint64(metric*devices + device + 1),
						},
						Timestamp:     ts,
						PrecisionBits: 64,
					})
				}
			}
		}
		var mp inmemoryPart
		mp.InitFromRows(rows)
		path := filepath.Join(t.TempDir(), "part")
		var bsr blockStreamReader
		bsr.MustInitFromInmemoryPart(&mp)
		testMergeToFilePart(t, path, &bsr)
		testCheckRowsInFilePart(t, path, rows)
		testCheckRowsViaQuery(t, path, rows)

		size := fs.MustFileSize(filepath.Join(path, timestampsFilename))
		SetUseTimestampsRef(false)
		path = filepath.Join(t.TempDir(), "part")
		bsr.MustInitFromInmemoryPart(&mp)
		testMergeToFilePart(t, path, &bsr)
		SetUseTimestampsRef(true)
		sizeOrig := fs.MustFileSize(filepath.Join(path, timestampsFilename))
		if ratio := float64(size) / float64(sizeOrig); ratio > maxRatio {
			t.Fatalf("%s: too big timestamps; got %d bytes; want up to %.2f of %d bytes; ratio: %.2f", name, size, maxRatio, sizeOrig, ratio)
		}
	}

	f("a few milliseconds back or forth", 1, 20000, 0.8, func(rng *rand.Rand, _ int, ts int64) int64 {
		return ts + rng.Int63n(7) - 3
	})
	f("many devices", 200, 2000, 0.8, func(rng *rand.Rand, _ int, ts int64) int64 {
		return ts + rng.Int63n(3)
	})
	f("constant offset with noise", 1, 20000, 0.8, func(rng *rand.Rand, _ int, ts int64) int64 {
		return ts + 700 + rng.Int63n(4)
	})
	offset := int64(0)
	f("random walk", 1, 20000, 0.8, func(rng *rand.Rand, _ int, ts int64) int64 {
		offset += rng.Int63n(3) - 1
		return ts + offset
	})
	f("unrelated timestamps", 1, 20000, 1.001, func(rng *rand.Rand, i int, _ int64) int64 {
		return 1e12 + int64(i)*6500 + rng.Int63n(20000)
	})
}

func TestTimestampsRefOverlappingBlocks(t *testing.T) {
	defer func() {
		SetShareTimestampsBlocks(false)
		SetUseTimestampsRef(false)
	}()

	// writePart writes a part, where adjacent blocks of the same series overlap. This may happen if samples are ingested out of order.
	//
	// It returns timestamps for all the blocks in the order they are written.
	writePart := func(path string) [][]int64 {
		rng := rand.New(rand.NewSource(1))
		var timestamps []int64
		ts := int64(1e12)
		for range 40 * maxRowsPerBlock {
			ts += 5000 + rng.Int63n(3000)
			timestamps = append(timestamps, ts)
		}
		bsw := getBlockStreamWriter()
		bsw.MustInitFromFilePart(path, false, 1)
		var ph partHeader
		ph.Reset()
		rowsMerged := uint64(0)
		var blocks [][]int64
		for series := range 3 {
			tsid := TSID{
				MetricID: uint64(series + 1),
			}
			// Every pair of adjacent blocks covers the same time range. The samples are randomly spread among these blocks.
			// The time range for the pair depends on the series.
			for tail := timestamps[series*1000:]; len(tail) >= 2*maxRowsPerBlock; tail = tail[2*maxRowsPerBlock:] {
				var pair [2][]int64
				for _, timestamp := range tail[:2*maxRowsPerBlock] {
					i := rng.Intn(2)
					if len(pair[i]) == maxRowsPerBlock {
						i = 1 - i
					}
					pair[i] = append(pair[i], timestamp+rng.Int63n(3))
				}
				slices.SortFunc(pair[:], func(a, b []int64) int {
					return int(a[0] - b[0])
				})
				for _, a := range pair {
					slices.Sort(a)
					var b Block
					b.Init(&tsid, a, make([]int64, len(a)), 0, 64)
					bsw.WriteExternalBlock(&b, &ph, &rowsMerged)
					blocks = append(blocks, a)
				}
			}
		}
		bsw.MustClose()
		putBlockStreamWriter(bsw)
		ph.MustWriteMetadata(path)
		return blocks
	}

	var sizes [2]uint64
	for i, useRef := range []bool{false, true} {
		SetShareTimestampsBlocks(useRef)
		SetUseTimestampsRef(useRef)
		path := filepath.Join(t.TempDir(), "part")
		blocks := writePart(path)
		sizes[i] = fs.MustFileSize(filepath.Join(path, timestampsFilename))

		// Verify sequential reads.
		var bsr blockStreamReader
		bsr.MustInitFromFilePart(path)
		n := 0
		for bsr.NextBlock() {
			if err := bsr.Block.UnmarshalData(); err != nil {
				t.Fatalf("cannot unmarshal block %d: %s", n, err)
			}
			if !slices.Equal(bsr.Block.timestamps, blocks[n]) {
				t.Fatalf("unexpected timestamps in the block %d after sequential read", n)
			}
			n++
		}
		if err := bsr.Error(); err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		bsr.MustClose()
		if n != len(blocks) {
			t.Fatalf("unexpected number of blocks; got %d; want %d", n, len(blocks))
		}

		// Verify queries.
		p := mustOpenFilePart(path)
		var ps partSearch
		ps.Init(p, []TSID{{MetricID: 1}, {MetricID: 2}, {MetricID: 3}}, TimeRange{MinTimestamp: 0, MaxTimestamp: 1e15})
		var b Block
		n = 0
		for ps.NextBlock() {
			ps.BlockRef.MustReadBlock(&b)
			if err := b.UnmarshalData(); err != nil {
				t.Fatalf("cannot unmarshal block %d: %s", n, err)
			}
			if !slices.Equal(b.timestamps, blocks[n]) {
				t.Fatalf("unexpected timestamps in the block %d after query", n)
			}
			n++
		}
		if err := ps.Error(); err != nil {
			t.Fatalf("unexpected search error: %s", err)
		}
		if n != len(blocks) {
			t.Fatalf("unexpected number of blocks found; got %d; want %d", n, len(blocks))
		}
		p.MustClose()
	}
	if ratio := float64(sizes[1]) / float64(sizes[0]); ratio > 0.75 {
		t.Fatalf("too big timestamps for overlapping blocks; got %d bytes; want up to 75%% of %d bytes; ratio: %.2f", sizes[1], sizes[0], ratio)
	}
}

func TestTimestampsRefAfterTemporaryMismatch(t *testing.T) {
	defer SetUseTimestampsRef(false)
	SetUseTimestampsRef(true)

	// The second series has unrelated timestamps in the middle. This mustn't prevent from using references for the remaining timestamps.
	const blocksCount = 60
	rng := rand.New(rand.NewSource(1))
	var rows []rawRow
	for series := range 2 {
		rngTimestamps := rand.New(rand.NewSource(2))
		ts := int64(1e12)
		for i := range blocksCount * maxRowsPerBlock {
			ts += 5000 + rngTimestamps.Int63n(3000)
			timestamp := ts + rng.Int63n(2)
			if n := i / maxRowsPerBlock; series == 1 && n >= 10 && n < 30 {
				timestamp += rng.Int63n(3000)
			}
			rows = append(rows, rawRow{
				TSID: TSID{
					MetricID: uint64(series + 1),
				},
				Timestamp:     timestamp,
				PrecisionBits: 64,
			})
		}
	}
	var mp inmemoryPart
	mp.InitFromRows(rows)
	path := filepath.Join(t.TempDir(), "part")
	var bsr blockStreamReader
	bsr.MustInitFromInmemoryPart(&mp)
	testMergeToFilePart(t, path, &bsr)
	testCheckRowsInFilePart(t, path, rows)

	bsr.MustInitFromFilePart(path)
	refsCount := 0
	for bsr.NextBlock() {
		if bsr.Block.bh.TimestampsMarshalType == marshalTypeTimestampsRef {
			refsCount++
		}
	}
	if err := bsr.Error(); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	bsr.MustClose()
	if minRefs := blocksCount - 20 - 2*maxTimestampsRefFailures; refsCount < minRefs {
		t.Fatalf("too few references after temporary mismatch; got %d; want at least %d", refsCount, minRefs)
	}
}

func testCheckRowsViaQuery(t *testing.T, path string, rows []rawRow) {
	t.Helper()

	p := mustOpenFilePart(path)
	defer p.MustClose()
	var tsids []TSID
	for i := range rows {
		if n := len(tsids); n == 0 || tsids[n-1] != rows[i].TSID {
			tsids = append(tsids, rows[i].TSID)
		}
	}
	var ps partSearch
	ps.Init(p, tsids, TimeRange{MinTimestamp: 0, MaxTimestamp: 1e15})
	var b, portable, regular Block
	for ps.NextBlock() {
		ps.BlockRef.MustReadBlock(&b)

		// Verify that the block can be sent to other nodes.
		_, err := portable.UnmarshalPortable(b.MarshalPortable(nil))
		if err != nil {
			t.Fatalf("cannot unmarshal portable block: %s", err)
		}
		ps.BlockRef.MustReadBlock(&b)
		regular.Reset()
		if _, err := UnmarshalBlock(&regular, MarshalBlock(nil, &b)); err != nil {
			t.Fatalf("cannot unmarshal block: %s", err)
		}
		if err := regular.UnmarshalData(); err != nil {
			t.Fatalf("cannot unmarshal block data: %s", err)
		}

		ps.BlockRef.MustReadBlock(&b)
		if err := b.UnmarshalData(); err != nil {
			t.Fatalf("cannot unmarshal block data: %s", err)
		}
		if !slices.Equal(b.timestamps, portable.timestamps) || !slices.Equal(b.timestamps, regular.timestamps) {
			t.Fatalf("unexpected timestamps in the transferred block")
		}
		for i, timestamp := range b.timestamps {
			r := &rows[i]
			if b.bh.TSID != r.TSID || timestamp != r.Timestamp {
				t.Fatalf("unexpected row; got (%d, %d); want (%d, %d)", b.bh.TSID.MetricID, timestamp, r.TSID.MetricID, r.Timestamp)
			}
		}
		rows = rows[len(b.timestamps):]
	}
	if err := ps.Error(); err != nil {
		t.Fatalf("unexpected search error: %s", err)
	}
	if len(rows) > 0 {
		t.Fatalf("missing %d rows", len(rows))
	}
}
