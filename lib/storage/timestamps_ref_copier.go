package storage

import (
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/encoding"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
)

// maxTimestampsRefCopierBlocks is the maximum number of blocks per generation in timestampsRefCopier.
//
// Every block needs around 150 bytes of memory.
const maxTimestampsRefCopierBlocks = 16 * 1024

// timestampsRefCopier copies timestamps stored as a difference to other blocks from the source part to the destination part without decoding them.
//
// Most of blocks aren't modified during the merge. If the reference blocks are also copied without modifications,
// then the difference between timestamps remains the same. Only the locations of the reference blocks change.
// So it is enough to replace these locations. This is much faster than decoding timestamps, searching for the reference and encoding them again.
//
// timestampsRefCopier remembers new locations for regular timestamps blocks, which have been copied from source parts.
// It uses two generations of blocks in order to limit memory usage. If the location is already forgotten,
// then the caller must decode timestamps and encode them again.
//
// timestampsRefCopier cannot be used from concurrently running goroutines.
type timestampsRefCopier struct {
	curr map[timestampsRefSource]timestampsRefDestination
	prev map[timestampsRefSource]timestampsRefDestination

	// buf is a buffer for the copied reference.
	buf []byte
}

// timestampsRefSource identifies the regular timestamps block in the source part.
type timestampsRefSource struct {
	// r is the reader for the source part. It is nil if the block isn't copied from the source part as is.
	r *timestampsRefReader

	// rb is the location and the encoding of the block in the source part.
	rb timestampsRefBlock
}

// timestampsRefDestination is the regular timestamps block in the destination part with timestamps identical to the source block.
type timestampsRefDestination struct {
	rb timestampsRefBlock

	// rs is the series the block belongs to. It may be nil.
	rs *timestampsRefSeries
}

func (rc *timestampsRefCopier) reset() {
	clear(rc.curr)
	clear(rc.prev)
}

// newTimestampsRefSource returns the source for b. It must be called before b is marshaled, since this changes the location at the block header.
func newTimestampsRefSource(b *Block) timestampsRefSource {
	if len(b.values) > 0 || b.refReader == nil || b.hasTimestampsRef() {
		return timestampsRefSource{}
	}
	return timestampsRefSource{
		r:  b.refReader,
		rb: newTimestampsRefBlock(&b.bh),
	}
}

// add remembers that timestamps from src are available in the destination part at rb, which belongs to rs.
func (rc *timestampsRefCopier) add(src *timestampsRefSource, rb timestampsRefBlock, rs *timestampsRefSeries) {
	if src.r == nil {
		return
	}
	if len(rc.curr) >= maxTimestampsRefCopierBlocks {
		rc.curr, rc.prev = rc.prev, rc.curr
		clear(rc.curr)
	}
	if rc.curr == nil {
		rc.curr = make(map[timestampsRefSource]timestampsRefDestination)
	}
	rc.curr[*src] = timestampsRefDestination{
		rb: rb,
		rs: rs,
	}
}

func (rc *timestampsRefCopier) get(src *timestampsRefSource) (timestampsRefDestination, bool) {
	dst, ok := rc.curr[*src]
	if !ok {
		dst, ok = rc.prev[*src]
	}
	return dst, ok
}

// copyRef returns marshaled timestamps for b, which refer to blocks in the destination part, plus the series these blocks belong to.
//
// b.hasTimestampsRef() must return true.
//
// It returns nil data if some of the reference blocks weren't copied to the destination part.
// The returned data is valid until the next call.
func (rc *timestampsRefCopier) copyRef(b *Block) ([]byte, *timestampsRefSeries) {
	if b.refReader == nil || len(b.resolvedTimestamps) > 0 {
		return nil, nil
	}
	data := b.timestampsData
	n, nSize := encoding.UnmarshalVarUint64(data)
	if nSize <= 0 || n == 0 || n > maxTimestampsRefBlocks {
		logger.Panicf("FATAL: unexpected number of reference blocks in the source part: %d", n)
	}
	data = data[nSize:]
	dst := encoding.MarshalVarUint64(rc.buf[:0], n)
	var rs *timestampsRefSeries
	src := timestampsRefSource{
		r: b.refReader,
	}
	for range n {
		tail, err := src.rb.unmarshal(data, b.bh.TimestampsBlockOffset)
		if err != nil {
			logger.Panicf("FATAL: cannot unmarshal the reference block from the source part: %s", err)
		}
		data = tail
		d, ok := rc.get(&src)
		if !ok {
			return nil, nil
		}
		dst = d.rb.marshal(dst)
		rs = d.rs
	}
	dst = append(dst, data...)
	rc.buf = dst
	return dst, rs
}
