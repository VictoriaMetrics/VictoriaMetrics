package storage

import (
	"cmp"
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/decimal"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/uint64set"
)

func TestMergeBlockStreamsOneStreamOneRow(t *testing.T) {
	rows := []rawRow{
		{
			Timestamp:     82394327423432,
			Value:         123.42389,
			PrecisionBits: defaultPrecisionBits,
		},
	}
	bsr := newTestBlockStreamReader(rows)
	bsrs := []*blockStreamReader{bsr}
	testMergeBlockStreams(t, bsrs, 1, 1, rows[0].Timestamp, rows[0].Timestamp)
}

func TestMergeBlockStreamsOneStreamOneBlockManyRows(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	var rows []rawRow
	var r rawRow
	r.PrecisionBits = 4
	minTimestamp := int64(1<<63 - 1)
	maxTimestamp := int64(-1 << 63)
	for range maxRowsPerBlock {
		r.Timestamp = int64(rng.Intn(1e9))
		r.Value = rng.NormFloat64() * 2332
		rows = append(rows, r)

		if r.Timestamp < minTimestamp {
			minTimestamp = r.Timestamp
		}
		if r.Timestamp > maxTimestamp {
			maxTimestamp = r.Timestamp
		}
	}
	bsr := newTestBlockStreamReader(rows)
	bsrs := []*blockStreamReader{bsr}
	testMergeBlockStreams(t, bsrs, 1, maxRowsPerBlock, minTimestamp, maxTimestamp)
}

func TestMergeBlockStreamsOneStreamManyBlocksOneRow(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	var rows []rawRow
	var r rawRow
	r.PrecisionBits = 4
	const blocksCount = 1234
	minTimestamp := int64(1<<63 - 1)
	maxTimestamp := int64(-1 << 63)
	for i := range blocksCount {
		initTestTSID(&r.TSID)
		r.TSID.MetricID = uint64(i * 123)
		r.Timestamp = int64(rng.Intn(1e9))
		r.Value = rng.NormFloat64() * 2332
		rows = append(rows, r)

		if r.Timestamp < minTimestamp {
			minTimestamp = r.Timestamp
		}
		if r.Timestamp > maxTimestamp {
			maxTimestamp = r.Timestamp
		}
	}
	bsr := newTestBlockStreamReader(rows)
	bsrs := []*blockStreamReader{bsr}
	testMergeBlockStreams(t, bsrs, blocksCount, blocksCount, minTimestamp, maxTimestamp)
}

func TestMergeBlockStreamsOneStreamManyBlocksManyRows(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	var rows []rawRow
	var r rawRow
	initTestTSID(&r.TSID)
	r.PrecisionBits = 4
	const blocksCount = 1234
	const rowsCount = 4938
	minTimestamp := int64(1<<63 - 1)
	maxTimestamp := int64(-1 << 63)
	for i := range rowsCount {
		r.TSID.MetricID = uint64(i % blocksCount)
		r.Timestamp = int64(rng.Intn(1e9))
		r.Value = rng.NormFloat64() * 2332
		rows = append(rows, r)

		if r.Timestamp < minTimestamp {
			minTimestamp = r.Timestamp
		}
		if r.Timestamp > maxTimestamp {
			maxTimestamp = r.Timestamp
		}
	}
	bsr := newTestBlockStreamReader(rows)
	bsrs := []*blockStreamReader{bsr}
	testMergeBlockStreams(t, bsrs, blocksCount, rowsCount, minTimestamp, maxTimestamp)
}

func TestMergeBlockStreamsTwoStreamsOneBlockTwoRows(t *testing.T) {
	// Identical rows
	rows := []rawRow{
		{
			Timestamp:     182394327423432,
			Value:         3123.42389,
			PrecisionBits: defaultPrecisionBits,
		},
	}
	bsr1 := newTestBlockStreamReader(rows)
	bsr2 := newTestBlockStreamReader(rows)
	bsrs := []*blockStreamReader{bsr1, bsr2}
	testMergeBlockStreams(t, bsrs, 1, 2, rows[0].Timestamp, rows[0].Timestamp)

	// Distinct rows for the same TSID.
	minTimestamp := int64(12332443)
	maxTimestamp := int64(23849834543)
	rows = []rawRow{
		{
			Timestamp:     maxTimestamp,
			Value:         3123.42389,
			PrecisionBits: defaultPrecisionBits,
		},
	}
	bsr1 = newTestBlockStreamReader(rows)
	rows = []rawRow{
		{
			Timestamp:     minTimestamp,
			Value:         23.42389,
			PrecisionBits: defaultPrecisionBits,
		},
	}
	bsr2 = newTestBlockStreamReader(rows)
	bsrs = []*blockStreamReader{bsr1, bsr2}
	testMergeBlockStreams(t, bsrs, 1, 2, minTimestamp, maxTimestamp)
}

func TestMergeBlockStreamsTwoStreamsTwoBlocksOneRow(t *testing.T) {
	minTimestamp := int64(4389345)
	maxTimestamp := int64(8394584354)

	rows := []rawRow{
		{
			TSID: TSID{
				MetricID: 8454,
			},
			Timestamp:     minTimestamp,
			Value:         33.42389,
			PrecisionBits: defaultPrecisionBits,
		},
	}
	bsr1 := newTestBlockStreamReader(rows)

	rows = []rawRow{
		{
			TSID: TSID{
				MetricID: 4454,
			},
			Timestamp:     maxTimestamp,
			Value:         323.42389,
			PrecisionBits: defaultPrecisionBits,
		},
	}
	bsr2 := newTestBlockStreamReader(rows)

	bsrs := []*blockStreamReader{bsr1, bsr2}
	testMergeBlockStreams(t, bsrs, 2, 2, minTimestamp, maxTimestamp)
}

func TestMergeBlockStreamsTwoStreamsManyBlocksManyRows(t *testing.T) {
	const blocksCount = 1234
	minTimestamp := int64(1<<63 - 1)
	maxTimestamp := int64(-1 << 63)

	rng := rand.New(rand.NewSource(1))
	var rows []rawRow
	var r rawRow
	initTestTSID(&r.TSID)
	r.PrecisionBits = 2
	const rowsCount1 = 4938
	for i := range rowsCount1 {
		r.TSID.MetricID = uint64(i % blocksCount)
		r.Timestamp = int64(rng.Intn(1e9))
		r.Value = rng.NormFloat64() * 2332
		rows = append(rows, r)

		if r.Timestamp < minTimestamp {
			minTimestamp = r.Timestamp
		}
		if r.Timestamp > maxTimestamp {
			maxTimestamp = r.Timestamp
		}
	}
	bsr1 := newTestBlockStreamReader(rows)

	rows = rows[:0]
	const rowsCount2 = 3281
	for i := range rowsCount2 {
		r.TSID.MetricID = uint64((i + 17) % blocksCount)
		r.Timestamp = int64(rng.Intn(1e9))
		r.Value = rng.NormFloat64() * 2332
		rows = append(rows, r)

		if r.Timestamp < minTimestamp {
			minTimestamp = r.Timestamp
		}
		if r.Timestamp > maxTimestamp {
			maxTimestamp = r.Timestamp
		}
	}
	bsr2 := newTestBlockStreamReader(rows)

	bsrs := []*blockStreamReader{bsr1, bsr2}
	testMergeBlockStreams(t, bsrs, blocksCount, rowsCount1+rowsCount2, minTimestamp, maxTimestamp)
}

func TestMergeBlockStreamsTwoStreamsBigOverlappingBlocks(t *testing.T) {
	minTimestamp := int64(1<<63 - 1)
	maxTimestamp := int64(-1 << 63)

	rng := rand.New(rand.NewSource(1))
	var rows []rawRow
	var r rawRow
	r.PrecisionBits = 5
	const rowsCount1 = maxRowsPerBlock + 234
	for i := range rowsCount1 {
		r.Timestamp = int64(i * 2894)
		r.Value = float64(int(rng.NormFloat64() * 1e2))
		rows = append(rows, r)

		if r.Timestamp < minTimestamp {
			minTimestamp = r.Timestamp
		}
		if r.Timestamp > maxTimestamp {
			maxTimestamp = r.Timestamp
		}
	}
	bsr1 := newTestBlockStreamReader(rows)

	rows = rows[:0]
	const rowsCount2 = maxRowsPerBlock + 2344
	for i := range rowsCount2 {
		r.Timestamp = int64(i * 2494)
		r.Value = float64(int(rng.NormFloat64() * 1e2))
		rows = append(rows, r)

		if r.Timestamp < minTimestamp {
			minTimestamp = r.Timestamp
		}
		if r.Timestamp > maxTimestamp {
			maxTimestamp = r.Timestamp
		}
	}
	bsr2 := newTestBlockStreamReader(rows)

	bsrs := []*blockStreamReader{bsr1, bsr2}
	testMergeBlockStreams(t, bsrs, 3, rowsCount1+rowsCount2, minTimestamp, maxTimestamp)
}

func TestMergeBlockStreamsTwoStreamsBigSequentialBlocks(t *testing.T) {
	minTimestamp := int64(1<<63 - 1)
	maxTimestamp := int64(-1 << 63)

	rng := rand.New(rand.NewSource(1))
	var rows []rawRow
	var r rawRow
	r.PrecisionBits = 5
	const rowsCount1 = maxRowsPerBlock + 234
	for i := range rowsCount1 {
		r.Timestamp = int64(i * 2894)
		r.Value = float64(int(rng.NormFloat64() * 1e2))
		rows = append(rows, r)

		if r.Timestamp < minTimestamp {
			minTimestamp = r.Timestamp
		}
		if r.Timestamp > maxTimestamp {
			maxTimestamp = r.Timestamp
		}
	}
	maxTimestampB1 := rows[len(rows)-1].Timestamp
	bsr1 := newTestBlockStreamReader(rows)

	rows = rows[:0]
	const rowsCount2 = maxRowsPerBlock - 233
	for i := range rowsCount2 {
		r.Timestamp = maxTimestampB1 + int64(i*2494)
		r.Value = float64(int(rng.NormFloat64() * 1e2))
		rows = append(rows, r)

		if r.Timestamp < minTimestamp {
			minTimestamp = r.Timestamp
		}
		if r.Timestamp > maxTimestamp {
			maxTimestamp = r.Timestamp
		}
	}
	bsr2 := newTestBlockStreamReader(rows)

	bsrs := []*blockStreamReader{bsr1, bsr2}
	testMergeBlockStreams(t, bsrs, 3, rowsCount1+rowsCount2, minTimestamp, maxTimestamp)
}

func TestMergeBlockStreamsManyStreamsManyBlocksManyRows(t *testing.T) {
	minTimestamp := int64(1<<63 - 1)
	maxTimestamp := int64(-1 << 63)

	var r rawRow
	initTestTSID(&r.TSID)
	r.PrecisionBits = defaultPrecisionBits

	rng := rand.New(rand.NewSource(1))
	rowsCount := 0
	const blocksCount = 113
	var bsrs []*blockStreamReader
	for range 20 {
		rowsPerStream := rng.Intn(500)
		var rows []rawRow
		for j := range rowsPerStream {
			r.TSID.MetricID = uint64(j % blocksCount)
			r.Timestamp = int64(rng.Intn(1e9))
			r.Value = rng.NormFloat64()
			rows = append(rows, r)

			if r.Timestamp < minTimestamp {
				minTimestamp = r.Timestamp
			}
			if r.Timestamp > maxTimestamp {
				maxTimestamp = r.Timestamp
			}
		}
		bsr := newTestBlockStreamReader(rows)
		bsrs = append(bsrs, bsr)
		rowsCount += rowsPerStream
	}
	testMergeBlockStreams(t, bsrs, blocksCount, rowsCount, minTimestamp, maxTimestamp)
}

func TestMergeBlockStreamsManyOverlappingBlocks(t *testing.T) {
	// f spreads chunks of adjacent samples for multiple time series among partsCount parts and merges these parts.
	//
	// It returns the number of blocks in the merged part, which overlap with the previous block for the same time series.
	f := func(t *testing.T, partsCount, chunkSize int, retentionDeadline int64) int {
		t.Helper()

		rng := rand.New(rand.NewSource(1))
		const seriesCount = 3
		const rowsPerSeries = 40 * maxRowsPerBlock
		type row struct {
			timestamp int64
			value     float64
		}
		rowsExpected := make(map[uint64][]row)
		rrs := make([][]rawRow, partsCount)
		for metricID := uint64(1); metricID <= seriesCount; metricID++ {
			timestamp := int64(1e12)
			partIdx := 0
			for i := range rowsPerSeries {
				if i%chunkSize == 0 {
					partIdx = rng.Intn(partsCount)
				}
				timestamp += 1 + rng.Int63n(20000)
				value := float64(rng.Intn(1e6))
				rrs[partIdx] = append(rrs[partIdx], rawRow{
					TSID: TSID{
						MetricID: metricID,
					},
					Timestamp:     timestamp,
					Value:         value,
					PrecisionBits: 64,
				})
				rowsExpected[metricID] = append(rowsExpected[metricID], row{
					timestamp: timestamp,
					value:     value,
				})
			}
		}
		var bsrs []*blockStreamReader
		for _, rows := range rrs {
			if len(rows) > 0 {
				bsrs = append(bsrs, newTestBlockStreamReader(rows))
			}
		}

		var mp inmemoryPart
		var bsw blockStreamWriter
		bsw.MustInitFromInmemoryPart(&mp, -5)
		var rowsMerged, rowsDeleted atomic.Uint64
		if err := mergeBlockStreams(&mp.ph, &bsw, bsrs, nil, nil, retentionDeadline, &rowsMerged, &rowsDeleted); err != nil {
			t.Fatalf("unexpected error in mergeBlockStreams: %s", err)
		}
		if n := rowsMerged.Load() + rowsDeleted.Load(); n != seriesCount*rowsPerSeries {
			t.Fatalf("unexpected number of merged and deleted rows; got %d; want %d", n, seriesCount*rowsPerSeries)
		}
		if n := mp.ph.RowsCount; n != rowsMerged.Load() {
			t.Fatalf("unexpected number of rows in partHeader; got %d; want %d", n, rowsMerged.Load())
		}

		// Verify the merged part.
		rows := make(map[uint64][]row)
		overlaps := 0
		prevMetricID := uint64(0)
		var prevMinTimestamp, prevMaxTimestamp int64
		var bsr blockStreamReader
		bsr.MustInitFromInmemoryPart(&mp)
		for bsr.NextBlock() {
			b := &bsr.Block
			bh := &b.bh
			if bh.RowsCount > maxRowsPerBlock {
				t.Fatalf("too many rows in the block; got %d; want up to %d", bh.RowsCount, maxRowsPerBlock)
			}
			if bh.TSID.MetricID == prevMetricID {
				if bh.MinTimestamp < prevMinTimestamp {
					t.Fatalf("blocks must be sorted by MinTimestamp; got %d after %d", bh.MinTimestamp, prevMinTimestamp)
				}
				if bh.MinTimestamp < prevMaxTimestamp {
					overlaps++
				}
			}
			prevMetricID = bh.TSID.MetricID
			prevMinTimestamp = bh.MinTimestamp
			prevMaxTimestamp = bh.MaxTimestamp
			if err := b.UnmarshalData(); err != nil {
				t.Fatalf("cannot unmarshal block: %s", err)
			}
			if !slices.IsSorted(b.timestamps) {
				t.Fatalf("timestamps inside the block must be sorted")
			}
			values := decimal.AppendDecimalToFloat(nil, b.values, bh.Scale)
			for i, timestamp := range b.timestamps {
				rows[prevMetricID] = append(rows[prevMetricID], row{
					timestamp: timestamp,
					value:     values[i],
				})
			}
		}
		if err := bsr.Error(); err != nil {
			t.Fatalf("unexpected error when reading the merged part: %s", err)
		}
		for metricID, a := range rows {
			slices.SortFunc(a, func(x, y row) int {
				return cmp.Compare(x.timestamp, y.timestamp)
			})
			// Only samples outside the retention may be missing.
			expected := rowsExpected[metricID]
			n := len(expected) - len(a)
			if n < 0 || !slices.Equal(a, expected[n:]) {
				t.Fatalf("unexpected rows for metricID=%d; got %d rows; source rows: %d", metricID, len(a), len(expected))
			}
			if n > 0 && expected[n-1].timestamp >= retentionDeadline {
				t.Fatalf("missing row with timestamp=%d for metricID=%d; retentionDeadline=%d", expected[n-1].timestamp, metricID, retentionDeadline)
			}
		}
		return overlaps
	}

	for _, partsCount := range []int{1, 2, 3, 5, 15} {
		for _, chunkSize := range []int{1, 100, 5000, 20000} {
			t.Run(fmt.Sprintf("parts=%d/chunkSize=%d", partsCount, chunkSize), func(t *testing.T) {
				if n := f(t, partsCount, chunkSize, 0); n != 0 {
					t.Fatalf("unexpected number of overlapping blocks in the merged part: %d", n)
				}
			})
		}
	}

	t.Run("retention", func(t *testing.T) {
		// Drop samples in the middle of overlapping blocks. All the samples have timestamps bigger than 1e12.
		if n := f(t, 5, 100, 1e12+10000*10*maxRowsPerBlock); n != 0 {
			t.Fatalf("unexpected number of overlapping blocks in the merged part: %d", n)
		}
	})

	t.Run("too-many-overlapping-blocks", func(t *testing.T) {
		// It is OK if some blocks overlap in the merged part, since the number of rows in memory is limited.
		// The merged part must contain all the rows in this case. This is verified inside f.
		f(t, 2*maxPendingRowsDuringMerge/maxRowsPerBlock, 1, 0)
	})
}

func TestMergeBlockStreamsOversizedBlocks(t *testing.T) {
	// Verify that blocks with more than maxRowsPerBlock rows are merged properly. Such blocks are valid according to blockHeader.validate.
	const rowsCount = 2 * maxRowsPerBlock

	newBlockStreamReader := func(metricID uint64, minTimestamp, step int64) *blockStreamReader {
		var timestamps, values []int64
		for i := range int64(rowsCount) {
			timestamps = append(timestamps, minTimestamp+i*step)
			values = append(values, i)
		}
		var b Block
		b.Init(&TSID{
			MetricID: metricID,
		}, timestamps, values, 0, 64)
		var mp inmemoryPart
		var bsw blockStreamWriter
		bsw.MustInitFromInmemoryPart(&mp, -5)
		rowsMerged := uint64(0)
		mp.ph.Reset()
		bsw.WriteExternalBlock(&b, &mp.ph, &rowsMerged)
		bsw.MustClose()
		var bsr blockStreamReader
		bsr.MustInitFromInmemoryPart(&mp)
		return &bsr
	}

	f := func(bsrs []*blockStreamReader, blockSizesExpected []int) {
		t.Helper()

		rowsExpected := len(bsrs) * rowsCount
		var mp inmemoryPart
		var bsw blockStreamWriter
		bsw.MustInitFromInmemoryPart(&mp, -5)
		var rowsMerged, rowsDeleted atomic.Uint64
		if err := mergeBlockStreams(&mp.ph, &bsw, bsrs, nil, nil, 0, &rowsMerged, &rowsDeleted); err != nil {
			t.Fatalf("unexpected error in mergeBlockStreams: %s", err)
		}
		if n := rowsMerged.Load(); n != uint64(rowsExpected) {
			t.Fatalf("unexpected number of merged rows; got %d; want %d", n, rowsExpected)
		}
		var blockSizes []int
		var prevTSID TSID
		prevMaxTimestamp := int64(0)
		var bsr blockStreamReader
		bsr.MustInitFromInmemoryPart(&mp)
		for bsr.NextBlock() {
			bh := &bsr.Block.bh
			if bh.TSID == prevTSID && bh.MinTimestamp < prevMaxTimestamp {
				t.Fatalf("unexpected overlapping block; minTimestamp=%d, prevMaxTimestamp=%d", bh.MinTimestamp, prevMaxTimestamp)
			}
			prevTSID = bh.TSID
			prevMaxTimestamp = bh.MaxTimestamp
			if err := bsr.Block.UnmarshalData(); err != nil {
				t.Fatalf("cannot unmarshal block: %s", err)
			}
			blockSizes = append(blockSizes, len(bsr.Block.timestamps))
		}
		if err := bsr.Error(); err != nil {
			t.Fatalf("unexpected error when reading the merged part: %s", err)
		}
		if !slices.Equal(blockSizes, blockSizesExpected) {
			t.Fatalf("unexpected block sizes; got %d; want %d", blockSizes, blockSizesExpected)
		}
	}

	// A single block. It must be copied as is.
	f([]*blockStreamReader{
		newBlockStreamReader(1, 1000, 10),
	}, []int{rowsCount})

	// Blocks for distinct time series. They must be copied as is.
	f([]*blockStreamReader{
		newBlockStreamReader(1, 1000, 10),
		newBlockStreamReader(2, 1000, 10),
	}, []int{rowsCount, rowsCount})

	// Blocks for the same time series, which do not overlap. They must be copied as is.
	f([]*blockStreamReader{
		newBlockStreamReader(1, 1000, 10),
		newBlockStreamReader(1, 1000+rowsCount*10, 10),
	}, []int{rowsCount, rowsCount})

	// Overlapping blocks for the same time series. They must be sorted and split into blocks of the regular size.
	f([]*blockStreamReader{
		newBlockStreamReader(1, 1000, 10),
		newBlockStreamReader(1, 1001, 10),
		newBlockStreamReader(1, 1002, 10),
	}, []int{maxRowsPerBlock, maxRowsPerBlock, maxRowsPerBlock, maxRowsPerBlock, maxRowsPerBlock, maxRowsPerBlock})
}

func TestMergeForciblyStop(t *testing.T) {
	minTimestamp := int64(1<<63 - 1)
	maxTimestamp := int64(-1 << 63)

	var r rawRow
	initTestTSID(&r.TSID)
	r.PrecisionBits = defaultPrecisionBits

	rng := rand.New(rand.NewSource(1))
	const blocksCount = 113
	var bsrs []*blockStreamReader
	for range 20 {
		rowsPerStream := rng.Intn(1000)
		var rows []rawRow
		for j := range rowsPerStream {
			r.TSID.MetricID = uint64(j % blocksCount)
			r.Timestamp = int64(rng.Intn(1e9))
			r.Value = rng.NormFloat64()
			rows = append(rows, r)

			if r.Timestamp < minTimestamp {
				minTimestamp = r.Timestamp
			}
			if r.Timestamp > maxTimestamp {
				maxTimestamp = r.Timestamp
			}
		}
		bsr := newTestBlockStreamReader(rows)
		bsrs = append(bsrs, bsr)
	}

	var mp inmemoryPart
	var bsw blockStreamWriter
	bsw.MustInitFromInmemoryPart(&mp, -5)
	ch := make(chan struct{})
	dmis := &uint64set.Set{}
	const retentionDeadline = 0
	var rowsMerged, rowsDeleted atomic.Uint64

	close(ch) // forcibly close the stop channel
	if err := mergeBlockStreams(&mp.ph, &bsw, bsrs, ch, dmis, retentionDeadline, &rowsMerged, &rowsDeleted); !errors.Is(err, errForciblyStopped) {
		t.Fatalf("unexpected error in mergeBlockStreams: got %v; want %v", err, errForciblyStopped)
	}
	if n := rowsMerged.Load(); n != 0 {
		t.Fatalf("unexpected rowsMerged; got %d; want %d", n, 0)
	}
	if n := rowsDeleted.Load(); n != 0 {
		t.Fatalf("unexpected rowsDeleted; got %d; want %d", n, 0)
	}
}

func testMergeBlockStreams(t *testing.T, bsrs []*blockStreamReader, expectedBlocksCount, expectedRowsCount int, expectedMinTimestamp, expectedMaxTimestamp int64) {
	t.Helper()

	var mp inmemoryPart
	var bsw blockStreamWriter
	bsw.MustInitFromInmemoryPart(&mp, -5)
	dmis := &uint64set.Set{}
	const retentionDeadline = 0
	var rowsMerged, rowsDeleted atomic.Uint64
	if err := mergeBlockStreams(&mp.ph, &bsw, bsrs, nil, dmis, retentionDeadline, &rowsMerged, &rowsDeleted); err != nil {
		t.Fatalf("unexpected error in mergeBlockStreams: %s", err)
	}

	// Verify written data.
	if mp.ph.RowsCount != uint64(expectedRowsCount) {
		t.Fatalf("unexpected rows count in partHeader; got %d; want %d", mp.ph.RowsCount, expectedRowsCount)
	}
	if n := rowsMerged.Load(); n != mp.ph.RowsCount {
		t.Fatalf("unexpected rowsMerged; got %d; want %d", n, mp.ph.RowsCount)
	}
	if n := rowsDeleted.Load(); n != 0 {
		t.Fatalf("unexpected rowsDeleted; got %d; want %d", n, 0)
	}
	if mp.ph.MinTimestamp != expectedMinTimestamp {
		t.Fatalf("unexpected MinTimestamp in partHeader; got %d; want %d", mp.ph.MinTimestamp, expectedMinTimestamp)
	}
	if mp.ph.MaxTimestamp != expectedMaxTimestamp {
		t.Fatalf("unexpected MaxTimestamp in partHeader; got %d; want %d", mp.ph.MaxTimestamp, expectedMaxTimestamp)
	}

	var bsr1 blockStreamReader
	bsr1.MustInitFromInmemoryPart(&mp)
	blocksCount := 0
	rowsCount := 0
	var prevTSID TSID
	for bsr1.NextBlock() {
		if bsr1.Block.bh.TSID.Less(&prevTSID) {
			t.Fatalf("the next block cannot have higher TSID than the previous block; got\n%+v vs\n%+v", &bsr1.Block.bh.TSID, &prevTSID)
		}
		prevTSID = bsr1.Block.bh.TSID

		expectedRowsPerBlock := int(bsr1.Block.bh.RowsCount)
		if expectedRowsPerBlock == 0 {
			t.Fatalf("got zero rows in a block")
		}
		if bsr1.Block.bh.MinTimestamp < expectedMinTimestamp {
			t.Fatalf("too small MinTimestamp in the blockHeader; got %d; cannot be smaller than %d", bsr1.Block.bh.MinTimestamp, expectedMinTimestamp)
		}
		if bsr1.Block.bh.MaxTimestamp > expectedMaxTimestamp {
			t.Fatalf("too big MaxTimestamp in the blockHeader; got %d; cannot be bigger than %d", bsr1.Block.bh.MaxTimestamp, expectedMaxTimestamp)
		}

		if err := bsr1.Block.UnmarshalData(); err != nil {
			t.Fatalf("cannot unmarshal block from merged stream: %s", err)
		}

		prevTimestamp := bsr1.Block.bh.MinTimestamp
		blockMaxTimestamp := bsr1.Block.bh.MaxTimestamp
		rowsPerBlock := 0
		for bsr1.Block.nextRow() {
			rowsPerBlock++
			timestamp := bsr1.Block.timestamps[bsr1.Block.nextIdx-1]
			if timestamp < prevTimestamp {
				t.Fatalf("the next timestamp cannot be smaller than the previous timestamp; got %d vs %d", timestamp, prevTimestamp)
			}
			prevTimestamp = timestamp
		}
		if prevTimestamp > blockMaxTimestamp {
			t.Fatalf("the last timestamp cannot be bigger than the MaxTimestamp in the blockHeader; got %d vs %d", prevTimestamp, blockMaxTimestamp)
		}
		if rowsPerBlock != expectedRowsPerBlock {
			t.Fatalf("unexpected rows read in the block; got %d; want %d", rowsPerBlock, expectedRowsPerBlock)
		}
		rowsCount += rowsPerBlock
		blocksCount++
	}
	if err := bsr1.Error(); err != nil {
		t.Fatalf("unexpected error when reading merged stream: %s", err)
	}
	if blocksCount != expectedBlocksCount {
		t.Fatalf("unexpected blocks read from merged stream; got %d; want %d", blocksCount, expectedBlocksCount)
	}
	if rowsCount != expectedRowsCount {
		t.Fatalf("unexpected rows read from merged stream; got %d; want %d", rowsCount, expectedRowsCount)
	}
}
