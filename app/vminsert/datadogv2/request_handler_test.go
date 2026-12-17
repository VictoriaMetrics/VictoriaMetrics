package datadogv2

import (
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/app/vmstorage"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/protoparser/datadogv2"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/storage"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/storage/metricsmetadata"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/vminsertapi"
)

type testInsertAPI struct {
	metricNames []string
}

func (api *testInsertAPI) WriteRows(rows []storage.MetricRow) error {
	for i := range rows {
		var mn storage.MetricName
		if err := mn.UnmarshalRaw(rows[i].MetricNameRaw); err != nil {
			return err
		}
		api.metricNames = append(api.metricNames, mn.String())
	}
	return nil
}

func (api *testInsertAPI) WriteMetadata(_ []metricsmetadata.Row) error { return nil }

func (api *testInsertAPI) IsReadOnly() bool { return false }

func TestInsertRowsTagNames(t *testing.T) {
	f := func(tags []string, resultExpected string) {
		t.Helper()

		api := &testInsertAPI{}
		apiOrig := vmstorage.VMInsertAPI
		vmstorage.VMInsertAPI = vminsertapi.API(api)
		defer func() {
			vmstorage.VMInsertAPI = apiOrig
		}()

		series := []datadogv2.Series{{
			Metric: "process.cpu",
			Tags:   tags,
			Points: []datadogv2.Point{{Timestamp: 1, Value: 2}},
		}}
		if err := insertRows(series, nil); err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		if len(api.metricNames) != 1 {
			t.Fatalf("unexpected number of stored rows; got %d; want 1", len(api.metricNames))
		}
		if api.metricNames[0] != resultExpected {
			t.Fatalf("unexpected stored metric name;\ngot\n%s\nwant\n%s", api.metricNames[0], resultExpected)
		}
	}

	f(nil, `process.cpu{}`)
	f([]string{"env:prod"}, `process.cpu{env="prod"}`)

	// Tags with an empty name must be skipped, since an empty label name
	// is equal to __name__ at the ingestion path, so such a tag replaces the metric name.
	f([]string{":prod"}, `process.cpu{}`)
	f([]string{""}, `process.cpu{}`)
	f([]string{"env:prod", ":oops"}, `process.cpu{env="prod"}`)
}
