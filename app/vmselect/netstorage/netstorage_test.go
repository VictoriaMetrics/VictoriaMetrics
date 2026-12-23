package netstorage

import (
	"errors"
	"flag"
	"math"
	"reflect"
	"runtime"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/decimal"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/storage"
)

func TestInitStopNodes(t *testing.T) {
	if err := flag.Set("vmstorageDialTimeout", "1ms"); err != nil {
		t.Fatalf("cannot set vmstorageDialTimeout flag: %s", err)
	}
	for range 3 {
		Init([]string{"host1", "host2"})
		runtime.Gosched()
		MustStop()
	}

	// Try initializing the netstorage with bigger number of nodes
	for range 3 {
		Init([]string{"host1", "host2", "host3"})
		runtime.Gosched()
		MustStop()
	}

	// Try initializing the netstorage with smaller number of nodes
	for range 3 {
		Init([]string{"host1"})
		runtime.Gosched()
		MustStop()
	}
}

func TestMergeSortBlocks(t *testing.T) {
	f := func(blocks []*sortBlock, dedupInterval int64, expectedResult *Result) {
		t.Helper()
		var result Result
		sbh := getSortBlocksHeap()
		sbh.sbs = append(sbh.sbs[:0], blocks...)
		mergeSortBlocks(&result, sbh, dedupInterval)
		putSortBlocksHeap(sbh)
		if !reflect.DeepEqual(result.Values, expectedResult.Values) {
			t.Fatalf("unexpected values;\ngot\n%v\nwant\n%v", result.Values, expectedResult.Values)
		}
		if !reflect.DeepEqual(result.Timestamps, expectedResult.Timestamps) {
			t.Fatalf("unexpected timestamps;\ngot\n%v\nwant\n%v", result.Timestamps, expectedResult.Timestamps)
		}
	}

	// Zero blocks
	f(nil, 1, &Result{})

	// Single block without samples
	f([]*sortBlock{{}}, 1, &Result{})

	// Single block with a single samples.
	f([]*sortBlock{
		{
			Timestamps: []int64{1},
			Values:     []float64{4.2},
		},
	}, 1, &Result{
		Timestamps: []int64{1},
		Values:     []float64{4.2},
	})

	// Single block with multiple samples.
	f([]*sortBlock{
		{
			Timestamps: []int64{1, 2, 3},
			Values:     []float64{4.2, 2.1, 10},
		},
	}, 1, &Result{
		Timestamps: []int64{1, 2, 3},
		Values:     []float64{4.2, 2.1, 10},
	})

	// Single block with multiple samples with deduplication.
	f([]*sortBlock{
		{
			Timestamps: []int64{1, 2, 3},
			Values:     []float64{4.2, 2.1, 10},
		},
	}, 2, &Result{
		Timestamps: []int64{2, 3},
		Values:     []float64{2.1, 10},
	})

	// Multiple blocks without time range intersection.
	f([]*sortBlock{
		{
			Timestamps: []int64{3, 5},
			Values:     []float64{5.2, 6.1},
		},
		{
			Timestamps: []int64{1, 2},
			Values:     []float64{4.2, 2.1},
		},
	}, 1, &Result{
		Timestamps: []int64{1, 2, 3, 5},
		Values:     []float64{4.2, 2.1, 5.2, 6.1},
	})

	// Multiple blocks with time range intersection.
	f([]*sortBlock{
		{
			Timestamps: []int64{3, 5},
			Values:     []float64{5.2, 6.1},
		},
		{
			Timestamps: []int64{1, 2, 4},
			Values:     []float64{4.2, 2.1, 42},
		},
	}, 1, &Result{
		Timestamps: []int64{1, 2, 3, 4, 5},
		Values:     []float64{4.2, 2.1, 5.2, 42, 6.1},
	})

	// Multiple blocks with time range inclusion.
	f([]*sortBlock{
		{
			Timestamps: []int64{0, 3, 5},
			Values:     []float64{9, 5.2, 6.1},
		},
		{
			Timestamps: []int64{1, 2, 4},
			Values:     []float64{4.2, 2.1, 42},
		},
	}, 1, &Result{
		Timestamps: []int64{0, 1, 2, 3, 4, 5},
		Values:     []float64{9, 4.2, 2.1, 5.2, 42, 6.1},
	})

	// Multiple blocks with identical timestamps and identical values.
	f([]*sortBlock{
		{
			Timestamps: []int64{1, 2, 4, 5},
			Values:     []float64{9, 5.2, 6.1, 9},
		},
		{
			Timestamps: []int64{1, 2, 4},
			Values:     []float64{9, 5.2, 6.1},
		},
	}, 1, &Result{
		Timestamps: []int64{1, 2, 4, 5},
		Values:     []float64{9, 5.2, 6.1, 9},
	})

	// Multiple blocks with identical timestamps.
	f([]*sortBlock{
		{
			Timestamps: []int64{1, 2, 4, 5},
			Values:     []float64{9, 5.2, 6.1, 9},
		},
		{
			Timestamps: []int64{1, 2, 4},
			Values:     []float64{4.2, 2.1, 42},
		},
	}, 1, &Result{
		Timestamps: []int64{1, 2, 4, 5},
		Values:     []float64{9, 5.2, 42, 9},
	})
	// Multiple blocks with identical timestamps, disabled deduplication.
	f([]*sortBlock{
		{
			Timestamps: []int64{1, 2, 4},
			Values:     []float64{9, 5.2, 6.1},
		},
		{
			Timestamps: []int64{1, 2, 4},
			Values:     []float64{4.2, 2.1, 42},
		},
	}, 0, &Result{
		Timestamps: []int64{1, 1, 2, 2, 4, 4},
		Values:     []float64{9, 4.2, 2.1, 5.2, 6.1, 42},
	})

	// Multiple blocks with identical timestamp ranges.
	f([]*sortBlock{
		{
			Timestamps: []int64{1, 2, 5, 10, 11},
			Values:     []float64{9, 8, 7, 6, 5},
		},
		{
			Timestamps: []int64{1, 2, 4, 10, 11, 12},
			Values:     []float64{21, 22, 23, 24, 25, 26},
		},
	}, 1, &Result{
		Timestamps: []int64{1, 2, 4, 5, 10, 11, 12},
		Values:     []float64{21, 22, 23, 7, 24, 25, 26},
	})

	// Multiple blocks with identical timestamp ranges, no deduplication.
	f([]*sortBlock{
		{
			Timestamps: []int64{1, 2, 5, 10, 11},
			Values:     []float64{9, 8, 7, 6, 5},
		},
		{
			Timestamps: []int64{1, 2, 4, 10, 11, 12},
			Values:     []float64{21, 22, 23, 24, 25, 26},
		},
	}, 0, &Result{
		Timestamps: []int64{1, 1, 2, 2, 4, 5, 10, 10, 11, 11, 12},
		Values:     []float64{9, 21, 22, 8, 23, 7, 6, 24, 25, 5, 26},
	})

	// Multiple blocks with identical timestamp ranges with deduplication.
	f([]*sortBlock{
		{
			Timestamps: []int64{1, 2, 5, 10, 11},
			Values:     []float64{9, 8, 7, 6, 5},
		},
		{
			Timestamps: []int64{1, 2, 4, 10, 11, 12},
			Values:     []float64{21, 22, 23, 24, 25, 26},
		},
	}, 5, &Result{
		Timestamps: []int64{5, 10, 12},
		Values:     []float64{7, 24, 26},
	})
}

func TestEqualSamplesPrefix(t *testing.T) {
	f := func(a, b *sortBlock, expected int) {
		t.Helper()

		actual := equalSamplesPrefix(a, b)
		if actual != expected {
			t.Fatalf("unexpected result: got %d, want %d", actual, expected)
		}
	}

	// Empty blocks
	f(&sortBlock{}, &sortBlock{}, 0)

	// Identical blocks
	f(&sortBlock{
		Timestamps: []int64{1, 2, 3, 4},
		Values:     []float64{5, 6, 7, 8},
	}, &sortBlock{
		Timestamps: []int64{1, 2, 3, 4},
		Values:     []float64{5, 6, 7, 8},
	}, 4)

	// Non-zero NextIdx
	f(&sortBlock{
		Timestamps: []int64{1, 2, 3, 4},
		Values:     []float64{5, 6, 7, 8},
		NextIdx:    2,
	}, &sortBlock{
		Timestamps: []int64{10, 20, 3, 4},
		Values:     []float64{50, 60, 7, 8},
		NextIdx:    2,
	}, 2)

	// Non-zero NextIdx with mismatch
	f(&sortBlock{
		Timestamps: []int64{1, 2, 3, 4},
		Values:     []float64{5, 6, 7, 8},
		NextIdx:    1,
	}, &sortBlock{
		Timestamps: []int64{10, 2, 3, 4},
		Values:     []float64{50, 6, 7, 80},
		NextIdx:    1,
	}, 2)

	// Different lengths
	f(&sortBlock{
		Timestamps: []int64{1, 2, 3, 4},
		Values:     []float64{5, 6, 7, 8},
	}, &sortBlock{
		Timestamps: []int64{1, 2, 3},
		Values:     []float64{5, 6, 7},
	}, 3)

	// Timestamps diverge
	f(&sortBlock{
		Timestamps: []int64{1, 2, 3, 4},
		Values:     []float64{5, 6, 7, 8},
	}, &sortBlock{
		Timestamps: []int64{1, 2, 30, 4},
		Values:     []float64{5, 6, 7, 8},
	}, 2)

	// Values diverge
	f(&sortBlock{
		Timestamps: []int64{1, 2, 3, 4},
		Values:     []float64{5, 6, 7, 8},
	}, &sortBlock{
		Timestamps: []int64{1, 2, 3, 4},
		Values:     []float64{5, 60, 7, 8},
	}, 1)

	// Zero matches
	f(&sortBlock{
		Timestamps: []int64{1, 2, 3, 4},
		Values:     []float64{5, 6, 7, 8},
	}, &sortBlock{
		Timestamps: []int64{5, 6, 7, 8},
		Values:     []float64{1, 2, 3, 4},
	}, 0)

	// Compare staleness markers, matching
	f(&sortBlock{
		Timestamps: []int64{1, 2, 3, 4},
		Values:     []float64{5, decimal.StaleNaN, 7, 8},
	}, &sortBlock{
		Timestamps: []int64{1, 2, 3, 4},
		Values:     []float64{5, decimal.StaleNaN, 7, 8},
	}, 4)

	// Special float values: +Inf, -Inf, 0, -0
	f(&sortBlock{
		Timestamps: []int64{1, 2, 3, 4},
		Values:     []float64{math.Inf(1), math.Inf(-1), math.Copysign(0, +1), math.Copysign(0, -1)},
	}, &sortBlock{
		Timestamps: []int64{1, 2, 3, 4},
		Values:     []float64{math.Inf(1), math.Inf(-1), math.Copysign(0, +1), math.Copysign(0, -1)},
	}, 4)

	// Positive zero vs negative zero (bitwise different)
	f(&sortBlock{
		Timestamps: []int64{1, 2},
		Values:     []float64{5, math.Copysign(0, +1)},
	}, &sortBlock{
		Timestamps: []int64{1, 2},
		Values:     []float64{5, math.Copysign(0, -1)},
	}, 1)
}

func TestCollectTSDBStatuses(t *testing.T) {
	status := func(n uint64) *storage.TSDBStatus {
		return &storage.TSDBStatus{
			TotalSeries:             n,
			SeriesCountByMetricName: []storage.TopHeapEntry{{Name: "requests", Count: n}},
		}
	}
	// Counts are in response order. Four nodes represent two two-node shards.
	// A negative count fails the second tenant on that node.
	f := func(dedup, deny bool, group string, rf int, counts []int, want uint64, wantPartial, wantErr bool) {
		t.Helper()
		n := len(counts)
		g := &storageNodesGroup{name: group, nodesCount: n, replicationFactor: rf, groupsCount: 1}
		if n == 4 {
			g.nodesCount = 2
			g.groupsCount = 2
		}
		snr := &storageNodesRequest{denyPartialResponse: deny, resultsCh: make(chan rpcResult, n)}
		for i, count := range counts {
			if n == 4 && i == 2 {
				g = &storageNodesGroup{name: "b", nodesCount: 2, replicationFactor: 2, groupsCount: 2}
			}
			snr.sns = append(snr.sns, &storageNode{group: g})
			// A failed second tenant must discard the first tenant's statistics too.
			results := []any{&tsdbStatusResult{group: g, status: status(1)}}
			r := &tsdbStatusResult{group: g}
			if count < 0 {
				r.err = errors.New("unavailable")
			} else {
				r.status = status(uint64(count - 1))
			}
			snr.resultsCh <- rpcResult{group: g, data: append(results, r)}
		}
		st, partial, err := snr.collectTSDBStatuses(10, dedup)
		if (err != nil) != wantErr || partial != wantPartial {
			t.Fatalf("got partial=%v, err=%v; want partial=%v, error=%v", partial, err, wantPartial, wantErr)
		}
		if err != nil {
			return
		}
		if got := st.SeriesCountByMetricName; !reflect.DeepEqual(got, status(want).SeriesCountByMetricName) {
			t.Fatalf("unexpected metric counts %v; want requests=%d", got, want)
		}
		if st.TotalSeries != want {
			t.Fatalf("got %d series; want %d", st.TotalSeries, want)
		}
	}

	// default
	f(false, false, "a", 2, []int{3, 3, 5, 5}, 16, false, false)

	// distinct shards
	f(true, false, "a", 2, []int{3, 3, 5, 5}, 8, false, false)

	// divergent replicas
	f(true, false, "a", 2, []int{3, 9, 5, 1}, 8, false, false)

	// unnamed
	f(true, false, "", 2, []int{3, 4}, 7, false, false)

	// no replication
	f(true, false, "a", 1, []int{3, 4}, 7, false, false)

	// partially replicated
	f(true, false, "a", 2, []int{3, 4, 5}, 12, false, false)

	// fallback
	f(true, true, "a", 2, []int{-1, 4}, 4, false, false)

	// missing shard
	f(true, false, "a", 2, []int{-1, -1, 5, 5}, 5, true, false)

	// deny partial
	f(true, true, "a", 2, []int{-1, -1, 5, 5}, 0, false, true)

	// all failed
	f(true, false, "a", 2, []int{-1, -1}, 0, false, true)
}

func TestMergeResult(t *testing.T) {
	f := func(dstTimestamps []int64, updateTimestamps []int64, expectedTimestamps []int64, expectedValues []float64) {
		t.Helper()
		dst := &Result{
			Timestamps: dstTimestamps,
			Values:     make([]float64, len(dstTimestamps)),
		}
		update := &Result{
			Timestamps: updateTimestamps,
			Values:     make([]float64, len(updateTimestamps)),
		}
		for i := range update.Values {
			update.Values[i] = 1
		}
		mergeResult(dst, update)
		if !reflect.DeepEqual(dst.Timestamps, expectedTimestamps) {
			t.Fatalf("unexpected timestamps; got %v; want %v", dst.Timestamps, expectedTimestamps)
		}
		if !reflect.DeepEqual(dst.Values, expectedValues) {
			t.Fatalf("unexpected values; got %v; want %v", dst.Values, expectedValues)
		}
	}

	// empty update
	f([]int64{1, 2}, nil, []int64{1, 2}, []float64{0, 0})

	// empty origin
	f(nil, []int64{1, 2}, []int64{1, 2}, []float64{1, 1})

	// update before origin
	f([]int64{5, 6}, []int64{1, 2}, []int64{1, 2, 5, 6}, []float64{1, 1, 0, 0})

	// update after origin
	f([]int64{1, 2}, []int64{5, 6}, []int64{1, 2, 5, 6}, []float64{0, 0, 1, 1})

	// update touches origin edges
	f([]int64{1, 2, 3}, []int64{3, 4}, []int64{1, 2, 3, 4}, []float64{0, 0, 1, 1})
	f([]int64{3, 4, 5}, []int64{1, 3}, []int64{1, 3, 4, 5}, []float64{1, 1, 0, 0})

	// update inside origin replaces the whole covered range
	f([]int64{1, 2, 3, 4, 5, 6}, []int64{2, 5}, []int64{1, 2, 5, 6}, []float64{0, 1, 1, 0})
	f([]int64{1, 3, 5}, []int64{2, 4}, []int64{1, 2, 4, 5}, []float64{0, 1, 1, 0})

	// update covers origin
	f([]int64{2, 3}, []int64{1, 4}, []int64{1, 4}, []float64{1, 1})
}
