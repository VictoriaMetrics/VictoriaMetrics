package storage

import (
	"bytes"
	"path/filepath"
	"sync"

	"github.com/cespare/xxhash/v2"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/atomicutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/bytesutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/encoding"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/filestream"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fs"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
)

// blockStreamWriter represents block stream writer.
type blockStreamWriter struct {
	compressLevel int

	timestampsWriter filestream.WriteCloser
	valuesWriter     filestream.WriteCloser
	indexWriter      filestream.WriteCloser
	metaindexWriter  filestream.WriteCloser

	mr metaindexRow

	timestampsBlockOffset uint64
	valuesBlockOffset     uint64
	indexBlockOffset      uint64

	indexData           []byte
	compressedIndexData []byte

	metaindexData           []byte
	compressedMetaindexData []byte

	// prevTimestamps* is used as an optimization for reducing disk space usage
	// when serially written blocks have identical timestamps.
	// This is usually the case when adjacent blocks contain metrics scraped from the same target,
	// since such metrics have identical timestamps.
	prevTimestampsData        []byte
	prevTimestampsBlockOffset uint64

	// shareTimestamps enables searching for identical timestamps blocks across all the recently written blocks
	// via timestampsIndex instead of checking only the previous block.
	//
	// It is enabled only for file-based parts. In-memory parts live for a few seconds and are created
	// at high rate during data ingestion, so it isn't worth spending CPU time on them.
	// Their timestamps blocks are shared later, when they are merged into file-based parts.
	shareTimestamps bool

	// timestampsIndex contains recently written timestamps blocks if shareTimestamps is set.
	timestampsIndex timestampsBlockIndex

	// timestampsReader is used for reading the already written timestamps blocks if shareTimestamps or refTimestamps is set.
	timestampsReader writtenDataReader

	// sharedTimestampsData is a buffer for the already written timestamps block.
	sharedTimestampsData []byte

	// refTimestamps enables storing timestamps as a difference to timestamps from the already written blocks.
	//
	// It is enabled only for file-based parts for the same reason as shareTimestamps.
	refTimestamps bool

	// timestampsRefIndex contains recently written timestamps blocks, which can be used as a reference if refTimestamps is set.
	timestampsRefIndex timestampsRefIndex

	// timestampsRefCopier allows copying references from the source parts without decoding them if refTimestamps is set.
	timestampsRefCopier timestampsRefCopier
}

// SetUseTimestampsRef enables or disables storing timestamps as a difference to almost identical timestamps from other time series.
//
// The resulting parts can be always read by the current version independently of this setting.
// They cannot be read by versions without the support for this setting.
//
// This function must be called before initializing the storage.
func SetUseTimestampsRef(enabled bool) {
	useTimestampsRef = enabled
}

var useTimestampsRef bool

// writtenDataReader reads the data, which has been already written to the file.
type writtenDataReader interface {
	MustReadAt(p []byte, off int64)
}

// SetShareTimestampsBlocks enables or disables storing identical timestamps blocks only once per file-based part.
//
// The resulting parts can be always read by the current version independently of this setting.
// They can be queried by versions without the support for this setting, but such versions cannot merge them.
//
// This function must be called before initializing the storage.
func SetShareTimestampsBlocks(enabled bool) {
	shareTimestampsBlocks = enabled
}

var shareTimestampsBlocks bool

// Init initializes bsw with the given writers.
func (bsw *blockStreamWriter) reset() {
	bsw.compressLevel = 0

	bsw.timestampsWriter = nil
	bsw.valuesWriter = nil
	bsw.indexWriter = nil
	bsw.metaindexWriter = nil

	bsw.mr.Reset()

	bsw.timestampsBlockOffset = 0
	bsw.valuesBlockOffset = 0
	bsw.indexBlockOffset = 0

	bsw.indexData = bsw.indexData[:0]
	bsw.compressedIndexData = bsw.compressedIndexData[:0]

	bsw.metaindexData = bsw.metaindexData[:0]
	bsw.compressedMetaindexData = bsw.compressedMetaindexData[:0]

	bsw.prevTimestampsData = bsw.prevTimestampsData[:0]
	bsw.prevTimestampsBlockOffset = 0

	bsw.shareTimestamps = false
	bsw.timestampsIndex.reset()
	bsw.timestampsReader = nil
	bsw.sharedTimestampsData = bsw.sharedTimestampsData[:0]

	bsw.refTimestamps = false
	bsw.timestampsRefIndex.reset()
	bsw.timestampsRefCopier.reset()
}

// MustInitFromInmemoryPart initializes bsw from inmemory part.
func (bsw *blockStreamWriter) MustInitFromInmemoryPart(mp *inmemoryPart, compressLevel int) {
	bsw.reset()

	bsw.compressLevel = compressLevel
	bsw.timestampsWriter = &mp.timestampsData
	bsw.valuesWriter = &mp.valuesData
	bsw.indexWriter = &mp.indexData
	bsw.metaindexWriter = &mp.metaindexData
}

// MustInitFromFilePart initializes bsw from a file-based part on the given path.
//
// The bsw doesn't pollute OS page cache if nocache is set.
func (bsw *blockStreamWriter) MustInitFromFilePart(path string, nocache bool, compressLevel int) {
	bsw.reset()
	bsw.compressLevel = compressLevel

	path = filepath.Clean(path)

	// Create the directory
	fs.MustMkdirFailIfExist(path)

	// Create part files in the directory in parallel in order to reduce the duration
	// of the operation on high-latency storage systems such as NFS and Ceph.

	var pfc filestream.ParallelFileCreator

	timestampsPath := filepath.Join(path, timestampsFilename)
	valuesPath := filepath.Join(path, valuesFilename)
	indexPath := filepath.Join(path, indexFilename)
	metaindexPath := filepath.Join(path, metaindexFilename)

	pfc.Add(timestampsPath, &bsw.timestampsWriter, nocache)
	pfc.Add(valuesPath, &bsw.valuesWriter, nocache)
	pfc.Add(indexPath, &bsw.indexWriter, nocache)

	// Always cache metaindex file in OS page cache, since it is immediately
	// read after the merge.
	pfc.Add(metaindexPath, &bsw.metaindexWriter, false)

	pfc.Run()

	bsw.shareTimestamps = shareTimestampsBlocks
	bsw.refTimestamps = useTimestampsRef
	bsw.timestampsReader = bsw.timestampsWriter.(writtenDataReader)
	bsw.timestampsRefIndex.r = bsw.timestampsReader
}

// MustClose closes the bsw.
//
// It closes *Writer files passed to Init*.
func (bsw *blockStreamWriter) MustClose() {
	// Flush remaining data.
	bsw.flushIndexData()

	// Write metaindex data.
	bsw.compressedMetaindexData = encoding.CompressZSTDLevel(bsw.compressedMetaindexData[:0], bsw.metaindexData, bsw.compressLevel)
	fs.MustWriteData(bsw.metaindexWriter, bsw.compressedMetaindexData)

	// Close writers in parallel in order to reduce the time needed for closing them
	// on high-latency storage systems such as NFS or Ceph.
	cs := []fs.MustCloser{
		bsw.timestampsWriter,
		bsw.valuesWriter,
		bsw.indexWriter,
		bsw.metaindexWriter,
	}
	fs.MustCloseParallel(cs)

	bsw.reset()
}

// WriteExternalBlock writes b to bsw and updates ph and rowsMerged.
func (bsw *blockStreamWriter) WriteExternalBlock(b *Block, ph *partHeader, rowsMerged *uint64) {
	*rowsMerged += uint64(b.rowsCount())
	b.deduplicateSamplesDuringMerge()

	if bsw.refTimestamps && b.bh.PrecisionBits == 64 {
		// Lossy timestamps aren't stored as a reference, since the original timestamps may differ from the marshaled timestamps.
		bsw.writeBlockWithTimestampsRef(b)
		updatePartHeader(b, ph)
		return
	}

	headerData, timestampsData, valuesData := b.MarshalData(bsw.timestampsBlockOffset, bsw.valuesBlockOffset)

	sharedBlockOffset, isShared := bsw.getSharedTimestampsBlockOffset(timestampsData)
	if isShared {
		// The current timestamps block equals to the already written timestamps block.
		// Update headerData so it points to the already written block. This saves disk space.
		//
		// It is OK if the blocks have different first timestamps, since MinTimestamp is stored in the block header,
		// while timestampsData contains only deltas between timestamps.
		headerData, timestampsData, valuesData = b.MarshalData(sharedBlockOffset, bsw.valuesBlockOffset)
		timestampsBlocksMerged.Add(1)
		timestampsBytesSaved.Add(uint64(len(timestampsData)))
		timestampsData = nil
	}
	bsw.writeBlockData(headerData, timestampsData, valuesData, &b.bh)
	updatePartHeader(b, ph)
}

// writeBlockData writes the given marshaled block data to bsw.
//
// timestampsData must be empty if headerData refers to the already written timestamps block.
func (bsw *blockStreamWriter) writeBlockData(headerData, timestampsData, valuesData []byte, bh *blockHeader) {
	if len(bsw.indexData)+len(headerData) > maxBlockSize {
		bsw.flushIndexData()
	}
	bsw.indexData = append(bsw.indexData, headerData...)
	bsw.mr.RegisterBlockHeader(bh)
	fs.MustWriteData(bsw.timestampsWriter, timestampsData)
	bsw.timestampsBlockOffset += uint64(len(timestampsData))
	fs.MustWriteData(bsw.valuesWriter, valuesData)
	bsw.valuesBlockOffset += uint64(len(valuesData))
}

// writeBlockWithTimestampsRef writes b to bsw. It stores timestamps as a difference to the already written timestamps
// if this saves enough disk space.
func (bsw *blockStreamWriter) writeBlockWithTimestampsRef(b *Block) {
	ri := &bsw.timestampsRefIndex
	if ri.tsid.MetricID != b.bh.TSID.MetricID {
		ri.startSeries(&b.bh.TSID)
	}

	// Fastest path - copy the reference from the source part without decoding it.
	if b.hasTimestampsRef() {
		if data, rs := bsw.timestampsRefCopier.copyRef(b); data != nil {
			if rs != nil && !rs.isDropped {
				// The next blocks of the same series most likely need the same reference.
				ri.ref = rs
				ri.markAsUsed(rs)
			}
			ri.failures = 0
			bsw.writeTimestampsRefData(b, data)
			return
		}
		if err := b.resolvePendingTimestampsRef(); err != nil {
			logger.Panicf("FATAL: cannot read timestamps from the source part: %s", err)
		}
	}

	// Remember the location of the block in the source part, since other blocks from this part may refer to it.
	src := newTimestampsRefSource(b)

	// Obtain unmarshaled timestamps if they are already available.
	var timestamps []int64
	wasRef := false
	if len(b.values) > 0 {
		timestamps = b.timestamps[b.nextIdx:]
	} else if b.hasTimestampsRef() {
		timestamps = b.resolvedTimestamps
		wasRef = true
	}

	if len(timestamps) > 0 {
		// Fast path - try the reference, which was used by the previous block of the same series.
		// This avoids creating the regular timestamps block, which needs a lot of CPU time.
		rs := ri.ref
		maxSize := int(maxTimestampsRefRatio * ri.bytesPerRow * float64(len(timestamps)))
		if wasRef {
			// The block was already stored as a reference in the source part, so it is enough to obtain similar size.
			maxSize = int(b.bh.TimestampsBlockSize)*5/4 + 64
			if rs == nil {
				rs = ri.findBestSeries(timestamps, 64)
			}
		}
		if rs != nil && maxSize > 0 {
			data, exactBlock := ri.encode(rs, timestamps)
			if data != nil && len(data) <= maxSize {
				bsw.writeTimestampsRef(b, rs, data, exactBlock)
				return
			}
		}
	}

	// Slow path - create the regular timestamps block and check whether it can be replaced with a reference.
	//
	// It is OK to use timestamps after MarshalData call, since it doesn't modify the underlying buffer.
	headerData, timestampsData, valuesData := b.MarshalData(bsw.timestampsBlockOffset, bsw.valuesBlockOffset)
	if offset, ok := bsw.findSharedTimestampsBlock(timestampsData); ok {
		headerData, _, valuesData = b.MarshalData(offset, bsw.valuesBlockOffset)
		bsw.timestampsRefCopier.add(&src, newTimestampsRefBlock(&b.bh), nil)
		timestampsBlocksMerged.Add(1)
		timestampsBytesSaved.Add(uint64(len(timestampsData)))
		bsw.writeBlockData(headerData, nil, valuesData, &b.bh)
		return
	}
	if len(timestampsData) >= minTimestampsRefBlockSize {
		if len(timestamps) == 0 {
			var err error
			ri.timestamps, err = encoding.UnmarshalTimestamps(ri.timestamps[:0], timestampsData, b.bh.TimestampsMarshalType, b.bh.MinTimestamp, int(b.bh.RowsCount))
			if err != nil {
				logger.Panicf("FATAL: cannot unmarshal timestamps: %s", err)
			}
			timestamps = ri.timestamps
		}
		if ri.failures < maxTimestampsRefFailures || ri.failures%maxTimestampsRefFailures == 0 {
			ri.bytesPerRow = float64(len(timestampsData)) / float64(len(timestamps))
			if rs := ri.findBestSeries(timestamps, maxTimestampsRefRatio*8*ri.bytesPerRow/timestampsRefOverhead); rs != nil {
				data, exactBlock := ri.encode(rs, timestamps)
				if data != nil && float64(len(data)) <= maxTimestampsRefRatio*float64(len(timestampsData)) {
					bsw.writeTimestampsRef(b, rs, data, exactBlock)
					return
				}
			}
			ri.ref = nil
		}
		ri.failures++
		ri.add(&b.bh, timestamps)
		bsw.timestampsRefCopier.add(&src, newTimestampsRefBlock(&b.bh), ri.curr)
	}
	bsw.rememberTimestampsBlock(timestampsData, bsw.timestampsBlockOffset)
	bsw.writeBlockData(headerData, timestampsData, valuesData, &b.bh)
}

// maxTimestampsRefRatio is the maximum size of the encoded reference compared to the size of the regular timestamps block.
//
// Bigger references do not save enough disk space for justifying additional reads.
const maxTimestampsRefRatio = 0.7

// timestampsRefOverhead is the typical size of the encoded reference compared to the estimation at timestampsRefIndex.findBestSeries.
//
// It is used for skipping useless encoding if the reference has no chances to be small enough.
const timestampsRefOverhead = 1.25

// writeTimestampsRef writes b with timestamps encoded into data as a difference to timestamps from rs.
//
// exactBlock must be set if timestamps are identical to the timestamps in this block.
func (bsw *blockStreamWriter) writeTimestampsRef(b *Block, rs *timestampsRefSeries, data []byte, exactBlock *timestampsRefBlock) {
	ri := &bsw.timestampsRefIndex
	ri.ref = rs
	ri.failures = 0
	ri.markAsUsed(rs)

	if exactBlock != nil && bsw.shareTimestamps {
		// There is no need in the reference, since the header can point directly to the block with identical timestamps.
		headerData, valuesData := b.marshalDataExceptTimestamps(exactBlock, bsw.valuesBlockOffset)
		timestampsBlocksMerged.Add(1)
		timestampsBytesSaved.Add(uint64(exactBlock.size))
		bsw.writeBlockData(headerData, nil, valuesData, &b.bh)
		return
	}

	bsw.writeTimestampsRefData(b, data)
}

// writeTimestampsRefData writes b with timestamps encoded into data as a difference to the already written timestamps.
func (bsw *blockStreamWriter) writeTimestampsRefData(b *Block, data []byte) {
	// It is OK to search for data among both regular timestamps blocks and references, since the encoding is stored
	// in the block header instead of the timestamps block. So identical bytes are always decoded according to the header, which points to them.
	offset, isShared := bsw.getSharedTimestampsBlockOffset(data)
	tb := timestampsRefBlock{
		offset:      offset,
		size:        uint32(len(data)),
		marshalType: marshalTypeTimestampsRef,
	}
	headerData, valuesData := b.marshalDataExceptTimestamps(&tb, bsw.valuesBlockOffset)
	if isShared {
		// The same difference to the same reference means that timestamps are also the same.
		timestampsBlocksMerged.Add(1)
		timestampsBytesSaved.Add(uint64(len(data)))
		data = nil
	}
	bsw.writeBlockData(headerData, data, valuesData, &b.bh)
}

// getSharedTimestampsBlockOffset returns the offset of the already written timestamps block with the given timestampsData.
//
// If there is no such block, then timestampsData is remembered at bsw.timestampsBlockOffset, and false is returned.
// The caller must write timestampsData at this offset in this case.
func (bsw *blockStreamWriter) getSharedTimestampsBlockOffset(timestampsData []byte) (uint64, bool) {
	if offset, ok := bsw.findSharedTimestampsBlock(timestampsData); ok {
		return offset, true
	}
	bsw.rememberTimestampsBlock(timestampsData, bsw.timestampsBlockOffset)
	return bsw.timestampsBlockOffset, false
}

// findSharedTimestampsBlock returns the offset of the already written timestamps block with the given timestampsData.
//
// It returns false if there is no such block.
func (bsw *blockStreamWriter) findSharedTimestampsBlock(timestampsData []byte) (uint64, bool) {
	if len(bsw.prevTimestampsData) > 0 && bytes.Equal(timestampsData, bsw.prevTimestampsData) {
		// Fast path - the block equals to the previous block.
		return bsw.prevTimestampsBlockOffset, true
	}
	if !bsw.shareTimestamps || len(timestampsData) < minSharedTimestampsBlockSize {
		return 0, false
	}

	// Slow path - search for the block among all the recently written blocks.
	loc, ok := bsw.timestampsIndex.get(xxhash.Sum64(timestampsData))
	if !ok || !bsw.isTimestampsBlockAt(loc, timestampsData) {
		return 0, false
	}
	// Remember the block for the fast path above, since adjacent blocks frequently have identical timestamps.
	bsw.prevTimestampsData = append(bsw.prevTimestampsData[:0], timestampsData...)
	bsw.prevTimestampsBlockOffset = loc.offset
	return loc.offset, true
}

// rememberTimestampsBlock remembers the block with the given timestampsData, so it can be found by findSharedTimestampsBlock.
//
// The caller must write timestampsData at the given blockOffset.
func (bsw *blockStreamWriter) rememberTimestampsBlock(timestampsData []byte, blockOffset uint64) {
	bsw.prevTimestampsData = append(bsw.prevTimestampsData[:0], timestampsData...)
	bsw.prevTimestampsBlockOffset = blockOffset
	if bsw.shareTimestamps && len(timestampsData) >= minSharedTimestampsBlockSize {
		bsw.timestampsIndex.add(xxhash.Sum64(timestampsData), timestampsBlockLocation{
			offset: blockOffset,
			size:   uint32(len(timestampsData)),
		})
	}
}

// isTimestampsBlockAt returns true if the already written timestamps block at the given loc equals to timestampsData.
//
// It compares block contents, since different blocks may have identical hashes.
func (bsw *blockStreamWriter) isTimestampsBlockAt(loc timestampsBlockLocation, timestampsData []byte) bool {
	if int(loc.size) != len(timestampsData) {
		return false
	}
	bsw.sharedTimestampsData = bytesutil.ResizeNoCopyMayOverallocate(bsw.sharedTimestampsData, len(timestampsData))
	bsw.timestampsReader.MustReadAt(bsw.sharedTimestampsData, int64(loc.offset))
	return bytes.Equal(bsw.sharedTimestampsData, timestampsData)
}

var (
	timestampsBlocksMerged atomicutil.Uint64
	timestampsBytesSaved   atomicutil.Uint64
)

func updatePartHeader(b *Block, ph *partHeader) {
	ph.BlocksCount++
	ph.RowsCount += uint64(b.bh.RowsCount)
	if b.bh.MinTimestamp < ph.MinTimestamp {
		ph.MinTimestamp = b.bh.MinTimestamp
	}
	if b.bh.MaxTimestamp > ph.MaxTimestamp {
		ph.MaxTimestamp = b.bh.MaxTimestamp
	}
}

func (bsw *blockStreamWriter) flushIndexData() {
	if len(bsw.indexData) == 0 {
		return
	}

	// Write compressed index block to index data.
	bsw.compressedIndexData = encoding.CompressZSTDLevel(bsw.compressedIndexData[:0], bsw.indexData, bsw.compressLevel)
	indexBlockSize := len(bsw.compressedIndexData)
	if uint64(indexBlockSize) >= 1<<32 {
		logger.Panicf("BUG: indexBlock size must fit uint32; got %d", indexBlockSize)
	}
	fs.MustWriteData(bsw.indexWriter, bsw.compressedIndexData)

	// Write metaindex row to metaindex data.
	bsw.mr.IndexBlockOffset = bsw.indexBlockOffset
	bsw.mr.IndexBlockSize = uint32(indexBlockSize)
	bsw.metaindexData = bsw.mr.Marshal(bsw.metaindexData)

	// Update offsets.
	bsw.indexBlockOffset += uint64(indexBlockSize)

	bsw.indexData = bsw.indexData[:0]
	bsw.mr.Reset()
}

func getBlockStreamWriter() *blockStreamWriter {
	v := bswPool.Get()
	if v == nil {
		return &blockStreamWriter{}
	}
	return v.(*blockStreamWriter)
}

func putBlockStreamWriter(bsw *blockStreamWriter) {
	bsw.reset()
	bswPool.Put(bsw)
}

var bswPool sync.Pool
