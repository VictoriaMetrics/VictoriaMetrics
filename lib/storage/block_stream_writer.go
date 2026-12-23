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

	// timestampsReader is used for reading the already written timestamps blocks if shareTimestamps is set.
	timestampsReader writtenDataReader

	// sharedTimestampsData is a buffer for the already written timestamps block.
	sharedTimestampsData []byte
}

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

	if shareTimestampsBlocks {
		bsw.shareTimestamps = true
		bsw.timestampsReader = bsw.timestampsWriter.(writtenDataReader)
	}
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
	}

	if len(bsw.indexData)+len(headerData) > maxBlockSize {
		bsw.flushIndexData()
	}
	bsw.indexData = append(bsw.indexData, headerData...)
	bsw.mr.RegisterBlockHeader(&b.bh)

	if !isShared {
		fs.MustWriteData(bsw.timestampsWriter, timestampsData)
		bsw.timestampsBlockOffset += uint64(len(timestampsData))
	}
	fs.MustWriteData(bsw.valuesWriter, valuesData)
	bsw.valuesBlockOffset += uint64(len(valuesData))
	updatePartHeader(b, ph)
}

// getSharedTimestampsBlockOffset returns the offset of the already written timestamps block with the given timestampsData.
//
// If there is no such block, then timestampsData is remembered at bsw.timestampsBlockOffset, and false is returned.
// The caller must write timestampsData at this offset in this case.
func (bsw *blockStreamWriter) getSharedTimestampsBlockOffset(timestampsData []byte) (uint64, bool) {
	if len(bsw.prevTimestampsData) > 0 && bytes.Equal(timestampsData, bsw.prevTimestampsData) {
		// Fast path - the block equals to the previous block.
		return bsw.prevTimestampsBlockOffset, true
	}

	blockOffset := bsw.timestampsBlockOffset
	isShared := false
	if bsw.shareTimestamps && len(timestampsData) >= minSharedTimestampsBlockSize {
		// Slow path - search for the block among all the recently written blocks.
		h := xxhash.Sum64(timestampsData)
		if loc, ok := bsw.timestampsIndex.get(h); ok && bsw.isTimestampsBlockAt(loc, timestampsData) {
			blockOffset = loc.offset
			isShared = true
		} else {
			bsw.timestampsIndex.add(h, timestampsBlockLocation{
				offset: blockOffset,
				size:   uint32(len(timestampsData)),
			})
		}
	}

	// Remember the block for the fast path above, even if it is shared,
	// since adjacent blocks frequently have identical timestamps.
	bsw.prevTimestampsData = append(bsw.prevTimestampsData[:0], timestampsData...)
	bsw.prevTimestampsBlockOffset = blockOffset

	return blockOffset, isShared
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
