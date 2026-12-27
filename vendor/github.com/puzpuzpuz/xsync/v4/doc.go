// Package xsync provides concurrent data structures that scale better
// on multicore machines than their counterparts from the standard sync
// package.
//
// # Choosing a data structure
//
//   - [Map] is a concurrent hash map: a typed, faster alternative to
//     sync.Map or to a built-in map guarded by a mutex. Reads take no
//     locks, writes lock a single bucket, and [Map.Compute] and
//     [Map.LoadOrCompute] do atomic per-key read-modify-write.
//   - [Counter] is a striped int64 counter for the counters that many
//     goroutines update at once, such as metrics.
//   - [RBMutex] is a reader-biased reader/writer mutex for data that is
//     read far more often than it is written.
//   - [MPMCQueue] is a bounded queue for any number of producer and
//     consumer goroutines. Its operations never block: the caller
//     deals with a full or an empty queue.
//   - [SPSCQueue] is a bounded queue for one producer goroutine and one
//     consumer goroutine. Its operations never block either.
//   - [UMPSCQueue] is an unbounded queue for any number of producer
//     goroutines and one consumer goroutine. Producers never block,
//     while the consumer blocks if the queue is empty.
//
// # Creating and sharing
//
// Create a data structure with its New function and share the returned
// pointer. None of the types may be copied after first use. Except for
// [RBMutex], the zero values are not usable. Most methods of a zero
// [Map], [Counter] or queue panic, but some don't: for example,
// [SPSCQueue.TryDequeue] always reports an empty queue.
//
//	type Cache struct {
//		entries *xsync.Map[string, Entry] // not xsync.Map[string, Entry]
//		hits    *xsync.Counter            // not xsync.Counter
//	}
//
//	func NewCache() *Cache {
//		return &Cache{
//			entries: xsync.NewMap[string, Entry](),
//			hits:    xsync.NewCounter(),
//		}
//	}
//
// # Things to keep in mind
//
//   - The functions passed to [Map.Compute], [Map.LoadOrCompute] and
//     [Map.DeleteMatching] are called with a part of the map locked.
//     They must be short, and they must not modify or iterate the same
//     map, which leads to a deadlock. The functions passed to
//     [Map.Range] and [Map.RangeRelaxed] have no such limits.
//   - [MPMCQueue.TryEnqueue] and [MPMCQueue.TryDequeue] make a single
//     attempt, which may fail because of a race with another goroutine
//     and not only because the queue is full or empty. Retry a failed
//     call before deciding that the queue is full or empty.
//   - [UMPSCQueue.Dequeue] can't be interrupted. To stop the consumer,
//     enqueue a value that tells it to stop.
//   - [RBMutex.RLock] returns a token that must be passed to
//     [RBMutex.RUnlock]. The token may be nil: pass it anyway.
//   - [Map.Size] and [Counter.Value] return estimates while other
//     goroutines modify the map or the counter.
//
// # Migrating from sync.Map
//
// [Map] has the methods of sync.Map, with a few differences:
//
//   - It has type parameters and must be created with [NewMap].
//   - Swap is replaced with [Map.LoadAndStore]. For a missing key,
//     Swap returns nil, while LoadAndStore returns the value passed
//     to it, so check the loaded result instead of comparing the
//     returned value with nil.
//   - CompareAndSwap and CompareAndDelete are replaced with
//     [Map.Compute], which handles any conditional update.
//
// # Migrating from xsync v3
//
// Version 4 has no non-generic Map and queues and needs Go 1.24 or
// newer:
//
//   - MapOf, MPMCQueueOf and SPSCQueueOf are now [Map], [MPMCQueue] and
//     [SPSCQueue]. The old names, as well as NewMapOf, NewMPMCQueueOf
//     and NewSPSCQueueOf, are kept as deprecated aliases.
//   - The v3 non-generic constructors need type arguments now:
//     NewMap() is NewMap[string, any](), NewMPMCQueue(n) is
//     NewMPMCQueue[any](n) and NewSPSCQueue(n) is NewSPSCQueue[any](n).
//   - NewMapOfPresized[K, V](n) is NewMap[K, V](WithPresize(n)),
//     NewMapPresized(n) is NewMap[string, any](WithPresize(n)), and
//     ToPlainMapOf is [ToPlainMap]. NewMapOfWithHasher is gone: the
//     built-in hash function is always used.
//   - The function passed to [Map.Compute] returns a [ComputeOp]
//     instead of the delete flag: [UpdateOp] instead of false,
//     [DeleteOp] instead of true, or [CancelOp] to keep the entry as
//     it is.
//   - The function passed to [Map.LoadOrCompute] returns the value
//     and a cancel flag instead of just the value. LoadOrTryCompute is
//     gone: use [Map.LoadOrCompute].
//   - The blocking Enqueue and Dequeue methods of MPMCQueue are gone:
//     call [MPMCQueue.TryEnqueue] and [MPMCQueue.TryDequeue] in a loop.
//   - The capacity of [MPMCQueue] is rounded up to the next power of
//     2, while v3 used the given capacity as is. The capacity of
//     [SPSCQueue] is still not rounded.
package xsync
