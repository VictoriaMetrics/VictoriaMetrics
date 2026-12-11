package notifier

import (
	"testing"
	"time"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/prompb"
	metricset "github.com/VictoriaMetrics/metrics"
)

func TestBlackHoleNotifier_Send(t *testing.T) {
	bh := newBlackHoleNotifier()
	bh.Send([]Alert{{
		GroupID:     0,
		Name:        "alert0",
		Start:       time.Now().UTC(),
		End:         time.Now().UTC(),
		Annotations: map[string]string{"a": "b", "c": "d", "e": "f"},
	}}, [][]prompb.Label{{}}, nil)

	alertCount := bh.metrics.alertsSent.Get()
	if alertCount != 1 {
		t.Fatalf("expect value 1; instead got %d", alertCount)
	}
}

func TestBlackHoleNotifier_Close(t *testing.T) {
	bh := newBlackHoleNotifier()
	bh.Send([]Alert{{
		GroupID:     0,
		Name:        "alert0",
		Start:       time.Now().UTC(),
		End:         time.Now().UTC(),
		Annotations: map[string]string{"a": "b", "c": "d", "e": "f"},
	}}, [][]prompb.Label{{}}, nil)

	bh.Close()

	defaultMetrics := metricset.GetDefaultSet()
	alertMetricName := "vmalert_alerts_sent_total{addr=\"blackhole\"}"
	for _, name := range defaultMetrics.ListMetricNames() {
		if name == alertMetricName {
			t.Fatalf("Metric name should have unregistered.But still present")
		}
	}
}
