package xsync

import (
	"fmt"
	"hash/maphash"
	"iter"
	"math"
	"math/bits"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"
)

const (
	// number of Map entries per bucket; 5 entries lead to size of 64B
	// (one cache line) on 64-bit machines
	entriesPerMapBucket = 5
	// threshold fraction of table occupation to start a table shrinking
	// when deleting the last entry in a bucket chain
	mapShrinkFraction = 128
	// map load factor to trigger a table resize during insertion;
	// a map holds up to mapLoadFactor*entriesPerMapBucket*mapTableLen
	// key-value pairs (this is a soft limit)
	mapLoadFactor = 0.75
	// minimal table size, i.e. number of buckets; thus, minimal map
	// capacity can be calculated as entriesPerMapBucket*defaultMinMapTableLen
	defaultMinMapTableLen = 32
	// minimum counter stripes to use
	minMapCounterLen = 8
	// maximum counter stripes to use; stands for around 4KB of memory
	maxMapCounterLen   = 32
	metaMask           = 0xffffffffff
	occupiedMeta       = 0x8080808080808080
	occupiedMetaMasked = occupiedMeta & metaMask
	// minimal number of buckets to transfer when participating in cooperative
	// resize; should be at least defaultMinMapTableLen
	minResizeTransferStride = 64
	// upper limit for max number of additional goroutines that participate
	// in cooperative resize; must be changed simultaneously with resizeCtl
	// and the related code
	maxResizeHelpersLimit = (1 << 5) - 1
)

// max number of additional goroutines that participate in cooperative resize;
// "resize owner" goroutine isn't counted
var maxResizeHelpers = min(max(int32(parallelism()-1), 1), maxResizeHelpersLimit)

type mapResizeHint int

const (
	mapGrowHint   mapResizeHint = 0
	mapShrinkHint mapResizeHint = 1
	mapClearHint  mapResizeHint = 2
)

// ComputeOp is returned by the function passed to [Map.Compute] and
// tells what to do with the entry: update it ([UpdateOp]), delete it
// ([DeleteOp]) or leave it as it is ([CancelOp]).
type ComputeOp int

const (
	// CancelOp signals to Compute to not do anything as a result
	// of executing the lambda. If the entry was not present in
	// the map, nothing happens, and if it was present, the
	// returned value is ignored.
	CancelOp ComputeOp = iota
	// UpdateOp signals to Compute to update the entry to the
	// value returned by the lambda, creating it if necessary.
	UpdateOp
	// DeleteOp signals to Compute to always delete the entry
	// from the map.
	DeleteOp
)

type loadOp int

const (
	noLoadOp loadOp = iota
	loadOrStoreOp
	loadAndDeleteOp
)

// Deprecated: use [Map]
type MapOf[K comparable, V any] = Map[K, V]

// Map is like a Go map[K]V but is safe for concurrent
// use by multiple goroutines without additional locking or
// coordination. It follows the interface of sync.Map with
// a number of valuable extensions like Compute or Size.
//
// Map instances must be created with NewMap function. Unlike with
// sync.Map, the zero value is not usable: calling a method on it
// panics. A Map must not be copied after first use.
//
// Like a built-in map, Map stores copies of the values passed to it
// and returns copies of the stored values. To modify a stored value
// atomically, use Compute. If V is a pointer, a slice or a map,
// access to the data it refers to is not synchronized by the Map.
//
// Apart from the methods of sync.Map, the main methods are:
//   - Compute atomically updates, deletes or inspects the value for
//     a key. It replaces CompareAndSwap and CompareAndDelete methods
//     of sync.Map.
//   - LoadAndStore replaces Swap of sync.Map. Unlike Swap, it
//     returns the given value, and not nil, if the key is missing.
//   - LoadOrCompute returns the value for a key, computing and
//     storing it first if the key is missing. If multiple goroutines
//     ask for the same missing key at once, then as soon as one of
//     them stores a value, the rest get it without computing it.
//   - DeleteMatching deletes the entries selected by a function.
//   - Range and All iterate over the map. RangeRelaxed and
//     AllRelaxed are faster, but may visit a key more than once.
//   - Size returns the number of entries.
//
// Map uses a modified version of Cache-Line Hash Table (CLHT)
// data structure: https://github.com/LPD-EPFL/CLHT
//
// CLHT is built around idea to organize the hash table in
// cache-line-sized buckets, so that on all modern CPUs update
// operations complete with at most one cache-line transfer.
// Also, Get operations involve no write to memory, as well as no
// mutexes or any other sort of locks. Due to this design, in all
// considered scenarios Map outperforms sync.Map.
//
// Map also borrows ideas from Java's j.u.c.ConcurrentHashMap
// (immutable K/V pair structs instead of atomic snapshots)
// and C++'s absl::flat_hash_map (meta memory and SWAR-based
// lookups).
type Map[K comparable, V any] struct {
	totalGrowths atomic.Int64
	totalShrinks atomic.Int64
	table        atomic.Pointer[mapTable[K, V]]
	// table being transferred to
	nextTable atomic.Pointer[mapTable[K, V]]
	// resize control state: combines resize sequence number (upper 59 bits) and
	// the current number of resize helpers (lower 5 bits);
	// odd values of resize sequence mean in-progress resize
	resizeCtl atomic.Uint64
	// resizeMu and resizeCond let goroutines sleep until a resize publishes
	// nextTable (waitForNextTable) or ends (waitForResize). Any change that can
	// end such a wait (publishing nextTable, or moving resizeCtl to the next
	// seq) must be followed by a Broadcast with resizeMu held, or waiters may
	// sleep forever. publishNextTable, cancelResize and endResize do that.
	resizeMu   sync.Mutex
	resizeCond sync.Cond
	// transfer progress index for resize
	resizeIdx   atomic.Int64
	minTableLen int
	growOnly    bool
	intKey      bool
	// number of goroutines sleeping on resizeCond; protected by resizeMu.
	// It's an int32 placed after the bools to fit into the padding there,
	// so that it doesn't make the struct larger.
	resizeWaiters int32
}

type mapTable[K comparable, V any] struct {
	buckets []bucketPadded
	// striped counter for number of table entries;
	// used to determine if a table shrinking is needed
	// occupies min(buckets_memory/1024, 64KB) of memory
	size []counterStripe
	seed maphash.Seed
	// intSeed is derived from seed for fast integer hashing
	intSeed uint64
}

type counterStripe struct {
	c int64
	// Padding to prevent false sharing.
	_ [cacheLineSize - 8]byte
}

// bucketPadded is a CL-sized map bucket holding up to
// entriesPerMapBucket entries.
type bucketPadded struct {
	//lint:ignore U1000 ensure each bucket takes two cache lines on both 32 and 64-bit archs
	pad [(cacheLineSize - unsafe.Sizeof(bucket{})%cacheLineSize) % cacheLineSize]byte
	bucket
}

// Field order matters: when the []bucketPadded slice is not cache-line
// aligned, the last 8 bytes of each bucket share a cache line with the
// next bucket's first 56 bytes. Keeping mu (written on every Store/Delete)
// ahead of next (written only on overflow chain growth) avoids
// invalidating neighboring buckets' hot read fields on every write.
//
// Reason: a []bucketPadded slice is not guaranteed to start cache-line
// aligned: for tables in the [16, 512) bucket range the Go allocator
// prefixes the allocation with an 8-byte malloc header, so each bucket
// straddles two cache lines.
type bucket struct {
	meta    uint64
	entries [entriesPerMapBucket]unsafe.Pointer // *entry
	mu      sync.Mutex
	next    unsafe.Pointer // *bucketPadded
}

// entry is an immutable map entry.
type entry[K comparable, V any] struct {
	key   K
	value V
}

// MapConfig defines configurable Map options. It is set up with
// the option functions passed to [NewMap], such as [WithPresize]
// or [WithGrowOnly].
type MapConfig struct {
	sizeHint int
	growOnly bool
}

// WithPresize configures new Map instance with capacity enough
// to hold sizeHint entries. The capacity is treated as the minimal
// capacity meaning that the underlying hash table will never shrink
// to a smaller capacity. If sizeHint is zero or negative, the value
// is ignored.
func WithPresize(sizeHint int) func(*MapConfig) {
	return func(c *MapConfig) {
		c.sizeHint = sizeHint
	}
}

// WithGrowOnly configures new Map instance to be grow-only.
// This means that the underlying hash table grows in capacity when
// new keys are added, but does not shrink when keys are deleted.
// The only exception to this rule is the Clear method which
// shrinks the hash table back to the initial capacity.
func WithGrowOnly() func(*MapConfig) {
	return func(c *MapConfig) {
		c.growOnly = true
	}
}

// Deprecated: map resizing now happens cooperatively, without starting
// any additional goroutines.
func WithSerialResize() func(*MapConfig) {
	return func(c *MapConfig) {
	}
}

// Deprecated: use [NewMap].
func NewMapOf[K comparable, V any](options ...func(*MapConfig)) *Map[K, V] {
	return NewMap[K, V](options...)
}

// NewMap creates a new Map instance configured with the given
// options. The available options are [WithPresize] and
// [WithGrowOnly]:
//
//	m := xsync.NewMap[string, int]()
//	presized := xsync.NewMap[string, int](xsync.WithPresize(10_000))
func NewMap[K comparable, V any](options ...func(*MapConfig)) *Map[K, V] {
	c := &MapConfig{
		sizeHint: defaultMinMapTableLen * entriesPerMapBucket,
	}
	for _, o := range options {
		o(c)
	}

	m := &Map[K, V]{}
	m.resizeCond = *sync.NewCond(&m.resizeMu)
	m.intKey = detectIntKey[K]()
	var table *mapTable[K, V]
	if c.sizeHint <= defaultMinMapTableLen*entriesPerMapBucket {
		table = newMapTable[K, V](defaultMinMapTableLen, maphash.MakeSeed())
	} else {
		tableLen := nextPowOf2(uint64((float64(c.sizeHint) / entriesPerMapBucket) / mapLoadFactor))
		table = newMapTable[K, V](int(tableLen), maphash.MakeSeed())
	}
	m.minTableLen = len(table.buckets)
	m.growOnly = c.growOnly
	m.table.Store(table)
	return m
}

// detectIntKey returns true if the key type is an integer type.
func detectIntKey[K comparable]() bool {
	var zero K
	switch any(zero).(type) {
	case int, uint, uintptr, int64, uint64, int32, uint32, int16, uint16, int8, uint8:
		return true
	default:
		return false
	}
}

// hashUint64 computes a hash for integer keys using two rounds of
// multiply-xorshift mixing (wyhash-style).
// This is significantly faster than maphash.Comparable for integer types.
func hashUint64(seed, v uint64) uint64 {
	hi, lo := bits.Mul64(v^seed, 0x2d358dccaa6c78a5)
	hi2, lo2 := bits.Mul64(hi^lo, 0x8bb84b93962eacc9)
	return hi2 ^ lo2
}

// toUint64 reinterprets integer-like keys as uint64 for hashUint64.
// The size switch is folded per instantiated K by the compiler.
func toUint64[K any](k K) uint64 {
	switch unsafe.Sizeof(k) {
	case 8:
		return *(*uint64)(unsafe.Pointer(&k))
	case 4:
		return uint64(*(*uint32)(unsafe.Pointer(&k)))
	case 2:
		return uint64(*(*uint16)(unsafe.Pointer(&k)))
	case 1:
		return uint64(*(*uint8)(unsafe.Pointer(&k)))
	default:
		panic("unreachable")
	}
}

func newMapTable[K comparable, V any](minTableLen int, seed maphash.Seed) *mapTable[K, V] {
	buckets := make([]bucketPadded, minTableLen)
	counterLen := minTableLen >> 10
	if counterLen < minMapCounterLen {
		counterLen = minMapCounterLen
	} else if counterLen > maxMapCounterLen {
		counterLen = maxMapCounterLen
	}
	counter := make([]counterStripe, counterLen)
	// Derive intSeed from maphash.Seed for fast integer hashing
	var h maphash.Hash
	h.SetSeed(seed)
	h.WriteByte(0)
	intSeed := h.Sum64()
	t := &mapTable[K, V]{
		buckets: buckets,
		size:    counter,
		seed:    seed,
		intSeed: intSeed,
	}
	return t
}

// ToPlainMap returns a native map with a copy of xsync Map's
// contents. The copied xsync Map should not be modified while
// this call is made. If the copied Map is modified, the copying
// behavior is the same as in the Range method.
func ToPlainMap[K comparable, V any](m *Map[K, V]) map[K]V {
	pm := make(map[K]V)
	if m != nil {
		m.Range(func(key K, value V) bool {
			pm[key] = value
			return true
		})
	}
	return pm
}

// Load returns the value stored in the map for a key, or zero value
// of type V if no value is present.
// The ok result indicates whether value was found in the map.
func (m *Map[K, V]) Load(key K) (value V, ok bool) {
	table := m.table.Load()
	var hash uint64
	if m.intKey {
		hash = hashUint64(table.intSeed, toUint64(key))
	} else {
		hash = maphash.Comparable(table.seed, key)
	}
	h1 := h1(hash)
	h2w := broadcast(h2(hash))
	bidx := uint64(len(table.buckets)-1) & h1
	// Same as: b := &table.buckets[bidx]
	// Inline bounds check elimination via unsafe pointer arithmetic.
	// Safety: bidx is always < len(table.buckets) since it's masked with (len-1).
	b := (*bucketPadded)(unsafe.Add(unsafe.Pointer(&table.buckets[0]),
		uintptr(bidx)*unsafe.Sizeof(bucketPadded{})))
	for {
		metaw := atomic.LoadUint64(&b.meta)
		markedw := markZeroBytes(metaw^h2w) & metaMask
		for markedw != 0 {
			idx := firstMarkedByteIndex(markedw)
			// Same as: eptr := atomic.LoadPointer(&b.entries[idx])
			// Inline bounds check elimination via unsafe pointer arithmetic.
			// Safety: idx is always < entriesPerMapBucket (5) since it comes from
			// firstMarkedByteIndex which returns index of a marked byte in the
			// 5-byte metadata mask (metaMask).
			eptr := atomic.LoadPointer((*unsafe.Pointer)(unsafe.Add(
				unsafe.Pointer(&b.entries[0]),
				uintptr(idx)*unsafe.Sizeof(b.entries[0]))))
			if eptr != nil {
				e := (*entry[K, V])(eptr)
				if e.key == key {
					return e.value, true
				}
			}
			markedw &= markedw - 1
		}
		bptr := atomic.LoadPointer(&b.next)
		if bptr == nil {
			return
		}
		b = (*bucketPadded)(bptr)
	}
}

// Store sets the value for a key.
func (m *Map[K, V]) Store(key K, value V) {
	// Store is a popular operation, hence instead of using doCompute,
	// it uses a simplified and slightly faster version of it.
	for {
	store_attempt:
		var (
			emptyb   *bucketPadded
			emptyidx int
		)
		table := m.table.Load()
		tableLen := len(table.buckets)
		var hash uint64
		if m.intKey {
			hash = hashUint64(table.intSeed, toUint64(key))
		} else {
			hash = maphash.Comparable(table.seed, key)
		}
		h1 := h1(hash)
		h2 := h2(hash)
		h2w := broadcast(h2)
		bidx := uint64(len(table.buckets)-1) & h1
		rootb := &table.buckets[bidx]

		rootb.mu.Lock()
		// The following two checks must go in reverse to what's
		// in the resize method.
		if seq := resizeSeq(m.resizeCtl.Load()); seq&1 == 1 {
			// Resize is in progress. Help with the transfer, then go for another attempt.
			rootb.mu.Unlock()
			m.helpResize(seq)
			goto store_attempt
		}
		if m.newerTableExists(table) {
			// Someone resized the table. Go for another attempt.
			rootb.mu.Unlock()
			goto store_attempt
		}
		b := rootb
		for {
			metaw := b.meta
			markedw := markZeroBytes(metaw^h2w) & metaMask
			for markedw != 0 {
				idx := firstMarkedByteIndex(markedw)
				eptr := b.entries[idx]
				if eptr != nil {
					e := (*entry[K, V])(eptr)
					if e.key == key {
						// In-place update.
						newe := new(entry[K, V])
						newe.key = key
						newe.value = value
						atomic.StorePointer(&b.entries[idx], unsafe.Pointer(newe))
						rootb.mu.Unlock()
						return
					}
				}
				markedw &= markedw - 1
			}
			if emptyb == nil {
				// Search for empty entries (up to 5 per bucket).
				emptyw := ^metaw & occupiedMetaMasked
				if emptyw != 0 {
					idx := firstMarkedByteIndex(emptyw)
					emptyb = b
					emptyidx = idx
				}
			}
			if b.next == nil {
				if emptyb != nil {
					// Insertion into an existing bucket.
					newe := new(entry[K, V])
					newe.key = key
					newe.value = value
					// First we update meta, then the entry.
					atomic.StoreUint64(&emptyb.meta, setByte(emptyb.meta, h2, emptyidx))
					atomic.StorePointer(&emptyb.entries[emptyidx], unsafe.Pointer(newe))
					rootb.mu.Unlock()
					table.addSize(bidx, 1)
					return
				}
				growThreshold := float64(tableLen) * entriesPerMapBucket * mapLoadFactor
				if table.sumSize() > int64(growThreshold) {
					// Need to grow the table. Then go for another attempt.
					rootb.mu.Unlock()
					m.resize(table, mapGrowHint)
					goto store_attempt
				}
				// Insertion into a new bucket.
				// Create and append a bucket.
				newb := new(bucketPadded)
				newb.meta = setByte(0, h2, 0)
				newe := new(entry[K, V])
				newe.key = key
				newe.value = value
				newb.entries[0] = unsafe.Pointer(newe)
				atomic.StorePointer(&b.next, unsafe.Pointer(newb))
				rootb.mu.Unlock()
				table.addSize(bidx, 1)
				return
			}
			b = (*bucketPadded)(b.next)
		}
	}
}

// LoadOrStore returns the existing value for the key if present.
// Otherwise, it stores and returns the given value.
// The loaded result is true if the value was loaded, false if stored.
func (m *Map[K, V]) LoadOrStore(key K, value V) (actual V, loaded bool) {
	return m.doComputeUnsafe(
		key,
		func(oldValue V, loaded bool) (V, ComputeOp) {
			if loaded {
				return oldValue, CancelOp
			}
			return value, UpdateOp
		},
		loadOrStoreOp,
	)
}

// LoadAndStore returns the existing value for the key if present,
// while setting the new value for the key.
// It stores the new value and returns the existing one, if present.
// The loaded result is true if the existing value was loaded,
// false otherwise. If there was no existing value, actual is
// the given value.
//
// This method replaces Swap of sync.Map with one difference: for
// a missing key, Swap returns nil, while LoadAndStore returns the
// given value. Check loaded to tell if there was an existing value.
func (m *Map[K, V]) LoadAndStore(key K, value V) (actual V, loaded bool) {
	return m.doComputeUnsafe(
		key,
		func(V, bool) (V, ComputeOp) {
			return value, UpdateOp
		},
		noLoadOp,
	)
}

// LoadOrCompute returns the existing value for the key if
// present. Otherwise, it tries to compute the value using the
// provided function and, if successful, stores and returns
// the computed value. The loaded result is true if the value was
// loaded, or false if computed. If valueFn returns true as the
// cancel value, the computation is cancelled and the zero value
// for type V is returned.
//
// valueFn is called at most once per LoadOrCompute call, and only
// if the key is not present.
//
// If multiple goroutines call LoadOrCompute for the same missing
// key at once, their functions are called one after another. As
// soon as one of them stores a value, the remaining calls return
// it without calling their functions. If a function cancels the
// computation, nothing is stored, so the next one is called.
//
// A concurrent [Map.Clear] is an exception. Clear doesn't wait for
// a valueFn that is already running, so a LoadOrCompute call made
// after the Clear may run its function at the same time.
//
// To return an error from valueFn, assign it to a variable declared
// outside of the function and cancel the computation:
//
//	var err error
//	re, _ := m.LoadOrCompute(pattern, func() (*regexp.Regexp, bool) {
//		var re *regexp.Regexp
//		re, err = regexp.Compile(pattern)
//		return re, err != nil
//	})
//	if err != nil {
//		return err // nothing was stored
//	}
//
// This call locks a hash table bucket while the compute function
// is executed. It means that modifications on other entries in
// the bucket will be blocked until the valueFn executes. Consider
// this when the function includes long-running operations. For
// such operations, store a placeholder that is cheap to create,
// like a pointer to a struct with a sync.Once and the result,
// and run the operation after LoadOrCompute returns.
//
// valueFn must not modify the map, including calls to [Map.Clear],
// or iterate it with [Map.Range], [Map.All] or [ToPlainMap], and it
// must not wait for another goroutine that does. Such calls may wait
// for the locked bucket, directly or through a concurrent resize
// that waits for it, and deadlock. Reads that don't lock buckets,
// such as [Map.Load], [Map.RangeRelaxed], [Map.AllRelaxed] and
// [Map.Size], are safe.
func (m *Map[K, V]) LoadOrCompute(
	key K,
	valueFn func() (newValue V, cancel bool),
) (value V, loaded bool) {
	table := m.table.Load()
	var hash uint64
	if m.intKey {
		hash = hashUint64(table.intSeed, toUint64(key))
	} else {
		hash = maphash.Comparable(table.seed, key)
	}
	h1 := h1(hash)
	h2w := broadcast(h2(hash))
	bidx := uint64(len(table.buckets)-1) & h1
	b := &table.buckets[bidx]
	for {
		metaw := atomic.LoadUint64(&b.meta)
		markedw := markZeroBytes(metaw^h2w) & metaMask
		for markedw != 0 {
			idx := firstMarkedByteIndex(markedw)
			eptr := atomic.LoadPointer(&b.entries[idx])
			if eptr != nil {
				e := (*entry[K, V])(eptr)
				if e.key == key {
					return e.value, true
				}
			}
			markedw &= markedw - 1
		}
		bptr := atomic.LoadPointer(&b.next)
		if bptr == nil {
			break
		}
		b = (*bucketPadded)(bptr)
	}
	var computed bool
	value, ok := m.doCompute(
		key,
		func(oldValue V, loaded bool) (V, ComputeOp) {
			if loaded {
				return oldValue, CancelOp
			}
			newValue, c := valueFn()
			if !c {
				computed = true
				return newValue, UpdateOp
			}
			return oldValue, CancelOp
		},
		table,
		hash,
	)
	return value, ok && !computed
}

// Compute either sets the computed new value for the key,
// deletes the value for the key, or does nothing, based on
// the returned [ComputeOp]. When the op returned by valueFn
// is [UpdateOp], the value is updated to the new value. If
// it is [DeleteOp], the entry is removed from the map
// altogether. And finally, if the op is [CancelOp] then the
// entry is left as-is. In other words, if it did not already
// exist, it is not created, and if it did exist, it is not
// updated. This is useful to synchronously execute some
// operation on the value without incurring the cost of
// updating the map every time. The ok result indicates
// whether the entry is present in the map after the compute
// operation. The actual result contains the value of the map
// if a corresponding entry is present. Otherwise, it contains
// the value deleted by this call or, if there was nothing to
// delete, the zero value. valueFn is called exactly once.
//
// For example, the following call increments a counter stored
// under the key, starting from zero if the key is not present:
//
//	m.Compute(key, func(oldValue int, loaded bool) (int, xsync.ComputeOp) {
//		return oldValue + 1, xsync.UpdateOp
//	})
//
// And this one is a compare-and-swap that never creates an entry:
//
//	swapped := false
//	m.Compute(key, func(oldValue State, loaded bool) (State, xsync.ComputeOp) {
//		if !loaded || oldValue != from {
//			return oldValue, xsync.CancelOp
//		}
//		swapped = true
//		return to, xsync.UpdateOp
//	})
//
// This call locks a hash table bucket while the compute function
// is executed. It means that modifications on other entries in
// the bucket will be blocked until the valueFn executes. Consider
// this when the function includes long-running operations.
//
// valueFn must not modify the map, including calls to [Map.Clear],
// or iterate it with [Map.Range], [Map.All] or [ToPlainMap], and it
// must not wait for another goroutine that does. Such calls may wait
// for the locked bucket, directly or through a concurrent resize
// that waits for it, and deadlock. Reads that don't lock buckets,
// such as [Map.Load], [Map.RangeRelaxed], [Map.AllRelaxed] and
// [Map.Size], are safe.
func (m *Map[K, V]) Compute(
	key K,
	valueFn func(oldValue V, loaded bool) (newValue V, op ComputeOp),
) (actual V, ok bool) {
	return m.doCompute(key, valueFn, nil, 0)
}

// LoadAndDelete deletes the value for a key, returning the previous
// value if any. The loaded result reports whether the key was
// present.
func (m *Map[K, V]) LoadAndDelete(key K) (value V, loaded bool) {
	return m.doComputeUnsafe(
		key,
		func(value V, loaded bool) (V, ComputeOp) {
			return value, DeleteOp
		},
		loadAndDeleteOp,
	)
}

// Delete deletes the value for a key.
func (m *Map[K, V]) Delete(key K) {
	m.LoadAndDelete(key)
}

// doCompute executes a user-supplied valueFn under the bucket lock,
// releasing the lock if valueFn panics or calls runtime.Goexit.
// If table is non-nil, the first attempt reuses table and hash instead
// of reloading the table and rehashing key.
// Used by Compute and LoadOrCompute.
func (m *Map[K, V]) doCompute(
	key K,
	valueFn func(oldValue V, loaded bool) (V, ComputeOp),
	table *mapTable[K, V],
	hash uint64,
) (V, bool) {
	var lockedMu *sync.Mutex
	defer func() {
		if lockedMu != nil {
			lockedMu.Unlock()
		}
	}()
	for {
	compute_attempt:
		var (
			emptyb   *bucketPadded
			emptyidx int
		)
		if table == nil {
			table = m.table.Load()
			if m.intKey {
				hash = hashUint64(table.intSeed, toUint64(key))
			} else {
				hash = maphash.Comparable(table.seed, key)
			}
		}
		tableLen := len(table.buckets)
		h1 := h1(hash)
		h2 := h2(hash)
		h2w := broadcast(h2)
		bidx := uint64(tableLen-1) & h1
		rootb := &table.buckets[bidx]

		rootb.mu.Lock()
		// The following two checks must go in reverse to what's
		// in the resize method.
		if seq := resizeSeq(m.resizeCtl.Load()); seq&1 == 1 {
			// Resize is in progress. Help with the transfer, then go for another attempt.
			rootb.mu.Unlock()
			m.helpResize(seq)
			table = nil
			goto compute_attempt
		}
		if m.newerTableExists(table) {
			// Someone resized the table. Go for another attempt.
			rootb.mu.Unlock()
			table = nil
			goto compute_attempt
		}
		b := rootb
		for {
			metaw := b.meta
			markedw := markZeroBytes(metaw^h2w) & metaMask
			for markedw != 0 {
				idx := firstMarkedByteIndex(markedw)
				eptr := b.entries[idx]
				if eptr != nil {
					e := (*entry[K, V])(eptr)
					if e.key == key {
						// In-place update/delete.
						oldv := e.value
						lockedMu = &rootb.mu
						newv, op := valueFn(oldv, true)
						lockedMu = nil
						switch op {
						case DeleteOp:
							// Deletion.
							// First we update the hash, then the entry.
							newmetaw := setByte(metaw, 0, idx)
							atomic.StoreUint64(&b.meta, newmetaw)
							atomic.StorePointer(&b.entries[idx], nil)
							rootb.mu.Unlock()
							table.addSize(bidx, -1)
							// Might need to shrink the table if we left bucket empty.
							if newmetaw == 0 {
								m.resize(table, mapShrinkHint)
							}
							return oldv, false
						case UpdateOp:
							newe := new(entry[K, V])
							newe.key = key
							newe.value = newv
							atomic.StorePointer(&b.entries[idx], unsafe.Pointer(newe))
						case CancelOp:
							newv = oldv
						}
						rootb.mu.Unlock()
						return newv, true
					}
				}
				markedw &= markedw - 1
			}
			if emptyb == nil {
				// Search for empty entries (up to 5 per bucket).
				emptyw := ^metaw & occupiedMetaMasked
				if emptyw != 0 {
					idx := firstMarkedByteIndex(emptyw)
					emptyb = b
					emptyidx = idx
				}
			}
			if b.next == nil {
				if emptyb == nil {
					growThreshold := float64(tableLen) * entriesPerMapBucket * mapLoadFactor
					if table.sumSize() > int64(growThreshold) {
						// Need to grow the table. Then go for another attempt.
						rootb.mu.Unlock()
						m.resize(table, mapGrowHint)
						table = nil
						goto compute_attempt
					}
				}
				var zeroV V
				lockedMu = &rootb.mu
				newValue, op := valueFn(zeroV, false)
				lockedMu = nil
				switch op {
				case DeleteOp, CancelOp:
					rootb.mu.Unlock()
					return zeroV, false
				default:
					newe := new(entry[K, V])
					newe.key = key
					newe.value = newValue
					if emptyb != nil {
						// Insertion into an existing bucket.
						// First we update meta, then the entry.
						atomic.StoreUint64(&emptyb.meta, setByte(emptyb.meta, h2, emptyidx))
						atomic.StorePointer(&emptyb.entries[emptyidx], unsafe.Pointer(newe))
					} else {
						// Insertion into a new bucket.
						newb := new(bucketPadded)
						newb.meta = setByte(0, h2, 0)
						newb.entries[0] = unsafe.Pointer(newe)
						atomic.StorePointer(&b.next, unsafe.Pointer(newb))
					}
					rootb.mu.Unlock()
					table.addSize(bidx, 1)
					return newValue, true
				}
			}
			b = (*bucketPadded)(b.next)
		}
	}
}

// doComputeUnsafe is a defer-free variant of doCompute for internal
// callbacks (LoadOrStore, LoadAndStore, LoadAndDelete) that cannot
// panic or call runtime.Goexit.
func (m *Map[K, V]) doComputeUnsafe(
	key K,
	valueFn func(oldValue V, loaded bool) (V, ComputeOp),
	loadOp loadOp,
) (V, bool) {
	for {
	compute_attempt:
		var (
			emptyb   *bucketPadded
			emptyidx int
		)
		table := m.table.Load()
		tableLen := len(table.buckets)
		var hash uint64
		if m.intKey {
			hash = hashUint64(table.intSeed, toUint64(key))
		} else {
			hash = maphash.Comparable(table.seed, key)
		}
		h1 := h1(hash)
		h2 := h2(hash)
		h2w := broadcast(h2)
		bidx := uint64(tableLen-1) & h1
		rootb := &table.buckets[bidx]

		if loadOp != noLoadOp {
			b := rootb
		load:
			for {
				metaw := atomic.LoadUint64(&b.meta)
				markedw := markZeroBytes(metaw^h2w) & metaMask
				for markedw != 0 {
					idx := firstMarkedByteIndex(markedw)
					eptr := atomic.LoadPointer(&b.entries[idx])
					if eptr != nil {
						e := (*entry[K, V])(eptr)
						if e.key == key {
							if loadOp == loadOrStoreOp {
								return e.value, true
							}
							break load
						}
					}
					markedw &= markedw - 1
				}
				bptr := atomic.LoadPointer(&b.next)
				if bptr == nil {
					if loadOp == loadAndDeleteOp {
						return *new(V), false
					}
					break load
				}
				b = (*bucketPadded)(bptr)
			}
		}

		rootb.mu.Lock()
		// The following two checks must go in reverse to what's
		// in the resize method.
		if seq := resizeSeq(m.resizeCtl.Load()); seq&1 == 1 {
			// Resize is in progress. Help with the transfer, then go for another attempt.
			rootb.mu.Unlock()
			m.helpResize(seq)
			goto compute_attempt
		}
		if m.newerTableExists(table) {
			// Someone resized the table. Go for another attempt.
			rootb.mu.Unlock()
			goto compute_attempt
		}
		b := rootb
		for {
			metaw := b.meta
			markedw := markZeroBytes(metaw^h2w) & metaMask
			for markedw != 0 {
				idx := firstMarkedByteIndex(markedw)
				eptr := b.entries[idx]
				if eptr != nil {
					e := (*entry[K, V])(eptr)
					if e.key == key {
						// In-place update/delete.
						oldv := e.value
						newv, op := valueFn(oldv, true)
						switch op {
						case DeleteOp:
							// Deletion.
							// First we update the hash, then the entry.
							newmetaw := setByte(metaw, 0, idx)
							atomic.StoreUint64(&b.meta, newmetaw)
							atomic.StorePointer(&b.entries[idx], nil)
							rootb.mu.Unlock()
							table.addSize(bidx, -1)
							// Might need to shrink the table if we left bucket empty.
							if newmetaw == 0 {
								m.resize(table, mapShrinkHint)
							}
							return oldv, true
						case UpdateOp:
							newe := new(entry[K, V])
							newe.key = key
							newe.value = newv
							atomic.StorePointer(&b.entries[idx], unsafe.Pointer(newe))
						}
						rootb.mu.Unlock()
						// LoadOrStore and LoadAndStore expect the old value to be returned.
						return oldv, true
					}
				}
				markedw &= markedw - 1
			}
			if emptyb == nil {
				// Search for empty entries (up to 5 per bucket).
				emptyw := ^metaw & occupiedMetaMasked
				if emptyw != 0 {
					idx := firstMarkedByteIndex(emptyw)
					emptyb = b
					emptyidx = idx
				}
			}
			if b.next == nil {
				if emptyb == nil {
					growThreshold := float64(tableLen) * entriesPerMapBucket * mapLoadFactor
					if table.sumSize() > int64(growThreshold) {
						// Need to grow the table. Then go for another attempt.
						rootb.mu.Unlock()
						m.resize(table, mapGrowHint)
						goto compute_attempt
					}
				}
				var zeroV V
				newValue, op := valueFn(zeroV, false)
				switch op {
				case DeleteOp, CancelOp:
					rootb.mu.Unlock()
					return zeroV, false
				default:
					newe := new(entry[K, V])
					newe.key = key
					newe.value = newValue
					if emptyb != nil {
						// Insertion into an existing bucket.
						// First we update meta, then the entry.
						atomic.StoreUint64(&emptyb.meta, setByte(emptyb.meta, h2, emptyidx))
						atomic.StorePointer(&emptyb.entries[emptyidx], unsafe.Pointer(newe))
					} else {
						// Insertion into a new bucket.
						newb := new(bucketPadded)
						newb.meta = setByte(0, h2, 0)
						newb.entries[0] = unsafe.Pointer(newe)
						atomic.StorePointer(&b.next, unsafe.Pointer(newb))
					}
					rootb.mu.Unlock()
					table.addSize(bidx, 1)
					return newValue, false
				}
			}
			b = (*bucketPadded)(b.next)
		}
	}
}

func (m *Map[K, V]) newerTableExists(table *mapTable[K, V]) bool {
	return table != m.table.Load()
}

func resizeSeq(ctl uint64) uint64 {
	return ctl >> 5
}

func resizeHelpers(ctl uint64) uint64 {
	return ctl & maxResizeHelpersLimit
}

func resizeCtl(seq uint64, helpers uint64) uint64 {
	return (seq << 5) | (helpers & maxResizeHelpersLimit)
}

// waitForResize blocks until the resize with the given seq ends. It doesn't
// wait for the resizes that start after it: the caller retries its operation,
// so it helps with those instead of sleeping through them.
func (m *Map[K, V]) waitForResize(seq uint64) {
	m.resizeMu.Lock()
	for resizeSeq(m.resizeCtl.Load()) == seq {
		m.waitOnResizeCond()
	}
	m.resizeMu.Unlock()
}

// waitOnResizeCond sleeps until the next Broadcast on resizeCond.
// The caller must hold resizeMu.
func (m *Map[K, V]) waitOnResizeCond() {
	m.resizeWaiters++
	m.resizeCond.Wait()
	m.resizeWaiters--
}

// resize grows, shrinks or clears the current table, depending on hint.
// A shrink is skipped if it isn't needed (grow-only map, table at its minimum
// length, or table not sparse enough), checking knownTable first and then the
// current table. A grow is skipped if the current table is no longer knownTable,
// because another resize may have replaced it since the caller checked it
// against the grow threshold. This is checked before and after starting the
// resize. The caller then checks the current table again.
//
// resize returns true if it did the resize or skipped an unneeded grow or shrink.
// It returns false if another resize was already running or started concurrently.
// In that case, it may help with that resize and wait for it to end, but it may also
// return while that resize is still running. Callers that need their own resize
// must call it again.
func (m *Map[K, V]) resize(knownTable *mapTable[K, V], hint mapResizeHint) bool {
	knownTableLen := len(knownTable.buckets)
	switch hint {
	case mapGrowHint:
		// Fast path for stale grow attempts. Skipping them here means that
		// they don't start a resize, which would make writers wait for it
		// and other resizes fail to start.
		if m.table.Load() != knownTable {
			return true
		}
	case mapShrinkHint:
		// Fast path for shrink attempts.
		if m.growOnly ||
			m.minTableLen == knownTableLen ||
			knownTable.sumSize() > int64((knownTableLen*entriesPerMapBucket)/mapShrinkFraction) {
			return true
		}
	}
	return m.resizeSlow(knownTable, hint)
}

// resizeSlow is the slow path of resize: it starts a resize and, unless the
// grow or shrink turns out to be unneeded, does it. It doesn't depend on the
// fast path checks of resize, because the table may change right after them.
func (m *Map[K, V]) resizeSlow(knownTable *mapTable[K, V], hint mapResizeHint) bool {
	seq := resizeSeq(m.resizeCtl.Load())
	if seq&1 == 1 || !m.resizeCtl.CompareAndSwap(resizeCtl(seq, 0), resizeCtl(seq+1, 0)) {
		m.helpResize(seq)
		return false
	}
	var newTable *mapTable[K, V]
	table := m.table.Load()
	tableLen := len(table.buckets)
	switch hint {
	case mapGrowHint:
		if table != knownTable {
			// Another resize replaced the table after the caller saw it
			// as overloaded, and after the fast path check in resize.
			// Give up and let the caller check the new one.
			m.cancelResize(seq)
			return true
		}
		// Grow the table with factor of 2.
		// We must keep the same table seed here to keep the same hash codes
		// allowing us to avoid locking destination buckets when resizing.
		m.totalGrowths.Add(1)
		newTable = newMapTable[K, V](tableLen<<1, table.seed)
	case mapShrinkHint:
		shrinkThreshold := int64((tableLen * entriesPerMapBucket) / mapShrinkFraction)
		if tableLen > m.minTableLen && table.sumSize() <= shrinkThreshold {
			// Shrink the table with factor of 2.
			// Analogous to growth, we must preserve the seed to ensure stable
			// hash mapping, enabling lock-free writes to destination buckets.
			m.totalShrinks.Add(1)
			newTable = newMapTable[K, V](tableLen>>1, table.seed)
		} else {
			// No need to shrink. Give up.
			m.cancelResize(seq)
			return true
		}
	case mapClearHint:
		newTable = newMapTable[K, V](m.minTableLen, maphash.MakeSeed())
	default:
		panic(fmt.Sprintf("unexpected resize hint: %d", hint))
	}

	// Copy the data only if we're not clearing the map.
	if hint != mapClearHint {
		m.publishNextTable(newTable)
		// Copy the buckets.
		m.transfer(table, newTable)
	}

	wokeWaiters := m.endResize(seq, newTable)
	if wokeWaiters && hint == mapClearHint {
		// Give the woken goroutines a chance to run. They need much longer
		// to get back to their operations than this goroutine needs to
		// start another clear, so without the yield a Clear loop keeps
		// sending them back to sleep before they complete anything.
		// Grows and shrinks can't follow each other that closely.
		// The yield is skipped when nobody waited: it would only cost
		// the caller its time slice.
		runtime.Gosched()
	}
	return true
}

// endResize replaces the current table with newTable and ends the resize
// started by the CAS from seq to seq+1, waking up all waiters. It reports
// whether there were any.
func (m *Map[K, V]) endResize(seq uint64, newTable *mapTable[K, V]) (wokeWaiters bool) {
	// We're about to publish the new table, but before that
	// we must wait for all helpers to finish.
	for resizeHelpers(m.resizeCtl.Load()) != 0 {
		runtime.Gosched()
	}
	m.table.Store(newTable)
	m.nextTable.Store(nil)
	ctl := resizeCtl(seq+1, 0)
	newCtl := resizeCtl(seq+2, 0)
	// Increment the sequence number and wake up all waiters.
	m.resizeMu.Lock()
	// There may be slowpoke helpers who have just incremented
	// the helper counter. This CAS loop makes sure to wait
	// for them to back off.
	for !m.resizeCtl.CompareAndSwap(ctl, newCtl) {
		runtime.Gosched()
	}
	wokeWaiters = m.resizeWaiters > 0
	m.resizeCond.Broadcast()
	m.resizeMu.Unlock()
	return wokeWaiters
}

// publishNextTable sets up the cooperative transfer to newTable and wakes up
// the goroutines waiting in helpResize, so that they help with the transfer.
func (m *Map[K, V]) publishNextTable(newTable *mapTable[K, V]) {
	// Next table must be published as the last step.
	m.resizeIdx.Store(0)
	m.nextTable.Store(newTable)
	m.resizeMu.Lock()
	m.resizeCond.Broadcast()
	m.resizeMu.Unlock()
}

// cancelResize ends the resize started by the CAS from seq to seq+1
// without replacing the table, and wakes up all waiters.
// It must be called before publishNextTable: helpers register only
// once a next table is published, so a plain store can't overwrite
// a helper count here.
func (m *Map[K, V]) cancelResize(seq uint64) {
	m.resizeMu.Lock()
	m.resizeCtl.Store(resizeCtl(seq+2, 0))
	m.resizeCond.Broadcast()
	m.resizeMu.Unlock()
}

// waitForNextTable blocks until the resize with the given seq publishes its
// next table or ends.
func (m *Map[K, V]) waitForNextTable(seq uint64) {
	m.resizeMu.Lock()
	for resizeSeq(m.resizeCtl.Load()) == seq {
		nextTable := m.nextTable.Load()
		if nextTable != nil && nextTable != m.table.Load() {
			break
		}
		m.waitOnResizeCond()
	}
	m.resizeMu.Unlock()
}

func (m *Map[K, V]) helpResize(seq uint64) {
	for {
		table := m.table.Load()
		nextTable := m.nextTable.Load()
		if resizeSeq(m.resizeCtl.Load()) == seq {
			if nextTable == nil || nextTable == table {
				// The main resize goroutine hasn't published the next table
				// yet, or is about to finish. A clear never publishes one.
				// Sleep instead of spinning: the next table may take long
				// to allocate, and a clear takes as long as that.
				m.waitForNextTable(seq)
				continue
			}
			// The resize is still in-progress, so let's try registering
			// as a helper.
			for {
				ctl := m.resizeCtl.Load()
				if resizeSeq(ctl) != seq || resizeHelpers(ctl) >= uint64(maxResizeHelpers) {
					// The resize has ended or there are too many helpers.
					break
				}
				if m.resizeCtl.CompareAndSwap(ctl, ctl+1) {
					// Yay, we're a resize helper!
					m.transfer(table, nextTable)
					// Don't forget to unregister as a helper.
					m.resizeCtl.Add(^uint64(0))
					break
				}
			}
			m.waitForResize(seq)
		}
		break
	}
}

func (m *Map[K, V]) transfer(table, newTable *mapTable[K, V]) {
	tableLen := len(table.buckets)
	newTableLen := len(newTable.buckets)
	// Determines the concurrent task range for destination buckets.
	// We iterate based on these properties to avoid locking destination
	// buckets:
	// - Grow (Pow2):   baseLen == tableLen
	//   Entries from source bucket i move to dest buckets i and i+baseLen
	// - Shrink (Pow2): baseLen == newTableLen
	//   Entries from source buckets i and i+baseLen move to dest bucket i
	// By iterating 0..baseLen and processing all possible source buckets
	// (srcIdx += baseLen) in the inner loop, a single goroutine exclusively
	// owns the write operations for its assigned destination buckets.
	baseLen := min(tableLen, newTableLen)
	stride := max((baseLen>>3)/int(maxResizeHelpers), minResizeTransferStride)
	for {
		// Claim work by incrementing resizeIdx.
		nextIdx := m.resizeIdx.Add(int64(stride))
		start := max(0, int(nextIdx)-stride)
		if start >= baseLen {
			break
		}
		end := min(int(nextIdx), baseLen)
		// Transfer buckets in this range.
		total := 0
		for i := start; i < end; i++ {
			// Visit all source buckets that map to this destination bucket.
			// When growing, runs once. When shrinking, runs twice.
			for srcIdx := i; srcIdx < tableLen; srcIdx += baseLen {
				total += transferBucketUnsafe(&table.buckets[srcIdx], newTable, m.intKey)
			}
		}
		// The exact counter stripe doesn't matter here, so pick up the one
		// that corresponds to the start value to avoid contention.
		newTable.addSize(uint64(start), total)
	}
}

// Doesn't acquire dest bucket lock.
func transferBucketUnsafe[K comparable, V any](
	b *bucketPadded,
	destTable *mapTable[K, V],
	intKey bool,
) (copied int) {
	rootb := b
	rootb.mu.Lock()
	for {
		for i := range entriesPerMapBucket {
			if eptr := b.entries[i]; eptr != nil {
				e := (*entry[K, V])(eptr)
				var hash uint64
				if intKey {
					hash = hashUint64(destTable.intSeed, toUint64(e.key))
				} else {
					hash = maphash.Comparable(destTable.seed, e.key)
				}
				bidx := uint64(len(destTable.buckets)-1) & h1(hash)
				destb := &destTable.buckets[bidx]
				appendToBucket(h2(hash), e, destb)
				copied++
			}
		}
		if b.next == nil {
			rootb.mu.Unlock()
			return
		}
		b = (*bucketPadded)(b.next)
	}
}

// Range calls f sequentially for each key and value present in the
// map. If f returns false, range stops the iteration.
//
// Range does not necessarily correspond to any consistent snapshot
// of the Map's contents: no key will be visited more than once, but
// if the value for any key is stored or deleted concurrently, Range
// may reflect any mapping for that key from any point during the
// Range call.
//
// It is safe to modify the map while iterating it, including entry
// creation, modification and deletion. However, the concurrent
// modification rule apply, i.e. the changes may be not reflected
// in the subsequently iterated entries. The map may be modified
// from f as well: f is called with no locks held.
//
// To delete the entries that match a condition, consider using
// [Map.DeleteMatching], which checks and deletes each entry
// atomically.
//
// For a faster, lock-free alternative with relaxed consistency
// guarantees, see [Map.RangeRelaxed].
func (m *Map[K, V]) Range(f func(key K, value V) bool) {
	// Pre-allocate array big enough to fit entries for most hash tables.
	bentries := make([]*entry[K, V], 0, 16*entriesPerMapBucket)
	table := m.table.Load()
	for i := range table.buckets {
		rootb := &table.buckets[i]
		b := rootb
		// Prevent concurrent modifications and copy all entries into
		// the intermediate slice.
		rootb.mu.Lock()
		for {
			for i := range entriesPerMapBucket {
				if b.entries[i] != nil {
					bentries = append(bentries, (*entry[K, V])(b.entries[i]))
				}
			}
			if b.next == nil {
				rootb.mu.Unlock()
				break
			}
			b = (*bucketPadded)(b.next)
		}
		// Call the function for all copied entries.
		for j, e := range bentries {
			if !f(e.key, e.value) {
				return
			}
			// Remove the reference to avoid preventing the copied
			// entries from being GCed until this method finishes.
			bentries[j] = nil
		}
		bentries = bentries[:0]
	}
}

// All is similar to [Map.Range], but returns an [iter.Seq2], so is compatible with
// Go 1.23+ iterators. All of the same caveats and behaviour from [Map.Range] apply
// to All.
//
// For a faster, lock-free alternative with relaxed consistency
// guarantees, see [Map.AllRelaxed].
func (m *Map[K, V]) All() iter.Seq2[K, V] {
	return m.Range
}

// RangeRelaxed calls f sequentially for each key and value present
// in the map. If f returns false, range stops the iteration.
//
// RangeRelaxed is a faster, lock-free alternative to [Map.Range]. Unlike
// Range, it does not acquire bucket locks and does not allocate memory
// for entry snapshots. Instead, it reads entries directly using atomic
// loads.
//
// RangeRelaxed does not necessarily correspond to any consistent
// snapshot of the Map's contents: if the value for any key is stored
// or deleted concurrently, RangeRelaxed may reflect any mapping for
// that key from any point during the RangeRelaxed call. Unlike [Map.Range],
// the same key may be visited more than once if it is concurrently
// deleted and re-inserted during the iteration.
//
// It is safe to modify the map while iterating it, including entry
// creation, modification and deletion. However, the concurrent
// modification rule apply, i.e. the changes may be not reflected
// in the subsequently iterated entries.
//
// For stronger consistency guarantees where each key is visited at
// most once, see [Map.Range].
func (m *Map[K, V]) RangeRelaxed(f func(key K, value V) bool) {
	table := m.table.Load()
	for i := range table.buckets {
		b := &table.buckets[i]
		for {
			metaw := atomic.LoadUint64(&b.meta)
			markedw := metaw & occupiedMeta
			for markedw != 0 {
				idx := firstMarkedByteIndex(markedw)
				eptr := atomic.LoadPointer(&b.entries[idx])
				if eptr != nil {
					e := (*entry[K, V])(eptr)
					if !f(e.key, e.value) {
						return
					}
				}
				markedw &= markedw - 1
			}
			bptr := atomic.LoadPointer(&b.next)
			if bptr == nil {
				break
			}
			b = (*bucketPadded)(bptr)
		}
	}
}

// AllRelaxed is similar to [Map.RangeRelaxed], but returns an [iter.Seq2],
// so is compatible with Go 1.23+ iterators. All of the same caveats
// and behaviour from [Map.RangeRelaxed] apply to AllRelaxed.
//
// For stronger consistency guarantees where each key is visited at
// most once, see [Map.All].
func (m *Map[K, V]) AllRelaxed() iter.Seq2[K, V] {
	return m.RangeRelaxed
}

// DeleteMatching deletes all entries for which the delete return
// value of f is true. If the stop return value is true, the
// iteration stops immediately. The function returns the number
// of deleted entries.
//
// DeleteMatching does not necessarily correspond to any consistent
// snapshot of the Map's contents: if the value for any key is stored
// or deleted concurrently (including by a concurrent DeleteMatching
// call), DeleteMatching may reflect any mapping for that key from
// any point during the call. In particular, if the map is resized
// during the call (for example, due to concurrent modifications),
// the iteration restarts internally with the new table, which may
// result in calling f with the same key more than once.
//
// This call locks a hash table bucket for the duration of
// evaluating f for all entries in the bucket and performing
// deletions. It means that modifications on other entries in
// the bucket will be blocked until f executes. Consider this when
// the function includes long-running operations.
//
// f must not modify the map, including calls to [Map.Clear], or
// iterate it with [Map.Range], [Map.All] or [ToPlainMap], and it
// must not wait for another goroutine that does. Such calls may
// wait for the locked bucket, directly or through a concurrent
// resize that waits for it, and deadlock. Reads that don't lock
// buckets, such as [Map.Load], [Map.RangeRelaxed], [Map.AllRelaxed]
// and [Map.Size], are safe.
func (m *Map[K, V]) DeleteMatching(f func(key K, value V) (delete, stop bool)) int {
	var totalDeleted int
	var anyBucketEmptied bool
	var (
		table         *mapTable[K, V]
		lockedMu      *sync.Mutex
		lockedBidx    uint64
		bucketDeleted int
	)
	defer func() {
		if lockedMu != nil {
			lockedMu.Unlock()
			if bucketDeleted > 0 {
				table.addSize(lockedBidx, -bucketDeleted)
			}
		}
	}()
delete_loop_attempt:
	table = m.table.Load()
	for bidx := range table.buckets {
		rootb := &table.buckets[bidx]
		rootb.mu.Lock()
		// The following two checks must go in reverse to what's
		// in the resize method.
		if seq := resizeSeq(m.resizeCtl.Load()); seq&1 == 1 {
			// Resize is in progress. Help with the transfer, then go for another attempt.
			rootb.mu.Unlock()
			m.helpResize(seq)
			goto delete_loop_attempt
		}
		if m.newerTableExists(table) {
			// Someone resized the table. Go for another attempt.
			rootb.mu.Unlock()
			goto delete_loop_attempt
		}

		lockedBidx = uint64(bidx)
		bucketDeleted = 0
		lockedMu = &rootb.mu
		b := rootb
		for {
			for i := range entriesPerMapBucket {
				eptr := b.entries[i]
				if eptr != nil {
					e := (*entry[K, V])(eptr)
					del, stop := f(e.key, e.value)
					if del {
						// Deletion.
						// First we update the meta, then the entry.
						newmetaw := setByte(b.meta, 0, i)
						atomic.StoreUint64(&b.meta, newmetaw)
						atomic.StorePointer(&b.entries[i], nil)
						bucketDeleted++
						if newmetaw == 0 {
							anyBucketEmptied = true
						}
					}
					if stop {
						lockedMu = nil
						rootb.mu.Unlock()
						totalDeleted += bucketDeleted
						if bucketDeleted > 0 {
							table.addSize(uint64(bidx), -bucketDeleted)
						}
						if anyBucketEmptied {
							m.resize(table, mapShrinkHint)
						}
						return totalDeleted
					}
				}
			}
			if b.next == nil {
				break
			}
			b = (*bucketPadded)(b.next)
		}
		lockedMu = nil
		rootb.mu.Unlock()
		if bucketDeleted > 0 {
			totalDeleted += bucketDeleted
			table.addSize(uint64(bidx), -bucketDeleted)
		}
	}
	if anyBucketEmptied {
		m.resize(table, mapShrinkHint)
	}
	return totalDeleted
}

// Clear deletes all keys and values currently stored in the map.
func (m *Map[K, V]) Clear() {
	// If another resize is running, resize returns false without clearing.
	// A grow or shrink copies all entries to the new table, so we must try again.
	for !m.resize(m.table.Load(), mapClearHint) {
		runtime.Gosched()
	}
}

// Size returns current size of the map.
//
// Size doesn't iterate over the map, so its cost doesn't depend on
// the number of entries. When the map is modified concurrently, the
// result is an estimate that may not account for the modifications
// in progress.
func (m *Map[K, V]) Size() int {
	return int(m.table.Load().sumSize())
}

// It is safe to use plain stores here because the destination bucket must be
// either locked or exclusively written to by the helper during resize.
func appendToBucket[K comparable, V any](h2 uint8, e *entry[K, V], b *bucketPadded) {
	for {
		for i := range entriesPerMapBucket {
			if b.entries[i] == nil {
				b.meta = setByte(b.meta, h2, i)
				b.entries[i] = unsafe.Pointer(e)
				return
			}
		}
		if b.next == nil {
			newb := new(bucketPadded)
			newb.meta = setByte(0, h2, 0)
			newb.entries[0] = unsafe.Pointer(e)
			b.next = unsafe.Pointer(newb)
			return
		}
		b = (*bucketPadded)(b.next)
	}
}

func (table *mapTable[K, V]) addSize(bucketIdx uint64, delta int) {
	cidx := bucketIdx & uint64(len(table.size)-1)
	atomic.AddInt64(&table.size[cidx].c, int64(delta))
}

func (table *mapTable[K, V]) sumSize() int64 {
	sum := int64(0)
	for i := range table.size {
		sum += atomic.LoadInt64(&table.size[i].c)
	}
	return sum
}

func h1(h uint64) uint64 {
	return h >> 7
}

func h2(h uint64) uint8 {
	return 0x80 | uint8(h&0x7f)
}

// MapStats is Map statistics.
//
// Warning: map statistics are intended to be used for diagnostic
// purposes, not for production code. This means that breaking changes
// may be introduced into this struct even between minor releases.
type MapStats struct {
	// RootBuckets is the number of root buckets in the hash table.
	// Each bucket holds a few entries.
	RootBuckets int
	// TotalBuckets is the total number of buckets in the hash table,
	// including root and their chained buckets. Each bucket holds
	// a few entries.
	TotalBuckets int
	// EmptyBuckets is the number of buckets that hold no entries.
	EmptyBuckets int
	// Capacity is the Map capacity, i.e. the total number of
	// entries that all buckets can physically hold. This number
	// does not consider the load factor.
	Capacity int
	// Size is the exact number of entries stored in the map.
	Size int
	// Counter is the number of entries stored in the map according
	// to the internal atomic counter. In case of concurrent map
	// modifications this number may be different from Size.
	Counter int
	// CounterLen is the number of internal atomic counter stripes.
	// This number may grow with the map capacity to improve
	// multithreaded scalability.
	CounterLen int
	// MinEntries is the minimum number of entries per a chain of
	// buckets, i.e. a root bucket and its chained buckets.
	MinEntries int
	// MaxEntries is the maximum number of entries per a chain of
	// buckets, i.e. a root bucket and its chained buckets.
	MaxEntries int
	// TotalGrowths is the number of times the hash table grew.
	TotalGrowths int64
	// TotalShrinks is the number of times the hash table shrunk.
	TotalShrinks int64
}

// ToString returns string representation of map stats.
func (s *MapStats) ToString() string {
	var sb strings.Builder
	sb.WriteString("MapStats{\n")
	sb.WriteString(fmt.Sprintf("RootBuckets:  %d\n", s.RootBuckets))
	sb.WriteString(fmt.Sprintf("TotalBuckets: %d\n", s.TotalBuckets))
	sb.WriteString(fmt.Sprintf("EmptyBuckets: %d\n", s.EmptyBuckets))
	sb.WriteString(fmt.Sprintf("Capacity:     %d\n", s.Capacity))
	sb.WriteString(fmt.Sprintf("Size:         %d\n", s.Size))
	sb.WriteString(fmt.Sprintf("Counter:      %d\n", s.Counter))
	sb.WriteString(fmt.Sprintf("CounterLen:   %d\n", s.CounterLen))
	sb.WriteString(fmt.Sprintf("MinEntries:   %d\n", s.MinEntries))
	sb.WriteString(fmt.Sprintf("MaxEntries:   %d\n", s.MaxEntries))
	sb.WriteString(fmt.Sprintf("TotalGrowths: %d\n", s.TotalGrowths))
	sb.WriteString(fmt.Sprintf("TotalShrinks: %d\n", s.TotalShrinks))
	sb.WriteString("}\n")
	return sb.String()
}

// Stats returns statistics for the Map. Just like other map
// methods, this one is thread-safe. Yet it's an O(N) operation,
// so it should be used only for diagnostics or debugging purposes.
func (m *Map[K, V]) Stats() MapStats {
	stats := MapStats{
		TotalGrowths: m.totalGrowths.Load(),
		TotalShrinks: m.totalShrinks.Load(),
		MinEntries:   math.MaxInt32,
	}
	table := m.table.Load()
	stats.RootBuckets = len(table.buckets)
	stats.Counter = int(table.sumSize())
	stats.CounterLen = len(table.size)
	for i := range table.buckets {
		nentries := 0
		b := &table.buckets[i]
		stats.TotalBuckets++
		for {
			nentriesLocal := 0
			stats.Capacity += entriesPerMapBucket
			for i := range entriesPerMapBucket {
				if atomic.LoadPointer(&b.entries[i]) != nil {
					stats.Size++
					nentriesLocal++
				}
			}
			nentries += nentriesLocal
			if nentriesLocal == 0 {
				stats.EmptyBuckets++
			}
			if b.next == nil {
				break
			}
			b = (*bucketPadded)(atomic.LoadPointer(&b.next))
			stats.TotalBuckets++
		}
		if nentries < stats.MinEntries {
			stats.MinEntries = nentries
		}
		if nentries > stats.MaxEntries {
			stats.MaxEntries = nentries
		}
	}
	return stats
}
