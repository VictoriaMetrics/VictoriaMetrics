package tests

import (
	"net/http"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/apptest"
)

func TestSingleIngestionLatency(t *testing.T) {
	tc := apptest.NewTestCase(t)
	defer tc.Stop()
	vmsingle := tc.MustStartDefaultVmsingle()
	vmagent := tc.MustStartDefaultRWVmagent("vmagent", []string{
		"-remoteWrite.url=http://" + vmsingle.HTTPAddr() + "/api/v1/write",
		"-enableMultitenantHandlers",
	})
	defer tc.StopApp("vmagent")

	t.Run("vmsingle", func(t *testing.T) {
		testIngestionLatency(t, tc.Client(), vmsingle, "vminsert_http_request_duration_seconds", false, "")
		vmsingle.GetIntMetric(t, "vminsert_request_duration_seconds_count ")
	})
	t.Run("vmagent", func(t *testing.T) {
		testIngestionLatency(t, tc.Client(), vmagent, "vmagent_http_request_duration_seconds", false, "", "/insert/17")
	})
}

func TestClusterIngestionLatency(t *testing.T) {
	tc := apptest.NewTestCase(t)
	defer tc.Stop()
	vmstorage := tc.MustStartVmstorage("vmstorage", []string{
		"-storageDataPath=" + tc.Dir() + "/vmstorage",
	})
	vminsert := tc.MustStartVminsert("vminsert", []string{
		"-storageNode=" + vmstorage.VminsertAddr(),
	})
	defer tc.StopApp("vminsert")

	t.Run("vminsert", func(t *testing.T) {
		testIngestionLatency(t, tc.Client(), vminsert, "vminsert_http_request_duration_seconds", true, "/insert/17", "/insert/23")
		vminsert.GetIntMetric(t, "vminsert_request_duration_seconds_count ")
	})

	vmagent := tc.MustStartDefaultRWVmagent("vmagent", []string{
		"-remoteWrite.url=http://" + vminsert.HTTPAddr() + "/insert/17/prometheus/api/v1/write",
		"-enableMultitenantHandlers",
	})
	defer tc.StopApp("vmagent")

	t.Run("vmagent", func(t *testing.T) {
		testIngestionLatency(t, tc.Client(), vmagent, "vmagent_http_request_duration_seconds", false, "", "/insert/17")
	})
}

type ingestionMetricsApp interface {
	HTTPAddr() string
	GetMetricsByPrefix(t *testing.T, prefix string) []float64
}

func testIngestionLatency(t *testing.T, client *apptest.Client, app ingestionMetricsApp, metric string, cluster bool, prefixes ...string) {
	t.Helper()
	for _, prefix := range prefixes {
		url := "http://" + app.HTTPAddr() + prefix
		post := func(path, data string, headers http.Header, wantStatus int) {
			t.Helper()
			body, status := client.Post(t, url+path, []byte(data), headers)
			if status != wantStatus {
				t.Fatalf("POST %s returned %d, want %d: %s", path, status, wantStatus, body)
			}
		}

		post("/prometheus/api/v1/import/prometheus/metrics/job/latency_test", "latency_test 1\n", nil, http.StatusOK)
		post("/influx/api/v2/write", "latency_test value=1\n", nil, http.StatusNoContent)
		post("/influx/write", "invalid gzip body", http.Header{"Content-Encoding": {"gzip"}}, http.StatusBadRequest)
		if body, status := client.Get(t, url+"/influx/health", nil); status != http.StatusOK {
			t.Fatalf("GET /influx/health returned %d, want 200: %s", status, body)
		}
	}

	checkCount := func(path, protocol string, want int) {
		t.Helper()
		name := metric + `_count{path="` + path + `", protocol="` + protocol + `"}`
		got := app.GetMetricsByPrefix(t, name+" ")
		if len(got) != 1 || got[0] != float64(want) {
			t.Errorf("%s samples = %v, want [%d]", name, got, want)
		}
	}
	prometheusPath := "/api/v1/import/prometheus"
	influxPath := "/influx/write"
	if cluster {
		prometheusPath = "/insert/{}/prometheus" + prometheusPath
		influxPath = "/insert/{}" + influxPath
	}
	checkCount(prometheusPath, "prometheusimport", len(prefixes))
	checkCount(influxPath, "influx", 2*len(prefixes))

	counts := app.GetMetricsByPrefix(t, metric+"_count")
	if len(counts) != 2 {
		t.Errorf("got %d ingestion histogram label sets, want 2", len(counts))
	}
}
