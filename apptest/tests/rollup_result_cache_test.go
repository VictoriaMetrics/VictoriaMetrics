package tests

import (
	"fmt"
	"testing"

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

// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/12214
func TestSingleRollupResultCacheAggrLimit(t *testing.T) {
	fs.MustRemoveDir(t.Name())

	tc := apptest.NewTestCase(t)
	defer tc.Stop()
	sut := tc.MustStartVmsingle("vmsingle", []string{
		"-storageDataPath=" + tc.Dir() + "/vmsingle",
		"-retentionPeriod=100y",
		// The import of historical samples must not reset the cache between the queries below.
		"-search.disableAutoCacheReset",
	})

	const minute = int64(60_000)
	add := func(samples []string, group string, value int, from, to, step int64) []string {
		for ts := from; ts <= to; ts += step {
			samples = append(samples, fmt.Sprintf(`m{g=%q} %d %d`, group, value, ts))
		}
		return samples
	}

	// The cached part of the range query has the groups a and b, while the new part has the groups b and c.
	rangeStart := int64(1652169600_000) // 2022-05-10T08:00:00Z
	var samples []string
	samples = add(samples, "a", 1, rangeStart, rangeStart+20*minute, minute)
	samples = add(samples, "b", 2, rangeStart, rangeStart+60*minute, minute)
	samples = add(samples, "c", 3, rangeStart+40*minute, rangeStart+60*minute, minute)

	// The cached part of the instant query has the group d, while the new part has the group e.
	instantTime := int64(1652198400_000) // 2022-05-10T16:00:00Z
	samples = add(samples, "d", 1, instantTime-350*minute, instantTime-60*minute, 10*minute)
	samples = add(samples, "e", 1, instantTime+minute, instantTime+2*minute, minute)

	sut.PrometheusAPIV1ImportPrometheus(t, samples, apptest.QueryOpts{})
	sut.ForceFlush(t)

	// checkLimitedResult verifies that got has limit series and every series equals the series for the same group in all.
	checkLimitedResult := func(got, all *apptest.PrometheusAPIV1QueryResponse, groups, limit int) {
		t.Helper()
		if len(all.Data.Result) != groups {
			t.Fatalf("unexpected number of series without limit; got %d; want %d", len(all.Data.Result), groups)
		}
		if len(got.Data.Result) != limit {
			t.Fatalf("unexpected number of series with limit; got %d; want %d", len(got.Data.Result), limit)
		}
		for _, r := range got.Data.Result {
			var want *apptest.QueryResult
			for _, a := range all.Data.Result {
				if a.Metric["g"] == r.Metric["g"] {
					want = a
				}
			}
			if diff := cmp.Diff(want, r); diff != "" {
				t.Fatalf("unexpected series for the group %q (-want, +got):\n%s", r.Metric["g"], diff)
			}
		}
	}

	// Range query: the first query fills the cache, the second one gets a partial cache hit.
	rangeOpts := apptest.QueryOpts{Start: "2022-05-10T08:00:00.000Z", End: "2022-05-10T08:30:00.000Z", Step: "1m"}
	sut.PrometheusAPIV1QueryRange(t, `sum(m{g=~"a|b|c"}) by (g) limit 2`, rangeOpts)
	rangeOpts.End = "2022-05-10T09:00:00.000Z"
	got := sut.PrometheusAPIV1QueryRange(t, `sum(m{g=~"a|b|c"}) by (g) limit 2`, rangeOpts)
	all := sut.PrometheusAPIV1QueryRange(t, `sum(m{g=~"a|b|c"}) by (g)`, rangeOpts)
	checkLimitedResult(got, all, 3, 2)

	// Instant query: the first query fills the cache, the second one uses the cached value 5 minutes later.
	sut.PrometheusAPIV1Query(t, `sum(count_over_time(m{g=~"d|e"}[6h])) by (g) limit 1`, apptest.QueryOpts{Time: "2022-05-10T16:00:00.000Z"})
	instantOpts := apptest.QueryOpts{Time: "2022-05-10T16:05:00.000Z"}
	got = sut.PrometheusAPIV1Query(t, `sum(count_over_time(m{g=~"d|e"}[6h])) by (g) limit 1`, instantOpts)
	all = sut.PrometheusAPIV1Query(t, `sum(count_over_time(m{g=~"d|e"}[6h])) by (g)`, instantOpts)
	checkLimitedResult(got, all, 2, 1)
}
