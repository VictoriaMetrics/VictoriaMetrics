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
	// labelToIdx maps prompb.Label to *labelEntry
	labelToIdx sync.Map

	// entries is the number of entries in labelToIdx
	entries atomic.Uint64

	// idxToLabel maps idx to prompb.Label
	idxToLabel labelsMap

	// labelsSizeBytes is the size of labels stored in idxToLabel
	labelsSizeBytes atomic.Uint64

	// cleanupLock protects Cleanup call
	cleanupLock sync.Mutex
}

// label entry states.
//
// Cleanup changes labelUsed to labelIdle, and drops labelIdle entries;
// Compress changes labelIdle back to labelUsed.
const (
	labelUsed uint32 = iota
	labelIdle
	labelDropped
)

type labelEntry struct {
	idx   uint64
	state atomic.Uint32
}

// use marks e as used and returns true, or returns false if e has been dropped
func (e *labelEntry) use() bool {
	for {
		switch e.state.Load() {
		case labelUsed:
			return true
		case labelIdle:
			// the CAS fails only if Cleanup drops e or a concurrent Compress marks it as used, so check the state again.
			if e.state.CompareAndSwap(labelIdle, labelUsed) {
				return true
			}
		default:
			return false
		}
	}
}

// labelToIdxEntrySizeBytes is the approximate size of a single labelToIdx entry
const labelToIdxEntrySizeBytes = uint64(unsafe.Sizeof(prompb.Label{}) + unsafe.Sizeof(any(nil)) + unsafe.Sizeof(labelEntry{}))

// labelSizeBytes returns the approximate size of the label stored in idxToLabel
func labelSizeBytes(label prompb.Label) uint64 {
	return uint64(len(label.Name)+len(label.Value)) + uint64(unsafe.Sizeof(label)+unsafe.Sizeof(&label))
}

// SizeBytes returns the size of lc
func (lc *LabelsCompressor) SizeBytes() uint64 {
	return uint64(unsafe.Sizeof(*lc)) + lc.labelsSizeBytes.Load() + lc.entries.Load()*labelToIdxEntrySizeBytes
}

// ItemsCount returns the number of items in lc
func (lc *LabelsCompressor) ItemsCount() uint64 {
	return lc.idxToLabel.itemsCount.Load()
}

// Cleanup drops labels that haven't been used since the previous Cleanup call and frees their idxs.
// So a label is dropped at the second Cleanup call after its last use.
//
// The caller must stop using a compressed key before the second Cleanup call after the Compress call that created it,
// since the labels of the key may be dropped at that call.
//
// Stream aggregation ensures this by calling Cleanup once per -streamAggr.labelsCleanupWindow,
// which cannot be smaller than the lifetime of keys in aggregation and deduplication state.
//
// It is safe calling Cleanup concurrently with Compress and Decompress.
func (lc *LabelsCompressor) Cleanup() {
	lc.cleanupLock.Lock()
	defer lc.cleanupLock.Unlock()

	var idxs []uint64
	var sizeBytes uint64
	lc.labelToIdx.Range(func(k, v any) bool {
		e := v.(*labelEntry)
		if e.state.CompareAndSwap(labelUsed, labelIdle) {
			return true
		}
		// clean the label that hasn't been used since the previous Cleanup call
		if e.state.CompareAndSwap(labelIdle, labelDropped) {
			lc.deleteEntry(k.(prompb.Label), e)
			idxs = append(idxs, e.idx)
			sizeBytes += labelSizeBytes(k.(prompb.Label))
		}
		return true
	})

	// free idxs in batches, so concurrent Compress calls don't wait for long
	for len(idxs) > 0 {
		n := min(len(idxs), 4096)
		lc.idxToLabel.free(idxs[:n])
		idxs = idxs[n:]
	}
	lc.labelsSizeBytes.Add(^(sizeBytes - 1))
}

// deleteEntry deletes the dropped e from labelToIdx, unless it has been already deleted.
func (lc *LabelsCompressor) deleteEntry(label prompb.Label, e *labelEntry) {
	if lc.labelToIdx.CompareAndDelete(label, e) {
		lc.entries.Add(^uint64(0))
	}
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
		v, ok := lc.labelToIdx.Load(label)
		if !ok {
			v = lc.storeLabel(label)
		}
		e := v.(*labelEntry)
		if e.use() {
			return e.idx
		}
		// e has been dropped by concurrent Cleanup, since the label wasn't used for at least one cleanup window.
		// Delete it and store a new entry for the label in the next loop.
		lc.deleteEntry(label, e)
	}
}

// storeLabel stores a new entry for the label and returns it.
// If a concurrent goroutine has already stored an entry for the label, then the existing entry is returned.
func (lc *LabelsCompressor) storeLabel(label prompb.Label) any {
	labelCopy := cloneLabel(label)

	// must store idxToLabel entry before labelToIdx,
	// so it can be found by possible concurrent goroutines.
	e := &labelEntry{
		idx: lc.idxToLabel.Add(labelCopy),
	}
	v, loaded := lc.labelToIdx.LoadOrStore(labelCopy, e)
	if loaded {
		// label has been stored by a concurrent goroutine with different index,
		// use it for key consistency in aggrState,
		// and the e.idx is not needed and can be freed immediately
		lc.idxToLabel.free([]uint64{e.idx})
		return v
	}
	lc.entries.Add(1)
	lc.labelsSizeBytes.Add(labelSizeBytes(labelCopy))
	return v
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
	// It is replaced by moveMutableToReadOnlyLocked(), while free() clears items for unused idxs in place.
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
	defer lm.mutableLock.Unlock()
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
		// the label for idx is either in mutable or in readOnly, depending on whether it has been moved to readOnly.
		// It is safe to update readOnly in place, since nobody uses those idxs.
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
