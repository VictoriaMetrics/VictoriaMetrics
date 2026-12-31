package promscrape

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/promrelabel"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/promutil"
)

func setupConsulSharding(t *testing.T) {
	members, id, replicas := *clusterMembersCount, clusterMemberID, *clusterReplicationFactor
	labels, drop := clusterShardByLabelsSorted, *dropOriginalLabels
	t.Cleanup(func() {
		*clusterMembersCount, clusterMemberID, *clusterReplicationFactor = members, id, replicas
		clusterShardByLabelsSorted, *dropOriginalLabels = labels, drop
	})
	*clusterMembersCount, clusterMemberID, *clusterReplicationFactor = 2, 0, 1
	clusterShardByLabelsSorted, *dropOriginalLabels = []string{"service"}, true
}

func TestConsulShardedWatches(t *testing.T) {
	setupConsulSharding(t)
	catalog := make(map[string][]string)
	all := make(map[string]int)
	for i := range 16 {
		name := fmt.Sprintf("Service-%d", i)
		catalog[name] = []string{"prod"}
		all[name] = 2
	}
	discover := func(id int, extra string, filtered bool) map[string]int {
		t.Helper()
		clusterMemberID = id
		var mu sync.Mutex
		requests := make(map[string]int)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Consul-Index", "1")
			if r.URL.Path == "/v1/catalog/services" {
				json.NewEncoder(w).Encode(catalog)
				return
			}
			name, ok := strings.CutPrefix(r.URL.Path, "/v1/health/service/")
			if !ok || all[name] == 0 {
				t.Errorf("unexpected request %s", r.URL.Path)
				http.NotFound(w, r)
				return
			}
			if r.URL.Query().Get("index") == "0" {
				mu.Lock()
				requests[name]++
				mu.Unlock()
			}
			fmt.Fprint(w, `[{"Node":{"Address":"127.0.0.1","Meta":{"service":"other"}},"Service":{"Service":"other","Port":8080,"Tags":["service=other"],"Meta":{"service":"other"}}},{"Node":{"Address":"127.0.0.2"},"Service":{"Service":"other","Port":8081}}]`)
		}))
		defer server.Close()
		data := fmt.Sprintf(`scrape_configs:
- job_name: test
  consul_sd_configs:
  - server: %s
    datacenter: dc
    token: test
  relabel_configs:
  - source_labels: [__meta_consul_service]
    target_label: service
    %s
`, server.URL, extra)
		var cfg Config
		if err := cfg.parseData([]byte(data), "test.yml"); err != nil {
			t.Fatal(err)
		}
		targets := make(map[string]int)
		for _, sw := range cfg.getConsulSDScrapeWork(nil) {
			targets[sw.Labels.Get("service")]++
		}
		cfg.mustStop()
		want := all
		if filtered {
			want = targets
		}
		mu.Lock()
		defer mu.Unlock()
		expected := make(map[string]int, len(want))
		for name := range want {
			expected[name] = 1
		}
		t.Logf("member %d, %d initial health requests, %d services", id, len(requests), len(targets))
		if !maps.Equal(requests, expected) {
			t.Fatalf("member %d initial health requests %v, want %v", id, requests, expected)
		}
		return targets
	}
	union := make(map[string]int)
	for id := range 2 {
		// An explicit separator preserves the single source value but forces full discovery.
		baseline := discover(id, "separator: ';'", false)
		got := discover(id, "", true)
		if len(got) == 0 || !maps.Equal(got, baseline) {
			t.Fatalf("member %d targets %v, baseline %v", id, got, baseline)
		}
		if upper := discover(id, "action: REPLACE", true); !maps.Equal(upper, baseline) {
			t.Fatalf("member %d targets with REPLACE %v, baseline %v", id, upper, baseline)
		}
		for name, n := range got {
			union[name] += n
		}
	}
	if !maps.Equal(union, all) {
		t.Fatalf("unexpected target union %v", union)
	}
	*clusterReplicationFactor = 2
	for id := range 2 {
		if got := discover(id, "", false); !maps.Equal(got, all) {
			t.Fatalf("member %d replicated targets %v", id, got)
		}
	}
	*clusterMembersCount, *clusterReplicationFactor = 1, 1
	if got := discover(0, "", false); !maps.Equal(got, all) {
		t.Fatalf("surviving member targets %v", got)
	}
}

func TestConsulServiceFilterFallback(t *testing.T) {
	setupConsulSharding(t)
	rc := promrelabel.RelabelConfig{SourceLabels: []string{"__meta_consul_service"}, TargetLabel: "service", Action: "replace"}
	sc := ScrapeConfig{RelabelConfigs: []promrelabel.RelabelConfig{rc}}
	var global GlobalConfig
	filter := sc.consulServiceFilter(&global)
	if filter == nil || !filter("") {
		t.Fatal("empty service names must always be watched")
	}
	fallback := func() {
		t.Helper()
		if sc.consulServiceFilter(&global) != nil {
			t.Fatal("expected full discovery")
		}
	}
	global.RelabelConfigs = []promrelabel.RelabelConfig{rc}
	fallback()
	global = GlobalConfig{ExternalLabels: promutil.NewLabelsFromMap(map[string]string{"service": "other"})}
	fallback()
	global = GlobalConfig{}
	*dropOriginalLabels = false
	fallback()
	*dropOriginalLabels = true
	clusterShardByLabelsSorted = []string{"service", "zone"}
	fallback()
	clusterShardByLabelsSorted = nil
	fallback()
	for _, name := range []string{"__meta_consul_service", "job", "instance", "$1", ""} {
		clusterShardByLabelsSorted = []string{name}
		sc.RelabelConfigs[0].TargetLabel = name
		fallback()
	}
	clusterShardByLabelsSorted = []string{"service"}
	sc.RelabelConfigs = []promrelabel.RelabelConfig{rc, rc}
	fallback()
	sc.RelabelConfigs = sc.RelabelConfigs[:1]
	check := func(rule promrelabel.RelabelConfig) {
		t.Helper()
		sc.RelabelConfigs[0] = rule
		fallback()
	}
	rule := rc
	rule.SourceLabels = []string{"__meta_consul_node"}
	check(rule)
	rule = rc
	rule.If = &promrelabel.IfExpression{}
	check(rule)
	rule = rc
	rule.Regex = &promrelabel.MultiLineRegex{}
	check(rule)
	rule = rc
	rule.Replacement = new(string)
	check(rule)
	rule = rc
	rule.Action = "lowercase"
	check(rule)
}
