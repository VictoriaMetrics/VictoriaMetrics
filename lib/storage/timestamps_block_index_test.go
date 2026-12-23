package storage

import (
	"math/rand"
	"path/filepath"
	"testing"

	"github.com/cespare/xxhash/v2"
)

func TestTimestampsBlockIndex(t *testing.T) {
	var tbi timestampsBlockIndex

	f := func(h uint64, locExpected timestampsBlockLocation, okExpected bool) {
		t.Helper()
		loc, ok := tbi.get(h)
		if ok != okExpected || loc != locExpected {
			t.Fatalf("unexpected result for h=%d; got (%v, %v); want (%v, %v)", h, loc, ok, locExpected, okExpected)
		}
	}

	a := timestampsBlockLocation{offset: 10, size: 20}
	b := timestampsBlockLocation{offset: 30, size: 40}

	// Missing block
	f(1, timestampsBlockLocation{}, false)

	tbi.add(1, a)
	tbi.add(2, b)
	f(1, a, true)
	f(2, b, true)
	f(3, timestampsBlockLocation{}, false)

	// The block with the same hash must be overwritten
	tbi.add(1, b)
	f(1, b, true)

	tbi.reset()
	f(1, timestampsBlockLocation{}, false)
	f(2, timestampsBlockLocation{}, false)
}

func TestTimestampsBlockIndex_Rotation(t *testing.T) {
	var tbi timestampsBlockIndex

	const hotHash = 1 << 60
	const coldHash = hotHash + 1
	loc := timestampsBlockLocation{offset: 123, size: 456}
	tbi.add(hotHash, loc)
	tbi.add(coldHash, loc)

	for i := range uint64(4 * maxTimestampsBlockIndexEntries) {
		tbi.add(i, timestampsBlockLocation{offset: i})
		if i%(maxTimestampsBlockIndexEntries/2) == 0 {
			// Frequently used block must survive the rotation.
			if got, ok := tbi.get(hotHash); !ok || got != loc {
				t.Fatalf("unexpected result for the frequently used block at iteration %d; got (%v, %v); want (%v, true)", i, got, ok, loc)
			}
		}
		if len(tbi.curr) > maxTimestampsBlockIndexEntries || len(tbi.prev) > maxTimestampsBlockIndexEntries {
			t.Fatalf("too many entries in the index: %d and %d; want up to %d", len(tbi.curr), len(tbi.prev), maxTimestampsBlockIndexEntries)
		}
	}
	if _, ok := tbi.get(coldHash); ok {
		t.Fatalf("unused block must be dropped from the index")
	}
}

func TestBlockStreamWriterSharedTimestamps_HashCollision(t *testing.T) {
	SetShareTimestampsBlocks(true)
	defer SetShareTimestampsBlocks(false)

	path := filepath.Join(t.TempDir(), "part")
	var bsw blockStreamWriter
	bsw.MustInitFromFilePart(path, false, 1)

	rng := rand.New(rand.NewSource(1))
	var ph partHeader
	ph.Reset()
	var rows []rawRow
	var rowsMerged uint64
	writeBlock := func(metricID uint64, timestamps []int64) {
		var b Block
		b.Init(&TSID{MetricID: metricID}, timestamps, make([]int64, len(timestamps)), 0, 64)
		bsw.WriteExternalBlock(&b, &ph, &rowsMerged)
		for _, timestamp := range timestamps {
			rows = append(rows, rawRow{
				TSID:      TSID{MetricID: metricID},
				Timestamp: timestamp,
			})
		}
	}
	newTimestamps := func() []int64 {
		timestamps := make([]int64, 1000)
		ts := int64(1e12)
		for i := range timestamps {
			ts += 1000 + rng.Int63n(100)
			timestamps[i] = ts
		}
		return timestamps
	}

	a := newTimestamps()
	b := newTimestamps()
	writeBlock(1, a)
	sizeA := uint32(bsw.timestampsBlockOffset)

	// Pretend that the hash for b equals to the hash for the already written a.
	var block Block
	block.Init(&TSID{}, b, make([]int64, len(b)), 0, 64)
	_, dataB, _ := block.MarshalData(0, 0)
	for _, size := range []uint32{sizeA, uint32(len(dataB)), uint32(len(dataB)) - 1} {
		bsw.timestampsIndex.add(xxhash.Sum64(dataB), timestampsBlockLocation{offset: 0, size: min(size, sizeA)})
		writeBlock(uint64(2+len(rows)), b)
		writeBlock(uint64(2+len(rows)), a)
	}

	bsw.MustClose()
	ph.MustWriteMetadata(path)
	testCheckRowsInFilePart(t, path, rows)
}
