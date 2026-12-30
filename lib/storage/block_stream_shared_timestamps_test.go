package storage

import (
	"fmt"
	"math/rand"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/decimal"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fs"
)

func TestBlockStreamSharedTimestamps(t *testing.T) {
	SetShareTimestampsBlocks(true)
	defer SetShareTimestampsBlocks(false)

	const seriesCount = 5
	const blocksPerSeries = 3
	const rowsPerSeries = blocksPerSeries * maxRowsPerBlock

	// Generate series with identical irregular timestamps, like series collected from the same target.
	rng := rand.New(rand.NewSource(1))
	timestamps := make([]int64, rowsPerSeries)
	ts := int64(1e12)
	for i := range timestamps {
		ts += 5000 + rng.Int63n(1000)
		timestamps[i] = ts
	}
	var rows []rawRow
	for i := range seriesCount {
		for _, timestamp := range timestamps {
			rows = append(rows, rawRow{
				TSID:      TSID{MetricID: uint64(i + 1)},
				Timestamp: timestamp,
				Value:     float64(rng.Intn(1000)),
				// Use the maximum precision, so timestamps are stored without losses.
				PrecisionBits: 64,
			})
		}
	}
	var mp inmemoryPart
	mp.InitFromRows(rows)
	inmemoryTimestampsSize := uint64(mp.timestampsData.Len())

	// Convert the in-memory part to the file-based part.
	path1 := filepath.Join(t.TempDir(), "part1")
	var bsr blockStreamReader
	bsr.MustInitFromInmemoryPart(&mp)
	testMergeToFilePart(t, path1, &bsr)

	// Timestamps must be stored only once.
	size := fs.MustFileSize(filepath.Join(path1, timestampsFilename))
	if size*(seriesCount-1) > inmemoryTimestampsSize {
		t.Fatalf("timestamps aren't shared; got %d bytes in the file-based part; %d bytes in the in-memory part", size, inmemoryTimestampsSize)
	}
	testCheckRowsInFilePart(t, path1, rows)

	// Shared blocks must survive the subsequent merge.
	path2 := filepath.Join(t.TempDir(), "part2")
	bsr.MustInitFromFilePart(path1)
	testMergeToFilePart(t, path2, &bsr)
	if n := fs.MustFileSize(filepath.Join(path2, timestampsFilename)); n != size {
		t.Fatalf("unexpected size of timestamps after the second merge; got %d bytes; want %d bytes", n, size)
	}
	testCheckRowsInFilePart(t, path2, rows)

	// Shared blocks must be readable and mergeable after disabling the sharing. The result mustn't contain shared blocks.
	SetShareTimestampsBlocks(false)
	path3 := filepath.Join(t.TempDir(), "part3")
	bsr.MustInitFromFilePart(path2)
	testMergeToFilePart(t, path3, &bsr)
	if n := fs.MustFileSize(filepath.Join(path3, timestampsFilename)); n != seriesCount*size {
		t.Fatalf("unexpected size of timestamps after disabling the sharing; got %d bytes; want %d bytes", n, seriesCount*size)
	}
	testCheckRowsInFilePart(t, path3, rows)

	// Shared blocks must be readable via the query path.
	p := mustOpenFilePart(path2)
	defer p.MustClose()
	for i := range seriesCount {
		var ps partSearch
		ps.Init(p, []TSID{{MetricID: uint64(i + 1)}}, TimeRange{MinTimestamp: 0, MaxTimestamp: 1e15})
		var b Block
		n := 0
		for ps.NextBlock() {
			ps.BlockRef.MustReadBlock(&b)
			if err := b.UnmarshalData(); err != nil {
				t.Fatalf("cannot unmarshal block: %s", err)
			}
			for j, timestamp := range b.timestamps {
				if timestamp != timestamps[n+j] {
					t.Fatalf("unexpected timestamp at row %d for series %d; got %d; want %d", n+j, i, timestamp, timestamps[n+j])
				}
			}
			n += len(b.timestamps)
		}
		if err := ps.Error(); err != nil {
			t.Fatalf("unexpected search error: %s", err)
		}
		if n != rowsPerSeries {
			t.Fatalf("unexpected number of rows for series %d; got %d; want %d", i, n, rowsPerSeries)
		}
	}
}

func TestBlockStreamReaderInvalidSharedTimestamps(t *testing.T) {
	f := func(timestampsBlockOffset uint64, timestampsBlockSize uint32, errExpected string) {
		t.Helper()

		// Create a part with two blocks, where the second block has the given invalid location of timestamps.
		var mp inmemoryPart
		var bsw blockStreamWriter
		bsw.MustInitFromInmemoryPart(&mp, 1)
		rng := rand.New(rand.NewSource(1))
		var rowsMerged uint64
		for i := range 2 {
			timestamps := make([]int64, 1000)
			values := make([]int64, 1000)
			ts := int64(0)
			for j := range timestamps {
				ts += rng.Int63n(1000)
				timestamps[j] = ts
			}
			var b Block
			b.Init(&TSID{MetricID: uint64(i + 1)}, timestamps, values, 0, defaultPrecisionBits)
			if i == 1 {
				b.MarshalData(0, 0)
				b.bh.TimestampsBlockOffset = timestampsBlockOffset
				b.bh.TimestampsBlockSize = timestampsBlockSize
				bsw.indexData = b.bh.Marshal(bsw.indexData)
				bsw.mr.RegisterBlockHeader(&b.bh)
				updatePartHeader(&b, &mp.ph)
				continue
			}
			bsw.WriteExternalBlock(&b, &mp.ph, &rowsMerged)
		}
		bsw.MustClose()

		var bsr blockStreamReader
		bsr.MustInitFromInmemoryPart(&mp)
		defer bsr.MustClose()
		for bsr.NextBlock() {
		}
		err := bsr.Error()
		if err == nil {
			t.Fatalf("expecting non-nil error")
		}
		if !strings.Contains(err.Error(), errExpected) {
			t.Fatalf("unexpected error; got %q; want %q", err, errExpected)
		}
	}

	// The shared block ends outside the already read data
	f(1, maxBlockSize, "invalid shared timestamps block")

	// The block is located after the already read data
	f(1<<30, 10, "invalid TimestampsBlockOffset")
}

func testMergeToFilePart(t *testing.T, path string, bsr *blockStreamReader) {
	t.Helper()

	var bsw blockStreamWriter
	bsw.MustInitFromFilePart(path, false, 1)
	var ph partHeader
	var rowsMerged, rowsDeleted atomic.Uint64
	// mergeBlockStreams closes bsw.
	if err := mergeBlockStreams(&ph, &bsw, []*blockStreamReader{bsr}, nil, nil, 0, &rowsMerged, &rowsDeleted); err != nil {
		t.Fatalf("unexpected error during the merge: %s", err)
	}
	bsr.MustClose()
	ph.MustWriteMetadata(path)
}

func testCheckRowsInFilePart(t *testing.T, path string, rows []rawRow) {
	t.Helper()

	var bsr blockStreamReader
	bsr.MustInitFromFilePart(path)
	defer bsr.MustClose()
	if err := testCheckRows(&bsr, rows); err != nil {
		t.Fatalf("unexpected contents of the part %q: %s", path, err)
	}
}

func testCheckRows(bsr *blockStreamReader, rows []rawRow) error {
	for bsr.NextBlock() {
		b := &bsr.Block
		if err := b.UnmarshalData(); err != nil {
			return fmt.Errorf("cannot unmarshal block: %w", err)
		}
		values := decimal.AppendDecimalToFloat(nil, b.values, b.bh.Scale)
		if len(b.timestamps) > len(rows) {
			return fmt.Errorf("too many rows")
		}
		for i, timestamp := range b.timestamps {
			r := &rows[i]
			if b.bh.TSID.MetricID != r.TSID.MetricID || timestamp != r.Timestamp {
				return fmt.Errorf("unexpected row; got (metricID=%d, timestamp=%d); want (metricID=%d, timestamp=%d)",
					b.bh.TSID.MetricID, timestamp, r.TSID.MetricID, r.Timestamp)
			}
			if values[i] != r.Value {
				return fmt.Errorf("unexpected value for metricID=%d at timestamp=%d; got %v; want %v", r.TSID.MetricID, r.Timestamp, values[i], r.Value)
			}
		}
		rows = rows[len(b.timestamps):]
	}
	if err := bsr.Error(); err != nil {
		return err
	}
	if len(rows) > 0 {
		return fmt.Errorf("missing %d rows", len(rows))
	}
	return nil
}
