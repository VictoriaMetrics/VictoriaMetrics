package remotewrite

import (
	"fmt"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fasttime"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/persistentqueue"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/prompb"
	"github.com/golang/snappy"
)

func TestWriteRequestTrimsUnusedBuffers(t *testing.T) {
	var wr writeRequest
	wr.roundDigits = 100
	big := newTestWriteRequest(6000, 12).Timeseries
	metadata := make([]prompb.MetricMetadata, 1000)
	for i := range metadata {
		metadata[i].MetricFamilyName = fmt.Sprintf("metric_%d", i)
		metadata[i].Help = "metric help string"
		metadata[i].Unit = "seconds"
	}
	push := func(tss []prompb.TimeSeries, mms []prompb.MetricMetadata) {
		t.Helper()
		if !wr.tryPushTimeSeries(tss) || !wr.tryPushMetadata(mms) {
			t.Fatal("unexpected push failure")
		}
		if !reflect.DeepEqual(wr.tss, tss) || !reflect.DeepEqual(wr.mms, mms) {
			t.Fatal("input data did not survive buffer growth")
		}
	}
	caps := func() [6]int {
		return [6]int{cap(wr.tss), cap(wr.mms), cap(wr.labels), cap(wr.samples), cap(wr.buf), cap(wr.metadatabuf)}
	}
	push(big, metadata)
	original := caps()
	wr.resetAt(100)
	// Retain buffers during a short empty period and when a large scrape
	// occurs in the next interval.
	wr.resetAt(115)
	push(big, metadata)
	wr.resetAt(130)
	if got := caps(); got != original {
		t.Fatalf("active buffers were trimmed: got %v; want %v", got, original)
	}
	// One small request and empty flushes in a full interval are enough
	// to release the previously large backing arrays.
	push(big[:1], metadata[:1])
	wr.resetAt(145)
	wr.resetAt(160)
	if got := caps(); got != [6]int{} {
		t.Fatalf("inactive buffer capacity remains: %v", got)
	}
	push(big, metadata)
	wr.resetAt(170)
	wr.resetAt(190)
	if got := caps(); got != original {
		t.Fatalf("buffers used again before the check were trimmed: got %v; want %v", got, original)
	}
	wr.resetAt(220)
	if got := caps(); got != [6]int{} {
		t.Fatalf("idle buffer capacity remains: %v", got)
	}
}

func TestWriteRequestTrimPreservesFailedFlush(t *testing.T) {
	fq := persistentqueue.MustOpenFastQueue(t.TempDir(), "trim-test", 1, 0, true)
	defer fq.MustClose()
	wr := writeRequest{fq: fq, isVMRemoteWrite: &atomic.Bool{}, roundDigits: 100}
	if !fq.TryWriteBlock([]byte("full")) {
		t.Fatal("could not fill queue")
	}
	input := newTestWriteRequest(1, 2).Timeseries
	if !wr.tryPushTimeSeries(input) {
		t.Fatal("could not buffer request")
	}
	wr.lastBufferTrimTime = fasttime.UnixTimestamp() - 60
	if wr.tryFlush() {
		t.Fatal("flush succeeded despite full queue")
	}
	if !reflect.DeepEqual(wr.tss, input) {
		t.Fatal("blocked flush lost pending data")
	}
	if b, ok := fq.MustReadInMemoryBlock(nil); !ok || string(b) != "full" {
		t.Fatal("could not drain original block")
	}
	if !wr.tryFlush() {
		t.Fatal("flush did not succeed after queue drained")
	}
	if len(wr.tss) != 0 {
		t.Fatal("successful flush left pending data")
	}
	block, ok := fq.MustReadInMemoryBlock(nil)
	if !ok {
		t.Fatal("retry did not write data")
	}
	data, err := snappy.Decode(nil, block)
	if err != nil {
		t.Fatalf("cannot decode retry block: %s", err)
	}
	decoder := prompb.GetWriteRequestUnmarshaler()
	defer prompb.PutWriteRequestUnmarshaler(decoder)
	decoded, err := decoder.UnmarshalProtobuf(data)
	if err != nil {
		t.Fatalf("cannot unmarshal retry block: %s", err)
	}
	if !reflect.DeepEqual(decoded.Timeseries, input) {
		t.Fatal("successful retry changed data")
	}
}

func BenchmarkWriteRequestResetBuffers(b *testing.B) {
	for _, n := range []int{1, 6000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			var wr writeRequest
			wr.roundDigits = 100
			tss := newTestWriteRequest(n, 12).Timeseries
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if !wr.tryPushTimeSeries(tss) {
					b.Fatal("could not buffer samples")
				}
				wr.reset()
			}
		})
	}
}
