package storage

import (
	"fmt"
	"math/rand"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestRefTimestampsCache(t *testing.T) {
	defer func() {
		SetShareTimestampsBlocks(false)
		SetUseTimestampsRef(false)
	}()
	SetShareTimestampsBlocks(true)
	SetUseTimestampsRef(true)

	// Create a part with multiple series, which refer to the first series.
	const seriesCount = 8
	const blocksPerSeries = 12
	rng := rand.New(rand.NewSource(1))
	var timestamps []int64
	ts := int64(1e12)
	for range blocksPerSeries * maxRowsPerBlock {
		ts += 5000 + rng.Int63n(3000)
		timestamps = append(timestamps, ts)
	}
	var rows []rawRow
	var tsids []TSID
	for series := range seriesCount {
		tsid := TSID{
			MetricID: uint64(series + 1),
		}
		tsids = append(tsids, tsid)
		for _, timestamp := range timestamps {
			rows = append(rows, rawRow{
				TSID:          tsid,
				Timestamp:     timestamp + rng.Int63n(3),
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

	p := mustOpenFilePart(path)
	getCachedBlocks := func() int {
		n := 0
		for rb := range getRegularTimestampsBlocks(t, path) {
			if getCachedRefTimestamps(p, &rb) != nil {
				n++
			}
		}
		return n
	}

	checkQuery := func() error {
		var ps partSearch
		ps.Init(p, slices.Clone(tsids), TimeRange{MinTimestamp: 0, MaxTimestamp: 1e15})
		var b Block
		i := 0
		for ps.NextBlock() {
			ps.BlockRef.MustReadBlock(&b)
			if err := b.UnmarshalData(); err != nil {
				return fmt.Errorf("cannot unmarshal block: %w", err)
			}
			for _, timestamp := range b.timestamps {
				if r := &rows[i]; b.bh.TSID != r.TSID || timestamp != r.Timestamp {
					return fmt.Errorf("unexpected row %d; got (%d, %d); want (%d, %d)", i, b.bh.TSID.MetricID, timestamp, r.TSID.MetricID, r.Timestamp)
				}
				i++
			}
		}
		if err := ps.Error(); err != nil {
			return fmt.Errorf("unexpected search error: %w", err)
		}
		if i != len(rows) {
			return fmt.Errorf("unexpected number of rows; got %d; want %d", i, len(rows))
		}
		return nil
	}

	// Verify that cached timestamps aren't corrupted by concurrently running queries.
	const concurrency = 5
	ch := make(chan error, concurrency)
	for range concurrency {
		go func() {
			for range 3 {
				if err := checkQuery(); err != nil {
					ch <- err
					return
				}
			}
			ch <- nil
		}()
	}
	for range concurrency {
		select {
		case err := <-ch:
			if err != nil {
				t.Fatalf("unexpected error: %s", err)
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("timeout")
		}
	}
	if n := getCachedBlocks(); n == 0 {
		t.Fatalf("missing reference blocks in the cache")
	}

	// Another block at the same offset mustn't be returned from the cache.
	for rb := range getRegularTimestampsBlocks(t, path) {
		other := rb
		other.minTimestamp++
		if getCachedRefTimestamps(p, &other) != nil {
			t.Fatalf("unexpected timestamps returned for the block with another minTimestamp")
		}
	}

	// The cache mustn't hold blocks for the closed part.
	p.MustClose()
	if n := getCachedBlocks(); n != 0 {
		t.Fatalf("unexpected number of cached blocks for the closed part: %d", n)
	}
}

// getRegularTimestampsBlocks returns all the blocks with regular timestamps in the part at the given path.
func getRegularTimestampsBlocks(t *testing.T, path string) map[timestampsRefBlock]struct{} {
	t.Helper()
	m := make(map[timestampsRefBlock]struct{})
	var bsr blockStreamReader
	bsr.MustInitFromFilePart(path)
	for bsr.NextBlock() {
		if bh := &bsr.Block.bh; bh.TimestampsMarshalType != marshalTypeTimestampsRef {
			m[newTimestampsRefBlock(bh)] = struct{}{}
		}
	}
	if err := bsr.Error(); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	bsr.MustClose()
	return m
}
