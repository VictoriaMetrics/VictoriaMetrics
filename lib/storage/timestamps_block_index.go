package storage

// minSharedTimestampsBlockSize is the minimum size in bytes of the marshaled timestamps block, which can be shared via timestampsBlockIndex.
//
// Timestamps with constant intervals between them are marshaled into a few bytes.
// Sharing such blocks saves almost no disk space, while it costs an entry in the index during the write
// and a random read during the next merge. So do not share them.
const minSharedTimestampsBlockSize = 64

// maxTimestampsBlockIndexEntries is the maximum number of timestamps blocks per a single generation of timestampsBlockIndex.
//
// Every entry needs up to 60 bytes of memory, so the index needs up to 16MiB of memory for two generations.
const maxTimestampsBlockIndexEntries = 128 * 1024

// timestampsBlockIndex remembers locations of recently written timestamps blocks in timestamps.bin.
//
// It is used by blockStreamWriter for storing identical timestamps blocks only once per part.
//
// Blocks in the part are sorted by TSID and then by time. So if time series collected from the same target
// have more than one block per part, then blocks with identical timestamps aren't adjacent:
//
//	series A: block for hours 0-11, block for hours 11-22, ...
//	series B: block for hours 0-11, block for hours 11-22, ...
//
// That's why it isn't enough to compare the timestamps block to the previously written block.
//
// The index contains only hashes of blocks. The caller must verify that the found block has the expected contents,
// since hash collision would result in silent data corruption otherwise.
//
// Memory usage is limited by splitting the remembered blocks into two generations. New blocks are added to curr.
// When curr becomes full, it replaces prev, while the old prev is dropped. Blocks found in prev are added to curr,
// so frequently used blocks remain in the index. This is much cheaper than maintaining the exact LRU order.
//
// The index is needed only during the write. The reader doesn't depend on its limits,
// so they can be changed at any time without breaking the compatibility with the existing parts.
type timestampsBlockIndex struct {
	// curr and prev map the hash of block contents to the block location.
	//
	// They do not contain pointers, so they aren't scanned by Go GC.
	curr map[uint64]timestampsBlockLocation
	prev map[uint64]timestampsBlockLocation
}

// timestampsBlockLocation is the location of the timestamps block in timestamps.bin
type timestampsBlockLocation struct {
	offset uint64
	size   uint32
}

// reset resets tbi, so it can be used for writing another part.
func (tbi *timestampsBlockIndex) reset() {
	// Do not keep maps for the next part, since clearing a big map for a small part would take a lot of CPU time.
	tbi.curr = nil
	tbi.prev = nil
}

// get returns the location of the block with the given hash h.
func (tbi *timestampsBlockIndex) get(h uint64) (timestampsBlockLocation, bool) {
	if loc, ok := tbi.curr[h]; ok {
		return loc, true
	}
	loc, ok := tbi.prev[h]
	if ok {
		// Add the block to the current generation, so it survives the next rotation.
		tbi.add(h, loc)
	}
	return loc, ok
}

// add registers the block with the given hash h at the given loc.
//
// The previously registered block with the same hash is overwritten.
func (tbi *timestampsBlockIndex) add(h uint64, loc timestampsBlockLocation) {
	if len(tbi.curr) >= maxTimestampsBlockIndexEntries {
		// The current generation is full. Drop the previous generation.
		tbi.prev = tbi.curr
		tbi.curr = nil
	}
	if tbi.curr == nil {
		tbi.curr = make(map[uint64]timestampsBlockLocation)
	}
	tbi.curr[h] = loc
}
