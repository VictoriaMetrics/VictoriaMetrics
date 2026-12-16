package datadogsketches

import (
	"strings"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/app/vmstorage"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/protoparser/datadogsketches"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/storage"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/storage/metricsmetadata"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/vminsertapi"
)

type testInsertAPI struct {
	metricGroups []string
}

func (api *testInsertAPI) WriteRows(rows []storage.MetricRow) error {
	for i := range rows {
		var mn storage.MetricName
		if err := mn.UnmarshalRaw(rows[i].MetricNameRaw); err != nil {
			return err
		}
		api.metricGroups = append(api.metricGroups, string(mn.MetricGroup))
	}
	return nil
}

func (api *testInsertAPI) WriteMetadata(_ []metricsmetadata.Row) error { return nil }

func (api *testInsertAPI) IsReadOnly() bool { return false }

func TestInsertRowsTagNames(t *testing.T) {
	f := func(tags []string) {
		t.Helper()

		api := &testInsertAPI{}
		apiOrig := vmstorage.VMInsertAPI
		vmstorage.VMInsertAPI = vminsertapi.API(api)
		defer func() {
			vmstorage.VMInsertAPI = apiOrig
		}()

		sketches := []*datadogsketches.Sketch{{
			Metric: "process.cpu",
			Tags:   tags,
			Dogsketches: []*datadogsketches.Dogsketch{{
				Ts:  1,
				Cnt: 1,
				Min: 1,
				Max: 1,
				Sum: 1,
			}},
		}}
		if err := insertRows(sketches, nil); err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		if len(api.metricGroups) == 0 {
			t.Fatalf("no rows have been stored")
		}
		for _, mg := range api.metricGroups {
			if !strings.HasPrefix(mg, "process.cpu") {
				t.Fatalf("unexpected metric name %q for tags %q; want a name starting with process.cpu; got all names %q",
					mg, tags, api.metricGroups)
			}
		}
	}

	f(nil)
	f([]string{"env:prod"})

	// Tags with an empty name must be skipped, since an empty label name
	// is equal to __name__ at the ingestion path, so such a tag replaces the metric name.
	f([]string{":prod"})
	f([]string{""})
	f([]string{"env:prod", ":oops"})
}
