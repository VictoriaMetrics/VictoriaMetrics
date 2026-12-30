package datasource

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/prompb"
)

func TestParseGraphiteResponse(t *testing.T) {
	f := func(body string, metricsExpected []Metric) {
		t.Helper()

		resp := &http.Response{
			Body: io.NopCloser(strings.NewReader(body)),
		}
		result, err := parseGraphiteResponse(resp)
		if err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		if len(result.Data) != len(metricsExpected) {
			t.Fatalf("unexpected number of metrics; got %d; want %d; metrics: %+v", len(result.Data), len(metricsExpected), result.Data)
		}
		metricsEqual(t, result.Data, metricsExpected)
	}

	newMetric := func(value float64, timestamp int64) Metric {
		return Metric{
			Labels:     []prompb.Label{{Name: "name", Value: "foo"}},
			Values:     []float64{value},
			Timestamps: []int64{timestamp},
		}
	}

	// no datapoints
	f(`[{"target":"foo","tags":{"name":"foo"},"datapoints":[]}]`, nil)

	// the last datapoint has a value
	f(`[{"target":"foo","tags":{"name":"foo"},"datapoints":[[10,60],[null,70],[20,80]]}]`, []Metric{newMetric(20, 80)})

	// zero is a regular value
	f(`[{"target":"foo","tags":{"name":"foo"},"datapoints":[[10,60],[0,70]]}]`, []Metric{newMetric(0, 70)})

	// the last datapoints are null
	f(`[{"target":"foo","tags":{"name":"foo"},"datapoints":[[10,60],[20,70],[null,80],[null,90]]}]`, []Metric{newMetric(20, 70)})

	// all the datapoints are null
	f(`[{"target":"foo","tags":{"name":"foo"},"datapoints":[[null,60],[null,70]]}]`, nil)

	// a series with null datapoints only doesn't affect other series
	f(`[{"target":"bar","tags":{"name":"bar"},"datapoints":[[null,60]]},{"target":"foo","tags":{"name":"foo"},"datapoints":[[10,60]]}]`, []Metric{newMetric(10, 60)})
}
