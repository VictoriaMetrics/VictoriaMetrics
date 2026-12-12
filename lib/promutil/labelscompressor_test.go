package promutil

import (
	"fmt"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"unsafe"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/prompb"
)

func TestLabelsCompressorSerial(t *testing.T) {
	var lc LabelsCompressor

	f := func(labels []prompb.Label) {
		t.Helper()

		sExpected := labelsToString(labels)

		data := lc.Compress(nil, labels)
		labelsResult := lc.Decompress(nil, data)

		sResult := labelsToString(labelsResult)
		if sExpected != sResult {
			t.Fatalf("unexpected result; got %s; want %s", sResult, sExpected)
		}

		if len(labels) > 0 {
			if n := lc.SizeBytes(); n == 0 {
				t.Fatalf("Unexpected zero SizeBytes()")
			}
			if n := lc.ItemsCount(); n == 0 {
				t.Fatalf("Unexpected zero ItemsCount()")
			}
		}
	}

	// empty labels
	f(nil)
	f([]prompb.Label{})

	// non-empty labels
	f([]prompb.Label{
		{
			Name:  "instance",
			Value: "12345.4342.342.3",
		},
		{
			Name:  "job",
			Value: "kube-pod-12323",
		},
	})
	f([]prompb.Label{
		{
			Name:  "instance",
			Value: "12345.4342.342.3",
		},
		{
			Name:  "job",
			Value: "kube-pod-12323",
		},
		{
			Name:  "pod",
			Value: "foo-bar-baz",
		},
	})
}

func TestLabelsCompressorConcurrent(t *testing.T) {
	const concurrency = 5
	var lc LabelsCompressor
	var expectCompressedKeys sync.Map

	var wg sync.WaitGroup
	for i := range concurrency {
		wg.Go(func() {
			series := newTestSeries(100, 20)
			for n, labels := range series {
				sExpected := labelsToString(labels)
				data := lc.Compress(nil, labels)
				if expectData, ok := expectCompressedKeys.LoadOrStore(n, data); ok {
					if string(data) != string(expectData.([]byte)) {
						panic(fmt.Errorf("unexpected compress result at series/%d in iteration %d ", n, i))
					}
				}
				labelsResult := lc.Decompress(nil, data)
				sResult := labelsToString(labelsResult)
				if sExpected != sResult {
					panic(fmt.Errorf("unexpected result on iteration %d; got %s; want %s", i, sResult, sExpected))
				}
			}
		})
	}
	wg.Wait()

	if n := lc.SizeBytes(); n == 0 {
		t.Fatalf("Unexpected zero SizeBytes()")
	}
	if n := lc.ItemsCount(); n == 0 {
		t.Fatalf("Unexpected zero ItemsCount()")
	}
}

func labelsToString(labels []prompb.Label) string {
	l := Labels{
		Labels: labels,
	}
	return l.String()
}

func newTestSeries(seriesCount, labelsPerSeries int) [][]prompb.Label {
	series := make([][]prompb.Label, seriesCount)
	for i := range seriesCount {
		labels := make([]prompb.Label, labelsPerSeries)
		for j := range labelsPerSeries {
			labels[j] = prompb.Label{
				Name:  fmt.Sprintf("label_%d", j),
				Value: fmt.Sprintf("value_%d_%d", i, j),
			}
		}
		series[i] = labels
	}
	return series
}

func TestLabelsCompressorRotateGenKeepsUsedLabels(t *testing.T) {
	var lc LabelsCompressor
	series := newTestSeries(100, 5)

	compressAll := func() []string {
		keys := make([]string, len(series))
		for i, labels := range series {
			keys[i] = string(lc.Compress(nil, labels))
		}
		return keys
	}

	// Labels used in every generation must keep the same keys, so aggregation state isn't reset.
	keysExpected := compressAll()
	for i := range 10 {
		lc.RotateGen()
		keys := compressAll()
		for j := range keys {
			if keys[j] != keysExpected[j] {
				t.Fatalf("unexpected compressed key for series %d after %d rotations", j, i+1)
			}
			labels := lc.Decompress(nil, []byte(keys[j]))
			if s, sExpected := labelsToString(labels), labelsToString(series[j]); s != sExpected {
				t.Fatalf("unexpected labels after %d rotations; got %s; want %s", i+1, s, sExpected)
			}
		}
	}
	if n, nExpected := lc.ItemsCount(), uint64(len(series)*5); n != nExpected {
		t.Fatalf("unexpected ItemsCount; got %d; want %d", n, nExpected)
	}
}

func TestLabelsCompressorRotateGen(t *testing.T) {
	var lc LabelsCompressor
	stable := []prompb.Label{{Name: "job", Value: "stable"}}
	unused := []prompb.Label{{Name: "pod", Value: "unused"}}

	stableKey := string(lc.Compress(nil, stable))
	unusedKey := string(lc.Compress(nil, unused))

	mustDecompress := func(key string, labelsExpected []prompb.Label) {
		t.Helper()
		labels := lc.Decompress(nil, []byte(key))
		if s, sExpected := labelsToString(labels), labelsToString(labelsExpected); s != sExpected {
			t.Fatalf("unexpected labels; got %s; want %s", s, sExpected)
		}
	}
	rotateAndUseStable := func() {
		t.Helper()
		lc.RotateGen()
		// The label used in every generation keeps the same key.
		if key := string(lc.Compress(nil, stable)); key != stableKey {
			t.Fatalf("unexpected key change for the label used in every generation")
		}
		mustDecompress(stableKey, stable)
	}
	mustItemsCount := func(nExpected uint64) {
		t.Helper()
		if n := lc.ItemsCount(); n != nExpected {
			t.Fatalf("unexpected ItemsCount; got %d; want %d", n, nExpected)
		}
	}

	// The unused label moves to prev.
	rotateAndUseStable()
	mustDecompress(unusedKey, unused)
	mustItemsCount(2)

	// The unused label is removed from lookups, but its idx isn't freed yet, so the stored key can be decompressed.
	rotateAndUseStable()
	mustDecompress(unusedKey, unused)
	mustItemsCount(2)

	// The idx of the unused label is freed.
	rotateAndUseStable()
	mustItemsCount(1)

	// A new label re-uses the freed idx.
	newLabel := []prompb.Label{{Name: "pod", Value: "new"}}
	if key := string(lc.Compress(nil, newLabel)); key != unusedKey {
		t.Fatalf("expecting the new label to re-use the freed idx")
	}
	mustDecompress(unusedKey, newLabel)
	mustDecompress(stableKey, stable)

	// The removed label gets a new idx when it is used again.
	if key := string(lc.Compress(nil, unused)); key == unusedKey {
		t.Fatalf("expecting a new idx for the removed label")
	}
	mustItemsCount(3)
}

func TestLabelsCompressorRotateGenConcurrent(t *testing.T) {
	const workers = 5
	const iterations = 2000
	var lc LabelsCompressor
	stableSeries := newTestSeries(10, 5)

	// rotations is the number of finished RotateGen calls.
	var rotations atomic.Uint64

	// pairStarts contains the number of finished RotateGen calls seen by every worker at the start of its current Compress and Decompress calls.
	// math.MaxUint64 means the worker is done.
	//
	// RotateGen is called concurrently with Compress and Decompress, but only after every worker started new calls after the previous RotateGen call.
	// So Compress and Decompress calls never span multiple RotateGen calls, as LabelsCompressor requires.
	pairStarts := make([]atomic.Uint64, workers)

	stopCh := make(chan struct{})
	var rotatorWG sync.WaitGroup
	rotatorWG.Go(func() {
		for {
			select {
			case <-stopCh:
				return
			default:
			}
			lc.RotateGen()
			n := rotations.Add(1)
			for i := range pairStarts {
				for pairStarts[i].Load() < n {
					select {
					case <-stopCh:
						return
					default:
						runtime.Gosched()
					}
				}
			}
		}
	})

	var wg sync.WaitGroup
	for worker := range workers {
		wg.Go(func() {
			var buf []byte
			var labels []prompb.Label
			for i := range iterations {
				pairStarts[worker].Store(rotations.Load())

				// Mix stable series with series containing new labels, so freed idxs are re-used.
				series := stableSeries[i%len(stableSeries)]
				if i%2 == 0 {
					series = []prompb.Label{
						{Name: "job", Value: "churn"},
						{Name: "pod", Value: fmt.Sprintf("pod-%d-%d", worker, i)},
					}
				}
				buf = lc.Compress(buf[:0], series)
				labels = lc.Decompress(labels[:0], buf)
				if s, sExpected := labelsToString(labels), labelsToString(series); s != sExpected {
					panic(fmt.Errorf("unexpected labels; got %s; want %s", s, sExpected))
				}
			}
			pairStarts[worker].Store(math.MaxUint64)
		})
	}
	wg.Wait()
	close(stopCh)
	rotatorWG.Wait()

	if n := rotations.Load(); n < 10 {
		t.Fatalf("too few rotations; got %d; want at least 10", n)
	}
}

func TestLabelsCompressorRotateGenBoundedChurn(t *testing.T) {
	var lc LabelsCompressor
	const seriesPerGeneration = 1000
	stable := prompb.Label{Name: "job", Value: "stable"}
	for gen := range 100 {
		for i := range seriesPerGeneration {
			lc.Compress(nil, []prompb.Label{stable, {
				Name:  "pod",
				Value: fmt.Sprintf("pod-%d-%d", gen, i),
			}})
		}
		lc.RotateGen()
	}

	// Labels of the last 3 generations can be kept: in curr, in prev and the removed ones waiting for freeing their idxs.
	if n, nMax := lc.ItemsCount(), uint64(3*seriesPerGeneration+1); n > nMax {
		t.Fatalf("too many items left; got %d; want up to %d", n, nMax)
	}
	// Freed idxs are re-used, so idxs remain packed close to 0.
	if n := lc.idxToLabel.nextIdx; n > 4*seriesPerGeneration {
		t.Fatalf("freed idxs aren't re-used; got nextIdx=%d", n)
	}
}

func TestLabelsCompressorSizeBytes(t *testing.T) {
	var lc LabelsCompressor
	label := prompb.Label{Name: "pod", Value: "foo"}

	f := func(lookupEntries uint64) {
		t.Helper()
		sizeExpected := uint64(unsafe.Sizeof(lc)) + labelSizeBytes(label) + lookupEntries*labelToIdxEntrySizeBytes
		if n := lc.SizeBytes(); n != sizeExpected {
			t.Fatalf("unexpected SizeBytes; got %d; want %d", n, sizeExpected)
		}
	}

	// The new label is stored in curr.
	lc.Compress(nil, []prompb.Label{label})
	f(1)

	// The label used after the rotation is stored in both prev and curr.
	lc.RotateGen()
	lc.Compress(nil, []prompb.Label{label})
	f(2)

	// The label wasn't used since the rotation, so it is stored in prev only.
	lc.RotateGen()
	f(1)

	// The label is removed from lookups. It remains in idxToLabel until its idx is freed.
	lc.RotateGen()
	f(0)

	// The idx of the label is freed.
	lc.RotateGen()
	if n, nExpected := lc.SizeBytes(), uint64(unsafe.Sizeof(lc)); n != nExpected {
		t.Fatalf("unexpected SizeBytes after freeing the label; got %d; want %d", n, nExpected)
	}
}

func TestLabelsMapAddFree(t *testing.T) {
	var lm labelsMap

	mustLoad := func(idx uint64, labelExpected prompb.Label) {
		t.Helper()
		label, ok := lm.Load(idx)
		if !ok {
			t.Fatalf("missing label for idx=%d", idx)
		}
		if label != labelExpected {
			t.Fatalf("unexpected label for idx=%d; got %v; want %v", idx, label, labelExpected)
		}
	}
	mustMiss := func(idx uint64) {
		t.Helper()
		if label, ok := lm.Load(idx); ok {
			t.Fatalf("unexpected label for the freed idx=%d: %v", idx, label)
		}
	}

	foo := prompb.Label{Name: "pod", Value: "foo"}
	bar := prompb.Label{Name: "pod", Value: "bar"}
	baz := prompb.Label{Name: "pod", Value: "baz"}

	fooIdx := lm.Add(foo)
	barIdx := lm.Add(bar)
	mustLoad(fooIdx, foo)
	mustLoad(barIdx, bar)
	if n := lm.itemsCount.Load(); n != 2 {
		t.Fatalf("unexpected itemsCount; got %d; want 2", n)
	}

	// Move labels to readOnly, so free must clear readOnly items.
	for range 10 {
		mustLoad(fooIdx, foo)
	}
	if p := lm.readOnly.Load(); p == nil || len(*p) <= int(barIdx) {
		t.Fatalf("expecting labels to be moved to readOnly")
	}

	lm.free([]uint64{fooIdx})
	mustMiss(fooIdx)
	mustLoad(barIdx, bar)
	if n := lm.itemsCount.Load(); n != 1 {
		t.Fatalf("unexpected itemsCount; got %d; want 1", n)
	}

	// The freed idx is re-used by the next Add.
	if idx := lm.Add(baz); idx != fooIdx {
		t.Fatalf("expecting the freed idx=%d to be re-used; got %d", fooIdx, idx)
	}
	mustLoad(fooIdx, baz)
	mustLoad(barIdx, bar)
	if n := lm.itemsCount.Load(); n != 2 {
		t.Fatalf("unexpected itemsCount; got %d; want 2", n)
	}
}
