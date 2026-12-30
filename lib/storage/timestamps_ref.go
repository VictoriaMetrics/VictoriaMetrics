package storage

import (
	"fmt"
	"math/bits"
	"slices"
	"sync"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/bytesutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/encoding"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fs"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/slicesutil"
)

// This file contains encoding and decoding for timestamps, which are stored as a difference to timestamps of another time series.
//
// Time series collected from the same target frequently have almost identical timestamps:
//
//	reference: 1000 1995 3007 4001 4998
//	series A:  1000 1995 3008 4001 4998  (one timestamp differs by a millisecond)
//	series B:  1003 1998      4004 5001  (other offset and a missing sample)
//
// The jitter in such timestamps looks like a random noise, so it cannot be compressed well inside a single time series.
// But it can be almost completely eliminated by referring to the time series with similar jitter.
//
// Every timestamp is matched to the nearest timestamp in the reference. Then the following data is stored per every timestamp:
//
//   - step - how many reference timestamps are skipped since the previous match. It is zero in most cases.
//     It is positive if the series misses some samples, and it is negative if the series contains additional samples.
//   - diff - the difference between the timestamp and the matched reference timestamp.
//
// The encoding is lossless, since the original timestamp is restored as the sum of the reference timestamp and the diff.
//
// The reference consists of regular timestamps blocks located in the same part before the encoded block.
// Adjacent blocks of the same series may overlap if samples were ingested out of order. Timestamps from such blocks are sorted before the use.
// The reference blocks cannot refer to other blocks. This limits the number of blocks to read per every encoded block.

// maxTimestampsRefBlocks is the maximum number of reference blocks per encoded block.
//
// Blocks in the referred series may be not aligned with the encoded block, so usually it needs two reference blocks.
// More blocks may be needed if the referred series contains more samples than the encoded series.
const maxTimestampsRefBlocks = 4

// timestampsRefBlock describes the location and the encoding of a regular timestamps block in timestamps.bin.
type timestampsRefBlock struct {
	offset       uint64
	size         uint32
	marshalType  encoding.MarshalType
	minTimestamp int64
	rowsCount    uint32
}

func (rb *timestampsRefBlock) marshal(dst []byte) []byte {
	dst = encoding.MarshalVarUint64(dst, rb.offset)
	dst = encoding.MarshalVarUint64(dst, uint64(rb.size))
	dst = append(dst, byte(rb.marshalType))
	dst = encoding.MarshalVarInt64(dst, rb.minTimestamp)
	dst = encoding.MarshalVarUint64(dst, uint64(rb.rowsCount))
	return dst
}

// unmarshal unmarshals rb from src and returns the tail left after that.
//
// maxOffset is the offset of the block, which refers to rb. It is used for protecting from invalid references.
func (rb *timestampsRefBlock) unmarshal(src []byte, maxOffset uint64) ([]byte, error) {
	offset, n := encoding.UnmarshalVarUint64(src)
	if n <= 0 {
		return src, fmt.Errorf("cannot unmarshal offset")
	}
	src = src[n:]
	size, n := encoding.UnmarshalVarUint64(src)
	if n <= 0 {
		return src, fmt.Errorf("cannot unmarshal size")
	}
	src = src[n:]
	if len(src) == 0 {
		return src, fmt.Errorf("cannot unmarshal marshalType")
	}
	mt := encoding.MarshalType(src[0])
	src = src[1:]
	minTimestamp, n := encoding.UnmarshalVarInt64(src)
	if n <= 0 {
		return src, fmt.Errorf("cannot unmarshal minTimestamp")
	}
	src = src[n:]
	rowsCount, n := encoding.UnmarshalVarUint64(src)
	if n <= 0 {
		return src, fmt.Errorf("cannot unmarshal rowsCount")
	}
	src = src[n:]

	if size > 2*maxBlockSize {
		return src, fmt.Errorf("too big size: %d bytes; it cannot exceed %d bytes", size, 2*maxBlockSize)
	}
	if offset > maxOffset || size > maxOffset-offset {
		return src, fmt.Errorf("the reference block at offset %d with size %d must be located before the offset %d", offset, size, maxOffset)
	}
	if rowsCount == 0 || rowsCount > 2*maxRowsPerBlock {
		return src, fmt.Errorf("unexpected rowsCount: %d; it must be in the range [1..%d]", rowsCount, 2*maxRowsPerBlock)
	}
	if mt == marshalTypeTimestampsRef {
		return src, fmt.Errorf("the reference block cannot refer to other blocks")
	}
	if err := encoding.CheckMarshalType(mt); err != nil {
		return src, err
	}

	rb.offset = offset
	rb.size = uint32(size)
	rb.marshalType = mt
	rb.minTimestamp = minTimestamp
	rb.rowsCount = uint32(rowsCount)
	return src, nil
}

// marshalTypeTimestampsRef is the marshal type for timestamps encoded with marshalTimestampsRef.
//
// It isn't defined in lib/encoding, since such timestamps cannot be decoded without reading other blocks.
const marshalTypeTimestampsRef = encoding.MarshalType(65)

// marshalTimestampsRef appends timestamps encoded as a difference to refTimestamps to dst.
//
// refTimestamps must contain timestamps from refBlocks passed through sortRefTimestamps. Timestamps must be sorted too.
//
// The function returns isExact=true if timestamps are identical to refTimestamps.
//
// The encoded data has the following format:
//
//	varuint(len(refBlocks)) refBlocks varuint(startIdx) byte(flags) varint(typicalDiff) zstd(varints(steps) varints(diffs))
//
// Diffs are encoded with marshalPackedDiffs instead of varints if timestampsRefFlagPackedDiffs is set.
func marshalTimestampsRef(dst []byte, refBlocks []timestampsRefBlock, refTimestamps, timestamps []int64) (result []byte, isExact bool) {
	n := len(timestamps)
	is := encoding.GetInt64s(2 * n)
	steps := is.A[:n]
	diffs := is.A[n:]

	// Match every timestamp to the nearest reference timestamp.
	//
	// startIdx is the index for the first match. steps[0] is always zero.
	startIdx := 0
	for startIdx+1 < len(refTimestamps) && absDiff(refTimestamps[startIdx+1], timestamps[0]) < absDiff(refTimestamps[startIdx], timestamps[0]) {
		startIdx++
	}
	idx := startIdx
	steps[0] = 0
	diffs[0] = timestamps[0] - refTimestamps[idx]
	hasSteps := false
	diffsOr := diffs[0]
	for i := 1; i < n; i++ {
		ts := timestamps[i]
		if idx+2 < len(refTimestamps) {
			// Fast path - the timestamp matches the next reference timestamp. This is the most common case.
			// The conditions are the same as at the slow path below.
			refs := refTimestamps[idx : idx+3 : idx+3]
			diff := ts - refs[1]
			d := max(diff, -diff)
			if d <= ts-refs[0] && d <= refs[2]-ts {
				steps[i] = 0
				diffs[i] = diff
				diffsOr |= diff
				idx++
				continue
			}
		}
		// Prefer the next reference timestamp over the current one if both have the same distance to ts.
		// This gives zero step when both series contain duplicate timestamps.
		next := idx
		if idx+1 < len(refTimestamps) && absDiff(refTimestamps[idx+1], ts) <= absDiff(refTimestamps[idx], ts) {
			next = idx + 1
			for next+1 < len(refTimestamps) && absDiff(refTimestamps[next+1], ts) < absDiff(refTimestamps[next], ts) {
				next++
			}
		}
		step := int64(next - idx - 1)
		diff := ts - refTimestamps[next]
		steps[i] = step
		diffs[i] = diff
		hasSteps = hasSteps || step != 0
		diffsOr |= diff
		idx = next
	}
	hasDiffs := diffsOr != 0
	// The difference may slowly change over time if series use different clocks.
	// It is better to store changes of the difference in this case. Choose the variant with the smaller estimated size.
	//
	// Otherwise it is better to subtract the typical difference, since series frequently have constant offset between timestamps.
	typicalDiff := getTypicalDiff(diffs)
	diffsBits, changesBits := 0, 0
	prevDiff := typicalDiff
	for _, diff := range diffs {
		diffsBits += bits.Len64(uint64(absDiff(diff, typicalDiff)))
		changesBits += bits.Len64(uint64(absDiff(diff, prevDiff)))
		prevDiff = diff
	}
	flags := byte(0)
	if changesBits < diffsBits {
		flags |= timestampsRefFlagDiffChanges
		prevDiff = typicalDiff
		for i, diff := range diffs {
			diffs[i] = diff - prevDiff
			prevDiff = diff
		}
	} else {
		for i := range diffs {
			diffs[i] -= typicalDiff
		}
	}

	isExact = !hasSteps && !hasDiffs && startIdx == 0 && n == len(refTimestamps)

	dst = encoding.MarshalVarUint64(dst, uint64(len(refBlocks)))
	for i := range refBlocks {
		dst = refBlocks[i].marshal(dst)
	}
	dst = encoding.MarshalVarUint64(dst, uint64(startIdx))
	bb := refBufPool.Get()
	bb.B = bb.B[:0]
	if hasSteps {
		// Do not store steps in the common case when all of them are zero.
		flags |= timestampsRefFlagSteps
		bb.B = encoding.MarshalVarInt64s(bb.B, steps)
	}
	usePackedDiffs := canPackDiffs(diffs)
	if usePackedDiffs {
		flags |= timestampsRefFlagPackedDiffs
	}
	dst = append(dst, flags)
	dst = encoding.MarshalVarInt64(dst, typicalDiff)
	if usePackedDiffs {
		bb.B = marshalPackedDiffs(bb.B, diffs)
	} else {
		bb.B = encoding.MarshalVarInt64s(bb.B, diffs)
	}
	dst = encoding.CompressZSTDLevel(dst, bb.B, timestampsRefCompressLevel)
	refBufPool.Put(bb)
	encoding.PutInt64s(is)

	return dst, isExact
}

// getTypicalDiff returns the approximate median for diffs. It checks only a few evenly distributed diffs in order to save CPU time.
func getTypicalDiff(diffs []int64) int64 {
	var buf [63]int64
	samples := buf[:min(len(diffs), len(buf))]
	for i := range samples {
		samples[i] = diffs[i*len(diffs)/len(samples)]
	}
	slices.Sort(samples)
	return samples[len(samples)/2]
}

const (
	// timestampsRefFlagSteps is set if the block contains steps. Otherwise all the steps are zero.
	timestampsRefFlagSteps = 1

	// timestampsRefFlagDiffChanges is set if the block contains changes between adjacent diffs instead of diffs.
	timestampsRefFlagDiffChanges = 2

	// timestampsRefFlagPackedDiffs is set if diffs are encoded with marshalPackedDiffs instead of varints.
	timestampsRefFlagPackedDiffs = 4

	// timestampsRefFlagsAll contains all the supported flags.
	timestampsRefFlagsAll = timestampsRefFlagSteps | timestampsRefFlagDiffChanges | timestampsRefFlagPackedDiffs
)

// packedDiffException is the code for diffs, which do not fit two bits. See marshalPackedDiffs.
const packedDiffException = 3

// canPackDiffs returns true if diffs should be encoded with marshalPackedDiffs.
//
// It returns true if at least 3/4 of diffs are in the range [-1..1].
// Otherwise the list of exceptions could take more space than it is saved by the packing.
func canPackDiffs(diffs []int64) bool {
	exceptions := 0
	for _, diff := range diffs {
		// Avoid branches depending on diff values, since they are unpredictable for noisy diffs.
		// (code & (code >> 1)) equals to 1 only for packedDiffException.
		code := getPackedDiffCode(diff)
		exceptions += int(code & (code >> 1))
	}
	return exceptions <= len(diffs)/4
}

// marshalPackedDiffs packs every four adjacent diffs into a single byte and appends the result to dst.
//
// Diffs consist mostly of -1, 0 and 1 if both time series are collected from the same source.
// zstd uses Huffman codes, which need at least one bit per every byte outside repeated sequences.
// So such diffs cannot take less than one bit per diff if every diff occupies a separate byte.
// Packing multiple diffs into a single byte removes this limit.
//
// Every diff takes two bits, which contain zigzag-encoded diff: 0 means 0, 1 means -1, 2 means 1, while packedDiffException means
// that the diff must be read from the list of varints located after the packed data.
//
// The function avoids branches depending on diff values, since they are unpredictable for noisy diffs.
func marshalPackedDiffs(dst []byte, diffs []int64) []byte {
	dstLen := len(dst)
	dst = slicesutil.SetLength(dst, dstLen+(len(diffs)+3)/4)
	packed := dst[dstLen:]
	hasExceptions := byte(0)
	tail := diffs
	for len(tail) >= 4 {
		x := getPackedDiffCode(tail[0]) | getPackedDiffCode(tail[1])<<2 | getPackedDiffCode(tail[2])<<4 | getPackedDiffCode(tail[3])<<6
		// Both bits are set only for packedDiffException.
		hasExceptions |= x & (x >> 1) & 0x55
		packed[0] = x
		packed = packed[1:]
		tail = tail[4:]
	}
	if len(tail) > 0 {
		x := byte(0)
		for j, diff := range tail {
			x |= getPackedDiffCode(diff) << (2 * j)
		}
		hasExceptions |= x & (x >> 1) & 0x55
		packed[0] = x
	}
	if hasExceptions == 0 {
		return dst
	}
	for _, diff := range diffs {
		if getPackedDiffCode(diff) == packedDiffException {
			dst = encoding.MarshalVarInt64(dst, diff)
		}
	}
	return dst
}

func getPackedDiffCode(diff int64) byte {
	zigzag := uint64(diff<<1) ^ uint64(diff>>63)
	return byte(min(zigzag, packedDiffException))
}

// unmarshalPackedDiffs unpacks len(dst) diffs from src to dst and returns the tail left after that.
func unmarshalPackedDiffs(dst []int64, src []byte) ([]byte, error) {
	packedLen := (len(dst) + 3) / 4
	if len(src) < packedLen {
		return src, fmt.Errorf("cannot unmarshal %d packed diffs from %d bytes; need at least %d bytes", len(dst), len(src), packedLen)
	}
	packed := src[:packedLen]
	src = src[packedLen:]
	for len(dst) > 0 {
		x := packed[0]
		packed = packed[1:]
		var d *[4]int64
		var tail [4]int64
		n := 4
		if len(dst) >= 4 {
			d = (*[4]int64)(dst)
		} else {
			d = &tail
			n = len(dst)
		}
		// Unpack all the four diffs without branches, since they are unpredictable for noisy diffs.
		d[0] = getDiffByPackedCode(x & 3)
		d[1] = getDiffByPackedCode((x >> 2) & 3)
		d[2] = getDiffByPackedCode((x >> 4) & 3)
		d[3] = getDiffByPackedCode(x >> 6)

		// Replace codes equal to packedDiffException with the values from the list of exceptions.
		// Every such code has both bits set, so exceptions contains a single bit per every such code.
		for exceptions := x & (x >> 1) & 0x55; exceptions != 0; exceptions &= exceptions - 1 {
			idx := bits.TrailingZeros8(exceptions) / 2
			if len(src) > 0 && src[0] < 0x80 {
				// Fast path for exceptions occupying a single byte.
				d[idx&3] = int64(src[0]>>1) ^ -int64(src[0]&1)
				src = src[1:]
				continue
			}
			diff, nSize := encoding.UnmarshalVarInt64(src)
			if nSize <= 0 {
				return src, fmt.Errorf("cannot unmarshal the exception for the packed diff")
			}
			src = src[nSize:]
			d[idx&3] = diff
		}
		if n < 4 {
			copy(dst, tail[:n])
		}
		dst = dst[n:]
	}
	return src, nil
}

// getDiffByPackedCode is the reverse for getPackedDiffCode. The result for packedDiffException must be ignored.
func getDiffByPackedCode(code byte) int64 {
	return int64(code>>1) ^ -int64(code&1)
}

// timestampsRefCompressLevel is the compression level for steps and diffs.
//
// They consist mostly of repeated values and small noise, so higher levels need more CPU time without noticeable disk space savings.
const timestampsRefCompressLevel = 1

var refBufPool bytesutil.ByteBufferPool

func absDiff(a, b int64) int64 {
	if a > b {
		return a - b
	}
	return b - a
}

// timestampsRefReader decodes timestamps encoded with marshalTimestampsRef.
//
// It keeps recently decoded reference blocks, so they do not need to be read and decoded multiple times during the sequential read.
//
// timestampsRefReader cannot be used from concurrently running goroutines.
type timestampsRefReader struct {
	// r is used for reading reference blocks
	r fs.MustReadAtCloser

	// p is the part r belongs to. It is used as a key for refTimestampsCache. The cache isn't used if p is nil.
	p *part

	// cache contains recently decoded reference blocks from r.
	cache timestampsRefCache

	refBlocks     []timestampsRefBlock
	refTimestamps []int64
	buf           []byte
}

// reset drops all the references to the underlying file, including the cached blocks.
func (rr *timestampsRefReader) reset() {
	rr.r = nil
	rr.p = nil
	rr.cache.reset()
	rr.refBlocks = rr.refBlocks[:0]
	rr.refTimestamps = rr.refTimestamps[:0]
}

// getTimestampsRefReader returns the reader for decoding timestamps from p.
func getTimestampsRefReader(p *part) *timestampsRefReader {
	v := timestampsRefReaderPool.Get()
	if v == nil {
		v = &timestampsRefReader{}
	}
	rr := v.(*timestampsRefReader)
	if rr.p != p {
		// The cached blocks belong to another part.
		rr.reset()
		rr.r = p.timestampsFile
		rr.p = p
	}
	return rr
}

// putTimestampsRefReader returns rr to the pool.
//
// rr continues holding the recently decoded reference blocks, since adjacent blocks of the same time series
// usually refer to the same blocks. The memory is freed by Go GC if rr isn't used for some time, since it is stored in sync.Pool.
func putTimestampsRefReader(rr *timestampsRefReader) {
	timestampsRefReaderPool.Put(rr)
}

var timestampsRefReaderPool sync.Pool

// unmarshal decodes rowsCount timestamps from src and appends them to dst.
//
// blockOffset must contain the offset for src in the file.
func (rr *timestampsRefReader) unmarshal(dst []int64, src []byte, blockOffset uint64, rowsCount int) ([]int64, error) {
	refBlocksCount, n := encoding.UnmarshalVarUint64(src)
	if n <= 0 {
		return dst, fmt.Errorf("cannot unmarshal the number of reference blocks")
	}
	src = src[n:]
	if refBlocksCount == 0 || refBlocksCount > maxTimestampsRefBlocks {
		return dst, fmt.Errorf("unexpected number of reference blocks: %d; it must be in the range [1..%d]", refBlocksCount, maxTimestampsRefBlocks)
	}
	rr.refBlocks = slicesutil.SetLength(rr.refBlocks, int(refBlocksCount))
	for i := range rr.refBlocks {
		tail, err := rr.refBlocks[i].unmarshal(src, blockOffset)
		if err != nil {
			return dst, fmt.Errorf("cannot unmarshal reference block %d: %w", i, err)
		}
		src = tail
	}
	startIdx, n := encoding.UnmarshalVarUint64(src)
	if n <= 0 {
		return dst, fmt.Errorf("cannot unmarshal startIdx")
	}
	src = src[n:]
	if len(src) == 0 {
		return dst, fmt.Errorf("missing flags")
	}
	flags := src[0]
	if flags > timestampsRefFlagsAll {
		return dst, fmt.Errorf("unexpected flags: %d", flags)
	}
	hasSteps := flags&timestampsRefFlagSteps != 0
	src = src[1:]
	typicalDiff, n := encoding.UnmarshalVarInt64(src)
	if n <= 0 {
		return dst, fmt.Errorf("cannot unmarshal typicalDiff")
	}
	src = src[n:]

	// Read steps and diffs.
	var err error
	rr.buf, err = encoding.DecompressZSTDLimited(rr.buf[:0], src, maxTimestampsRefDataSize)
	if err != nil {
		return dst, fmt.Errorf("cannot decompress steps and diffs: %w", err)
	}
	is := encoding.GetInt64s(2 * rowsCount)
	defer encoding.PutInt64s(is)
	steps := is.A[:rowsCount]
	diffs := is.A[rowsCount:]
	tail := rr.buf
	if hasSteps {
		tail, err = encoding.UnmarshalVarInt64s(steps, tail)
		if err != nil {
			return dst, fmt.Errorf("cannot unmarshal steps: %w", err)
		}
	}
	if flags&timestampsRefFlagPackedDiffs != 0 {
		tail, err = unmarshalPackedDiffs(diffs, tail)
	} else {
		tail, err = encoding.UnmarshalVarInt64s(diffs, tail)
	}
	if err != nil {
		return dst, fmt.Errorf("cannot unmarshal diffs: %w", err)
	}
	if len(tail) > 0 {
		return dst, fmt.Errorf("unexpected tail left after unmarshaling diffs; len(tail)=%d", len(tail))
	}

	if flags&timestampsRefFlagDiffChanges != 0 {
		// Convert changes between adjacent diffs into diffs.
		diff := typicalDiff
		for i := range diffs {
			diff += diffs[i]
			diffs[i] = diff
		}
		typicalDiff = 0
	}

	dstLen := len(dst)
	dst = slicesutil.SetLength(dst, dstLen+rowsCount)
	result := dst[dstLen:]
	if hasSteps {
		err = rr.addRefTimestampsWithSteps(result, startIdx, steps, diffs, typicalDiff)
	} else {
		err = rr.addRefTimestamps(result, startIdx, diffs, typicalDiff)
	}
	if err != nil {
		return dst[:dstLen], err
	}
	return dst, nil
}

// addRefTimestamps stores the sum of reference timestamps starting from startIdx, diffs and typicalDiff into dst.
//
// It is used in the most common case when reference timestamps are used one by one.
func (rr *timestampsRefReader) addRefTimestamps(dst []int64, startIdx uint64, diffs []int64, typicalDiff int64) error {
	// Verify whether reference blocks overlap. This is a rare case.
	//
	// All the reference blocks fit rr.cache or they are owned by refTimestampsCache, so they are read and decoded only once here.
	var blocks [maxTimestampsRefBlocks][]int64
	refBlocks := blocks[:len(rr.refBlocks)]
	for i := range refBlocks {
		refs, err := rr.getRefBlock(&rr.refBlocks[i])
		if err != nil {
			return err
		}
		refBlocks[i] = refs
		if i > 0 && refs[0] < refBlocks[i-1][len(refBlocks[i-1])-1] {
			refTimestamps, err := rr.readRefTimestamps()
			if err != nil {
				return err
			}
			refBlocks = append(refBlocks[:0], refTimestamps)
			break
		}
	}

	for _, refs := range refBlocks {
		if startIdx >= uint64(len(refs)) {
			startIdx -= uint64(len(refs))
			continue
		}
		refs = refs[startIdx:]
		startIdx = 0
		n := min(len(refs), len(dst))
		refs = refs[:n]
		d := dst[:n]
		for j, diff := range diffs[:n] {
			d[j] = refs[j] + diff + typicalDiff
		}
		dst = dst[n:]
		diffs = diffs[n:]
	}
	if len(dst) > 0 {
		return fmt.Errorf("not enough reference timestamps; missing %d timestamps", len(dst))
	}
	return nil
}

// addRefTimestampsWithSteps is the same as addRefTimestamps, but it additionally takes into account steps between reference timestamps.
func (rr *timestampsRefReader) addRefTimestampsWithSteps(dst []int64, startIdx uint64, steps, diffs []int64, typicalDiff int64) error {
	refTimestamps, err := rr.readRefTimestamps()
	if err != nil {
		return err
	}
	if startIdx >= uint64(len(refTimestamps)) {
		return fmt.Errorf("too big startIdx=%d; it must be smaller than %d", startIdx, len(refTimestamps))
	}
	idx := int64(startIdx) - 1
	for i, diff := range diffs {
		idx += steps[i] + 1
		if uint64(idx) >= uint64(len(refTimestamps)) {
			return fmt.Errorf("the index of the reference timestamp is out of range; got %d; want [0..%d)", idx, len(refTimestamps))
		}
		dst[i] = refTimestamps[idx] + diff + typicalDiff
	}
	return nil
}

// maxTimestampsRefDataSize is the maximum size of decompressed steps and diffs per block.
//
// It cannot be smaller than the maximum zstd window size - see lib/encoding for details.
const maxTimestampsRefDataSize = 8 << 20

// sortRefTimestamps sorts timestamps collected from multiple reference blocks if these blocks overlap.
//
// It must be used by both the encoder and the decoder, so they obtain the same sequence of reference timestamps.
func sortRefTimestamps(refTimestamps []int64) {
	if !slices.IsSorted(refTimestamps) {
		slices.Sort(refTimestamps)
	}
}

// readRefTimestamps returns sorted timestamps from rr.refBlocks. The returned timestamps are valid until the next call.
func (rr *timestampsRefReader) readRefTimestamps() ([]int64, error) {
	if len(rr.refBlocks) == 1 {
		// Fast path - avoid copying timestamps.
		return rr.getRefBlock(&rr.refBlocks[0])
	}
	rr.refTimestamps = rr.refTimestamps[:0]
	for i := range rr.refBlocks {
		timestamps, err := rr.getRefBlock(&rr.refBlocks[i])
		if err != nil {
			return nil, err
		}
		rr.refTimestamps = append(rr.refTimestamps, timestamps...)
	}
	sortRefTimestamps(rr.refTimestamps)
	return rr.refTimestamps, nil
}

func (rr *timestampsRefReader) getRefBlock(rb *timestampsRefBlock) ([]int64, error) {
	if timestamps := rr.cache.get(rb); timestamps != nil {
		return timestamps, nil
	}
	if rr.p != nil {
		if timestamps := getCachedRefTimestamps(rr.p, rb); timestamps != nil {
			return timestamps, nil
		}
	}
	rr.buf = bytesutil.ResizeNoCopyMayOverallocate(rr.buf, int(rb.size))
	rr.r.MustReadAt(rr.buf, int64(rb.offset))
	timestamps, err := rr.cache.add(rb, rr.buf, timestampsRefReaderCacheSize)
	if err != nil {
		return nil, err
	}
	if rr.p != nil && cacheRefTimestamps(rr.p, rb, timestamps) {
		// Timestamps are owned by refTimestampsCache now, so their memory cannot be re-used by rr.cache.
		rr.cache.release(rb)
	}
	return timestamps, nil
}

// timestampsRefCache is a cache for recently decoded reference blocks.
type timestampsRefCache struct {
	entries []timestampsRefCacheEntry

	// useCounter is incremented on every access to the cache. It is used for dropping the least recently used entries.
	useCounter uint64
}

// timestampsRefReaderCacheSize is the maximum number of blocks in the cache held by timestampsRefReader.
//
// It must be bigger than maxTimestampsRefBlocks, so all the reference blocks for a single encoded block fit the cache.
// Every block needs up to 64KiB of memory.
const timestampsRefReaderCacheSize = 2 * maxTimestampsRefBlocks

type timestampsRefCacheEntry struct {
	// rb is the block the timestamps belong to.
	//
	// It isn't enough to compare block offsets, since blocks with identical marshaled contents are stored only once,
	// while their timestamps depend also on the first timestamp and on the marshal type. See timestampsBlockIndex.
	rb timestampsRefBlock

	// timestamps contains decoded timestamps for rb. It is empty if the entry isn't used.
	timestamps []int64

	// lastUse is the value of timestampsRefCache.useCounter during the last access to the entry.
	lastUse uint64
}

func (rc *timestampsRefCache) reset() {
	for i := range rc.entries {
		e := &rc.entries[i]
		e.timestamps = e.timestamps[:0]
		e.lastUse = 0
	}
	rc.useCounter = 0
}

// get returns timestamps for the given rb. It returns nil if the block is missing in the cache.
func (rc *timestampsRefCache) get(rb *timestampsRefBlock) []int64 {
	for i := range rc.entries {
		e := &rc.entries[i]
		if e.rb == *rb && len(e.timestamps) > 0 {
			rc.useCounter++
			e.lastUse = rc.useCounter
			return e.timestamps
		}
	}
	return nil
}

// release drops the entry for the given rb without re-using the memory occupied by its timestamps.
func (rc *timestampsRefCache) release(rb *timestampsRefBlock) {
	for i := range rc.entries {
		e := &rc.entries[i]
		if e.rb == *rb {
			e.timestamps = nil
			e.lastUse = 0
		}
	}
}

// add decodes data for the given rb, stores the result in the cache and returns it.
//
// The least recently used block is dropped from the cache if it already contains maxEntries blocks.
func (rc *timestampsRefCache) add(rb *timestampsRefBlock, data []byte, maxEntries int) ([]int64, error) {
	var e *timestampsRefCacheEntry
	if len(rc.entries) < maxEntries {
		rc.entries = append(rc.entries, timestampsRefCacheEntry{})
		e = &rc.entries[len(rc.entries)-1]
	} else {
		e = &rc.entries[0]
		for i := range rc.entries {
			if rc.entries[i].lastUse < e.lastUse {
				e = &rc.entries[i]
			}
		}
	}
	timestamps, err := encoding.UnmarshalTimestamps(e.timestamps[:0], data, rb.marshalType, rb.minTimestamp, int(rb.rowsCount))
	if err != nil {
		e.timestamps = e.timestamps[:0]
		return nil, fmt.Errorf("cannot unmarshal reference block at offset %d: %w", rb.offset, err)
	}
	rc.useCounter++
	e.rb = *rb
	e.timestamps = timestamps
	e.lastUse = rc.useCounter
	return timestamps, nil
}
