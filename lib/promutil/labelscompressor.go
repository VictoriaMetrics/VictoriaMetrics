package promutil

import (
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/bytesutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/encoding"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/prompb"
)

// LabelsCompressor compresses []prompb.Label into short binary strings
type LabelsCompressor struct {
	// labels are stored in two generations curr and prev.
	// In each rotation call, prev is dropped, so the labels that weren't used
	// during the whole rotation window can be cleaned
	gens atomic.Pointer[labelToIdxGens]

	// idxToLabel is shared by all generations
	idxToLabel labelsMap

	// labelsSizeBytes is the size of labels stored in idxToLabel
	labelsSizeBytes atomic.Uint64

	// rotateLock protects RotateGen call
	rotateLock sync.Mutex
	// droppedIdxs contains idxs of labels removed from lookups by the previous RotateGen call.
	// They are freed by the next RotateGen call.
	//
	// It is protected by rotateLock.
	droppedIdxs []uint64
}

type labelToIdxGens struct {
	curr *labelToIdx
	prev *labelToIdx
}

type labelToIdx struct {
	m sync.Map

	// entries is the number of entries in m
	entries atomic.Uint64
}

// load returns idx for the given label
func (ll *labelToIdx) load(label prompb.Label) (uint64, bool) {
	v, ok := ll.m.Load(label)
	if !ok {
		return 0, false
	}
	return v.(uint64), true
}

// has returns true if ll maps the given label to the given idx
func (ll *labelToIdx) has(label prompb.Label, idx uint64) bool {
	v, ok := ll.load(label)
	return ok && v == idx
}

// loadOrStore stores idx for the given label if the label is missing
func (ll *labelToIdx) loadOrStore(label prompb.Label, idx uint64) uint64 {
	v, loaded := ll.m.LoadOrStore(label, idx)
	if !loaded {
		ll.entries.Add(1)
	}
	return v.(uint64)
}

// labelToIdxEntrySizeBytes is the approximate size of a single labelToIdx entry
const labelToIdxEntrySizeBytes = uint64(unsafe.Sizeof(prompb.Label{}) + unsafe.Sizeof(any(nil)) + unsafe.Sizeof(uint64(0)))

// labelSizeBytes returns the approximate size of the label stored in idxToLabel
func labelSizeBytes(label prompb.Label) uint64 {
	return uint64(len(label.Name)+len(label.Value)) + uint64(unsafe.Sizeof(label)+unsafe.Sizeof(&label))
}

// SizeBytes returns the size of lc
func (lc *LabelsCompressor) SizeBytes() uint64 {
	g := lc.loadGens()
	entries := g.curr.entries.Load() + g.prev.entries.Load()
	return uint64(unsafe.Sizeof(*lc)) + lc.labelsSizeBytes.Load() + entries*labelToIdxEntrySizeBytes
}

// ItemsCount returns the number of items in lc
func (lc *LabelsCompressor) ItemsCount() uint64 {
	return lc.idxToLabel.itemsCount.Load()
}

func (lc *LabelsCompressor) loadGens() *labelToIdxGens {
	if g := lc.gens.Load(); g != nil {
		return g
	}
	return lc.initGens()
}

func (lc *LabelsCompressor) initGens() *labelToIdxGens {
	g := &labelToIdxGens{
		curr: &labelToIdx{},
		prev: &labelToIdx{},
	}
	if lc.gens.CompareAndSwap(nil, g) {
		return g
	}
	return lc.gens.Load()
}

// RotateGen drops the prev, moves curr to prev, and starts a new curr generation.
//
// It is safe calling RotateGen concurrently with Compress and Decompress,
func (lc *LabelsCompressor) RotateGen() {
	lc.rotateLock.Lock()
	defer lc.rotateLock.Unlock()

	g := lc.loadGens()

	// free idxs of labels removed by the previous RotateGen call
	idxs := make([]uint64, 0, len(lc.droppedIdxs))
	var sizeBytes uint64
	for _, idx := range lc.droppedIdxs {
		label, ok := lc.idxToLabel.Load(idx)
		if !ok {
			logger.Panicf("BUG: missing label for the dropped idx=%d", idx)
		}
		// Compress calls running concurrently with the previous RotateGen call could
		// put label to the current generation after the droppedIdxs scan,
		// so we need double check here if it is still used
		if g.curr.has(label, idx) || g.prev.has(label, idx) {
			continue
		}
		idxs = append(idxs, idx)
		sizeBytes += labelSizeBytes(label)
	}
	// free idxs in batches, so concurrent Compress calls don't wait for long
	for len(idxs) > 0 {
		n := min(len(idxs), 4096)
		lc.idxToLabel.free(idxs[:n])
		idxs = idxs[n:]
	}
	lc.labelsSizeBytes.Add(^(sizeBytes - 1))

	// scan for labels that are in the prev but not in curr,
	// it means these labels haven't been seen since the previous RotateGen call,
	// their idxs will be freed at the next RotateGen call with a double check
	var droppedIdxs []uint64
	g.prev.m.Range(func(k, v any) bool {
		idx := v.(uint64)
		if !g.curr.has(k.(prompb.Label), idx) {
			droppedIdxs = append(droppedIdxs, idx)
		}
		return true
	})
	lc.droppedIdxs = droppedIdxs

	lc.gens.Store(&labelToIdxGens{
		curr: &labelToIdx{},
		prev: g.curr,
	})
}

// Compress compresses labels, appends the compressed labels to dst and returns the result.
//
// It is safe calling Compress from concurrent goroutines.
func (lc *LabelsCompressor) Compress(dst []byte, labels []prompb.Label) []byte {
	if len(labels) == 0 {
		// Fast path
		return append(dst, 0)
	}

	a := encoding.GetUint64s(len(labels) + 1)
	a.A[0] = uint64(len(labels))
	lc.compress(a.A[1:], labels)
	dst = encoding.MarshalVarUint64s(dst, a.A)
	encoding.PutUint64s(a)
	return dst
}

func (lc *LabelsCompressor) compress(dst []uint64, labels []prompb.Label) {
	if len(labels) == 0 {
		return
	}
	_ = dst[len(labels)-1]
	for i, label := range labels {
		dst[i] = lc.compressLabel(label)
	}
}

func (lc *LabelsCompressor) compressLabel(label prompb.Label) uint64 {
	for {
		g := lc.loadGens()

		idx, ok := g.curr.load(label)
		if !ok {
			if idx, ok = g.prev.load(label); ok {
				// label already exists in the prev, add it to curr
				labelCopy, found := lc.idxToLabel.Load(idx)
				if !found {
					logger.Panicf("BUG: missing label for idx=%d in prev idxToLabel", idx)
				}
				idx = g.curr.loadOrStore(labelCopy, idx)
			} else {
				// label is new, add it to the current generation with a new idx
				labelCopy := cloneLabel(label)

				// must store idxToLabel entry before labelToIdx,
				// so it can be found by possible concurrent goroutines.
				newIdx := lc.idxToLabel.Add(labelCopy)

				// label has been stored by a concurrent goroutine with different index,
				// use it for key consistency in aggrState.
				idx = g.curr.loadOrStore(labelCopy, newIdx)
				if idx == newIdx {
					lc.labelsSizeBytes.Add(labelSizeBytes(labelCopy))
				} else {
					// A concurrent goroutine has stored the label with another idx,
					// newIdx is not needed and can be freed immediately
					lc.idxToLabel.free([]uint64{newIdx})
				}
			}
		}

		// Return the idx only if g is still the current generation.
		// Otherwise RotateGen was called concurrently, so a concurrent goroutine using the new generation
		// could miss the label in g.curr and store it with another idx.
		if lc.gens.Load() == g {
			return idx
		}
	}
}

func cloneLabel(label prompb.Label) prompb.Label {
	// pre-allocate memory for label name and value
	n := len(label.Name) + len(label.Value)
	buf := make([]byte, 0, n)

	buf = append(buf, label.Name...)
	labelName := bytesutil.ToUnsafeString(buf)

	buf = append(buf, label.Value...)
	labelValue := bytesutil.ToUnsafeString(buf[len(labelName):])
	return prompb.Label{
		Name:  labelName,
		Value: labelValue,
	}
}

// Decompress decompresses src into []prompb.Label, appends it to dst and returns the result.
//
// It is safe calling Decompress from concurrent goroutines.
func (lc *LabelsCompressor) Decompress(dst []prompb.Label, src []byte) []prompb.Label {
	labelsLen, nSize := encoding.UnmarshalVarUint64(src)
	if nSize <= 0 {
		logger.Panicf("BUG: cannot unmarshal labels length from uvarint")
	}
	tail := src[nSize:]
	if labelsLen == 0 {
		// fast path - nothing to decode
		if len(tail) > 0 {
			logger.Panicf("BUG: unexpected non-empty tail left; len(tail)=%d; tail=%X", len(tail), tail)
		}
		return dst
	}

	a := encoding.GetUint64s(int(labelsLen))
	var err error
	tail, err = encoding.UnmarshalVarUint64s(a.A, tail)
	if err != nil {
		logger.Panicf("BUG: cannot unmarshal label indexes: %s", err)
	}
	if len(tail) > 0 {
		logger.Panicf("BUG: unexpected non-empty tail left: len(tail)=%d; tail=%X", len(tail), tail)
	}
	dst = lc.decompress(dst, a.A)
	encoding.PutUint64s(a)
	return dst
}

func (lc *LabelsCompressor) decompress(dst []prompb.Label, src []uint64) []prompb.Label {
	for _, idx := range src {
		label, ok := lc.idxToLabel.Load(idx)
		if !ok {
			logger.Panicf("BUG: missing label for idx=%d", idx)
		}
		dst = append(dst, label)
	}
	return dst
}

// labelsMap maps uint64 key to prompb.Label
//
// uint64 keys must be packed close to 0. Otherwise the labelsMap structure will consume too much memory.
type labelsMap struct {
	// readOnly is read without locks.
	// It is replaced by moveMutableToReadOnlyLocked, while free clears items for unused idxs in place.
	readOnly atomic.Pointer[[]*prompb.Label]

	mutableLock sync.Mutex
	mutable     map[uint64]*prompb.Label
	misses      uint64

	// nextIdx and freeIdxs are protected by mutableLock.
	nextIdx  uint64
	freeIdxs []uint64

	// itemsCount is the number of labels in lm.
	itemsCount atomic.Uint64
}

// Add stores label under a free idx and returns the idx.
//
// It is safe calling Add from concurrent goroutines.
func (lm *labelsMap) Add(label prompb.Label) uint64 {
	lm.mutableLock.Lock()
	var idx uint64
	if n := len(lm.freeIdxs); n > 0 {
		// Re-use the freed idx
		idx = lm.freeIdxs[n-1]
		lm.freeIdxs = lm.freeIdxs[:n-1]
	} else {
		lm.nextIdx++
		idx = lm.nextIdx
	}
	if lm.mutable == nil {
		lm.mutable = make(map[uint64]*prompb.Label)
	}
	lm.mutable[idx] = &label
	lm.mutableLock.Unlock()

	lm.itemsCount.Add(1)
	return idx
}

// free removes labels for the given idxs, so the idxs can be returned by Add again.
//
// The caller must ensure that the idxs are no longer used.
func (lm *labelsMap) free(idxs []uint64) {
	lm.mutableLock.Lock()
	defer lm.mutableLock.Unlock()

	var readOnly []*prompb.Label
	if p := lm.readOnly.Load(); p != nil {
		readOnly = *p
	}
	for _, idx := range idxs {
		// The label for idx is either in mutable or in readOnly, depending on whether it has been moved to readOnly.
		// It is safe to update readOnly in place, since nobody uses idxs.
		delete(lm.mutable, idx)
		if idx < uint64(len(readOnly)) {
			readOnly[idx] = nil
		}
	}
	lm.freeIdxs = append(lm.freeIdxs, idxs...)
	lm.itemsCount.Add(^uint64(len(idxs) - 1))
}

// Load returns the label for the given idx.
//
// Load returns false if lm doesn't contain label for the given idx.
//
// It is safe calling Load from concurrent goroutines.
//
// The performance of Load() scales linearly with CPU cores.
func (lm *labelsMap) Load(idx uint64) (prompb.Label, bool) {
	if pReadOnly := lm.readOnly.Load(); pReadOnly != nil && idx < uint64(len(*pReadOnly)) {
		if pLabel := (*pReadOnly)[idx]; pLabel != nil {
			// Fast path - the label for the given idx has been found in lm.readOnly.
			return *pLabel, true
		}
	}

	// Slow path - search in lm.mutable.
	return lm.loadSlow(idx)
}

func (lm *labelsMap) loadSlow(idx uint64) (prompb.Label, bool) {
	lm.mutableLock.Lock()

	// Try loading label from readOnly, since it could be updated while acquiring mutableLock.
	pReadOnly := lm.readOnly.Load()
	if pReadOnly != nil && idx < uint64(len(*pReadOnly)) {
		if pLabel := (*pReadOnly)[idx]; pLabel != nil {
			lm.mutableLock.Unlock()
			return *pLabel, true
		}
	}

	// The label for the idx wasn't found in readOnly. Search it in mutable.
	lm.misses++
	pLabel := lm.mutable[idx]
	if pReadOnly == nil || lm.misses > uint64(len(*pReadOnly)) {
		lm.moveMutableToReadOnlyLocked(pReadOnly)
		lm.misses = 0
	}
	lm.mutableLock.Unlock()

	if pLabel == nil {
		return prompb.Label{}, false
	}
	return *pLabel, true
}

func (lm *labelsMap) moveMutableToReadOnlyLocked(pReadOnly *[]*prompb.Label) {
	if len(lm.mutable) == 0 {
		// Nothing to move
		return
	}

	var labels []*prompb.Label
	if pReadOnly != nil {
		labels = append(labels, *pReadOnly...)
	}
	for idx, pLabel := range lm.mutable {
		if idx < uint64(len(labels)) {
			labels[idx] = pLabel
		} else {
			for idx > uint64(len(labels)) {
				labels = append(labels, nil)
			}
			labels = append(labels, pLabel)
		}
	}
	clear(lm.mutable)
	lm.readOnly.Store(&labels)
}
