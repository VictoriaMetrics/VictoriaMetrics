package s3fifoblockcache

// minQueueCap is the minimum capacity for non-empty queues.
//
// It must be a power of two.
const minQueueCap = 64

// entryQueue is a FIFO queue of entries backed by a ring buffer.
//
// A ring buffer is used instead of container/list in order to avoid a memory allocation per pushed entry
// and to reduce the number of pointers the Go GC must scan.
//
// entryQueue cannot be used from concurrently running goroutines. Callers must serialize access to it, e.g. with shard.mu.
type entryQueue struct {
	// items contains the queue items. Its length is a power of two.
	items []*entry

	// mask is len(items)-1. It wraps indexes around items.
	//
	// It is updated together with items in resize and compactIfNeeded.
	mask int

	// head is the index of the first item in items.
	head int

	// size is the number of items in the queue, including removed entries.
	size int

	// removedCount is the number of entries in the queue with entry.removed set to true.
	removedCount int
}

// push adds e to the end of q.
//
// It doubles the capacity of q if q is full.
func (q *entryQueue) push(e *entry) {
	if q.size == len(q.items) {
		q.resize(max(2*len(q.items), minQueueCap))
	}
	q.items[(q.head+q.size)&q.mask] = e
	q.size++
}

// pop removes the first entry from q and returns it.
//
// It returns nil if q is empty.
func (q *entryQueue) pop() *entry {
	if q.size == 0 {
		return nil
	}
	e := q.items[q.head]
	q.items[q.head] = nil
	q.head = (q.head + 1) & q.mask
	q.size--
	if len(q.items) > minQueueCap && q.size < len(q.items)/4 {
		q.resize(len(q.items) / 2)
	}
	return e
}

func (q *entryQueue) resize(newCap int) {
	if newCap <= 0 || newCap&(newCap-1) != 0 {
		panic("BUG: entryQueue capacity must be a power of two")
	}
	items := make([]*entry, newCap)
	for i := range q.size {
		items[i] = q.items[(q.head+i)&q.mask]
	}
	q.items = items
	q.mask = newCap - 1
	q.head = 0
}

// compactIfNeeded drops removed entries from q if they occupy at least a half of q.
//
// This keeps memory usage bounded when entries are removed faster than they reach the queue head,
// e.g. when the cache isn't full, so nothing is evicted.
func (q *entryQueue) compactIfNeeded() {
	if q.removedCount == 0 || 2*q.removedCount < q.size {
		return
	}

	n := q.size - q.removedCount
	newCap := minQueueCap
	for newCap < 2*n {
		newCap *= 2
	}
	items := make([]*entry, newCap)
	j := 0
	for i := range q.size {
		e := q.items[(q.head+i)&q.mask]
		if !e.removed {
			items[j] = e
			j++
		}
	}
	if j != n {
		panic("BUG: the number of live entries in the queue doesn't match removedCount")
	}
	q.items = items
	q.mask = newCap - 1
	q.head = 0
	q.size = n
	q.removedCount = 0
}

// ghostQueue is a FIFO queue of key hashes, which supports fast lookups.
//
// ghostQueue cannot be used from concurrently running goroutines. Callers must serialize access to it, e.g. with shard.mu.
type ghostQueue struct {
	// items contains the queue items. Its length is a power of two.
	items []uint64

	// mask is len(items)-1. It wraps indexes around items.
	//
	// It is updated together with items in resize.
	mask int

	// head is the index of the first item in items.
	head int

	// size is the number of items in the queue.
	size int

	// seqs maps a hash to the sequence number of its latest push into the queue.
	//
	// The same hash may be pushed multiple times. The sequence number allows dropping it from seqs
	// only when its latest push leaves the queue.
	seqs map[uint64]uint64

	// nextSeq is the sequence number for the next push.
	nextSeq uint64
}

// add adds h to g and drops the oldest hashes, so g contains up to maxLen hashes.
func (g *ghostQueue) add(h uint64, maxLen int) {
	if g.seqs == nil {
		g.seqs = make(map[uint64]uint64)
	}
	if g.size == len(g.items) {
		g.resize(max(2*len(g.items), minQueueCap))
	}
	g.items[(g.head+g.size)&g.mask] = h
	g.size++
	g.seqs[h] = g.nextSeq
	g.nextSeq++

	maxLen = max(maxLen, 1)
	for g.size > maxLen {
		seq := g.nextSeq - uint64(g.size)
		hOld := g.items[g.head]
		g.head = (g.head + 1) & g.mask
		g.size--
		if s, ok := g.seqs[hOld]; ok && s == seq {
			delete(g.seqs, hOld)
		}
	}
	// maxLen may drop a lot between calls, so shrink to the final capacity at once.
	newCap := len(g.items)
	for newCap > minQueueCap && g.size < newCap/4 {
		newCap /= 2
	}
	if newCap != len(g.items) {
		g.resize(newCap)
	}
}

// remove removes h from g.
//
// It returns false if g doesn't contain h.
func (g *ghostQueue) remove(h uint64) bool {
	if _, ok := g.seqs[h]; !ok {
		return false
	}
	// The hash stays in g.items until it reaches the queue head. It is ignored there, since it is missing in g.seqs.
	delete(g.seqs, h)
	return true
}

func (g *ghostQueue) resize(newCap int) {
	if newCap <= 0 || newCap&(newCap-1) != 0 {
		panic("BUG: ghostQueue capacity must be a power of two")
	}
	items := make([]uint64, newCap)
	for i := range g.size {
		items[i] = g.items[(g.head+i)&g.mask]
	}
	g.items = items
	g.mask = newCap - 1
	g.head = 0
}
