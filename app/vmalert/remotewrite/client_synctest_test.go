//go:build synctest

package remotewrite

import (
	"testing"
	"testing/synctest"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/prompb"
)

func TestClient_FullQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Leave the queue without a worker so we control when space becomes available.
		c := &Client{input: make(chan prompb.TimeSeries, 1), maxQueueSize: 1}
		s := prompb.TimeSeries{Samples: []prompb.Sample{{Value: 1}}}
		c.input <- s
		before := GetDroppedRows()
		if err := c.Push(s); err == nil {
			t.Fatal("expected an error on a full queue")
		}
		if got := GetDroppedRows() - before; got != 1 {
			t.Fatalf("unexpected number of dropped rows: got %d; want 1", got)
		}

		c.blockOnFullQueue = true
		done := make(chan error, 1)
		go func() { done <- c.Push(s) }()
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("Push returned while the queue was full: %v", err)
		default:
		}
		<-c.input
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if len(c.input) != 1 || GetDroppedRows() != before+1 {
			t.Fatal("expected Push to enqueue the series without dropping any more rows")
		}
	})
}
