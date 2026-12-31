package storage

import (
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/decimal"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fasttime"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/uint64set"
)

// mergeBlockStreams merges bsrs into bsw and updates ph.
//
// mergeBlockStreams returns immediately if stopCh is closed.
//
// rowsMerged is atomically updated with the number of merged rows during the merge.
func mergeBlockStreams(ph *partHeader, bsw *blockStreamWriter, bsrs []*blockStreamReader, stopCh <-chan struct{}, dmis *uint64set.Set, retentionDeadline int64, rowsMerged, rowsDeleted *atomic.Uint64) error {
	ph.Reset()

	bsm := bsmPool.Get().(*blockStreamMerger)
	bsm.Init(bsrs, retentionDeadline)
	err := mergeBlockStreamsInternal(ph, bsw, bsm, stopCh, dmis, rowsMerged, rowsDeleted)
	bsm.reset()
	bsmPool.Put(bsm)
	bsw.MustClose()
	if err == nil {
		return nil
	}
	return fmt.Errorf("cannot merge %d streams: %s: %w", len(bsrs), bsrs, err)
}

var bsmPool = &sync.Pool{
	New: func() any {
		return &blockStreamMerger{}
	},
}

var errForciblyStopped = fmt.Errorf("forcibly stopped")

// maxPendingRowsDuringMerge is the maximum number of rows for a single time series, which may be held in memory during the merge
// until it becomes clear that the remaining blocks do not contain rows with smaller timestamps.
//
// Bigger values allow sorting more blocks with overlapping time ranges at the cost of higher memory usage.
// Every row occupies 16 bytes, while up to two copies of rows may be held in memory. So this limits memory usage by 8MiB per merge.
const maxPendingRowsDuringMerge = 32 * maxRowsPerBlock

func mergeBlockStreamsInternal(ph *partHeader, bsw *blockStreamWriter, bsm *blockStreamMerger, stopCh <-chan struct{}, dmis *uint64set.Set, rowsMerged, rowsDeleted *atomic.Uint64) error {
	pendingBlockIsEmpty := true
	// pendingBlock may contain more than maxRowsPerBlock rows if the source blocks overlap.
	pendingBlock := getBlock()
	defer putPendingBlock(pendingBlock)
	tmpBlock := getBlock()
	defer putPendingBlock(tmpBlock)
	// dstBlock is used for writing a part of rows from pendingBlock.
	dstBlock := getBlock()
	defer putBlock(dstBlock)

	// Use local variables for tracking the number of merged and deleted rows
	// and periodically propagate the collected stats to the caller, so it could be reflected in the exposed metrics.
	//
	// This minimizes expensive updates of rowsMerged and rowsDeleted vars from concurrently running goroutines,
	// and improves concurrent merge scalability on multi-CPU systems - see https://github.com/VictoriaMetrics/VictoriaMetrics/issues/8682 .
	var updateStatsDeadline uint64
	var localRowsMerged, localRowsDeleted uint64
	updateStats := func() {
		rowsDeleted.Add(localRowsDeleted)
		localRowsDeleted = 0

		rowsMerged.Add(localRowsMerged)
		localRowsMerged = 0
	}
	defer updateStats()

	// hasExtraRows returns true if pendingBlock contains more unmarshaled rows than it is allowed to write into a single block.
	//
	// Marshaled blocks are ignored, since they are written as is if they do not overlap with other blocks.
	// Note that such blocks may contain more than maxRowsPerBlock rows - see blockHeader.validate.
	hasExtraRows := func() bool {
		return len(pendingBlock.values)-pendingBlock.nextIdx > maxRowsPerBlock
	}

	// writeFirstRows writes the first maxRowsPerBlock rows from pendingBlock to bsw and removes them from pendingBlock.
	//
	// It must be called only if hasExtraRows returns true.
	writeFirstRows := func() {
		n := pendingBlock.nextIdx + maxRowsPerBlock
		dstBlock.Reset()
		dstBlock.bh = pendingBlock.bh
		dstBlock.timestamps = append(dstBlock.timestamps[:0], pendingBlock.timestamps[pendingBlock.nextIdx:n]...)
		dstBlock.values = append(dstBlock.values[:0], pendingBlock.values[pendingBlock.nextIdx:n]...)
		dstBlock.fixupTimestamps()
		bsw.WriteExternalBlock(dstBlock, ph, &localRowsMerged)

		pendingBlock.nextIdx = n
		pendingBlock.fixupTimestamps()
	}

	// writePendingBlock writes all the rows from pendingBlock to bsw.
	writePendingBlock := func() {
		for hasExtraRows() {
			writeFirstRows()
		}
		bsw.WriteExternalBlock(pendingBlock, ph, &localRowsMerged)
	}

	for bsm.NextBlock() {
		ct := fasttime.UnixTimestamp()
		if ct > updateStatsDeadline {
			updateStats()
			// Update the external stats once per second
			updateStatsDeadline = ct + 1
		}

		select {
		case <-stopCh:
			return errForciblyStopped
		default:
		}

		b := bsm.Block
		if dmis.Has(b.bh.TSID.MetricID) {
			// Skip blocks for deleted metrics.
			localRowsDeleted += uint64(b.bh.RowsCount)
			continue
		}
		retentionDeadline := bsm.getRetentionDeadline(&b.bh)
		if b.bh.MaxTimestamp < retentionDeadline {
			// Skip blocks out of the given retention.
			localRowsDeleted += uint64(b.bh.RowsCount)
			continue
		}
		if pendingBlockIsEmpty {
			// Load the next block if pendingBlock is empty.
			pendingBlock.CopyFrom(b)
			pendingBlockIsEmpty = false
			continue
		}

		// Verify whether pendingBlock may be merged with b (the current block).
		if pendingBlock.bh.TSID.MetricID != b.bh.TSID.MetricID {
			// Fast path - blocks belong to distinct time series.
			// Write the pendingBlock and then deal with b.
			if b.bh.TSID.Less(&pendingBlock.bh.TSID) {
				logger.Panicf("BUG: the next TSID=%+v is smaller than the current TSID=%+v", &b.bh.TSID, &pendingBlock.bh.TSID)
			}
			writePendingBlock()
			pendingBlock.CopyFrom(b)
			continue
		}

		// Write rows from pendingBlock, which cannot overlap with b and with the remaining blocks for the same time series.
		// Blocks are sorted by MinTimestamp, so the remaining blocks cannot contain rows with timestamps smaller than b.bh.MinTimestamp.
		//
		// Rows with bigger timestamps must stay in memory. Otherwise the destination part would contain blocks with overlapping time ranges
		// when more than two source blocks overlap. This worsens the compression ratio, since such blocks have irregular intervals between samples.
		for hasExtraRows() {
			maxTimestamp := pendingBlock.timestamps[pendingBlock.nextIdx+maxRowsPerBlock-1]
			if maxTimestamp > b.bh.MinTimestamp && pendingBlock.rowsCount() <= maxPendingRowsDuringMerge {
				break
			}
			writeFirstRows()
		}

		if pendingBlock.tooBig() && pendingBlock.bh.MaxTimestamp <= b.bh.MinTimestamp {
			// Fast path - pendingBlock is too big and it doesn't overlap with b.
			// Write the pendingBlock and then deal with b.
			bsw.WriteExternalBlock(pendingBlock, ph, &localRowsMerged)
			pendingBlock.CopyFrom(b)
			continue
		}

		// Slow path - pendingBlock and b belong to the same time series,
		// so they must be merged.
		if err := unmarshalAndCalibrateScale(pendingBlock, b); err != nil {
			return fmt.Errorf("cannot unmarshal and calibrate scale for blocks to be merged: %w", err)
		}
		tmpBlock.Reset()
		tmpBlock.bh.TSID = b.bh.TSID
		tmpBlock.bh.Scale = b.bh.Scale
		tmpBlock.bh.PrecisionBits = min(pendingBlock.bh.PrecisionBits, b.bh.PrecisionBits)
		mergeBlocks(tmpBlock, pendingBlock, b, retentionDeadline, &localRowsDeleted)
		// More rows may be added to tmpBlock. Swap it with pendingBlock, so more rows may be added to pendingBlock on the next iteration.
		if len(tmpBlock.timestamps) > 0 {
			tmpBlock.fixupTimestamps()
		} else {
			pendingBlockIsEmpty = true
		}
		pendingBlock, tmpBlock = tmpBlock, pendingBlock
	}
	if err := bsm.Error(); err != nil {
		return fmt.Errorf("cannot read block to be merged: %w", err)
	}
	if !pendingBlockIsEmpty {
		writePendingBlock()
	}
	return nil
}

// putPendingBlock returns b to the pool if it doesn't occupy too much memory.
func putPendingBlock(b *Block) {
	if cap(b.timestamps) > 4*maxRowsPerBlock {
		// Do not hold big buffers in the pool, since they are rarely needed.
		return
	}
	putBlock(b)
}

// mergeBlocks merges ib1 and ib2 to ob.
func mergeBlocks(ob, ib1, ib2 *Block, retentionDeadline int64, rowsDeleted *uint64) {
	ib1.assertMergeable(ib2)
	ib1.assertUnmarshaled()
	ib2.assertUnmarshaled()

	skipSamplesOutsideRetention(ib1, retentionDeadline, rowsDeleted)
	skipSamplesOutsideRetention(ib2, retentionDeadline, rowsDeleted)

	if ib1.bh.MaxTimestamp < ib2.bh.MinTimestamp {
		// Fast path - ib1 values have smaller timestamps than ib2 values.
		appendRows(ob, ib1)
		appendRows(ob, ib2)
		return
	}
	if ib2.bh.MaxTimestamp < ib1.bh.MinTimestamp {
		// Fast path - ib2 values have smaller timestamps than ib1 values.
		appendRows(ob, ib2)
		appendRows(ob, ib1)
		return
	}
	if ib1.nextIdx >= len(ib1.timestamps) {
		appendRows(ob, ib2)
		return
	}
	if ib2.nextIdx >= len(ib2.timestamps) {
		appendRows(ob, ib1)
		return
	}
	for {
		i := ib1.nextIdx
		ts2 := ib2.timestamps[ib2.nextIdx]
		for i < len(ib1.timestamps) && ib1.timestamps[i] <= ts2 {
			i++
		}
		ob.timestamps = append(ob.timestamps, ib1.timestamps[ib1.nextIdx:i]...)
		ob.values = append(ob.values, ib1.values[ib1.nextIdx:i]...)
		ib1.nextIdx = i
		if ib1.nextIdx >= len(ib1.timestamps) {
			appendRows(ob, ib2)
			return
		}
		ib1, ib2 = ib2, ib1
	}
}

func skipSamplesOutsideRetention(b *Block, retentionDeadline int64, rowsDeleted *uint64) {
	if b.bh.MinTimestamp >= retentionDeadline {
		// Fast path - the block contains only samples with timestamps bigger than retentionDeadline.
		return
	}
	timestamps := b.timestamps
	nextIdx := b.nextIdx
	nextIdxOrig := nextIdx
	for nextIdx < len(timestamps) && timestamps[nextIdx] < retentionDeadline {
		nextIdx++
	}
	if n := nextIdx - nextIdxOrig; n > 0 {
		*rowsDeleted += uint64(n)
		b.nextIdx = nextIdx
	}
}

func appendRows(ob, ib *Block) {
	ob.timestamps = append(ob.timestamps, ib.timestamps[ib.nextIdx:]...)
	ob.values = append(ob.values, ib.values[ib.nextIdx:]...)
}

func unmarshalAndCalibrateScale(b1, b2 *Block) error {
	if err := b1.UnmarshalData(); err != nil {
		return err
	}
	if err := b2.UnmarshalData(); err != nil {
		return err
	}

	scale := decimal.CalibrateScale(b1.values[b1.nextIdx:], b1.bh.Scale, b2.values[b2.nextIdx:], b2.bh.Scale)
	b1.bh.Scale = scale
	b2.bh.Scale = scale
	return nil
}
