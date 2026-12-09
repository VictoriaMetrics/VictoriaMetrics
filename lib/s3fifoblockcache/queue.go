package s3fifoblockcache

// minQueueCap is the minimum capacity for non-empty queues.
//
// It must be a power of two.
const minQueueCap = 64

// entryQueue is a FIFO queue of entries backed by a ring buffer.
//
// A ring buffer is used instead of container/list in order to avoid a memory allocation per pushed entry
// and to reduce the number of pointers the Go GC must scan.
type entryQueue struct {
	// a contains the queue items. Its length is a power of two.
	a []*entry

	// head is the index of the first item in a.
	head int

	// n is the number of items in the queue, including removed entries.
	n int

	// removedCount is the number of entries in the queue with entry.removed set to true.
	removedCount int
}

func (q *entryQueue) push(e *entry) {
	if q.n == len(q.a) {
		q.resize(max(2*len(q.a), minQueueCap))
	}
	q.a[(q.head+q.n)&(len(q.a)-1)] = e
	q.n++
}

// pop removes the first entry from q and returns it.
//
// It returns nil if q is empty.
func (q *entryQueue) pop() *entry {
	if q.n == 0 {
		return nil
	}
	e := q.a[q.head]
	q.a[q.head] = nil
	q.head = (q.head + 1) & (len(q.a) - 1)
	q.n--
	if len(q.a) > minQueueCap && q.n < len(q.a)/4 {
		q.resize(len(q.a) / 2)
	}
	return e
}

func (q *entryQueue) resize(newCap int) {
	a := make([]*entry, newCap)
	mask := len(q.a) - 1
	for i := range q.n {
		a[i] = q.a[(q.head+i)&mask]
	}
	q.a = a
	q.head = 0
}

// compactIfNeeded drops removed entries from q if they occupy at least a half of q.
//
// This keeps memory usage bounded when entries are removed faster than they reach the queue head,
// e.g. when the cache isn't full, so nothing is evicted.
func (q *entryQueue) compactIfNeeded() {
	if q.removedCount == 0 || 2*q.removedCount < q.n {
		return
	}

	n := q.n - q.removedCount
	newCap := minQueueCap
	for newCap < 2*n {
		newCap *= 2
	}
	a := make([]*entry, newCap)
	mask := len(q.a) - 1
	j := 0
	for i := range q.n {
		e := q.a[(q.head+i)&mask]
		if !e.removed {
			a[j] = e
			j++
		}
	}
	if j != n {
		panic("BUG: the number of live entries in the queue doesn't match removedCount")
	}
	q.a = a
	q.head = 0
	q.n = n
	q.removedCount = 0
}

// ghostQueue is a FIFO queue of key hashes, which supports fast lookups.
type ghostQueue struct {
	// a contains the queue items. Its length is a power of two.
	a []uint64

	// head is the index of the first item in a.
	head int

	// n is the number of items in the queue.
	n int

	// seqs maps a hash to the sequence number of its latest push into the queue.
	//
	// The same hash may be pushed multiple times. The sequence number allows dropping it from seqs
	// only when its latest push leaves the queue.
	seqs map[uint64]uint64

	// nextSeq is the sequence number for the next push.
	nextSeq uint64
}

func (g *ghostQueue) init() {
	g.a = nil
	g.head = 0
	g.n = 0
	g.seqs = make(map[uint64]uint64)
	g.nextSeq = 0
}

// add adds h to g and drops the oldest hashes, so g contains up to maxLen hashes.
func (g *ghostQueue) add(h uint64, maxLen int) {
	if g.n == len(g.a) {
		g.resize(max(2*len(g.a), minQueueCap))
	}
	g.a[(g.head+g.n)&(len(g.a)-1)] = h
	g.n++
	g.seqs[h] = g.nextSeq
	g.nextSeq++

	maxLen = max(maxLen, 1)
	for g.n > maxLen {
		seq := g.nextSeq - uint64(g.n)
		hOld := g.a[g.head]
		g.head = (g.head + 1) & (len(g.a) - 1)
		g.n--
		if s, ok := g.seqs[hOld]; ok && s == seq {
			delete(g.seqs, hOld)
		}
	}
	// maxLen may drop a lot between calls, so shrink to the final capacity at once.
	newCap := len(g.a)
	for newCap > minQueueCap && g.n < newCap/4 {
		newCap /= 2
	}
	if newCap != len(g.a) {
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
	// The hash stays in g.a until it reaches the queue head. It is ignored there, since it is missing in g.seqs.
	delete(g.seqs, h)
	return true
}

func (g *ghostQueue) resize(newCap int) {
	a := make([]uint64, newCap)
	mask := len(g.a) - 1
	for i := range g.n {
		a[i] = g.a[(g.head+i)&mask]
	}
	g.a = a
	g.head = 0
}
