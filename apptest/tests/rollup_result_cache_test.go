package tests

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/VictoriaMetrics/VictoriaMetrics/apptest"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fs"
)

func TestClusterRollupResultCache(t *testing.T) {
	fs.MustRemoveDir(t.Name())

	cmpOpt := cmpopts.IgnoreFields(apptest.PrometheusAPIV1QueryResponse{}, "Status", "Data.ResultType")

	tc := apptest.NewTestCase(t)
	defer tc.Stop()
	vmstorage := tc.MustStartVmstorage("vmstorage", []string{
		"-storageDataPath=" + tc.Dir() + "/vmstorage",
		"-retentionPeriod=100y",
	})
	vminsert := tc.MustStartVminsert("vminsert", []string{
		"-storageNode=" + vmstorage.VminsertAddr(),
	})
	vmselect := tc.MustStartVmselect("vmselect", []string{
		"-storageNode=" + vmstorage.VmselectAddr(),
		"-search.tenantCacheExpireDuration=0",
	})

	var tenantLabelsSamples = []string{
		`foo_bar{vm_account_id="5"} 1.00 1652169720000`,                    // 2022-05-10T08:00:00Z'
		`foo_bar{vm_account_id="5",vm_project_id="15"} 3.00 1652169720000`, // 2022-05-10T08:02:00Z
	}

	vminsert.PrometheusAPIV1ImportPrometheus(t, tenantLabelsSamples, apptest.QueryOpts{Tenant: "multitenant"})
	vmstorage.ForceFlush(t)

	want := apptest.NewPrometheusAPIV1QueryResponse(t,
		`{"data":
	   {"result":[
	        {"metric":{"__name__":"foo_bar","vm_account_id":"5","vm_project_id": "0"},"values":[[1652169720,"1"],[1652169780,"1"]]},
	        {"metric":{"__name__":"foo_bar","vm_account_id":"5","vm_project_id":"15"},"values":[[1652169720,"3"],[1652169780,"3"]]}
	               ]
	   }
	}`,
	)

	got := vmselect.PrometheusAPIV1QueryRange(t, `foo_bar{}`, apptest.QueryOpts{
		Tenant:       "multitenant",
		Start:        "2022-05-10T07:59:00.000Z",
		End:          "2022-05-10T08:05:00.000Z",
		Step:         "1m",
		ExtraFilters: []string{`{vm_account_id="5",vm_project_id="15" or vm_account_id="5",vm_project_id="0"}`},
	})
	if diff := cmp.Diff(want, got, cmpOpt); diff != "" {
		t.Errorf("unexpected response (-want, +got):\n%s", diff)
	}

	want = apptest.NewPrometheusAPIV1QueryResponse(t,
		`{"data":
	   {"result":[]}
	}`,
	)

	got = vmselect.PrometheusAPIV1QueryRange(t, `foo_bar{}`, apptest.QueryOpts{
		Tenant:       "multitenant",
		Start:        "2022-05-10T07:59:00.000Z",
		End:          "2022-05-10T08:05:00.000Z",
		Step:         "1m",
		ExtraFilters: []string{`{vm_account_id="99",vm_project_id="99"}`},
	})
	if diff := cmp.Diff(want, got, cmpOpt); diff != "" {
		t.Errorf("unexpected response (-want, +got):\n%s", diff)
	}

	// Multiple extra_filters args are merged with "and" logic.
	want = apptest.NewPrometheusAPIV1QueryResponse(t,
		`{"data":
	   {"result":[
	        {"metric":{"__name__":"foo_bar","vm_account_id":"5","vm_project_id":"15"},"values":[[1652169720,"3"],[1652169780,"3"]]}
	               ]
	   }
	}`,
	)

	got = vmselect.PrometheusAPIV1QueryRange(t, `foo_bar{}`, apptest.QueryOpts{
		Tenant:       "multitenant",
		Start:        "2022-05-10T07:59:00.000Z",
		End:          "2022-05-10T08:05:00.000Z",
		Step:         "1m",
		ExtraFilters: []string{`{vm_account_id="5",vm_project_id="15" or vm_account_id="5",vm_project_id="0"}`, `{vm_project_id="15"}`},
	})
	if diff := cmp.Diff(want, got, cmpOpt); diff != "" {
		t.Errorf("unexpected response (-want, +got):\n%s", diff)
	}
}

// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/12094
func TestClusterInstantRollupResultCachePartialResponse(t *testing.T) {
	fs.MustRemoveDir(t.Name())

	tc := apptest.NewTestCase(t)
	defer tc.Stop()

	vmstorages := make([]*apptest.Vmstorage, 2)
	vminsertAddrs := make([]string, len(vmstorages))
	vmselectAddrs := make([]string, len(vmstorages))
	for i := range vmstorages {
		instance := fmt.Sprintf("vmstorage-%d", i)
		vmstorages[i] = tc.MustStartVmstorage(instance, []string{
			"-storageDataPath=" + tc.Dir() + "/" + instance,
			"-retentionPeriod=100y",
		})
		vminsertAddrs[i] = vmstorages[i].VminsertAddr()
		vmselectAddrs[i] = vmstorages[i].VmselectAddr()
	}
	vminsert := tc.MustStartVminsert("vminsert", []string{
		"-storageNode=" + strings.Join(vminsertAddrs, ","),
	})
	apptest.EnsureBlockingIngestion(t, vminsert, vmstorages)
	vmselect := tc.MustStartVmselect("vmselect", []string{
		"-storageNode=" + strings.Join(vmselectAddrs, ","),
		"-search.minWindowForInstantRollupOptimization=3h",
	})

	const numSeries = 100
	ts := time.Now().Add(-time.Hour).UnixMilli()
	recs := make([]string, numSeries)
	for i := range numSeries {
		recs[i] = fmt.Sprintf("metric_%d %d %d", i, i, ts)
	}
	vminsert.PrometheusAPIV1ImportPrometheus(t, recs, apptest.QueryOpts{})
	tc.ForceFlush(vmstorages...)

	type result struct {
		IsPartial bool
		Series    int
	}
	query := func() result {
		resp := vmselect.PrometheusAPIV1Query(t, `max_over_time({__name__=~"metric_.*"}[3h])`, apptest.QueryOpts{})
		return result{IsPartial: resp.IsPartial, Series: len(resp.Data.Result)}
	}

	tc.StopApp(vmstorages[0].Name())
	tc.Assert(&apptest.AssertOptions{
		Msg:  "unexpected response with one vmstorage stopped",
		Got:  func() any { return query().IsPartial },
		Want: true,
	})

	tc.MustStartVmstorage(vmstorages[0].Name(), []string{
		"-storageDataPath=" + tc.Dir() + "/" + vmstorages[0].Name(),
		"-retentionPeriod=100y",
		"-vminsertAddr=" + vminsertAddrs[0],
		"-vmselectAddr=" + vmselectAddrs[0],
	})
	tc.Assert(&apptest.AssertOptions{
		Msg:     "unexpected response after the vmstorage is back",
		Got:     func() any { return query() },
		Want:    result{IsPartial: false, Series: numSeries},
		Retries: 100,
	})
}
