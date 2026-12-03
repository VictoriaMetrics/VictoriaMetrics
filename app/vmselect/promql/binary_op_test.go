package promql

import (
	"strings"
	"testing"
)

func TestGroupJoinMemoryLimit(t *testing.T) {
	f := func(q string, maxMemory int64, errExpected bool) {
		t.Helper()
		defer func(n int64) { maxMemoryPerQuery.N = n }(maxMemoryPerQuery.N)
		maxMemoryPerQuery.N = maxMemory
		ec := &EvalConfig{
			Start:              1000,
			End:                2000,
			Step:               100,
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
}
