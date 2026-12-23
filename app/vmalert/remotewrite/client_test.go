package remotewrite

import (
	"context"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/encoding/zstd"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/prompb"
)

func TestClient_Push(t *testing.T) {
	oldMinInterval := *retryMinInterval
	*retryMinInterval = time.Millisecond * 10
	defer func() {
		*retryMinInterval = oldMinInterval
	}()

	testSrv := newRWServer()
	client, err := NewClient(context.Background(), Config{
		Addr:         testSrv.URL,
		MaxBatchSize: 100,
	})
	if err != nil {
		t.Fatalf("failed to create client: %s", err)
	}

	faultySrv := newFaultyRWServer()
	faultyClient, err := NewClient(context.Background(), Config{
		Addr:         faultySrv.URL,
		MaxBatchSize: 50,
	})
	if err != nil {
		t.Fatalf("failed to create faulty client: %s", err)
	}

	r := rand.New(rand.NewSource(1))
	const rowsN = int(1e4)
	for range rowsN {
		s := prompb.TimeSeries{
			Samples: []prompb.Sample{{
				Value:     r.Float64(),
				Timestamp: time.Now().Unix(),
			}},
		}
		err := client.Push(s)
		if err != nil {
			t.Fatalf("unexpected err: %s", err)
		}
		err = faultyClient.Push(s)
		if err != nil {
			t.Fatalf("unexpected err: %s", err)
		}
	}
	if err := client.Close(); err != nil {
		t.Fatalf("failed to close client: %s", err)
	}
	if err := faultyClient.Close(); err != nil {
		t.Fatalf("failed to close faulty client: %s", err)
	}
	got := testSrv.accepted()
	if got != rowsN {
		t.Fatalf("expected to have %d series; got %d", rowsN, got)
	}
	got = faultySrv.accepted()
	if got != rowsN {
		t.Fatalf("expected to have %d series for faulty client; got %d", rowsN, got)
	}
}

func TestClient_BlockOnFullQueue(t *testing.T) {
	srv := newRWServer()
	defer srv.Close()
	c, err := NewClient(context.Background(), Config{
		Addr:             srv.URL,
		Concurrency:      1,
		MaxQueueSize:     1,
		MaxBatchSize:     3,
		BlockOnFullQueue: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	before := GetDroppedRows()
	var wg sync.WaitGroup
	// Leave a partial batch for Close to flush.
	const n = 4
	for i := range n {
		wg.Go(func() {
			s := prompb.TimeSeries{Samples: []prompb.Sample{{Value: float64(i)}}}
			if err := c.Push(s); err != nil {
				t.Errorf("unexpected Push error: %s", err)
			}
		})
	}
	wg.Wait()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if got := srv.accepted(); got != n {
		t.Fatalf("unexpected number of series: got %d; want %d", got, n)
	}
	if got := GetDroppedRows() - before; got != 0 {
		t.Fatalf("unexpected number of dropped rows: got %d; want 0", got)
	}
}

func TestClient_run_maxBatchSizeDuringShutdown(t *testing.T) {
	const batchSize = 20

	f := func(pushCnt, batchCntExpected int) {
		t.Helper()

		// run new server
		bcServer := newBatchCntRWServer()

		// run new client
		rwClient, err := NewClient(context.Background(), Config{
			MaxBatchSize: batchSize,

			// Set everything to 1 to simplify the calculation.
			Concurrency:   1,
			MaxQueueSize:  1000,
			FlushInterval: time.Minute,

			// batch count server
			Addr: bcServer.URL,
		})
		if err != nil {
			t.Fatalf("cannot create remote write client: %s", err)
		}

		// push time series to the client.
		for range pushCnt {
			if err = rwClient.Push(prompb.TimeSeries{
				Labels:  []prompb.Label{{Name: "__name__", Value: "m"}},
				Samples: []prompb.Sample{{Value: 1, Timestamp: 1000}},
			}); err != nil {
				t.Fatalf("cannot time series to the client: %s", err)
			}
		}

		// close the client so the rest ts will be flushed in `shutdown`
		if err = rwClient.Close(); err != nil {
			t.Fatalf("cannot shutdown client: %s", err)
		}

		// finally check how many batches is sent.
		if bcServer.acceptedBatches() != batchCntExpected {
			t.Fatalf("client sent batch count incorrect; got %d; want %d", bcServer.acceptedBatches(), batchCntExpected)
		}
		if pushCnt != bcServer.accepted() {
			t.Fatalf("client sent time series count incorrect; got %d; want %d", bcServer.accepted(), pushCnt)
		}
	}

	// pushCnt % batchSize == 0
	f(batchSize*40, 40)

	//pushCnt % batchSize != 0
	f(batchSize*40+1, 40+1)
}

func newRWServer() *rwServer {
	rw := &rwServer{}
	rw.Server = httptest.NewServer(http.HandlerFunc(rw.handler))
	return rw
}

type rwServer struct {
	acceptedRows atomic.Uint64
	*httptest.Server
}

func (rw *rwServer) accepted() int {
	return int(rw.acceptedRows.Load())
}

func (rw *rwServer) err(w http.ResponseWriter, err error) {
	w.WriteHeader(http.StatusBadRequest)
	w.Write([]byte(err.Error()))
}

func (rw *rwServer) handler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		rw.err(w, fmt.Errorf("bad method %q", r.Method))
		return
	}

	h := r.Header.Get("Content-Encoding")
	if h != "zstd" {
		rw.err(w, fmt.Errorf("header read error: Content-Encoding is not zstd (%q)", h))
	}

	h = r.Header.Get("Content-Type")
	if h != "application/x-protobuf" {
		rw.err(w, fmt.Errorf("header read error: Content-Type is not x-protobuf (%q)", h))
	}

	h = r.Header.Get("X-VictoriaMetrics-Remote-Write-Version")
	if h != "1" {
		rw.err(w, fmt.Errorf("header read error: X-VictoriaMetrics-Remote-Write-Version is not 1 (%q)", h))
	}

	data, err := io.ReadAll(r.Body)
	if err != nil {
		rw.err(w, fmt.Errorf("body read err: %w", err))
		return
	}
	defer func() { _ = r.Body.Close() }()

	b, err := zstd.Decompress(nil, data)
	if err != nil {
		rw.err(w, fmt.Errorf("decode err: %w", err))
		return
	}
	wru := &prompb.WriteRequestUnmarshaler{}
	wr, err := wru.UnmarshalProtobuf(b)
	if err != nil {
		rw.err(w, fmt.Errorf("unmarhsal err: %w", err))
		return
	}
	rw.acceptedRows.Add(uint64(len(wr.Timeseries)))
	w.WriteHeader(http.StatusNoContent)
}

// faultyRWServer sometimes respond with 5XX status code
// or just closes the connection. Is used for testing retries.
type faultyRWServer struct {
	*rwServer

	reqsMu sync.Mutex
	reqs   int
}

func newFaultyRWServer() *faultyRWServer {
	rw := &faultyRWServer{
		rwServer: &rwServer{},
	}
	rw.Server = httptest.NewServer(http.HandlerFunc(rw.handler))
	return rw
}

func (frw *faultyRWServer) handler(w http.ResponseWriter, r *http.Request) {
	frw.reqsMu.Lock()
	reqs := frw.reqs
	frw.reqs++
	if frw.reqs > 5 {
		frw.reqs = 0
	}
	frw.reqsMu.Unlock()

	switch reqs {
	case 0, 1, 2, 3:
		frw.rwServer.handler(w, r)
	case 4:
		hj, _ := w.(http.Hijacker)
		conn, _, _ := hj.Hijack()
		conn.Close()
	case 5:
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte("server overloaded"))
	}
}

type batchCntRWServer struct {
	*rwServer

	batchCnt atomic.Int64 // accepted batch count, which also equals to request count
}

func newBatchCntRWServer() *batchCntRWServer {
	bc := &batchCntRWServer{
		rwServer: &rwServer{},
	}

	bc.Server = httptest.NewServer(http.HandlerFunc(bc.handler))
	return bc
}

func (bc *batchCntRWServer) handler(w http.ResponseWriter, r *http.Request) {
	bc.batchCnt.Add(1)
	bc.rwServer.handler(w, r)
}

func (bc *batchCntRWServer) acceptedBatches() int {
	return int(bc.batchCnt.Load())
}

func TestClient_DoubleClose(t *testing.T) {
	srv := newRWServer()
	defer srv.Close()

	client, err := NewClient(context.Background(), Config{Addr: srv.URL})
	if err != nil {
		t.Fatalf("failed to create client: %s", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("failed to close client: %s", err)
	}
	// Push after Close must return an error
	if err := client.Push(prompb.TimeSeries{}); err == nil {
		t.Fatalf("expected error on Push after Close")
	}
	// the second Close must return an error instead of panic
	if err := client.Close(); err == nil {
		t.Fatalf("expected error on double Close")
	}
}
