package netstorage

import (
	"context"
	"errors"
	"flag"
	"io"
	"math"
	"net"
	"net/http"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/decimal"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/flagutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/handshake"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/httpserver"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/querytracer"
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

func TestCollectResultsSkipSlowReplicas(t *testing.T) {
	prevSkip := *skipSlowReplicas
	prevGlobalRF := *globalReplicationFactor
	defer func() {
		*skipSlowReplicas = prevSkip
		*globalReplicationFactor = prevGlobalRF
	}()
	*globalReplicationFactor = 1

	timestamps := []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	values := []float64{11, 12, 13, 14, 15, 16, 17, 18, 19, 20}
	pickSamples := func(indices []int) ([]int64, []float64) {
		ts := make([]int64, len(indices))
		vs := make([]float64, len(indices))
		for i, idx := range indices {
			ts[i] = timestamps[idx]
			vs[i] = values[idx]
		}
		return ts, vs
	}

	all10 := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	first6 := []int{0, 1, 2, 3, 4, 5}
	interiorGap := []int{0, 1, 2, 3, 4, 5, 8, 9}

	synctest.Test(t, func(t *testing.T) {
		f := func(skip, denyPartial bool, first, second, want []int, wantReplies int) {
			t.Helper()
			*skipSlowReplicas = skip
			group := &storageNodesGroup{groupsCount: 1, nodesCount: 2, replicationFactor: 2}
			qt := querytracer.New(true, "test")
			qt0 := querytracer.NewOrphan(qt, "rpc at vmstorage replica-0")
			qt1 := querytracer.NewOrphan(qt, "rpc at vmstorage replica-1")
			snr := storageNodesRequest{
				denyPartialResponse: denyPartial,
				sns:                 []*storageNode{{group: group}, {group: group}},
				resultsCh:           make(chan rpcResult, 2),
				qt:                  qt,
				qts: map[*querytracer.Tracer]string{
					qt0: "replica-0",
					qt1: "replica-1",
				},
			}
			partialBefore := partialSearchResults.Get()
			var done, isPartial bool
			var err error
			go func() {
				isPartial, err = snr.collectResults(partialSearchResults, func(any) error { return nil })
				done = true
			}()

			// The first replica streams its block and reports success before
			// the second sends any data. Wait for collectResults to return
			// or block on the next reply.
			var sbh sortBlocksHeap
			replies := []struct {
				indices []int
				qt      *querytracer.Tracer
			}{
				{indices: first, qt: qt0},
				{indices: second, qt: qt1},
			}
			gotReplies := 0
			for _, reply := range replies {
				ts, vs := pickSamples(reply.indices)
				sbh.sbs = append(sbh.sbs, &sortBlock{
					Timestamps: ts,
					Values:     vs,
				})
				gotReplies++
				snr.resultsCh <- rpcResult{qt: reply.qt, group: group}
				synctest.Wait()
				if done {
					break
				}
			}
			if !done {
				t.Fatal("collectResults did not finish after all replica replies")
			}
			if gotReplies != wantReplies {
				t.Fatalf("unexpected number of replica replies consumed; got %d; want %d", gotReplies, wantReplies)
			}
			if len(snr.qts) != 0 {
				t.Fatalf("expected all query tracers to be finalized; %d left", len(snr.qts))
			}
			qt.Done()
			if err != nil {
				t.Fatalf("unexpected error: %s", err)
			}
			if isPartial {
				t.Fatal("unexpected partial response")
			}
			if got := partialSearchResults.Get(); got != partialBefore {
				t.Fatalf("unexpected partialSearchResults increment; got %d; want %d", got, partialBefore)
			}
			wantTS, wantVS := pickSamples(want)
			var result Result
			mergeSortBlocks(&result, &sbh, 1)
			if !slices.Equal(result.Timestamps, wantTS) || !slices.Equal(result.Values, wantVS) {
				t.Fatalf("unexpected samples; got %v %v; want %v %v", result.Timestamps, result.Values, wantTS, wantVS)
			}
		}

		// With replicationFactor=2 and -search.skipSlowReplicas, a lagging replica
		// returning 6/10 points first satisfies the query with isPartial=false even
		// when denyPartialResponse=true. Waiting for both replicas merges all 10 points.
		// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/12273
		f(true, false, first6, all10, first6, 1)
		f(true, true, first6, all10, first6, 1)
		f(false, false, first6, all10, all10, 2)
		f(false, true, first6, all10, all10, 2)
		f(true, false, all10, first6, all10, 1)
		f(true, false, all10, all10, all10, 1)

		// Interior gap with the newest sample present still skips under skipSlowReplicas
		// and merges cleanly when waiting for both replicas.
		f(true, false, interiorGap, all10, interiorGap, 1)
		f(false, false, interiorGap, all10, all10, 2)

		// Negative control: a genuinely idle stream with 6/6 points across both replicas
		// must not be misclassified as partial.
		f(true, false, first6, first6, first6, 1)
		f(true, true, first6, first6, first6, 1)
		f(false, false, first6, first6, first6, 2)
		f(false, true, first6, first6, first6, 2)
	})

	// Positive control: under RF=1, an unavailable node marks the response partial
	// and fails with HTTP 503 when partial responses are denied.
	*skipSlowReplicas = false
	for _, denyPartial := range []bool{false, true} {
		group := &storageNodesGroup{groupsCount: 1, nodesCount: 2, replicationFactor: 1}
		snr := storageNodesRequest{
			denyPartialResponse: denyPartial,
			sns:                 []*storageNode{{group: group}, {group: group}},
			resultsCh:           make(chan rpcResult, 2),
		}
		snr.resultsCh <- rpcResult{group: group}
		snr.resultsCh <- rpcResult{data: errors.New("vmstorage unavailable"), group: group}
		partialBefore := partialSearchResults.Get()
		isPartial, err := snr.collectResults(partialSearchResults, func(result any) error {
			if result != nil {
				return result.(error)
			}
			return nil
		})
		if denyPartial {
			if isPartial {
				t.Fatal("expected isPartial=false when denyPartialResponse=true returns an error")
			}
			var esc *httpserver.ErrorWithStatusCode
			if !errors.As(err, &esc) || esc.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("expected HTTP 503 error; got %v", err)
			}
		} else {
			if err != nil {
				t.Fatalf("unexpected error: %s", err)
			}
			if !isPartial {
				t.Fatal("expected isPartial=true when RF=1 node fails")
			}
			if got := partialSearchResults.Get(); got != partialBefore+1 {
				t.Fatalf("unexpected partialSearchResults count; got %d; want %d", got, partialBefore+1)
			}
		}
	}
}

type testVMStorageServer struct {
	ln       net.Listener
	addr     string
	stopped  chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
}

func startTestVMStorageServer(t *testing.T, handler func(stopped <-chan struct{}) (blocks [][]byte, onSent func(), ok bool)) *testVMStorageServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("cannot listen on loopback: %s", err)
	}
	s := &testVMStorageServer{
		ln:      ln,
		addr:    ln.Addr().String(),
		stopped: make(chan struct{}),
	}
	s.wg.Go(func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s.wg.Go(func() {
				defer c.Close()
				if handler == nil {
					return
				}
				bc, err := handshake.VMSelectServer(c, 0)
				if err != nil {
					return
				}
				defer bc.Close()
				for {
					rpcName, err := readBytes(nil, bc, 128)
					if err != nil {
						return
					}
					if string(rpcName) == handshake.CancelRequestMarker {
						continue
					}
					if string(rpcName) != "search_v7" {
						return
					}
					var hdr [5]byte
					if _, err := io.ReadFull(bc, hdr[:]); err != nil {
						return
					}
					if _, err := readBytes(nil, bc, maxMetricBlockSize); err != nil {
						return
					}
					blocks, onSent, ok := handler(s.stopped)
					if !ok {
						return
					}
					if err := writeBytes(bc, nil); err != nil {
						return
					}
					for _, b := range blocks {
						if err := writeBytes(bc, b); err != nil {
							return
						}
					}
					if err := writeBytes(bc, nil); err != nil {
						return
					}
					if err := writeBytes(bc, nil); err != nil {
						return
					}
					if err := bc.Flush(); err != nil {
						return
					}
					if onSent != nil {
						onSent()
					}
				}
			})
		}
	})
	return s
}

func (s *testVMStorageServer) stop() {
	s.stopOnce.Do(func() {
		close(s.stopped)
		_ = s.ln.Close()
	})
	s.wg.Wait()
}

func newTestMetricBlock(metricGroup string, timestamps, values []int64) []byte {
	var mn storage.MetricName
	mn.MetricGroup = []byte(metricGroup)
	var mb storage.MetricBlock
	mb.MetricName = mn.Marshal(nil)
	mb.Block.Init(&storage.TSID{MetricID: 1}, timestamps, values, 0, 64)
	_, _, _ = mb.Block.MarshalData(0, 0)
	return mb.Marshal(nil)
}

// TestProcessSearchQueryReplicaCatchUp verifies the production ProcessSearchQuery
// path across two vmstorage replicas during replica catch-up lag, interior gaps,
// genuinely idle series, and RF=1 node unavailability.
// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/12273
func TestProcessSearchQueryReplicaCatchUp(t *testing.T) {
	prevSkip := *skipSlowReplicas
	prevGlobalRF := *globalReplicationFactor
	prevRF := replicationFactor
	prevDialTimeout := *vmstorageDialTimeout
	prevDedupInterval := storage.GetDedupInterval()
	defer func() {
		*skipSlowReplicas = prevSkip
		*globalReplicationFactor = prevGlobalRF
		replicationFactor = prevRF
		*vmstorageDialTimeout = prevDialTimeout
		storage.SetDedupInterval(time.Duration(prevDedupInterval) * time.Millisecond)
	}()

	*globalReplicationFactor = 1
	*vmstorageDialTimeout = 3 * time.Second
	storage.SetDedupInterval(time.Millisecond)

	const skipTraceMsg = "cancel request because -search.skipSlowReplicas is set"
	timestamps := []int64{60_000, 120_000, 180_000, 240_000, 300_000, 360_000, 420_000, 480_000, 540_000, 600_000}
	intValues := []int64{11, 12, 13, 14, 15, 16, 17, 18, 19, 20}
	floatValues := []float64{11, 12, 13, 14, 15, 16, 17, 18, 19, 20}

	pickInt := func(indices []int) ([]int64, []int64) {
		ts := make([]int64, len(indices))
		vs := make([]int64, len(indices))
		for i, idx := range indices {
			ts[i] = timestamps[idx]
			vs[i] = intValues[idx]
		}
		return ts, vs
	}
	pickFloat := func(indices []int) ([]int64, []float64) {
		ts := make([]int64, len(indices))
		vs := make([]float64, len(indices))
		for i, idx := range indices {
			ts[i] = timestamps[idx]
			vs[i] = floatValues[idx]
		}
		return ts, vs
	}

	all10 := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	first6 := []int{0, 1, 2, 3, 4, 5}
	interiorGap := []int{0, 1, 2, 3, 4, 5, 8, 9}

	type testCase struct {
		name           string
		metric         string
		rf             int
		skip           bool
		denyPartial    bool
		firstIdx       int
		samplesA       []int
		samplesB       []int
		replicaBDown   bool
		wantSamples    []int
		wantPartial    bool
		wantStatusCode int
		wantSkipTrace  bool
	}

	runCase := func(t *testing.T, tc testCase) {
		t.Helper()

		rf := &flagutil.DictInt{}
		if err := rf.Set(strconv.Itoa(tc.rf)); err != nil {
			t.Fatalf("cannot set replicationFactor=%d: %s", tc.rf, err)
		}
		replicationFactor = rf
		*skipSlowReplicas = tc.skip

		tsA, vsA := pickInt(tc.samplesA)
		blockA := newTestMetricBlock(tc.metric, tsA, vsA)
		var blockB []byte
		if !tc.replicaBDown {
			tsB, vsB := pickInt(tc.samplesB)
			blockB = newTestMetricBlock(tc.metric, tsB, vsB)
		}

		slowStarted := make(chan struct{})
		slowRelease := make(chan struct{})
		fastDone := make(chan struct{})
		var startOnce, releaseOnce, doneOnce sync.Once
		releaseSlow := func() {
			releaseOnce.Do(func() {
				close(slowRelease)
			})
		}

		makeHandler := func(idx int, block []byte) func(stopped <-chan struct{}) ([][]byte, func(), bool) {
			if tc.replicaBDown && idx == 1 {
				return nil
			}
			if tc.replicaBDown {
				return func(_ <-chan struct{}) ([][]byte, func(), bool) {
					return [][]byte{block}, nil, true
				}
			}
			if idx != tc.firstIdx {
				return func(stopped <-chan struct{}) ([][]byte, func(), bool) {
					startOnce.Do(func() { close(slowStarted) })
					select {
					case <-slowRelease:
						return [][]byte{block}, nil, true
					case <-stopped:
						return nil, nil, false
					}
				}
			}
			return func(stopped <-chan struct{}) ([][]byte, func(), bool) {
				select {
				case <-slowStarted:
				case <-stopped:
					return nil, nil, false
				}
				return [][]byte{block}, func() {
					doneOnce.Do(func() { close(fastDone) })
				}, true
			}
		}

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		srvA := startTestVMStorageServer(t, makeHandler(0, blockA))
		defer srvA.stop()
		srvB := startTestVMStorageServer(t, makeHandler(1, blockB))
		defer srvB.stop()

		Init([]string{srvA.addr, srvB.addr})
		defer MustStop()
		defer releaseSlow()

		stopUnblocker := make(chan struct{})
		var unblockerWG sync.WaitGroup
		if !tc.replicaBDown && !tc.skip {
			// Ensure the fast replica finishes sending before the slow replica is unblocked,
			// proving merge mode waits for both replicas.
			unblockerWG.Go(func() {
				select {
				case <-fastDone:
					releaseSlow()
				case <-stopUnblocker:
					releaseSlow()
				}
			})
		}
		defer unblockerWG.Wait()
		defer close(stopUnblocker)

		tfss := [][]storage.TagFilter{
			{{Value: []byte(tc.metric)}},
		}
		sq := storage.NewSearchQuery(0, 0, timestamps[0], timestamps[len(timestamps)-1], tfss, 1000)
		qt := querytracer.New(true, "test-%s", tc.name)
		partialBefore := partialSearchResults.Get()

		rss, isPartial, err := ProcessSearchQuery(ctx, qt, tc.denyPartial, sq)
		if tc.wantSkipTrace {
			select {
			case <-slowRelease:
				t.Fatal("slow replica should still be blocked when skipSlowReplicas returns")
			default:
			}
		}
		if tc.wantStatusCode != 0 {
			if isPartial {
				t.Fatal("expected isPartial=false on error")
			}
			var esc *httpserver.ErrorWithStatusCode
			if !errors.As(err, &esc) || esc.StatusCode != tc.wantStatusCode {
				t.Fatalf("expected HTTP status %d; got err=%v", tc.wantStatusCode, err)
			}
			qt.Done()
			return
		}
		if err != nil {
			t.Fatalf("ProcessSearchQuery failed: %s", err)
		}
		if isPartial != tc.wantPartial {
			rss.Cancel()
			t.Fatalf("unexpected isPartial; got %v; want %v", isPartial, tc.wantPartial)
		}
		wantPartialDelta := uint64(0)
		if tc.wantPartial {
			wantPartialDelta = 1
		}
		if got := partialSearchResults.Get(); got != partialBefore+wantPartialDelta {
			rss.Cancel()
			t.Fatalf("unexpected partialSearchResults; got %d; want %d", got, partialBefore+wantPartialDelta)
		}

		var mu sync.Mutex
		var gotTS []int64
		var gotVS []float64
		var seriesCount int
		if err := rss.RunParallel(ctx, qt, func(rs *Result, _ uint) error {
			mu.Lock()
			seriesCount++
			gotTS = append(gotTS, rs.Timestamps...)
			gotVS = append(gotVS, rs.Values...)
			mu.Unlock()
			return nil
		}); err != nil {
			t.Fatalf("RunParallel failed: %s", err)
		}
		qt.Done()

		if seriesCount != 1 {
			t.Fatalf("unexpected series count; got %d; want 1", seriesCount)
		}
		wantTS, wantVS := pickFloat(tc.wantSamples)
		if !slices.Equal(gotTS, wantTS) || !slices.Equal(gotVS, wantVS) {
			t.Fatalf("unexpected samples;\ngot  ts=%v vs=%v\nwant ts=%v vs=%v", gotTS, gotVS, wantTS, wantVS)
		}
		if got := strings.Contains(qt.String(), skipTraceMsg); got != tc.wantSkipTrace {
			t.Fatalf("unexpected skipSlowReplicas trace presence; got %v; want %v (trace:\n%s)", got, tc.wantSkipTrace, qt.String())
		}
	}

	cases := []testCase{
		{
			name:          "lagging_replica_b_first_skip_rf2",
			metric:        "active",
			rf:            2,
			skip:          true,
			denyPartial:   false,
			firstIdx:      1,
			samplesA:      all10,
			samplesB:      first6,
			wantSamples:   first6,
			wantPartial:   false,
			wantSkipTrace: true,
		},
		{
			name:          "lagging_replica_b_first_skip_rf2_deny_partial",
			metric:        "active",
			rf:            2,
			skip:          true,
			denyPartial:   true,
			firstIdx:      1,
			samplesA:      all10,
			samplesB:      first6,
			wantSamples:   first6,
			wantPartial:   false,
			wantSkipTrace: true,
		},
		{
			name:          "lagging_replica_b_first_merge_rf2",
			metric:        "active",
			rf:            2,
			skip:          false,
			denyPartial:   false,
			firstIdx:      1,
			samplesA:      all10,
			samplesB:      first6,
			wantSamples:   all10,
			wantPartial:   false,
			wantSkipTrace: false,
		},
		{
			name:          "lagging_replica_b_first_merge_rf2_deny_partial",
			metric:        "active",
			rf:            2,
			skip:          false,
			denyPartial:   true,
			firstIdx:      1,
			samplesA:      all10,
			samplesB:      first6,
			wantSamples:   all10,
			wantPartial:   false,
			wantSkipTrace: false,
		},
		{
			name:          "up_to_date_replica_a_first_skip_rf2",
			metric:        "active",
			rf:            2,
			skip:          true,
			denyPartial:   false,
			firstIdx:      0,
			samplesA:      all10,
			samplesB:      first6,
			wantSamples:   all10,
			wantPartial:   false,
			wantSkipTrace: true,
		},
		{
			name:          "caught_up_both_10_skip_rf2",
			metric:        "active",
			rf:            2,
			skip:          true,
			denyPartial:   false,
			firstIdx:      1,
			samplesA:      all10,
			samplesB:      all10,
			wantSamples:   all10,
			wantPartial:   false,
			wantSkipTrace: true,
		},
		{
			name:          "interior_gap_newest_present_skip_rf2",
			metric:        "interior",
			rf:            2,
			skip:          true,
			denyPartial:   false,
			firstIdx:      1,
			samplesA:      all10,
			samplesB:      interiorGap,
			wantSamples:   interiorGap,
			wantPartial:   false,
			wantSkipTrace: true,
		},
		{
			name:          "interior_gap_newest_present_merge_rf2",
			metric:        "interior",
			rf:            2,
			skip:          false,
			denyPartial:   false,
			firstIdx:      1,
			samplesA:      all10,
			samplesB:      interiorGap,
			wantSamples:   all10,
			wantPartial:   false,
			wantSkipTrace: false,
		},
		{
			name:          "idle_stream_6_of_6_skip_rf2",
			metric:        "idle",
			rf:            2,
			skip:          true,
			denyPartial:   false,
			firstIdx:      1,
			samplesA:      first6,
			samplesB:      first6,
			wantSamples:   first6,
			wantPartial:   false,
			wantSkipTrace: true,
		},
		{
			name:          "idle_stream_6_of_6_skip_rf2_deny_partial",
			metric:        "idle",
			rf:            2,
			skip:          true,
			denyPartial:   true,
			firstIdx:      1,
			samplesA:      first6,
			samplesB:      first6,
			wantSamples:   first6,
			wantPartial:   false,
			wantSkipTrace: true,
		},
		{
			name:          "idle_stream_6_of_6_merge_rf2",
			metric:        "idle",
			rf:            2,
			skip:          false,
			denyPartial:   false,
			firstIdx:      1,
			samplesA:      first6,
			samplesB:      first6,
			wantSamples:   first6,
			wantPartial:   false,
			wantSkipTrace: false,
		},
		{
			name:          "idle_stream_6_of_6_merge_rf2_deny_partial",
			metric:        "idle",
			rf:            2,
			skip:          false,
			denyPartial:   true,
			firstIdx:      1,
			samplesA:      first6,
			samplesB:      first6,
			wantSamples:   first6,
			wantPartial:   false,
			wantSkipTrace: false,
		},
		{
			name:         "unavailable_replica_rf1_marks_partial",
			metric:       "active",
			rf:           1,
			skip:         false,
			denyPartial:  false,
			samplesA:     all10,
			replicaBDown: true,
			wantSamples:  all10,
			wantPartial:  true,
		},
		{
			name:           "unavailable_replica_rf1_deny_partial_returns_503",
			metric:         "active",
			rf:             1,
			skip:           false,
			denyPartial:    true,
			samplesA:       all10,
			replicaBDown:   true,
			wantStatusCode: http.StatusServiceUnavailable,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runCase(t, tc)
		})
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
