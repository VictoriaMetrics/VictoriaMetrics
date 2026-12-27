package netstorage

import (
	"slices"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/app/vmselect/searchutil"
)

func TestParseStorageNodeLabelFilterFailure(t *testing.T) {
	f := func(s string) {
		t.Helper()
		if _, err := parseStorageNodeLabelFilter(s); err == nil {
			t.Fatalf("expecting non-nil error for -storageNode.labelFilter=%q", s)
		}
	}

	// missing `=`
	f(`region=eu-1^^eu-2`)

	// empty pair
	f(`region=eu-1^^`)

	// empty label name
	f(`=eu-1`)

	// empty label value
	f(`region=`)

	// metric name
	f(`__name__=up`)

	// tenant labels
	f(`vm_account_id=1`)
	f(`vm_project_id=1`)
}

func TestStorageNodeLabelFilterMayMatchFilterss(t *testing.T) {
	f := func(labelFilter, query string, resultExpected bool) {
		t.Helper()
		snlf, err := parseStorageNodeLabelFilter(labelFilter)
		if err != nil {
			t.Fatalf("cannot parse -storageNode.labelFilter=%q: %s", labelFilter, err)
		}
		tfss, err := searchutil.ParseMetricSelector(query)
		if err != nil {
			t.Fatalf("cannot parse query %q: %s", query, err)
		}
		result := snlf.mayMatchFilterss(newTagFilterMatchers(tfss))
		if result != resultExpected {
			t.Fatalf("unexpected result for -storageNode.labelFilter=%s and query %s; got %v; want %v", labelFilter, query, result, resultExpected)
		}
	}

	// the query has no filters on the labels from the label filter
	f(`region=eu-1`, `up{}`, true)
	f(`region=eu-1`, `up{job="foo"}`, true)

	// `=` query filter
	f(`region=eu-1`, `up{region="eu-1"}`, true)
	f(`region=eu-1`, `up{region="eu-2"}`, false)

	// `!=` query filter
	f(`region=eu-1`, `up{region!="eu-2"}`, true)
	f(`region=eu-1`, `up{region!="eu-1"}`, false)

	// `=~` query filter
	f(`region=eu-1`, `up{region=~"eu-.*"}`, true)
	f(`region=eu-1`, `up{region=~"us-.*"}`, false)
	f(`region=eu-1`, `up{region=~"eu"}`, false)

	// `!~` query filter
	f(`region=eu-1`, `up{region!~"us-.*"}`, true)
	f(`region=eu-1`, `up{region!~"eu-.*"}`, false)

	// the query filter matches only series without the label
	f(`region=eu-1`, `up{region=""}`, false)

	// multiple query filters for the same label
	f(`region=eu-1`, `up{region=~"eu-.*",region!="eu-1"}`, false)
	f(`region=eu-1`, `up{region=~"eu-.*",region!="eu-2"}`, true)

	// multiple values for the same label
	f(`region=us-east^^region=us-west`, `up{region="us-west"}`, true)
	f(`region=us-east^^region=us-west`, `up{region!="us-east"}`, true)
	f(`region=us-east^^region=us-west`, `up{region!~"us-.*"}`, false)

	// query filters are checked separately, so no value has to match all of them
	f(`region=us-east^^region=eu-1`, `up{region=~"us-.*",region!="us-east"}`, true)

	// multiple labels in the label filter
	f(`region=us-1^^department=security`, `up{region="us-1",department="security"}`, true)
	f(`region=us-1^^department=security`, `up{department="hr"}`, false)
	f(`region=us-1^^department=security`, `up{region="us-1",department="hr"}`, false)

	// `or` in the query
	f(`region=eu-1`, `{region="us-1" or region="eu-1"}`, true)
	f(`region=eu-1`, `{region="us-1" or region="us-2"}`, false)
	f(`region=eu-1`, `{region="us-1" or job="foo"}`, true)
}

func TestGetStorageNodesForTagFilterss(t *testing.T) {
	f := func(labelFilters []string, query string, addrsExpected []string) {
		t.Helper()
		Init([]string{"host1", "host2", "host3"}, labelFilters)
		defer MustStop()

		addrs := getQueriedAddrs(t, query)
		if !slices.Equal(addrs, addrsExpected) {
			t.Fatalf("unexpected storage nodes for query %s; got %q; want %q", query, addrs, addrsExpected)
		}
	}

	all := []string{"host1:8401", "host2:8401", "host3:8401"}

	// no label filters
	f(nil, `up{region="eu-1"}`, all)
	f([]string{"", "", ""}, `up{region="eu-1"}`, all)

	// nodes without label filter are always queried
	f([]string{"region=eu-1", "", "region=us-1"}, `up{region="eu-1"}`, []string{"host1:8401", "host2:8401"})

	// some nodes are skipped
	f([]string{"region=eu-1", "region=eu-2", "region=us-1"}, `up{region=~"eu-.*"}`, []string{"host1:8401", "host2:8401"})

	// all the nodes are skipped
	f([]string{"region=eu-1", "region=eu-2", "region=us-1"}, `up{region="ap-1"}`, nil)
}

func TestInitStorageNodesReorderedAddrs(t *testing.T) {
	snlfs := mustParseStorageNodeLabelFilters([]string{"host1", "host2"}, []string{"region=eu-1", "region=us-1"})
	setStorageNodesBucket(initStorageNodes([]string{"host2", "host1"}, snlfs))
	defer MustStop()

	addrs := getQueriedAddrs(t, `up{region="eu-1"}`)
	if !slices.Equal(addrs, []string{"host1:8401"}) {
		t.Fatalf("unexpected storage nodes; got %q; want [\"host1:8401\"]", addrs)
	}
}

func getQueriedAddrs(t *testing.T, query string) []string {
	t.Helper()
	tfss, err := searchutil.ParseMetricSelector(query)
	if err != nil {
		t.Fatalf("cannot parse query %q: %s", query, err)
	}
	var addrs []string
	for _, sn := range getStorageNodesForTagFilterss(nil, tfss) {
		addrs = append(addrs, sn.connPool.Addr())
	}
	return addrs
}

func TestNormalizeStorageNodeAddr(t *testing.T) {
	f := func(addr, resultExpected string) {
		t.Helper()
		if result := normalizeStorageNodeAddr(addr); result != resultExpected {
			t.Fatalf("unexpected result for -storageNode=%q; got %q; want %q", addr, result, resultExpected)
		}
	}

	f("host1", "host1:8401")
	f("host1:8401", "host1:8401")
	f("host1:1234", "host1:1234")
	f("g1/host1", "g1/host1:8401")
	f("g1/host1:8401", "g1/host1:8401")
}

func TestIsStorageNodeDiscoveryAddr(t *testing.T) {
	f := func(addr string, resultExpected bool) {
		t.Helper()
		if result := isStorageNodeDiscoveryAddr(addr); result != resultExpected {
			t.Fatalf("unexpected result for -storageNode=%q; got %v; want %v", addr, result, resultExpected)
		}
	}

	f("host1", false)
	f("host1:8401", false)
	f("g1/host1:8401", false)
	f("srv+vmstorage", true)
	f("g1/srv+vmstorage", true)
	f("file:/path/to/vmstorage-list", true)
	f("g1/file:http://some-host/vmstorage-list", true)
}
