package promutil

import (
	"fmt"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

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

// TestLabelsCompressorRotateGen mocks a Compress call to run in a specific order with RotateGen calls,
// so it simulates the lifecycle of stable, unused and in-flight labels over rotations.
func TestLabelsCompressorRotateGen(t *testing.T) {
	var lc LabelsCompressor
	stable := []prompb.Label{{Name: "job", Value: "stable"}, {Name: "instance", Value: "stable"}}
	unused := []prompb.Label{{Name: "pod", Value: "unused"}}
	inFlight := []prompb.Label{{Name: "pod", Value: "in-flight"}}

	stableKey := string(lc.Compress(nil, stable))
	unusedKey := string(lc.Compress(nil, unused))
	inFlightKey := string(lc.Compress(nil, inFlight))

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

	// rotation 1: the unused and in-flight labels move to prev.
	rotateAndUseStable()
	mustDecompress(unusedKey, unused)
	mustItemsCount(4)

	// between rotations 1 and 2: a Compress call finds the in-flight label in prev.
	g := lc.loadGens()
	inFlightIdx, ok := g.prev.load(inFlight[0])
	if !ok {
		t.Fatalf("missing in-flight label in prev")
	}

	// rotation 2: RotateGen runs before the call promotes the in-flight label to curr, so both the unused and in-flight labels are collected as dropped.
	// They are removed from lookups, but their idxs aren't freed yet, so the stored keys can be decompressed.
	rotateAndUseStable()
	if !slices.Contains(lc.droppedIdxs, inFlightIdx) {
		t.Fatalf("expecting idx=%d of the in-flight label in droppedIdxs %v", inFlightIdx, lc.droppedIdxs)
	}
	mustDecompress(unusedKey, unused)
	mustItemsCount(4)

	// between rotations 2 and 3: the call promotes the in-flight label to g.curr, which is prev now.
	// Then it sees the new generation and retries, so it promotes the label to curr with the same idx.
	g.curr.loadOrStore(inFlight[0], inFlightIdx)
	if key := string(lc.Compress(nil, inFlight)); key != inFlightKey {
		t.Fatalf("unexpected key change for the in-flight label")
	}

	// rotation 3: the idx of the unused label is freed, while the idx of the in-flight label is kept, since it is still used.
	rotateAndUseStable()
	mustItemsCount(3)
	mustDecompress(inFlightKey, inFlight)

	// after rotation 3: a new label re-uses the freed idx.
	newLabel := []prompb.Label{{Name: "pod", Value: "new"}}
	if key := string(lc.Compress(nil, newLabel)); key != unusedKey {
		t.Fatalf("expecting the new label to re-use the freed idx")
	}
	mustDecompress(unusedKey, newLabel)
	mustDecompress(stableKey, stable)
	mustDecompress(inFlightKey, inFlight)

	// after rotation 3: the removed label gets a new idx when it is used again.
	if key := string(lc.Compress(nil, unused)); key == unusedKey {
		t.Fatalf("expecting a new idx for the removed label")
	}
	mustItemsCount(5)
}

// TestLabelsCompressorRotateGenConcurrent runs RotateGen concurrently with Compress and Decompress
func TestLabelsCompressorRotateGenConcurrent(t *testing.T) {
	const workers = 5
	const iterations = 2000
	const minRotations = 10
	var lc LabelsCompressor
	stableSeries := newTestSeries(10, 5)

	var rotations atomic.Uint64

	// pairStarts holds the rotations value seen by every worker when it starts its current Compress and Decompress calls.
	//
	// After a RotateGen call, the rotator waits until pairStarts of every worker reaches the new rotations value,
	// which means every worker has finished its calls started before this RotateGen call.
	// So no Compress or Decompress call spans two RotateGen calls, as LabelsCompressor requires.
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
			// wait until every worker starts new calls after this rotation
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
			// keep running until minRotations
			for i := 0; i < iterations || rotations.Load() < minRotations; i++ {
				pairStarts[worker].Store(rotations.Load())

				// mix stable series with series containing new labels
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
		})
	}
	wg.Wait()
	close(stopCh)
	rotatorWG.Wait()
}

// TestLabelsCompressorRotateGenSameKey ensures every round compresses a new label concurrently with a single RotateGen call,
// and checks that concurrent Compress calls get the same key for a new label
func TestLabelsCompressorRotateGenSameKey(t *testing.T) {
	const workers = 4
	const rounds = 10000
	var lc LabelsCompressor
	keys := make([]string, workers)
	for i := range rounds {
		labels := []prompb.Label{{Name: "pod", Value: fmt.Sprintf("pod-%d", i)}}
		startCh := make(chan struct{})
		var wg sync.WaitGroup
		for worker := range workers {
			wg.Go(func() {
				<-startCh
				keys[worker] = string(lc.Compress(nil, labels))
			})
		}
		wg.Go(func() {
			<-startCh
			lc.RotateGen()
		})
		close(startCh)
		wg.Wait()

		for worker := 1; worker < workers; worker++ {
			if keys[worker] != keys[0] {
				t.Fatalf("round %d: unexpected different keys for the same label", i)
			}
		}
	}
}
