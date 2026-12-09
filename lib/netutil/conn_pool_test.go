package netutil

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/handshake"
	"github.com/VictoriaMetrics/metrics"
)

func TestConnPoolStartStopSerial(t *testing.T) {
	ms := metrics.NewSet()
	testConnPoolStartStop(t, "foobar", ms)
	ms.UnregisterAllMetrics()
}

func TestConnPoolStartStopConcurrent(t *testing.T) {
	ms := metrics.NewSet()
	concurrency := 5
	ch := make(chan struct{})
	for i := range concurrency {
		name := fmt.Sprintf("foobar_%d", i)
		go func() {
			testConnPoolStartStop(t, name, ms)
			ch <- struct{}{}
		}()
	}
	tc := time.NewTimer(time.Second * 5)
	for range concurrency {
		select {
		case <-tc.C:
			t.Fatalf("timeout")
		case <-ch:
		}
	}
	tc.Stop()
	ms.UnregisterAllMetrics()
}

func testConnPoolStartStop(t *testing.T, name string, ms *metrics.Set) {
	dialTimeout := 5 * time.Second
	compressLevel := 1
	var cps []*ConnPool
	for i := range 5 {
		addr := fmt.Sprintf("host-%d", i)
		cp := NewConnPool(ms, name, addr, handshake.VMSelectClient, compressLevel, dialTimeout, 0)
		cps = append(cps, cp)
	}
	for _, cp := range cps {
		cp.MustStop()
		// Make sure that Get works properly after MustStop()
		c, err := cp.Get(t.Context())
		if err == nil {
			t.Fatalf("expecting non-nil error after MustStop()")
		}
		if c != nil {
			t.Fatalf("expecting nil conn after MustStop()")
		}
	}
}

// TestGetPutDialConnectionPool test the concurrent dial limit of the connection pool.
// It simulates 256 concurrent goroutine to get new connections, while the concurrent dial limit shouldn't be more than 64.
// After the first 64 goroutines got connections, the rest 192 goroutines will race for the `select-case`.
// Only 64 of them have chance to create new connections while the rest will go to the default case and try to obtain
// used connections.
//
// Without extra logging or metrics, it's hard to verify if all the paths are covered. But the coverage report shows it
// does.
func TestGetPutDialConnectionPool(t *testing.T) {
	mockSvr := newMockServer()
	addr, _ := url.Parse(mockSvr.URL)
	cp := NewConnPool(metrics.NewSet(), "test-pool", addr.Host, mockHandshake, 1, 5*time.Second, 0)

	concurrency := 256
	connChan := make(chan *handshake.BufferedConn, concurrency)

	// concurrent create connections
	for range concurrency {
		go func() {
			conn, err := cp.Get(t.Context())
			if err != nil {
				t.Errorf("get conn from connection pool err:%v", err)
				panic(err)
			}
			connChan <- conn
		}()
	}

	// concurrent return connections to pool.
	var wg sync.WaitGroup
	for range concurrency {
		wg.Go(func() {
			conn := <-connChan
			time.Sleep(time.Millisecond * 10)
			cp.Put(conn)
		})
	}
	wg.Wait()
}

func TestConnPoolGetExistingOrDialNewConn(t *testing.T) {
	mockSvr := newMockServer()
	addr, _ := url.Parse(mockSvr.URL)
	cp := NewConnPool(metrics.NewSet(), "test-pool", addr.Host, mockHandshake, 1, 5*time.Second, 0)

	conn, err := cp.Get(t.Context())
	if err != nil {
		t.Fatalf("could not get conn from connection pool: %v", err)
	}
	cp.Put(conn)
	if len(cp.conns) != 1 {
		t.Fatalf("expecting 1 connection in the pool, but got %d", len(cp.conns))
	}
	// dail a new conn rather than getting one from pool.
	conn, err = cp.Dial(t.Context())
	if err != nil {
		t.Fatalf("could not create new conn: %v", err)
	}
	cp.Put(conn)
	if len(cp.conns) != 2 {
		t.Fatalf("expecting 2 connection in the pool, but got %d", len(cp.conns))
	}

}

// TestConnPoolDialFailFastOnUnavailableAddr verifies that Dial returns the recorded
// dial error immediately when the remote addr is known to be unavailable, instead of
// waiting for a free slot in concurrentDialsCh and re-dialing.
// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/12132
func TestConnPoolDialFailFastOnUnavailableAddr(t *testing.T) {
	// "host-0" misses the port, so the initial dial in NewConnPool fails instantly
	// and the pool records the dial error.
	cp := NewConnPool(metrics.NewSet(), "test-pool", "host-0", handshake.VMSelectClient, 1, 100*time.Millisecond, 0)
	defer cp.MustStop()

	// Detach cp from the global registry, so the once-a-second checkAvailability
	// probe cannot re-dial and overwrite cp.lastDialError or increment
	// cp.d.dialErrors while the assertions below run. cp is re-registered by the
	// deferred call below, so MustStop can find it.
	connPoolsMu.Lock()
	for i, cpTmp := range connPools {
		if cpTmp == cp {
			connPools = append(connPools[:i], connPools[i+1:]...)
			break
		}
	}
	connPoolsMu.Unlock()
	defer func() {
		connPoolsMu.Lock()
		connPools = append(connPools, cp)
		connPoolsMu.Unlock()
	}()

	cp.mu.Lock()
	if len(cp.conns) != 0 {
		cp.mu.Unlock()
		t.Fatalf("expecting no connections in the pool to an unavailable addr")
	}
	wantErr := cp.lastDialError
	cp.mu.Unlock()
	if wantErr == nil {
		t.Fatalf("expecting non-nil lastDialError for an unavailable addr")
	}

	// Occupy all the dial slots, so a Dial that waits for a free slot would block
	// until the ctx deadline.
	for range cap(cp.concurrentDialsCh) {
		cp.concurrentDialsCh <- struct{}{}
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	dials := cp.d.dialErrors.Get()
	bc, err := cp.Dial(ctx)
	if err == nil {
		t.Fatalf("expecting non-nil error from Dial on an unavailable addr")
	}
	if bc != nil {
		t.Fatalf("expecting nil conn from Dial on an unavailable addr")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Dial must not wait for a free dial slot on an unavailable addr")
	}
	if err != wantErr {
		t.Fatalf("Dial must return the recorded dial error %q; got %q", wantErr, err)
	}
	if n := cp.d.dialErrors.Get(); n != dials {
		t.Fatalf("Dial must not attempt a new dial on an unavailable addr; got %d dial errors, want %d", n, dials)
	}
}

// mockServer does nothing. It only acts as a tcp server for connection test.
type mockServer struct {
	*httptest.Server
}

func newMockServer() *mockServer {
	var s mockServer
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(""))
	}))
	return &s
}

func mockHandshake(c net.Conn, _ int) (*handshake.BufferedConn, error) {
	bc := &handshake.BufferedConn{
		Conn: c,
	}
	return bc, nil
}
