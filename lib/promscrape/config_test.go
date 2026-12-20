package promscrape

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/promauth"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/promrelabel"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/promscrape/discovery/gce"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/promutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/proxy"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/stringsutil"
)

func TestMergeLabels(t *testing.T) {
	f := func(swc *scrapeWorkConfig, target string, extraLabelsMap, metaLabelsMap map[string]string, resultExpected string) {
		t.Helper()
		extraLabels := promutil.NewLabelsFromMap(extraLabelsMap)
		metaLabels := promutil.NewLabelsFromMap(metaLabelsMap)
		labels := promutil.NewLabels(0)
		mergeLabels(labels, swc, target, extraLabels, metaLabels)
		result := labels.String()
		if result != resultExpected {
			t.Fatalf("unexpected result;\ngot\n%s\nwant\n%s", result, resultExpected)
		}
	}
	f(&scrapeWorkConfig{}, "foo", nil, nil, `{__address__="foo",__metrics_path__="",__scheme__="",__scrape_interval__="",__scrape_timeout__="",job=""}`)
	f(&scrapeWorkConfig{}, "foo", map[string]string{"foo": "bar"}, nil, `{__address__="foo",__metrics_path__="",__scheme__="",__scrape_interval__="",__scrape_timeout__="",foo="bar",job=""}`)
	f(&scrapeWorkConfig{}, "foo", map[string]string{"job": "bar"}, nil, `{__address__="foo",__metrics_path__="",__scheme__="",__scrape_interval__="",__scrape_timeout__="",job="bar"}`)
	f(&scrapeWorkConfig{
		jobName:              "xyz",
		scheme:               "https",
		metricsPath:          "/foo/bar",
		scrapeIntervalString: "15s",
		scrapeTimeoutString:  "10s",
	}, "foo", nil, nil, `{__address__="foo",__metrics_path__="/foo/bar",__scheme__="https",__scrape_interval__="15s",__scrape_timeout__="10s",job="xyz"}`)
	f(&scrapeWorkConfig{
		jobName:     "xyz",
		scheme:      "https",
		metricsPath: "/foo/bar",
	}, "foo", map[string]string{
		"job": "extra_job",
		"foo": "extra_foo",
		"a":   "xyz",
	}, map[string]string{
		"__meta_x": "y",
	}, `{__address__="foo",__meta_x="y",__metrics_path__="/foo/bar",__scheme__="https",__scrape_interval__="",__scrape_timeout__="",a="xyz",foo="extra_foo",job="extra_job"}`)
}

func TestScrapeConfigUnmarshalMarshal(t *testing.T) {
	f := func(data string) {
		t.Helper()
		var cfg Config
		data = strings.TrimSpace(data)
		if err := cfg.unmarshal([]byte(data), true); err != nil {
			t.Fatalf("parse error: %s\ndata:\n%s", err, data)
		}
		resultData := string(cfg.marshal())
		result := strings.TrimSpace(resultData)
		if result != data {
			t.Fatalf("unexpected marshaled config:\ngot\n%s\nwant\n%s", result, data)
		}
	}
	f(`
global:
  scrape_interval: 10s
`)
	f(`
scrape_config_files:
- foo
- bar
`)
	f(`
scrape_configs:
- job_name: foo
  scrape_timeout: 1.5s
  static_configs:
  - targets:
    - foo
    - bar
    labels:
      foo: bar
`)
	f(`
scrape_configs:
- job_name: foo
  honor_labels: true
  honor_timestamps: true
  scheme: https
  params:
    foo:
    - x
  authorization:
    type: foobar
  headers:
  - 'TenantID: fooBar'
  - 'X: y:z'
  relabel_configs:
  - source_labels: [abc]
  static_configs:
  - targets:
    - foo
  scrape_align_interval: 1h30m0s
  proxy_bearer_token_file: file.txt
  proxy_headers:
  - 'My-Auth-Header: top-secret'
`)
	f(`
global:
  scrape_interval: 10s
  relabel_configs:
  - source_labels: [job]
    target_label: job
    regex: (.+)
    replacement: prefix-${1}
  metric_relabel_configs:
  - action: labeldrop
    source_labels: [id]
`)
	f(`
scrape_configs:
- job_name: vultr
  vultr_sd_configs:
  - port: 80
`)
}

func TestGetClusterMemberNumsForScrapeWork(t *testing.T) {
	f := func(key string, membersCount, replicationFactor int, expectedMemberNums []int) {
		t.Helper()
		memberNums := getClusterMemberNumsForScrapeWork(key, membersCount, replicationFactor)
		if !reflect.DeepEqual(memberNums, expectedMemberNums) {
			t.Fatalf("unexpected memberNums; got %d; want %d", memberNums, expectedMemberNums)
		}
	}
	// Disabled clustering
	f("foo", 0, 0, []int{0})
	f("foo", 0, 0, []int{0})

	// A cluster with 2 nodes with disabled replication
	f("baz", 2, 0, []int{0})
	f("foo", 2, 0, []int{1})

	// A cluster with 2 nodes with replicationFactor=2
	f("baz", 2, 2, []int{0, 1})
	f("foo", 2, 2, []int{1, 0})

	// A cluster with 3 nodes with replicationFactor=2
	f("abc", 3, 2, []int{0, 1})
	f("bar", 3, 2, []int{1, 2})
	f("foo", 3, 2, []int{2, 0})
}

func TestAppendScrapeWorkKeyShardByLabels(t *testing.T) {
	f := func(labels map[string]string, shardByLabels []string, expectedKey string) {
		t.Helper()
		originValue := *clusterShardByLabels
		*clusterShardByLabels = shardByLabels
		defer func() {
			*clusterShardByLabels = originValue
		}()
		initClusterShardByLabels()
		outputKey := string(appendScrapeWorkKey(nil, promutil.NewLabelsFromMap(labels)))
		if expectedKey != outputKey {
			t.Fatalf("unexpected sharding key:%q for target labels:%v with shardByLabels=%q, expect: %q",
				outputKey, labels, shardByLabels, expectedKey)
		}
	}

	// didn't specify -promscrape.cluster.shardByLabels, so all labels will be used for sharding
	f(
		map[string]string{
			"a": "aa",
			"b": "bb",
			"c": "cc",
			"d": "dd"},
		[]string{},
		"a=aa,b=bb,c=cc,d=dd,",
	)

	// match all labels in -promscrape.cluster.shardByLabels, so label "a" and "c" will be used for sharding
	f(
		map[string]string{
			"a": "aa",
			"b": "bb",
			"c": "cc",
			"d": "dd"},
		[]string{"a", "c"},
		"a=aa,c=cc,",
	)

	// match all labels in -promscrape.cluster.shardByLabels, so label "a" and "c" will be used for sharding even if they're not in order in -promscrape.cluster.shardByLabels.
	f(
		map[string]string{
			"a": "aa",
			"b": "bb",
			"c": "cc",
			"d": "dd"},
		[]string{"c", "a"},
		"a=aa,c=cc,",
	)

	// match part of labels in -promscrape.cluster.shardByLabels, label "a" and "c" will be used for sharding
	f(
		map[string]string{
			"a": "aa",
			"c": "cc",
			"d": "dd"},

		[]string{"a", "b", "c"},
		"a=aa,c=cc,",
	)

	// none of labels in -promscrape.cluster.shardByLabels is matched, so all labels will be used for sharding
	f(
		map[string]string{
			"d": "dd",
			"e": "ee"},
		[]string{"a", "b", "c"},
		"d=dd,e=ee,",
	)

}

func TestLoadStaticConfigs(t *testing.T) {
	scs, err := loadStaticConfigs("testdata/file_sd.json")
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	if len(scs) == 0 {
		t.Fatalf("expecting non-zero static configs")
	}

	// Try loading non-existing file
	scs, err = loadStaticConfigs("testdata/non-exsiting-file")
	if err == nil {
		t.Fatalf("expecting non-nil error")
	}
	if scs != nil {
		t.Fatalf("unexpected non-nil static configs: %#v", scs)
	}

	// Try loading invalid file
	scs, err = loadStaticConfigs("testdata/prometheus.yml")
	if err == nil {
		t.Fatalf("expecting non-nil error")
	}
	if scs != nil {
		t.Fatalf("unexpected non-nil static configs: %#v", scs)
	}
}

func TestLoadConfig(t *testing.T) {
	cfg, err := loadConfig("testdata/prometheus.yml")
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	if cfg == nil {
		t.Fatalf("expecting non-nil config")
	}

	cfg, err = loadConfig("testdata/prometheus-with-scrape-config-files.yml")
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	if cfg == nil {
		t.Fatalf("expecting non-nil config")
	}

	// Try loading non-existing file
	cfg, err = loadConfig("testdata/non-existing-file")
	if err == nil {
		t.Fatalf("expecting non-nil error")
	}
	if cfg != nil {
		t.Fatalf("unexpected non-nil config: %#v", cfg)
	}

	// Try loading invalid file
	cfg, err = loadConfig("testdata/file_sd_1.yml")
	if err == nil {
		t.Fatalf("expecting non-nil error")
	}
	if cfg != nil {
		t.Fatalf("unexpected non-nil config: %#v", cfg)
	}
}

func TestAddressWithFullURL(t *testing.T) {
	data := `
scrape_configs:
- job_name: abc
  metrics_path: /foo/bar
  scheme: https
  params:
    x: [y]
  static_configs:
  - targets:
    # the following targets are scraped by the provided urls
    - 'http://host1/metric/path1'
    - 'https://host2/metric/path2'
    - 'http://host3:1234/metric/path3?arg1=value1'
    # the following target is scraped by <scheme>://host4:1234<metrics_path>
    - host4:1234
`
	var cfg Config
	if err := cfg.parseData([]byte(data), "sss"); err != nil {
		t.Fatalf("cannot parse data: %s", err)
	}
	sws := cfg.getStaticScrapeWork()
	swsExpected := []*ScrapeWork{
		{
			ScrapeURL:      "http://host1/metric/path1?x=y",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "host1:80",
				"job":      "abc",
			}),
			jobNameOriginal: "abc",
		},
		{
			ScrapeURL:      "https://host2/metric/path2?x=y",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "host2:443",
				"job":      "abc",
			}),
			jobNameOriginal: "abc",
		},
		{
			ScrapeURL:      "http://host3:1234/metric/path3?arg1=value1&x=y",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "host3:1234",
				"job":      "abc",
			}),
			jobNameOriginal: "abc",
		},
		{
			ScrapeURL:      "https://host4:1234/foo/bar?x=y",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "host4:1234",
				"job":      "abc",
			}),
			jobNameOriginal: "abc",
		},
	}
	checkEqualScrapeWorks(t, sws, swsExpected)
}

func TestBlackboxExporter(t *testing.T) {
	// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/684
	data := `
scrape_configs:
  - job_name: 'blackbox'
    metrics_path: /probe
    params:
      module: [dns_udp_example]  # Look for  dns response
    static_configs:
      - targets:
        - 8.8.8.8
    relabel_configs:
      - source_labels: [__address__]
        target_label: __param_target
      - source_labels: [__param_target]
        target_label: instance
      - target_label: __address__
        replacement: black:9115  # The blackbox exporter's real hostname:port.%
`
	var cfg Config
	if err := cfg.parseData([]byte(data), "sss"); err != nil {
		t.Fatalf("cannot parse data: %s", err)
	}
	sws := cfg.getStaticScrapeWork()
	swsExpected := []*ScrapeWork{{
		ScrapeURL:      "http://black:9115/probe?module=dns_udp_example&target=8.8.8.8",
		ScrapeInterval: defaultScrapeInterval,
		ScrapeTimeout:  defaultScrapeTimeout,
		MaxScrapeSize:  maxScrapeSize.N,
		Labels: promutil.NewLabelsFromMap(map[string]string{
			"instance": "8.8.8.8",
			"job":      "blackbox",
		}),
		jobNameOriginal: "blackbox",
	}}
	checkEqualScrapeWorks(t, sws, swsExpected)
}

// testTargetLabelsGetter returns the given targets or fails with the given error.
type testTargetLabelsGetter struct {
	addr string
	err  error
}

func (tlg *testTargetLabelsGetter) GetLabels(_ string) ([]*promutil.Labels, error) {
	if tlg.err != nil {
		return nil, tlg.err
	}
	return []*promutil.Labels{promutil.NewLabelsFromMap(map[string]string{
		"__address__": tlg.addr,
	})}, nil
}

func TestGetScrapeWorkGeneric(t *testing.T) {
	data := `
scrape_configs:
- job_name: foo
  static_configs:
  - targets: [unused]
`
	var cfg Config
	if err := cfg.parseData([]byte(data), "sss"); err != nil {
		t.Fatalf("cannot parse data: %s", err)
	}
	visitConfigs := func(sdcs ...targetLabelsGetter) func(sc *ScrapeConfig, visitor func(sdc targetLabelsGetter)) {
		return func(_ *ScrapeConfig, visitor func(sdc targetLabelsGetter)) {
			for _, sdc := range sdcs {
				visitor(sdc)
			}
		}
	}
	getScrapeURLs := func(sws []*ScrapeWork) []string {
		a := make([]string, 0, len(sws))
		for _, sw := range sws {
			a = append(a, sw.ScrapeURL)
		}
		return a
	}
	f := func(visitConfigs func(sc *ScrapeConfig, visitor func(sdc targetLabelsGetter)), prev []*ScrapeWork, scrapeURLsExpected []string) {
		t.Helper()
		sws := cfg.getScrapeWorkGeneric(visitConfigs, "test_sd_config", prev)
		scrapeURLs := getScrapeURLs(sws)
		if !reflect.DeepEqual(scrapeURLs, scrapeURLsExpected) {
			t.Fatalf("unexpected scrape urls;\ngot\n%q\nwant\n%q", scrapeURLs, scrapeURLsExpected)
		}
	}
	errFailed := fmt.Errorf("some error")
	prev := []*ScrapeWork{{
		ScrapeURL:       "http://prev:80/metrics",
		jobNameOriginal: "foo",
	}}

	// Successfully discovered targets replace the previous ones.
	f(visitConfigs(&testTargetLabelsGetter{addr: "host1:80"}), prev, []string{"http://host1:80/metrics"})

	// If all the sd_configs fail, then the previous targets are preserved.
	f(visitConfigs(&testTargetLabelsGetter{err: errFailed}, &testTargetLabelsGetter{err: errFailed}), prev, []string{"http://prev:80/metrics"})

	// If at least a single sd_config succeeds, then its targets are used without the previous ones.
	f(visitConfigs(&testTargetLabelsGetter{err: errFailed}, &testTargetLabelsGetter{addr: "host1:80"}), prev, []string{"http://host1:80/metrics"})

	// If the sd_configs are removed from the job, then the previous targets must be dropped.
	f(visitConfigs(), prev, []string{})
}

func TestGetFileSDScrapeWork(t *testing.T) {
	data := `
scrape_configs:
- job_name: foo
  file_sd_configs:
  - files: [testdata/file_sd.json]
`
	var cfg Config
	if err := cfg.parseData([]byte(data), "sss"); err != nil {
		t.Fatalf("cannot parse data: %s", err)
	}
	sws := cfg.getFileSDScrapeWork(nil)
	if !equalStaticConfigForScrapeWorks(sws, sws) {
		t.Fatalf("unexpected non-equal static configs;\nsws:\n%#v", sws)
	}

	// Load another static config
	dataNew := `
scrape_configs:
- job_name: foo
  file_sd_configs:
  - files: [testdata/file_sd_1.yml]
`
	var cfgNew Config
	if err := cfgNew.parseData([]byte(dataNew), "sss"); err != nil {
		t.Fatalf("cannot parse data: %s", err)
	}
	swsNew := cfgNew.getFileSDScrapeWork(sws)
	if equalStaticConfigForScrapeWorks(swsNew, sws) {
		t.Fatalf("unexpected equal static configs;\nswsNew:\n%#v\nsws:\n%#v", swsNew, sws)
	}

	// Try loading invalid static config
	data = `
scrape_configs:
- job_name: foo
  file_sd_configs:
  - files: [testdata/prometheus.yml]
`
	if err := cfg.parseData([]byte(data), "sss"); err != nil {
		t.Fatalf("cannot parse data: %s", err)
	}
	sws = cfg.getFileSDScrapeWork(swsNew)
	if len(sws) != 0 {
		t.Fatalf("unexpected non-empty sws:\n%#v", sws)
	}

	// Empty target in static config
	data = `
scrape_configs:
- job_name: foo
  file_sd_configs:
  - files: [testdata/empty_target_file_sd.yml]
`
	if err := cfg.parseData([]byte(data), "sss"); err != nil {
		t.Fatalf("cannot parse data: %s", err)
	}
	sws = cfg.getFileSDScrapeWork(swsNew)
	if len(sws) != 0 {
		t.Fatalf("unexpected non-empty sws:\n%#v", sws)
	}
}

func getFileSDScrapeWork(data []byte, path string) ([]*ScrapeWork, error) {
	var cfg Config
	if err := cfg.parseData(data, path); err != nil {
		return nil, fmt.Errorf("cannot parse data: %w", err)
	}
	return cfg.getFileSDScrapeWork(nil), nil
}

func getStaticScrapeWork(data []byte, path string) ([]*ScrapeWork, error) {
	var cfg Config
	if err := cfg.parseData(data, path); err != nil {
		return nil, fmt.Errorf("cannot parse data: %w", err)
	}
	return cfg.getStaticScrapeWork(), nil
}

func TestGetStaticScrapeWorkFailure(t *testing.T) {
	f := func(data string) {
		t.Helper()
		sws, err := getStaticScrapeWork([]byte(data), "non-existing-file")
		if err == nil {
			t.Fatalf("expecting non-nil error")
		}
		if sws != nil {
			t.Fatalf("expecting nil sws")
		}
	}

	// incorrect yaml
	f(`foo bar baz`)

	// yaml with unsupported fields
	f(`foo: bar`)
	f(`
scrape_configs:
- foo: bar
`)

	// invalid scrape_config_files contents
	f(`
scrape_config_files:
- job_name: aa
  static_configs:
  - targets: ["s"]
`)

	// null scrape config
	f(`
scrape_configs:
- null
`)

	// Duplicate job_name
	f(`
scrape_configs:
- job_name: foo
  static_configs:
    targets: ["foo"]
- job_name: foo
  static_configs:
    targets: ["bar"]
`)
}

// String returns human-readable representation for sw.
func (sw *ScrapeWork) String() string {
	return stringsutil.JSONString(sw.key())
}

func TestGetFileSDScrapeWorkSuccess(t *testing.T) {
	f := func(data string, expectedSws []*ScrapeWork) {
		t.Helper()
		sws, err := getFileSDScrapeWork([]byte(data), "non-existing-file")
		if err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		checkEqualScrapeWorks(t, sws, expectedSws)
	}

	f(`
scrape_configs:
- job_name: foo
  static_configs:
  - targets: ["xxx"]
`, []*ScrapeWork{})
	f(`
scrape_configs:
- job_name: foo
  metrics_path: /abc/de
  file_sd_configs:
  - files: ["testdata/file_sd.json", "testdata/file_sd*.yml"]
`, []*ScrapeWork{
		{
			ScrapeURL:      "http://host1/abc/de",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "host1:80",
				"job":      "foo",
				"qwe":      "rty",
			}),
			jobNameOriginal: "foo",
		},
		{
			ScrapeURL:      "http://host2/abc/de",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "host2:80",
				"job":      "foo",
				"qwe":      "rty",
			}),
			jobNameOriginal: "foo",
		},
		{
			ScrapeURL:      "http://localhost:9090/abc/de",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "localhost:9090",
				"job":      "foo",
				"yml":      "test",
			}),
			jobNameOriginal: "foo",
		},
	})
}

func TestGetStaticScrapeWorkSuccess(t *testing.T) {
	f := func(data string, expectedSws []*ScrapeWork) {
		t.Helper()
		sws, err := getStaticScrapeWork([]byte(data), "non-exsiting-file")
		if err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		checkEqualScrapeWorks(t, sws, expectedSws)
	}
	f(``, nil)

	// Scrape config with missing modulus for action=hashmod in relabel_configs must be skipped
	f(`
scrape_configs:
- job_name: aa
  relabel_configs:
  - action: hashmod
    source_labels: [foo]
    target_label: bar
  static_configs:
  - targets: ["s"]
`, []*ScrapeWork{})

	// Scrape config with invalid action in relabel_configs must be skipped
	f(`
scrape_configs:
- job_name: aa
  relabel_configs:
  - action: foobar
  static_configs:
  - targets: ["s"]
`, []*ScrapeWork{})

	// Scrape config with missing source_labels for action=keep in relabel_configs must be skipped
	f(`
scrape_configs:
- job_name: aa
  relabel_configs:
  - action: keep
  static_configs:
  - targets: ["s"]
`, []*ScrapeWork{})

	// Scrape config with missing source_labels for action=drop in relabel_configs must be skipped
	f(`
scrape_configs:
- job_name: aa
  relabel_configs:
  - action: drop
  static_configs:
  - targets: ["s"]
`, []*ScrapeWork{})

	// Scrape config with missing source_labels for action=hashmod in relabel_configs must be skipped
	f(`
scrape_configs:
- job_name: aa
  relabel_configs:
  - action: hashmod
    target_label: bar
    modulus: 123
  static_configs:
  - targets: ["s"]
`, []*ScrapeWork{})

	// Scrape config with missing target for action=hashmod in relabel_configs must be skipped
	f(`
scrape_configs:
- job_name: aa
  relabel_configs:
  - action: hashmod
    source_labels: [foo]
    modulus: 123
  static_configs:
  - targets: ["s"]
`, []*ScrapeWork{})

	// Scrape config with invalid regex in relabel_configs must be skipped
	f(`
scrape_configs:
- job_name: aa
  relabel_configs:
  - regex: "("
    source_labels: [foo]
    target_label: bar
  static_configs:
  - targets: ["s"]
`, []*ScrapeWork{})

	// Scrape config with missing target_label for action=replace in relabel_configs must be skipped
	f(`
scrape_configs:
- job_name: aa
  relabel_configs:
  - action: replace
    source_labels: [foo]
  static_configs:
  - targets: ["s"]
`, []*ScrapeWork{})

	// Scrape config with both `authorization` and `bearer_token` set must be skipped
	f(`
scrape_configs:
- job_name: x
  authorization:
    credentials: foobar
  bearer_token: foo
  static_configs:
  - targets: ["a"]
`, []*ScrapeWork{})

	// Scrape config with both `bearer_token` and `bearer_token_file` set must be skipped
	f(`
scrape_configs:
- job_name: x
  bearer_token: foo
  bearer_token_file: bar
  static_configs:
  - targets: ["a"]
`, []*ScrapeWork{})

	// Scrape config with both `basic_auth` and `bearer_token` set must be skipped
	f(`
scrape_configs:
- job_name: x
  bearer_token: foo
  basic_auth:
    username: foo
    password: bar
  static_configs:
  - targets: ["a"]
`, []*ScrapeWork{})

	// Scrape config with both `authorization` and `basic_auth` set must be skipped
	f(`
scrape_configs:
- job_name: x
  authorization:
    credentials: foobar
  basic_auth:
    username: foobar
  static_configs:
  - targets: ["a"]
`, []*ScrapeWork{})

	// Scrape config with invalid scheme must be skipped
	f(`
scrape_configs:
- job_name: x
  scheme: asdf
  static_configs:
  - targets: ["foo"]
`, []*ScrapeWork{})

	// Scrape config with missing job_name must be skipped
	f(`
scrape_configs:
- static_configs:
  - targets: ["foo"]
`, []*ScrapeWork{})

	// Scrape configs that omit the password in basic_auth must be skipped.
	f(`
scrape_configs:
- job_name: x
  basic_auth:
    password: ""
  static_configs:
  - targets: ["a"]
`, []*ScrapeWork{})

	// Scrape config with both password and password_file set in `basic_auth` must be skipped
	f(`
scrape_configs:
- job_name: x
  basic_auth:
    username: foobar
    password: sss
    password_file: sdfdf
  static_configs:
  - targets: ["a"]
`, []*ScrapeWork{})

	// Scrape config with invalid ca_file must be properly parsed, since ca_file may become valid later
	f(`
scrape_configs:
- job_name: aa
  tls_config:
    ca_file: testdata/prometheus.yml
  static_configs:
  - targets: ["s"]
`, []*ScrapeWork{
		{
			ScrapeURL:      "http://s/metrics",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "s:80",
				"job":      "aa",
			}),
			jobNameOriginal: "aa",
		},
	})

	// Scrape config with non-existing ca_file must be properly parsed, since the ca_file can become valid later
	f(`
scrape_configs:
- job_name: aa
  tls_config:
    ca_file: non/extising/file
  static_configs:
  - targets: ["s"]
`, []*ScrapeWork{
		{
			ScrapeURL:      "http://s/metrics",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "s:80",
				"job":      "aa",
			}),
			jobNameOriginal: "aa",
		},
	})

	// Scrape config with non-existing cert_file must be properly parsed, since the cert_file can become valid later
	f(`
scrape_configs:
- job_name: aa
  tls_config:
    cert_file: non/extising/file
  static_configs:
  - targets: ["s"]
`, []*ScrapeWork{
		{
			ScrapeURL:      "http://s/metrics",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "s:80",
				"job":      "aa",
			}),
			jobNameOriginal: "aa",
		},
	})

	// Scrape config with non-existing key_file must be properly parsed, since the key_file can become valid later
	f(`
scrape_configs:
- job_name: aa
  tls_config:
    key_file: non/extising/file
  static_configs:
  - targets: ["s"]
`, []*ScrapeWork{
		{
			ScrapeURL:      "http://s/metrics",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "s:80",
				"job":      "aa",
			}),
			jobNameOriginal: "aa",
		},
	})

	// Scrape configs that include a password but omit the username should still be parsed correctly
	f(`
scrape_configs:
- job_name: x
  basic_auth:
    password: sss
  static_configs:
  - targets: ["a"]
`, []*ScrapeWork{
		{
			ScrapeURL:      "http://a/metrics",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "a:80",
				"job":      "x",
			}),
			jobNameOriginal: "x",
		},
	})

	f(`
scrape_configs:
- job_name: foo
  static_configs:
  - targets: ["foo.bar:1234"]
`, []*ScrapeWork{
		{
			ScrapeURL:      "http://foo.bar:1234/metrics",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "foo.bar:1234",
				"job":      "foo",
			}),
			jobNameOriginal: "foo",
		},
	})
	f(`
global:
  external_labels:
    datacenter: foobar
    jobs: xxx
scrape_configs:
- job_name: foo
  static_configs:
  - targets: ["foo.bar:1234"]
`, []*ScrapeWork{
		{
			ScrapeURL:      "http://foo.bar:1234/metrics",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "foo.bar:1234",
				"job":      "foo",
			}),
			ExternalLabels: promutil.NewLabelsFromMap(map[string]string{
				"datacenter": "foobar",
				"jobs":       "xxx",
			}),
			jobNameOriginal: "foo",
		},
	})
	f(`
global:
  scrape_interval: 8s
  scrape_timeout: 34s
scrape_configs:
- job_name: foo
  scrape_interval: 54s
  scrape_timeout: 12s
  metrics_path: /foo/bar
  scheme: https
  honor_labels: true
  honor_timestamps: true
  follow_redirects: false
  params:
    p: ["x&y", "="]
    xaa:
  proxy_url: http://foo.bar
  static_configs:
  - targets: ["foo.bar", "aaa"]
    labels:
      x: y
      __scrape_timeout__: "5s"
- job_name: qwer
  tls_config:
    server_name: foobar
    insecure_skip_verify: true
  static_configs:
  - targets: [1.2.3.4]
- job_name: asdf
  static_configs:
  - targets: [foobar]
`, []*ScrapeWork{
		{
			ScrapeURL:       "https://foo.bar/foo/bar?p=x%26y&p=%3D",
			ScrapeInterval:  54 * time.Second,
			ScrapeTimeout:   5 * time.Second,
			MaxScrapeSize:   maxScrapeSize.N,
			HonorLabels:     true,
			HonorTimestamps: true,
			DenyRedirects:   true,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "foo.bar:443",
				"job":      "foo",
				"x":        "y",
			}),
			ProxyURL:        proxy.MustNewURL("http://foo.bar"),
			jobNameOriginal: "foo",
		},
		{
			ScrapeURL:       "https://aaa/foo/bar?p=x%26y&p=%3D",
			ScrapeInterval:  54 * time.Second,
			ScrapeTimeout:   5 * time.Second,
			MaxScrapeSize:   maxScrapeSize.N,
			HonorLabels:     true,
			HonorTimestamps: true,
			DenyRedirects:   true,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "aaa:443",
				"job":      "foo",
				"x":        "y",
			}),
			ProxyURL:        proxy.MustNewURL("http://foo.bar"),
			jobNameOriginal: "foo",
		},
		{
			ScrapeURL:      "http://1.2.3.4/metrics",
			ScrapeInterval: 8 * time.Second,
			ScrapeTimeout:  8 * time.Second,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "1.2.3.4:80",
				"job":      "qwer",
			}),
			jobNameOriginal: "qwer",
		},
		{
			ScrapeURL:      "http://foobar/metrics",
			ScrapeInterval: 8 * time.Second,
			ScrapeTimeout:  8 * time.Second,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "foobar:80",
				"job":      "asdf",
			}),
			jobNameOriginal: "asdf",
		},
	})
	f(`
scrape_configs:
- job_name: foo
  relabel_configs:
  - source_labels: [__scheme__, __address__]
    separator: "://"
    target_label: __tmp_url
  - source_labels: [__tmp_url, __metrics_path__]
    separator: ""
    target_label: url
  - action: labeldrop
    regex: "job|__tmp_.+"
  - action: drop
    source_labels: [__address__]
    regex: "drop-.*"
  - action: keep
    source_labels: [__param_x]
    regex: keep_me
  - action: labelkeep
    regex: "__.*|url"
  - action: labelmap
    regex: "(url)"
    replacement: "prefix:${1}"
  - action: hashmod
    modulus: 123
    source_labels: [__address__]
    target_label: hash
  - action: replace
    source_labels: [__address__]
    target_label: foobar
    replacement: ""
  params:
    x: [keep_me]
  static_configs:
  - targets: ["foo.bar:1234", "drop-this-target"]
`, []*ScrapeWork{
		{
			ScrapeURL:      "http://foo.bar:1234/metrics?x=keep_me",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"hash":       "82",
				"instance":   "foo.bar:1234",
				"prefix:url": "http://foo.bar:1234/metrics",
				"url":        "http://foo.bar:1234/metrics",
			}),
			jobNameOriginal: "foo",
		},
	})
	f(`
scrape_configs:
- job_name: foo
  scheme: https
  relabel_configs:
  - action: replace
    source_labels: [non-existing-label]
    target_label: instance
    replacement: fake.addr
  - action: replace
    source_labels: [__address__]
    target_label: foobar
    regex: "missing-regex"
    replacement: aaabbb
  - action: replace
    source_labels: [__scheme__]
    target_label: job
  - action: replace
    source_labels: [__scheme__]
    target_label: __scheme__
    replacement: mailto
  - target_label: __metrics_path__
    replacement: /abc.de
  - target_label: __param_a
    replacement: b
  static_configs:
  - targets: ["foo.bar:1234"]
`, []*ScrapeWork{
		{
			ScrapeURL:      "mailto://foo.bar:1234/abc.de?a=b",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "fake.addr",
				"job":      "https",
			}),
			jobNameOriginal: "foo",
		},
	})
	f(`
scrape_configs:
- job_name: foo
  scheme: https
  max_scrape_size: 1
  relabel_configs:
  - action: keep
    source_labels: [__address__]
    regex: "foo\\.bar:.*"
  - action: hashmod
    source_labels: [job]
    modulus: 4
    target_label: job
  - action: labeldrop
    regex: "non-matching-regex"
  - action: labelkeep
    regex: "job|__address__"
  - action: labeldrop
    regex: ""
  static_configs:
  - targets: ["foo.bar:1234", "xyz"]
`, []*ScrapeWork{
		{
			ScrapeURL:      "http://foo.bar:1234/metrics",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  1,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "foo.bar:1234",
				"job":      "3",
			}),
			jobNameOriginal: "foo",
		},
	})

	f(`
scrape_configs:
- job_name: foo
  max_scrape_size: 8MiB
  metric_relabel_configs:
  - source_labels: [foo]
    target_label: abc
  static_configs:
  - targets: ["foo.bar:1234"]
`, []*ScrapeWork{
		{
			ScrapeURL:      "http://foo.bar:1234/metrics",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  8 * 1024 * 1024,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "foo.bar:1234",
				"job":      "foo",
			}),
			jobNameOriginal: "foo",
		},
	})
	f(`
scrape_configs:
- job_name: foo
  max_scrape_size: 8MiB
  relabel_configs:
  - source_labels: [__address__]
    regex: foo1:.*
    target_label: __max_scrape_size__
    replacement: 2.5MiB
  - source_labels: [__address__]
    regex: foo2:.*
    target_label: __max_scrape_size__
    replacement: -1
  static_configs:
  - targets: ["foo1:1234", "foo2:1234", "foo3:1234"]
`, []*ScrapeWork{
		{
			ScrapeURL:      "http://foo1:1234/metrics",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  2.5 * 1024 * 1024,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "foo1:1234",
				"job":      "foo",
			}),
			jobNameOriginal: "foo",
		},
		// invalid __max_scrape_size__ will be ignored
		{
			ScrapeURL:      "http://foo2:1234/metrics",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  8 * 1024 * 1024,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "foo2:1234",
				"job":      "foo",
			}),
			jobNameOriginal: "foo",
		},
		{
			ScrapeURL:      "http://foo3:1234/metrics",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  8 * 1024 * 1024,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "foo3:1234",
				"job":      "foo",
			}),
			jobNameOriginal: "foo",
		},
	})
	f(`
scrape_configs:
- job_name: foo
  static_configs:
  - targets: ["foo.bar:1234"]
`, []*ScrapeWork{
		{
			ScrapeURL:      "http://foo.bar:1234/metrics",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "foo.bar:1234",
				"job":      "foo",
			}),
			jobNameOriginal: "foo",
		},
	})
	f(`
scrape_configs:
- job_name: foo
  static_configs:
  - targets: ["foo.bar:1234"]
`, []*ScrapeWork{
		{
			ScrapeURL:      "http://foo.bar:1234/metrics",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "foo.bar:1234",
				"job":      "foo",
			}),
			jobNameOriginal: "foo",
		},
	})
	f(`
global:
  external_labels:
    job: foobar
    foo: xx
    q: qwe
    __address__: aaasdf
    __param_a: jlfd
scrape_configs:
- job_name: aaa
  params:
    a: [b, xy]
  static_configs:
  - targets: ["a"]
    labels:
      foo: bar
      __param_a: c
      __address__: pp
      job: yyy
`, []*ScrapeWork{
		{
			ScrapeURL:      "http://pp/metrics?a=c&a=xy",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"foo":      "bar",
				"instance": "pp:80",
				"job":      "yyy",
			}),
			ExternalLabels: promutil.NewLabelsFromMap(map[string]string{
				"__address__": "aaasdf",
				"__param_a":   "jlfd",
				"foo":         "xx",
				"job":         "foobar",
				"q":           "qwe",
			}),
			jobNameOriginal: "aaa",
		},
	})

	// Test different precedence levels for sample_limit:
	// - Job 'a' uses the global limit (100).
	// - Job 'b' overrides the global limit with its own job-level limit (200).
	// - Job 'c' uses relabeling to set the final limit via the __sample_limit__ label (500), overriding the job-level limit.
	f(`
global:
  sample_limit: 100
scrape_configs:
- job_name: a
  static_configs:
  - targets: ["foo.a:1234"]
- job_name: b
  sample_limit: 200
  static_configs:
  - targets: ["foo.b:1234"]
- job_name: c
  sample_limit: 100
  static_configs:
  - targets: ["foo.c:1234"]
  relabel_configs:
    - target_label: __sample_limit__
      replacement: 500
`, []*ScrapeWork{
		{
			ScrapeURL:      "http://foo.a:1234/metrics",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			SampleLimit:    100,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "foo.a:1234",
				"job":      "a",
			}),
			jobNameOriginal: "a",
		},
		{
			ScrapeURL:      "http://foo.b:1234/metrics",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			SampleLimit:    200,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "foo.b:1234",
				"job":      "b",
			}),
			jobNameOriginal: "b",
		},
		{
			ScrapeURL:      "http://foo.c:1234/metrics",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			SampleLimit:    500,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "foo.c:1234",
				"job":      "c",
			}),
			jobNameOriginal: "c",
		},
	})

	f(`
scrape_configs:
  - job_name: 'snmp'
    sample_limit: 100
    disable_keepalive: true
    disable_compression: true
    headers:
    - "My-Auth: foo-Bar"
    proxy_headers:
    - "Foo: bar"
    scrape_align_interval: 1s
    scrape_offset: 0.5s
    static_configs:
      - targets:
        - 192.168.1.2  # SNMP device.
    metrics_path: /snmp
    params:
      module: [if_mib]
    relabel_configs:
      - source_labels: [__address__]
        target_label: __param_target
      - source_labels: [__param_target]
        target_label: instance
      - target_label: __address__
        replacement: 127.0.0.1:9116  # The SNMP exporter's real hostname:port.
      - target_label: __series_limit__
        replacement: 1234
      - target_label: __sample_limit__
        replacement: 5678
      - target_label: __label_limit__
        replacement: 42
      - target_label: __stream_parse__
        replacement: true
`, []*ScrapeWork{
		{
			ScrapeURL:      "http://127.0.0.1:9116/snmp?module=if_mib&target=192.168.1.2",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "192.168.1.2",
				"job":      "snmp",
			}),
			SampleLimit:         5678,
			LabelLimit:          42,
			DisableKeepAlive:    true,
			DisableCompression:  true,
			StreamParse:         true,
			ScrapeAlignInterval: time.Second,
			ScrapeOffset:        500 * time.Millisecond,
			SeriesLimit:         1234,
			jobNameOriginal:     "snmp",
		},
	})
	f(`
scrape_configs:
- job_name: path wo slash
  enable_compression: false
  static_configs:
  - targets: ["foo.bar:1234"]
  relabel_configs:
  - replacement: metricspath
    target_label: __metrics_path__
`, []*ScrapeWork{
		{
			ScrapeURL:      "http://foo.bar:1234/metricspath",
			ScrapeInterval: defaultScrapeInterval,
			ScrapeTimeout:  defaultScrapeTimeout,
			MaxScrapeSize:  maxScrapeSize.N,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "foo.bar:1234",
				"job":      "path wo slash",
			}),
			DisableCompression: true,
			jobNameOriginal:    "path wo slash",
		},
	})
	f(`
global:
  scrape_timeout: 1d
scrape_configs:
- job_name: foo
  scrape_interval: 1w
  scrape_align_interval: 1d
  scrape_offset: 2d
  no_stale_markers: true
  static_configs:
  - targets: ["foo.bar:1234"]
`, []*ScrapeWork{
		{
			ScrapeURL:           "http://foo.bar:1234/metrics",
			ScrapeInterval:      time.Hour * 24 * 7,
			ScrapeTimeout:       time.Hour * 24,
			ScrapeAlignInterval: time.Hour * 24,
			ScrapeOffset:        time.Hour * 24 * 2,
			MaxScrapeSize:       maxScrapeSize.N,
			NoStaleMarkers:      true,
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "foo.bar:1234",
				"job":      "foo",
			}),
			jobNameOriginal: "foo",
		},
	})

	defaultSeriesLimitPerTarget := *seriesLimitPerTarget
	*seriesLimitPerTarget = 1e3
	f(`
scrape_configs:
- job_name: foo
  series_limit: 0
  static_configs:
  - targets: ["foo.bar:1234"]
`, []*ScrapeWork{
		{
			ScrapeURL:       "http://foo.bar:1234/metrics",
			ScrapeInterval:  defaultScrapeInterval,
			ScrapeTimeout:   defaultScrapeTimeout,
			MaxScrapeSize:   maxScrapeSize.N,
			jobNameOriginal: "foo",
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"instance": "foo.bar:1234",
				"job":      "foo",
			}),
			SeriesLimit: 0,
		},
	})
	*seriesLimitPerTarget = defaultSeriesLimitPerTarget
}

func equalStaticConfigForScrapeWorks(a, b []*ScrapeWork) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		keyA := a[i].key()
		keyB := b[i].key()
		if keyA != keyB {
			return false
		}
	}
	return true
}

func TestScrapeConfigClone(t *testing.T) {
	f := func(sc *ScrapeConfig) {
		t.Helper()
		scCopy := sc.clone()
		scJSON := sc.marshalJSON()
		scCopyJSON := scCopy.marshalJSON()
		if !reflect.DeepEqual(scJSON, scCopyJSON) {
			t.Fatalf("unexpected cloned result:\ngot\n%s\nwant\n%s", scCopyJSON, scJSON)
		}
	}

	f(&ScrapeConfig{})

	var ie promrelabel.IfExpression
	if err := ie.Parse(`{foo=~"bar",baz!="z"}`); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	f(&ScrapeConfig{
		JobName:        "foo",
		ScrapeInterval: promutil.NewDuration(time.Second * 47),
		HonorLabels:    true,
		Params: map[string][]string{
			"foo": {"bar", "baz"},
		},
		HTTPClientConfig: promauth.HTTPClientConfig{
			Authorization: &promauth.Authorization{
				Credentials: promauth.NewSecret("foo"),
			},
			BasicAuth: &promauth.BasicAuthConfig{
				Username: "user_x",
				Password: promauth.NewSecret("pass_x"),
			},
			BearerToken: promauth.NewSecret("zx"),
			OAuth2: &promauth.OAuth2Config{
				ClientSecret: promauth.NewSecret("aa"),
				Scopes:       []string{"foo", "bar"},
				TLSConfig: &promauth.TLSConfig{
					CertFile: "foo",
				},
			},
			TLSConfig: &promauth.TLSConfig{
				KeyFile: "aaa",
			},
		},
		ProxyURL: proxy.MustNewURL("https://foo.bar:3434/assdf/dsfd?sdf=dsf"),
		RelabelConfigs: []promrelabel.RelabelConfig{{
			SourceLabels: []string{"foo", "aaa"},
			Regex: &promrelabel.MultiLineRegex{
				S: "foo\nbar",
			},
			If: &ie,
		}},
		SampleLimit: 10,
		GCESDConfigs: []gce.SDConfig{{
			Project: "foo",
			Zone: gce.ZoneYAML{
				Zones: []string{"a", "b"},
			},
		}},
		StreamParse: true,
		ProxyClientConfig: promauth.ProxyClientConfig{
			BearerTokenFile: "foo",
		},
	})
}

func checkEqualScrapeWorks(t *testing.T, got, want []*ScrapeWork) {
	t.Helper()

	if len(got) != len(want) {
		t.Fatalf("unexpected number of ScrapeWork items; got %d; want %d", len(got), len(want))
	}
	for i := range got {
		gotItem := *got[i]
		wantItem := want[i]

		// Zero fields with internal state before comparing the items.
		gotItem.ProxyAuthConfig = nil
		gotItem.AuthConfig = nil
		gotItem.OriginalLabels = nil
		gotItem.RelabelConfigs = nil
		gotItem.MetricRelabelConfigs = nil

		if !reflect.DeepEqual(&gotItem, wantItem) {
			t.Fatalf("unexpected scrapeWork at position %d out of %d;\ngot\n%#v\nwant\n%#v", i, len(got), &gotItem, wantItem)
		}
	}
}

func TestStaticConfigWithGlobalRelabelConfigs(t *testing.T) {
	f := func(data string, want []*ScrapeWork) {
		t.Helper()
		got, err := getStaticScrapeWork([]byte(data), "non-exsiting-file")
		if err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		if len(got) != len(want) {
			t.Fatalf("unexpected number of ScrapeWork items; got %d; want %d", len(got), len(want))
		}

		for i := range got {
			gotItem := got[i]
			wantItem := want[i]
			if wantItem.RelabelConfigs.String() != gotItem.RelabelConfigs.String() {
				t.Fatalf("unexpected relabel_config at scrape work idx=%d, want:\n%s\ngot:\n%s",
					i, wantItem.RelabelConfigs.String(), gotItem.RelabelConfigs.String())
			}
			if wantItem.RelabelConfigs.String() != gotItem.RelabelConfigs.String() {
				t.Fatalf("unexpected metric_relabel_config at scrape work idx=%d, want:\n%s\ngot:\n%s",
					i, wantItem.MetricRelabelConfigs.String(), gotItem.MetricRelabelConfigs.String())
			}
		}
	}
	f(`
global:
  relabel_configs:
  - target_label: job
    replacement: bar
scrape_configs:
- job_name: foo
  relabel_configs:
  - target_label: bar
    replacement: foo
  static_configs:
  - targets: ["foo.bar:1234"]
`, []*ScrapeWork{
		{
			jobNameOriginal: "foo",
			ScrapeURL:       "foo.bar:1234",
			RelabelConfigs: mustParseRelabelConfigs(`
  - target_label: job
    replacement: bar
  - target_label: bar
    replacement: foo
          `),
		},
	})
	f(`
global:
  relabel_configs:
  - target_label: job
    replacement: prefix_${1}
    source_labels: [job]
    regex: (.+)
  metric_relabel_configs:
  - source_labels: [id]
    action: labeldrop
scrape_configs:
- job_name: foo
  relabel_configs:
  - target_label: bar
    replacement: foo
  static_configs:
  - targets: ["foo.bar:1234"]
- job_name: bar
  relabel_configs:
  - target_label: baz
    replacement: bar
  metric_relabel_configs:
  - source_labels: [mount_path]
    replacement: ${2}
    regex: '(\/.+)?\/(.+)'
    target_label: mount_path
  static_configs:
  - targets: ["baz.bar:1235"]
- job_name: baz
  static_configs:
  - targets: ["baz.bar:1235"]

`, []*ScrapeWork{
		{
			jobNameOriginal: "foo",
			ScrapeURL:       "foo.bar:1234",
			RelabelConfigs: mustParseRelabelConfigs(`
  - target_label: job
    replacement: prefix_${1}
    source_labels: [job]
    regex: (.+)
  - target_label: bar
    replacement: foo
          `),
			MetricRelabelConfigs: mustParseRelabelConfigs(`
  - source_labels: [id]
    action: labeldrop
          `),
		},
		{
			jobNameOriginal: "bar",
			ScrapeURL:       "baz.bar:1235",
			RelabelConfigs: mustParseRelabelConfigs(`
  - target_label: job
    replacement: prefix_${1}
    source_labels: [job]
    regex: (.+)
  - target_label: baz
    replacement: bar
          `),
			MetricRelabelConfigs: mustParseRelabelConfigs(`
  - source_labels: [id]
    action: labeldrop
  - source_labels: [mount_path]
    replacement: ${2}
    regex: '(\/.+)?\/(.+)'
    target_label: mount_path
          `),
		},
		{
			jobNameOriginal: "baz",
			ScrapeURL:       "baz.bar:1235",
			RelabelConfigs: mustParseRelabelConfigs(`
  - target_label: job
    replacement: prefix_${1}
    source_labels: [job]
    regex: (.+)
          `),
			MetricRelabelConfigs: mustParseRelabelConfigs(`
  - source_labels: [id]
    action: labeldrop
`),
		},
	})

}

func TestScrapeTimeoutLimit(t *testing.T) {
	f := func(jobConfig string, timeoutExpected time.Duration) {
		t.Helper()

		data := `
global:
  scrape_interval: 1m
  scrape_timeout: 1m
scrape_configs:
- job_name: example
  static_configs:
  - targets: [localhost:8428]
` + jobConfig
		sws, err := getStaticScrapeWork([]byte(data), "scrape.yml")
		if err != nil {
			t.Fatalf("cannot get static scrape work: %s", err)
		}
		if len(sws) != 1 {
			t.Fatalf("unexpected number of scrape targets; got %d; want 1", len(sws))
		}
		if got := sws[0].ScrapeTimeout; got != timeoutExpected {
			t.Fatalf("unexpected scrape timeout; got %s; want %s", got, timeoutExpected)
		}
	}

	f(`  scrape_timeout: 2m
`, time.Minute)

	f(`  scrape_interval: 30s
`, 30*time.Second)

	f(`  relabel_configs:
  - target_label: __scrape_timeout__
    replacement: 5m
`, time.Minute)
}

func TestNonPositiveScrapeDurationLabels(t *testing.T) {
	f := func(labelName, replacement string) {
		t.Helper()

		data := `
global:
  scrape_interval: 1m
  scrape_timeout: 10s
scrape_configs:
- job_name: example
  static_configs:
  - targets: [localhost:8428]
  relabel_configs:
  - target_label: ` + labelName + `
    replacement: ` + replacement + `
`
		sws, err := getStaticScrapeWork([]byte(data), "scrape.yml")
		if err != nil {
			t.Fatalf("cannot get static scrape work: %s", err)
		}
		if len(sws) != 0 {
			t.Fatalf("unexpected number of scrape targets for %s=%s; got %d (ScrapeInterval=%s, ScrapeTimeout=%s); want 0",
				labelName, replacement, len(sws), sws[0].ScrapeInterval, sws[0].ScrapeTimeout)
		}
	}

	f("__scrape_interval__", "0s")
	f("__scrape_interval__", "-1m")
}

// getTargetAuthConfig tests for per-target credentials.
// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/9733
func TestGetTargetAuthConfigFromLabels(t *testing.T) {
	f := func(labelsStr, expectedAuthHeader string) {
		t.Helper()
		labels := promutil.MustNewLabelsFromString(labelsStr)
		swc := &scrapeWorkConfig{
			jobName: "test-job",
			baseDir: ".",
		}
		ac, err := swc.getTargetAuthConfig(labels, "host:1234", "")
		if err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		if expectedAuthHeader == "" {
			if ac != nil && ac.HasAuthHeader() {
				t.Fatalf("unexpected auth header for labels %s", labelsStr)
			}
			return
		}
		if ac == nil || !ac.HasAuthHeader() {
			t.Fatalf("expecting auth header %q for labels %s; got none", expectedAuthHeader, labelsStr)
		}
		ah, err := ac.GetAuthHeader()
		if err != nil {
			t.Fatalf("unexpected error when obtaining auth header: %s", err)
		}
		if ah != expectedAuthHeader {
			t.Fatalf("unexpected auth header for labels %s; got %q; want %q", labelsStr, ah, expectedAuthHeader)
		}
	}

	f(`{}`, "")
	f(`{some="label"}`, "")

	// __basic_auth_username__ + __basic_auth_password__
	expected := "Basic " + base64StdEncoding("user:passw0rd-XyZ")
	f(`{__basic_auth_username__="user",__basic_auth_password__="passw0rd-XyZ"}`, expected)

	// password-only basic auth
	expected = "Basic " + base64StdEncoding(":passw0rd-XyZ")
	f(`{__basic_auth_password__="passw0rd-XyZ"}`, expected)

	// username-only basic auth
	expected = "Basic " + base64StdEncoding("user:")
	f(`{__basic_auth_username__="user"}`, expected)
}

func TestGetTargetAuthConfigFromUserInfo(t *testing.T) {
	f := func(userInfo, expectedAuthHeader string) {
		t.Helper()
		labels := promutil.MustNewLabelsFromString("{}")
		swc := &scrapeWorkConfig{
			jobName: "test-job",
			baseDir: ".",
		}
		ac, err := swc.getTargetAuthConfig(labels, "host:1234", userInfo)
		if err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		if expectedAuthHeader == "" {
			if ac != nil && ac.HasAuthHeader() {
				t.Fatalf("unexpected auth header for userInfo %q", userInfo)
			}
			return
		}
		if ac == nil || !ac.HasAuthHeader() {
			t.Fatalf("expecting auth header %q for userInfo %q; got none", expectedAuthHeader, userInfo)
		}
		ah, err := ac.GetAuthHeader()
		if err != nil {
			t.Fatalf("unexpected error when obtaining auth header: %s", err)
		}
		if ah != expectedAuthHeader {
			t.Fatalf("unexpected auth header for userInfo %q; got %q; want %q", userInfo, ah, expectedAuthHeader)
		}
	}

	f("", "")
	f("user:passw0rd-XyZ", "Basic "+base64StdEncoding("user:passw0rd-XyZ"))
	f("user", "Basic "+base64StdEncoding("user:"))
}

func TestGetTargetAuthConfigConflicts(t *testing.T) {
	f := func(labelsStr string) {
		t.Helper()
		labels := promutil.MustNewLabelsFromString(labelsStr)
		swc := &scrapeWorkConfig{
			jobName: "test-job",
			baseDir: ".",
		}
		ac, err := swc.getTargetAuthConfig(labels, "host:1234", "")
		if err == nil {
			t.Fatalf("expecting error for labels %s", labelsStr)
		}
		if ac != nil {
			t.Fatalf("expecting nil auth config for labels %s", labelsStr)
		}
	}

	// both username and username_file are set
	f(`{__basic_auth_username__="user",__basic_auth_username_file__="file"}`)
	// both password and password_file are set
	f(`{__basic_auth_password__="pass",__basic_auth_password_file__="file"}`)
}

func TestGetTargetAuthConfigPrecedence(t *testing.T) {
	// The auth config from scrape_config wins over __basic_auth_* labels.
	jobCfg := &promauth.BasicAuthConfig{
		Username: "jobuser",
		Password: promauth.NewSecret("jobpass"),
	}
	jobAC, err := jobCfg.NewConfig(".")
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	labels := promutil.MustNewLabelsFromString(`{__basic_auth_username__="user",__basic_auth_password__="pass"}`)
	swc := &scrapeWorkConfig{
		jobName:    "test-job",
		baseDir:    ".",
		authConfig: jobAC,
	}
	ac, err := swc.getTargetAuthConfig(labels, "host:1234", "urluser:urlpass")
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	ah, err := ac.GetAuthHeader()
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	expected := "Basic " + base64StdEncoding("jobuser:jobpass")
	if ah != expected {
		t.Fatalf("unexpected auth header; got %q; want %q", ah, expected)
	}

	// URL userinfo credentials are used only when no other credentials are set.
	labels = promutil.MustNewLabelsFromString(`{}`)
	swc.authConfig = nil
	ac, err = swc.getTargetAuthConfig(labels, "host:1234", "urluser:urlpass")
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	ah, err = ac.GetAuthHeader()
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	expected = "Basic " + base64StdEncoding("urluser:urlpass")
	if ah != expected {
		t.Fatalf("unexpected auth header; got %q; want %q", ah, expected)
	}

	// __basic_auth_* labels win over URL userinfo credentials.
	labels = promutil.MustNewLabelsFromString(`{__basic_auth_username__="user",__basic_auth_password__="pass"}`)
	ac, err = swc.getTargetAuthConfig(labels, "host:1234", "urluser:urlpass")
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	ah, err = ac.GetAuthHeader()
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	expected = "Basic " + base64StdEncoding("user:pass")
	if ah != expected {
		t.Fatalf("unexpected auth header; got %q; want %q", ah, expected)
	}
}

func TestGetTargetAuthConfigFromFileLabels(t *testing.T) {
	// __basic_auth_password_file__
	passwordFile := filepath.Join(t.TempDir(), "password.txt")
	if err := os.WriteFile(passwordFile, []byte("filepass\n"), 0666); err != nil {
		t.Fatalf("cannot write password file: %s", err)
	}
	labels := promutil.MustNewLabelsFromString(fmt.Sprintf(`{__basic_auth_username__="user",__basic_auth_password_file__=%q}`, passwordFile))
	swc := &scrapeWorkConfig{
		jobName: "test-job",
		baseDir: ".",
	}
	ac, err := swc.getTargetAuthConfig(labels, "host:1234", "")
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	ah, err := ac.GetAuthHeader()
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	expected := "Basic " + base64StdEncoding("user:filepass")
	if ah != expected {
		t.Fatalf("unexpected auth header; got %q; want %q", ah, expected)
	}
}

// base64StdEncoding is a test helper for building expected basic auth headers.
func base64StdEncoding(s string) string {
	return base64.StdEncoding.EncodeToString([]byte(s))
}

// TestScrapeWorkInstanceWithoutUserInfo verifies that credentials embedded in __address__
// do not leak into the `instance` label and into the scrape URL.
// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/9733
func TestScrapeWorkInstanceWithoutUserInfo(t *testing.T) {
	data := `
scrape_configs:
- job_name: abc
  static_configs:
  - targets:
    - 'user:pass@host1:1234'
    - 'http://user2:pass2@host2/metric/path'
`
	var cfg Config
	if err := cfg.parseData([]byte(data), "sss"); err != nil {
		t.Fatalf("cannot parse data: %s", err)
	}
	sws := cfg.getStaticScrapeWork()
	if len(sws) != 2 {
		t.Fatalf("unexpected number of scrape works; got %d; want 2", len(sws))
	}
	sw1 := sws[0]
	if sw1.ScrapeURL != "http://host1:1234/metrics" {
		t.Fatalf("unexpected scrapeURL; got %q; want %q", sw1.ScrapeURL, "http://host1:1234/metrics")
	}
	if instance := sw1.Labels.Get("instance"); instance != "host1:1234" {
		t.Fatalf("unexpected instance label; got %q; want %q", instance, "host1:1234")
	}
	ah, err := sw1.AuthConfig.GetAuthHeader()
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	expectedAH := "Basic " + base64StdEncoding("user:pass")
	if ah != expectedAH {
		t.Fatalf("unexpected auth header; got %q; want %q", ah, expectedAH)
	}

	sw2 := sws[1]
	if sw2.ScrapeURL != "http://host2/metric/path" {
		t.Fatalf("unexpected scrapeURL; got %q; want %q", sw2.ScrapeURL, "http://host2/metric/path")
	}
	if instance := sw2.Labels.Get("instance"); instance != "host2:80" {
		t.Fatalf("unexpected instance label; got %q; want %q", instance, "host2:80")
	}
	ah, err = sw2.AuthConfig.GetAuthHeader()
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	expectedAH = "Basic " + base64StdEncoding("user2:pass2")
	if ah != expectedAH {
		t.Fatalf("unexpected auth header; got %q; want %q", ah, expectedAH)
	}
}

// TestScrapeWorkPerTargetBasicAuthLabels verifies per-target credentials for file_sd targets.
// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/9733
func TestScrapeWorkPerTargetBasicAuthLabels(t *testing.T) {
	data := `
scrape_configs:
- job_name: abc
  file_sd_configs:
  - files: ["testdata/per_target_auth.yml"]
`
	var cfg Config
	if err := cfg.parseData([]byte(data), "sss"); err != nil {
		t.Fatalf("cannot parse data: %s", err)
	}
	sws := cfg.getFileSDScrapeWork(nil)
	if len(sws) != 2 {
		t.Fatalf("unexpected number of scrape works; got %d; want 2", len(sws))
	}
	for _, sw := range sws {
		if sw.ScrapeURL != "http://host1/metrics" && sw.ScrapeURL != "http://host2/metrics" {
			t.Fatalf("unexpected scrapeURL %q", sw.ScrapeURL)
		}
		instance := sw.Labels.Get("instance")
		if instance != "host1:80" && instance != "host2:80" {
			t.Fatalf("unexpected instance label %q", instance)
		}
		ah, err := sw.AuthConfig.GetAuthHeader()
		if err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		var expectedUser string
		switch instance {
		case "host1:80":
			expectedUser = "user1:pass-user1"
		case "host2:80":
			expectedUser = "user2:pass-user2"
		default:
			t.Fatalf("unexpected instance %q", instance)
		}
		expectedAH := "Basic " + base64StdEncoding(expectedUser)
		if ah != expectedAH {
			t.Fatalf("unexpected auth header for instance %q; got %q; want %q", instance, ah, expectedAH)
		}
	}
}

// TestGetTargetAuthConfigKeepsJobHTTPClientOptions verifies that tls_config and headers
// from scrape_config are preserved when per-target credentials are used.
func TestGetTargetAuthConfigKeepsJobHTTPClientOptions(t *testing.T) {
	data := `
scrape_configs:
- job_name: abc
  scheme: https
  tls_config:
    insecure_skip_verify: true
    server_name: foo.bar
  headers: ["X-Custom: foo"]
  static_configs:
  - targets: ['host1:1234']
    labels:
      __basic_auth_username__: user
      __basic_auth_password__: pass
  - targets: ['user2:pass2@host2:1234']
`
	var cfg Config
	if err := cfg.parseData([]byte(data), "sss"); err != nil {
		t.Fatalf("cannot parse data: %s", err)
	}
	sws := cfg.getStaticScrapeWork()
	if len(sws) != 2 {
		t.Fatalf("unexpected number of scrape works; got %d; want 2", len(sws))
	}
	for _, sw := range sws {
		s := sw.AuthConfig.String()
		for _, want := range []string{"TLSServerName=foo.bar", "TLSInsecureSkipVerify=true"} {
			if !strings.Contains(s, want) {
				t.Fatalf("missing %q in auth config %q for %q", want, s, sw.ScrapeURL)
			}
		}
		if len(sw.AuthConfig.GetHTTPHeadersNoAuth()) == 0 {
			t.Fatalf("custom headers are lost for %q", sw.ScrapeURL)
		}
		if !sw.AuthConfig.HasAuthHeader() {
			t.Fatalf("missing auth header for %q", sw.ScrapeURL)
		}
	}
}

// TestOriginalLabelsDoNotExposeSecrets verifies that secrets are masked in the original labels,
// which are shown at /service-discovery, /targets and relabel debug pages and are written to logs.
// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/9733
func TestOriginalLabelsDoNotExposeSecrets(t *testing.T) {
	data := `
scrape_configs:
- job_name: abc
  static_configs:
  - targets: ['http://u:secretpw@host1:1234/path', 'u2:secretpw@host2']
    labels:
      __basic_auth_username__: user1
      __basic_auth_password__: topsecret
`
	var cfg Config
	if err := cfg.parseData([]byte(data), "sss"); err != nil {
		t.Fatalf("cannot parse data: %s", err)
	}
	sws := cfg.getStaticScrapeWork()
	if len(sws) != 2 {
		t.Fatalf("unexpected number of scrape works; got %d; want 2", len(sws))
	}
	for _, sw := range sws {
		s := sw.OriginalLabels.labelsString()
		if strings.Contains(s, "secretpw") || strings.Contains(s, "topsecret") {
			t.Fatalf("original labels expose secrets: %s", s)
		}
		if !strings.Contains(s, `__basic_auth_password__="<secret>"`) || !strings.Contains(s, `__basic_auth_username__="user1"`) {
			t.Fatalf("unexpected original labels: %s", s)
		}
		var b strings.Builder
		sw.OriginalLabels.writeJSON(&b)
		if strings.Contains(b.String(), "secretpw") || strings.Contains(b.String(), "topsecret") {
			t.Fatalf("original labels JSON expose secrets: %s", b.String())
		}
		if a := sw.OriginalLabels.getAddress(); strings.Contains(a, "secretpw") {
			t.Fatalf("address exposes secret: %s", a)
		}
	}
}

func TestMaskAddressPassword(t *testing.T) {
	f := func(address, expected string) {
		t.Helper()
		if got := maskAddressPassword(address); got != expected {
			t.Fatalf("unexpected result for %q; got %q; want %q", address, got, expected)
		}
	}
	f("", "")
	f("host", "host")
	f("host:1234", "host:1234")
	f("http://host:1234/path", "http://host:1234/path")
	f("user@host", "user@host")
	f("user:pass@host", "user:<secret>@host")
	f("http://user:pass@host:1234", "http://user:<secret>@host:1234")
	f("https://user:p:ss@host/metrics?a=b@c", "https://user:<secret>@host/metrics?a=b@c")
	f("user:p%40ss@host", "user:<secret>@host")
	// '@' in the path isn't a part of credentials
	f("host/path@x:y", "host/path@x:y")
}
