package xsync

import (
	"math/bits"
	"sync/atomic"
	"unsafe"
)

const mpmcQueueMaxRequestedCapacity uint64 = uint64(1) << (bits.UintSize - 2)

// Deprecated: use [MPMCQueue].
type MPMCQueueOf[I any] = MPMCQueue[I]

// A MPMCQueue is a bounded multi-producer multi-consumer concurrent
// queue.
//
// MPMCQueue instances must be created with NewMPMCQueue function.
// A MPMCQueue must not be copied after first use.
//
// The queue has no blocking operations. TryEnqueue and TryDequeue
// make a single attempt, which fails if the queue is full or empty,
// but also if it runs into a concurrent operation. The latter
// failures are transient, so a failed call alone doesn't mean that
// the queue is full or empty, and it should be retried, backing off
// between the attempts:
//
//	for !q.TryEnqueue(item) {
//		runtime.Gosched()
//	}
//
// To do something else when the queue is full, like dropping the
// item, limit the number of attempts: the queue may be considered
// full when several attempts fail in a row.
//
// A goroutine that retries in a loop keeps a CPU core busy. If the
// queue may stay full or empty for long, sleep between the attempts
// or wait on a separate signal, such as a channel.
//
// The capacity is rounded up to the next power of 2. All slots are
// allocated by NewMPMCQueue; each of them takes the size of an item
// plus 64 bytes.
//
// Based on the data structure from the following C++ library:
// https://github.com/rigtorp/MPMCQueue
type MPMCQueue[I any] struct {
	capMask  uint64
	capShift uint64
	// Padding to isolate read-only fields from the head/tail counters.
	_     [cacheLineSize - 16]byte
	head  uint64
	_     [cacheLineSize - 8]byte
	tail  uint64
	_     [cacheLineSize - 8]byte
	slots []slotPadded[I]
}

type slotPadded[I any] struct {
	slot[I]
	// Unfortunately, proper padding like the below one:
	//
	// pad [cacheLineSize - (unsafe.Sizeof(slot[I]{}) % cacheLineSize)]byte
	//
	// won't compile, so here we add a best-effort padding for items up to
	// 56 bytes size.
	_ [cacheLineSize - unsafe.Sizeof(atomic.Uint64{})]byte
}

type slot[I any] struct {
	// atomic.Uint64 is used here to get proper 8 byte alignment on
	// 32-bit archs.
	turn atomic.Uint64
	item I
}

// Deprecated: use [NewMPMCQueue].
func NewMPMCQueueOf[I any](capacity int) *MPMCQueue[I] {
	return NewMPMCQueue[I](capacity)
}

// NewMPMCQueue creates a new MPMCQueue instance with the given
// capacity. The capacity is rounded up to the next power of 2.
// It panics if the capacity is not positive.
func NewMPMCQueue[I any](capacity int) *MPMCQueue[I] {
	if capacity < 1 {
		panic("capacity must be positive number")
	}
	if uint64(capacity) > mpmcQueueMaxRequestedCapacity {
		panic("capacity is too large")
	}
	capPow2 := nextPowOf2(uint64(capacity))
	return &MPMCQueue[I]{
		capMask:  capPow2 - 1,
		capShift: uint64(bits.TrailingZeros64(capPow2)),
		slots:    make([]slotPadded[I], capPow2),
	}
}

// TryEnqueue inserts the given item into the queue. Does not block
// and returns immediately. The result indicates whether the item
// was inserted. A false result means that the queue is full or
// that the attempt lost a race with a concurrent operation. In the
// latter case, the queue may still have free slots.
func (q *MPMCQueue[I]) TryEnqueue(item I) bool {
	head := atomic.LoadUint64(&q.head)
	slot := &q.slots[q.idx(head)]
	turn := q.turn(head) * 2
	if slot.turn.Load() == turn {
		if atomic.CompareAndSwapUint64(&q.head, head, head+1) {
			slot.item = item
			slot.turn.Store(turn + 1)
			return true
		}
	}
	return false
}

// TryDequeue retrieves and removes the item from the head of the
// queue. Does not block and returns immediately. The ok result
// indicates whether an item was retrieved. A false result means
// that the queue is empty or that the attempt lost a race with
// a concurrent operation. In the latter case, the queue may still
// hold items.
func (q *MPMCQueue[I]) TryDequeue() (item I, ok bool) {
	tail := atomic.LoadUint64(&q.tail)
	slot := &q.slots[q.idx(tail)]
	turn := q.turn(tail)*2 + 1
	if slot.turn.Load() == turn {
		if atomic.CompareAndSwapUint64(&q.tail, tail, tail+1) {
			var zeroI I
			item = slot.item
			ok = true
			slot.item = zeroI
			slot.turn.Store(turn + 1)
			return
		}
	}
	return
}

func (q *MPMCQueue[I]) idx(i uint64) uint64 {
	return i & q.capMask
}

func (q *MPMCQueue[I]) turn(i uint64) uint64 {
	return i >> q.capShift
}
