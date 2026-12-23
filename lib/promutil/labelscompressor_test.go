package promutil

import (
	"fmt"
	"sync"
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

// TestLabelsCompressorCleanup mocks a Compress call to run in a specific order with Cleanup calls,
// so it simulates the lifecycle of stable, unused and in-flight labels over cleanups.
func TestLabelsCompressorCleanup(t *testing.T) {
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
	cleanupAndUseStable := func() {
		t.Helper()
		lc.Cleanup()
		if key := string(lc.Compress(nil, stable)); key != stableKey {
			t.Fatalf("unexpected key change for the label used between every two cleanups")
		}
		mustDecompress(stableKey, stable)
	}
	mustItemsCount := func(nExpected uint64) {
		t.Helper()
		if n := lc.ItemsCount(); n != nExpected {
			t.Fatalf("unexpected ItemsCount; got %d; want %d", n, nExpected)
		}
	}

	// cleanup 1: the unused and in-flight labels become idle.
	cleanupAndUseStable()
	mustDecompress(unusedKey, unused)
	mustDecompress(inFlightKey, inFlight)
	mustItemsCount(4)

	// between cleanups 1 and 2: a Compress call starts and loads the entry of the in-flight label, but doesn't call e.use() yet.
	v, ok := lc.labelToIdx.Load(inFlight[0])
	if !ok {
		t.Fatalf("missing in-flight label in labelToIdx")
	}
	e := v.(*labelEntry)

	// cleanup 2: Cleanup runs before the call uses the entry, so both the unused and in-flight labels are dropped and their idxs are freed.
	cleanupAndUseStable()
	mustItemsCount(2)

	// after cleanup 2: the call continues with e.use(), sees the dropped entry, so it stores the in-flight label again.
	if e.use() {
		t.Fatalf("expecting the dropped entry cannot be used")
	}
	isFreedKey := func(key string) bool {
		return key == unusedKey || key == inFlightKey
	}
	newInFlightKey := string(lc.Compress(nil, inFlight))
	if !isFreedKey(newInFlightKey) {
		t.Fatalf("expecting the in-flight label to re-use a freed idx")
	}
	mustDecompress(newInFlightKey, inFlight)
	mustItemsCount(3)

	// the call deletes the dropped entry after a concurrent Compress call has stored the new entry for the label above,
	// so the delete must keep the new entry.
	lc.deleteEntry(inFlight[0], e)
	if key := string(lc.Compress(nil, inFlight)); key != newInFlightKey {
		t.Fatalf("unexpected key change for the in-flight label after deleting the dropped entry")
	}
	mustItemsCount(3)

	// a new label re-uses the other freed idx.
	newLabel := []prompb.Label{{Name: "pod", Value: "new"}}
	newKey := string(lc.Compress(nil, newLabel))
	if !isFreedKey(newKey) || newKey == newInFlightKey {
		t.Fatalf("expecting the new label to re-use the other freed idx")
	}
	mustDecompress(newKey, newLabel)
	mustItemsCount(4)

	// the dropped unused label gets a new idx, since there are no freed idxs left.
	if key := string(lc.Compress(nil, unused)); isFreedKey(key) {
		t.Fatalf("expecting a new idx for the dropped unused label")
	}
	mustDecompress(stableKey, stable)
	mustDecompress(newInFlightKey, inFlight)
	mustDecompress(newKey, newLabel)
	mustItemsCount(5)
}

// TestLabelsCompressorCleanupSameKey ensures every round compresses a new label concurrently with a single Cleanup call,
// and checks that concurrent Compress calls get the same key for a new label
func TestLabelsCompressorCleanupSameKey(t *testing.T) {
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
			lc.Cleanup()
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
