package promql

import (
	"strings"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/app/vmselect/netstorage"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/storage"
)

func TestGroupJoinMemoryLimit(t *testing.T) {
	f := func(q string, maxMemory int64, errExpected bool) {
		t.Helper()
		defer func(n int64) { maxMemoryPerQuery.N = n }(maxMemoryPerQuery.N)
		maxMemoryPerQuery.N = maxMemory
		ec := &EvalConfig{
			Start:              1000e3,
			End:                2000e3,
			Step:               200e3,
			MaxPointsPerSeries: 1e4,
			MaxSeries:          1000,
			RoundDigits:        100,
		}
		_, err := Exec(nil, ec, q, false)
		if errExpected {
			if err == nil {
				t.Fatalf("expecting non-nil error on %q", q)
			}
			if !strings.Contains(err.Error(), "-search.maxMemoryPerQuery") {
				t.Fatalf("unexpected error on %q: %s", q, err)
			}
			return
		}
		if err != nil {
			t.Fatalf("unexpected error on %q: %s", q, err)
		}
	}

	manyToMany := `(label_set(1, "a", "1"), label_set(2, "a", "2")) * on(x) group_right(a) (label_set(3, "b", "1"), label_set(4, "b", "2"))`
	f(manyToMany, 0, false)
	f(manyToMany, 100e3, false)
	f(manyToMany, 4000, true)

	manyToManyLeft := `(label_set(3, "b", "1"), label_set(4, "b", "2")) * on(x) group_left(a) (label_set(1, "a", "1"), label_set(2, "a", "2"))`
	f(manyToManyLeft, 4000, true)

	oneToMany := `label_set(1, "a", "1") * on(x) group_right(a) (label_set(3, "b", "1"), label_set(4, "b", "2"))`
	f(oneToMany, 1, false)

	mergedOneSide := `(label_set(3, "b", "1"), label_set(4, "b", "2")) * on(x) group_left() (label_set(time() > 1500, "a", "1"), label_set(time() <= 1500, "a", "2"))`
	f(mergedOneSide, 3000, false)
	f(mergedOneSide, 2000, true)

	mergedOneSideWithLabel := `(label_set(3, "b", "1"), label_set(4, "b", "2")) * on(x) group_left(c) (label_set(time() > 1500, "a", "1", "c", "1"), label_set(time() <= 1500, "a", "2", "c", "1"))`
	f(mergedOneSideWithLabel, 3000, false)
}

func TestGroupJoinMergedOneSide(t *testing.T) {
	ec := &EvalConfig{
		Start:              1000e3,
		End:                2000e3,
		Step:               200e3,
		MaxPointsPerSeries: 1e4,
		MaxSeries:          1000,
		RoundDigits:        100,
	}
	q := `sort((label_set(3, "b", "1"), label_set(4, "b", "2")) * on(x) group_left(c) (label_set(time() > 1500, "a", "1", "c", "x"), label_set(time() <= 1500, "a", "2", "c", "x")))`
	result, err := Exec(nil, ec, q, false)
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	timestampsExpected := []int64{1000e3, 1200e3, 1400e3, 1600e3, 1800e3, 2000e3}
	metricNameExpected := storage.MetricName{}
	r1 := netstorage.Result{
		MetricName: metricNameExpected,
		Values:     []float64{3000, 3600, 4200, 4800, 5400, 6000},
		Timestamps: timestampsExpected,
	}
	r1.MetricName.Tags = []storage.Tag{{Key: []byte("b"), Value: []byte("1")}, {Key: []byte("c"), Value: []byte("x")}}
	r2 := netstorage.Result{
		MetricName: metricNameExpected,
		Values:     []float64{4000, 4800, 5600, 6400, 7200, 8000},
		Timestamps: timestampsExpected,
	}
	r2.MetricName.Tags = []storage.Tag{{Key: []byte("b"), Value: []byte("2")}, {Key: []byte("c"), Value: []byte("x")}}
	testResultsEqual(t, result, []netstorage.Result{r1, r2})
}
