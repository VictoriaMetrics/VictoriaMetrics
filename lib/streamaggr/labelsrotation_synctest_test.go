//go:build synctest

package streamaggr

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/prompb"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/protoparser/prometheus"
)

func TestLabelsRotationKeepsAggregationState(t *testing.T) {
	// The longest series lifetime is staleness_interval + 3*interval = 4m, so the rotation window must exceed it.
	const config = `
- interval: 1m
  without: [pod]
  outputs: [total, total_prometheus, increase, rate_sum, count_series, sum_samples]
- interval: 1m
  dedup_interval: 30s
  by: [job]
  outputs: [total, rate_avg]
`
	const rotationWindow = 5 * time.Minute

	run := func(rotate bool) (string, int) {
		t.Helper()

		var tssOutput []prompb.TimeSeries
		rotations := 0
		synctest.Test(t, func(t *testing.T) {
			var tssOutputLock sync.Mutex
			pushFunc := func(tss []prompb.TimeSeries) {
				tssOutputLock.Lock()
				tssOutput = appendClonedTimeseries(tssOutput, tss)
				tssOutputLock.Unlock()
			}
			a, err := LoadFromData([]byte(config), pushFunc, nil, "some_alias")
			if err != nil {
				t.Fatalf("cannot initialize aggregators: %s", err)
			}

			// Shift pushes from flush borders in order to avoid flaky results.
			time.Sleep(time.Millisecond)
			lastRotation := time.Now()
			for i := range 240 {
				// Stable series and series with pod label changing every 5 minutes.
				input := fmt.Sprintf(`requests_total{job="stable",pod="stable"} %d
requests_total{job="churn",pod="pod-%d"} %d
requests_total{job="churn",pod="pod-%d"} %d
`, 10*i, i/20, i%20, i/20+1000, 2*(i%20))
				tss := prometheus.MustParsePromMetrics(input, time.Now().UnixMilli())
				a.Push(tss, nil)
				time.Sleep(15 * time.Second)

				// Rotate lc directly, since the rotator started by startLabelsRotator uses -streamAggr.rotationWindow=0 in tests.
				if rotate && time.Since(lastRotation) >= rotationWindow {
					lc.RotateGen()
					rotations++
					lastRotation = time.Now()
				}
			}
			a.MustStop()
		})
		return timeSeriessToString(tssOutput), rotations
	}

	outputExpected, _ := run(false)
	output, rotations := run(true)
	// 60 minutes with 5m rotation window. Labels are freed starting from the third rotation.
	if rotations < 11 {
		t.Fatalf("unexpected number of rotations; got %d; want at least 11", rotations)
	}
	if output != outputExpected {
		t.Fatalf("unexpected output with labels rotation:\n%s", diffLines(output, outputExpected))
	}
	if !strings.Contains(output, `requests_total:1m_without_pod_total{job="stable"}`) {
		t.Fatalf("missing expected output series in\n%s", output)
	}
}

func diffLines(got, want string) string {
	gotLines := strings.Split(got, "\n")
	wantLines := strings.Split(want, "\n")
	var sb strings.Builder
	for i := range max(len(gotLines), len(wantLines)) {
		var g, w string
		if i < len(gotLines) {
			g = gotLines[i]
		}
		if i < len(wantLines) {
			w = wantLines[i]
		}
		if g != w {
			fmt.Fprintf(&sb, "line %d:\n  got:  %s\n  want: %s\n", i, g, w)
		}
	}
	return sb.String()
}
