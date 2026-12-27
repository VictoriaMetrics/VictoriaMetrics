package remotewrite

import (
	"math"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/prompb"
)

func TestTryPushTimeSeriesDoesNotMutateSourceSamples(t *testing.T) {
	shared := []prompb.TimeSeries{{
		Labels:  []prompb.Label{{Name: "__name__", Value: "cpu"}},
		Samples: []prompb.Sample{{Value: 1.234567, Timestamp: 1000}},
	}}

	wrRounded := &writeRequest{
		roundDigits:        1,
		significantFigures: 0,
	}
	if !wrRounded.tryPushTimeSeries(shared) {
		t.Fatal("tryPushTimeSeries returned false")
	}
	if got := shared[0].Samples[0].Value; got != 1.234567 {
		t.Fatalf("source sample was mutated to %v; want 1.234567", got)
	}
	if got := wrRounded.tss[0].Samples[0].Value; math.Abs(got-1.2) > 1e-9 {
		t.Fatalf("rounded sample = %v; want 1.2", got)
	}

	wrPlain := &writeRequest{
		roundDigits:        100,
		significantFigures: 0,
	}
	if !wrPlain.tryPushTimeSeries(shared) {
		t.Fatal("tryPushTimeSeries returned false")
	}
	if got := wrPlain.tss[0].Samples[0].Value; got != 1.234567 {
		t.Fatalf("unrounded sample = %v; want 1.234567", got)
	}
}
