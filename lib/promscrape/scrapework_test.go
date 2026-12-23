package promscrape

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/auth"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/chunkedbuffer"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/decimal"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/prommetadata"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/prompb"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/promrelabel"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/promutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/protoparser/prometheus"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/protoparser/protoparserutil"
)

func TestIsAutoMetric(t *testing.T) {
	f := func(metric string, resultExpected bool) {
		t.Helper()
		result := isAutoMetric(metric)
		if result != resultExpected {
			t.Fatalf("unexpected result for isAutoMetric(%q); got %v; want %v", metric, result, resultExpected)
		}
	}
	f("up", true)
	f("scrape_duration_seconds", true)
	f("scrape_response_size_bytes", true)
	f("scrape_samples_limit", true)
	f("scrape_samples_post_metric_relabeling", true)
	f("scrape_samples_scraped", true)
	f("scrape_series_added", true)
	f("scrape_series_current", true)
	f("scrape_series_limit_samples_dropped", true)
	f("scrape_series_limit", true)
	f("scrape_labels_limit", true)
	f("scrape_timeout_seconds", true)

	f("foobar", false)
	f("exported_up", false)
	f("upx", false)
}

func TestAppendExtraLabels(t *testing.T) {
	f := func(sourceLabels, extraLabels string, honorLabels bool, resultExpected string) {
		t.Helper()
		src := promutil.MustNewLabelsFromString(sourceLabels)
		extra := promutil.MustNewLabelsFromString(extraLabels)
		var labels promutil.Labels
		labels.Labels = appendExtraLabels(src.GetLabels(), extra.GetLabels(), 0, honorLabels)
		result := labels.String()
		if result != resultExpected {
			t.Fatalf("unexpected result; got\n%s\nwant\n%s", result, resultExpected)
		}
	}
	f("{}", "{}", true, "{}")
	f("{}", "{}", false, "{}")
	f("foo", "{}", true, `{__name__="foo"}`)
	f("foo", "{}", false, `{__name__="foo"}`)
	f("foo", "bar", true, `{__name__="foo"}`)
	f("foo", "bar", false, `{exported___name__="foo",__name__="bar"}`)
	f(`{a="b"}`, `{c="d"}`, true, `{a="b",c="d"}`)
	f(`{a="b"}`, `{c="d"}`, false, `{a="b",c="d"}`)
	f(`{a="b"}`, `{a="d"}`, true, `{a="b"}`)
	f(`{a="b"}`, `{a="d"}`, false, `{exported_a="b",a="d"}`)
	f(`{a="b",exported_a="x"}`, `{a="d"}`, true, `{a="b",exported_a="x"}`)
	f(`{a="b",exported_a="x"}`, `{a="d"}`, false, `{exported_a="b",exported_exported_a="x",a="d"}`)
	f(`{a="b"}`, `{a="d",exported_a="x"}`, true, `{a="b",exported_a="x"}`)
	f(`{a="b"}`, `{a="d",exported_a="x"}`, false, `{exported_exported_a="b",a="d",exported_a="x"}`)
	f(`{foo="a",exported_foo="b"}`, `{exported_foo="c"}`, true, `{foo="a",exported_foo="b"}`)
	f(`{foo="a",exported_foo="b"}`, `{exported_foo="c"}`, false, `{foo="a",exported_exported_foo="b",exported_foo="c"}`)
	f(`{foo="a",exported_foo="b"}`, `{exported_foo="c",bar="x"}`, true, `{foo="a",exported_foo="b",bar="x"}`)
	f(`{foo="a",exported_foo="b"}`, `{exported_foo="c",bar="x"}`, false, `{foo="a",exported_exported_foo="b",exported_foo="c",bar="x"}`)
	f(`{foo="a",exported_foo="b"}`, `{exported_foo="c",foo="d"}`, true, `{foo="a",exported_foo="b"}`)
	f(`{foo="a",exported_foo="b"}`, `{exported_foo="c",foo="d"}`, false, `{exported_foo="a",exported_exported_foo="b",exported_foo="c",foo="d"}`)
}

func TestScrapeWorkScrapeInternalFailure(t *testing.T) {
	dataExpected := `
		up 0 123
		scrape_samples_scraped 0 123
		scrape_response_size_bytes 0 123
		scrape_duration_seconds 0 123
		scrape_samples_post_metric_relabeling 0 123
		scrape_series_added 0 123
		scrape_timeout_seconds 42 123
`
	timeseriesExpected := parseData(dataExpected)

	var sw scrapeWork
	sw.Config = &ScrapeWork{
		ScrapeTimeout: time.Second * 42,
	}

	readDataCalls := 0
	sw.ReadData = func(_ *chunkedbuffer.Buffer) (bool, error) {
		readDataCalls++
		return false, fmt.Errorf("error when reading data")
	}

	pushDataCalls := 0
	var pushDataErr error
	sw.PushData = func(_ *auth.Token, wr *prompb.WriteRequest) {
		if err := expectEqualTimeseries(wr.Timeseries, timeseriesExpected); err != nil {
			pushDataErr = fmt.Errorf("unexpected data pushed: %w\ngot\n%#v\nwant\n%#v", err, wr.Timeseries, timeseriesExpected)
		}
		if len(wr.Metadata) > 0 {
			pushDataErr = fmt.Errorf("unexpected metadata pushed: %v", wr.Metadata)
		}
		pushDataCalls++
	}

	timestamp := int64(123000)
	tsmGlobal.Register(&sw)
	if err := sw.scrapeInternal(timestamp, timestamp); err == nil {
		t.Fatalf("expecting non-nil error")
	}
	tsmGlobal.Unregister(&sw)
	if pushDataErr != nil {
		t.Fatalf("unexpected error: %s", pushDataErr)
	}
	if readDataCalls != 1 {
		t.Fatalf("unexpected number of readData calls; got %d; want %d", readDataCalls, 1)
	}
	if pushDataCalls != 1 {
		t.Fatalf("unexpected number of pushData calls; got %d; want %d", pushDataCalls, 1)
	}
}

func TestScrapeWorkParseErrorsCount(t *testing.T) {
	f := func(streamParse bool) {
		t.Helper()

		const badLines = 5
		var data strings.Builder
		data.WriteString("foo 1\n")
		for i := 0; i < badLines; i++ {
			fmt.Fprintf(&data, "bad_metric_%d{\n", i)
		}

		var sw scrapeWork
		sw.Config = &ScrapeWork{
			StreamParse:   streamParse,
			ScrapeTimeout: time.Second * 42,
			MaxScrapeSize: maxScrapeSize.N,
		}
		sw.ReadData = func(dst *chunkedbuffer.Buffer) (bool, error) {
			dst.MustWrite([]byte(data.String()))
			return false, nil
		}
		sw.PushData = func(_ *auth.Token, _ *prompb.WriteRequest) {}

		if streamParse {
			protoparserutil.StartUnmarshalWorkers()
			defer protoparserutil.StopUnmarshalWorkers()
		}

		tsmGlobal.Register(&sw)
		defer tsmGlobal.Unregister(&sw)

		// The counter must be reset on every scrape instead of accumulating across scrapes.
		timestamp := int64(123000)
		for i := 0; i < 3; i++ {
			if err := sw.scrapeInternal(timestamp, timestamp); err != nil {
				t.Fatalf("unexpected error: %s", err)
			}
			if n := sw.parseErrorsCount.Load(); n != badLines {
				t.Fatalf("unexpected number of parse errors after scrape #%d; got %d; want %d", i, n, badLines)
			}
			timestamp += 10000
		}
	}

	// one-shot mode
	f(false)

	// stream mode
	f(true)
}

// TestScrapeWorkScrapeInternalSuccess validates that the parsing functionality, relabeling,
// sample limits, series limits, auto metrics and so on, works correctly and
// consistently between streaming and one-shot modes.

// The streaming concurrency is tested separately in TestScrapeWorkScrapeInternalStreamConcurrency.
func TestScrapeWorkScrapeInternalSuccess(t *testing.T) {
	t.Run("OneShot", func(t *testing.T) {
		testScrapeWorkScrapeInternalSuccess(t, false)
	})

	t.Run("Stream", func(t *testing.T) {
		testScrapeWorkScrapeInternalSuccess(t, true)
	})
}

func testScrapeWorkScrapeInternalSuccess(t *testing.T, streamParse bool) {
	oldMetadataEnabled := prommetadata.SetEnabled(true)
	defer func() {
		prommetadata.SetEnabled(oldMetadataEnabled)
	}()
	f := func(data string, cfg *ScrapeWork, dataExpected string, metaDataExpected []prompb.MetricMetadata) {
		t.Helper()

		timeseriesExpected := parseData(dataExpected)

		var sw scrapeWork
		cfg.MaxScrapeSize = maxScrapeSize.N
		sw.Config = cfg

		readDataCalls := 0
		sw.ReadData = func(dst *chunkedbuffer.Buffer) (bool, error) {
			readDataCalls++
			dst.MustWrite([]byte(data))
			return false, nil
		}

		var pushDataMu sync.Mutex
		var pushDataCalls int
		var pushDataErr error
		sw.PushData = func(_ *auth.Token, wr *prompb.WriteRequest) {
			pushDataMu.Lock()
			defer pushDataMu.Unlock()

			pushDataCalls++
			if len(wr.Timeseries) > len(timeseriesExpected) {
				pushDataErr = fmt.Errorf("too many time series obtained; got %d; want %d\ngot\n%+v\nwant\n%+v",
					len(wr.Timeseries), len(timeseriesExpected), wr.Timeseries, timeseriesExpected)
				return
			}
			tsExpected := timeseriesExpected[:len(wr.Timeseries)]
			timeseriesExpected = timeseriesExpected[len(tsExpected):]
			if err := expectEqualTimeseries(wr.Timeseries, tsExpected); err != nil {
				pushDataErr = fmt.Errorf("unexpected data pushed: %w\ngot\n%v\nwant\n%v", err, wr.Timeseries, tsExpected)
				return
			}
			mdExpected := metaDataExpected[:len(wr.Metadata)]
			metaDataExpected = metaDataExpected[len(mdExpected):]
			if err := expectEqualMetadata(wr.Metadata, mdExpected); err != nil {
				pushDataErr = fmt.Errorf("unexpected metadata pushed: %w\ngot\n%v\nwant\n%v", err, wr.Metadata, mdExpected)
				return
			}
		}

		if streamParse {
			protoparserutil.StartUnmarshalWorkers()
			defer protoparserutil.StopUnmarshalWorkers()
		}

		timestamp := int64(123000)
		tsmGlobal.Register(&sw)
		if err := sw.scrapeInternal(timestamp, timestamp); err != nil {
			if !strings.Contains(err.Error(), "sample_limit") && !strings.Contains(err.Error(), "label_limit") {
				t.Fatalf("unexpected error: %s", err)
			}
		}
		tsmGlobal.Unregister(&sw)
		if pushDataErr != nil {
			t.Fatalf("unexpected error: %s", pushDataErr)
		}
		if readDataCalls != 1 {
			t.Fatalf("unexpected number of readData calls; got %d; want %d", readDataCalls, 1)
		}
		if pushDataCalls == 0 {
			t.Fatalf("missing pushData calls")
		}
		if len(timeseriesExpected) != 0 {
			t.Fatalf("%d series weren't pushed", len(timeseriesExpected))
		}
		if len(metaDataExpected) != 0 {
			t.Fatalf("%d metadata weren't pushed", len(metaDataExpected))
		}
	}

	f(``, &ScrapeWork{
		StreamParse:   streamParse,
		ScrapeTimeout: time.Second * 42,
	}, `
		up 1 123
		scrape_samples_scraped 0 123
		scrape_response_size_bytes 0 123
		scrape_duration_seconds 0 123
		scrape_samples_post_metric_relabeling 0 123
		scrape_series_added 0 123
		scrape_timeout_seconds 42 123
	`, []prompb.MetricMetadata{})
	f(`
		# HELP foo This is test metric.
		# TYPE foo gauge
		foo{bar="baz",empty_label=""} 34.45 3
		abc -2
	`, &ScrapeWork{
		StreamParse:   streamParse,
		ScrapeTimeout: time.Second * 42,
	}, `
		foo{bar="baz"} 34.45 123
		abc -2 123
		up 1 123
		scrape_samples_scraped 2 123
		scrape_response_size_bytes 104 123
		scrape_duration_seconds 0 123
		scrape_samples_post_metric_relabeling 2 123
		scrape_series_added 2 123
		scrape_timeout_seconds 42 123
	`, []prompb.MetricMetadata{
		{
			Type:             prompb.MetricTypeGauge,
			MetricFamilyName: "foo",
			Help:             "This is test metric.",
		},
	})
	f(`
		## HELP foo This is test metric.
		## TYPE foo gauge
		foo{bar="baz"} 34.45 3
		abc -2
	`, &ScrapeWork{
		StreamParse:     streamParse,
		ScrapeTimeout:   time.Second * 42,
		HonorTimestamps: true,
		Labels: promutil.NewLabelsFromMap(map[string]string{
			"foo": "x",
		}),
	}, `
		foo{bar="baz",foo="x"} 34.45 3
		abc{foo="x"} -2 123
		up{foo="x"} 1 123
		scrape_samples_scraped{foo="x"} 2 123
		scrape_response_size_bytes{foo="x"} 91 123
		scrape_duration_seconds{foo="x"} 0 123
		scrape_samples_post_metric_relabeling{foo="x"} 2 123
		scrape_series_added{foo="x"} 2 123
		scrape_timeout_seconds{foo="x"} 42 123
	`, []prompb.MetricMetadata{})
	f(`
		foo{job="orig",bar="baz"} 34.45
		bar{y="2",job="aa",a="b",x="1"} -3e4 2345
	`, &ScrapeWork{
		StreamParse:   streamParse,
		ScrapeTimeout: time.Second * 42,
		HonorLabels:   false,
		Labels: promutil.NewLabelsFromMap(map[string]string{
			"job": "override",
		}),
	}, `
		foo{exported_job="orig",job="override",bar="baz"} 34.45 123
		bar{exported_job="aa",job="override",x="1",a="b",y="2"} -3e4 123
		up{job="override"} 1 123
		scrape_samples_scraped{job="override"} 2 123
		scrape_response_size_bytes{job="override"} 80 123
		scrape_duration_seconds{job="override"} 0 123
		scrape_samples_post_metric_relabeling{job="override"} 2 123
		scrape_series_added{job="override"} 2 123
		scrape_timeout_seconds{job="override"} 42 123
	`, []prompb.MetricMetadata{})
	// Empty instance override. See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/453
	f(`
		no_instance{instance="",job="some_job",label="val1",test=""} 5555
		test_with_instance{instance="some_instance",job="some_job",label="val2",test=""} 1555
	`, &ScrapeWork{
		StreamParse:   streamParse,
		ScrapeTimeout: time.Second * 42,
		HonorLabels:   true,
		Labels: promutil.NewLabelsFromMap(map[string]string{
			"instance": "foobar",
			"job":      "xxx",
		}),
	}, `
		no_instance{job="some_job",label="val1"} 5555 123
		test_with_instance{instance="some_instance",job="some_job",label="val2"} 1555 123
		up{instance="foobar",job="xxx"} 1 123
		scrape_samples_scraped{instance="foobar",job="xxx"} 2 123
		scrape_response_size_bytes{instance="foobar",job="xxx"} 158 123
		scrape_duration_seconds{instance="foobar",job="xxx"} 0 123
		scrape_samples_post_metric_relabeling{instance="foobar",job="xxx"} 2 123
		scrape_series_added{instance="foobar",job="xxx"} 2 123
		scrape_timeout_seconds{instance="foobar",job="xxx"} 42 123
	`, []prompb.MetricMetadata{})
	f(`
		no_instance{instance="",job="some_job",label="val1",test=""} 5555
		test_with_instance{instance="some_instance",job="some_job",label="val2",test=""} 1555
	`, &ScrapeWork{
		StreamParse:   streamParse,
		ScrapeTimeout: time.Second * 42,
		HonorLabels:   false,
		Labels: promutil.NewLabelsFromMap(map[string]string{
			"instance": "foobar",
			"job":      "xxx",
		}),
	}, `
		no_instance{exported_job="some_job",instance="foobar",job="xxx",label="val1"} 5555 123
		test_with_instance{exported_instance="some_instance",exported_job="some_job",instance="foobar",job="xxx",label="val2"} 1555 123
		up{instance="foobar",job="xxx"} 1 123
		scrape_samples_scraped{instance="foobar",job="xxx"} 2 123
		scrape_response_size_bytes{instance="foobar",job="xxx"} 158 123
		scrape_duration_seconds{instance="foobar",job="xxx"} 0 123
		scrape_samples_post_metric_relabeling{instance="foobar",job="xxx"} 2 123
		scrape_series_added{instance="foobar",job="xxx"} 2 123
		scrape_timeout_seconds{instance="foobar",job="xxx"} 42 123
	`, []prompb.MetricMetadata{})
	f(`
		# HELP foo This is test metric.
		# TYPE foo counter
		foo{job="orig",bar="baz"} 34.45

		# HELP bar This is another test metric.
		# TYPE bar gauge
		bar{job="aa",a="b"} -3e4 2345
	`, &ScrapeWork{
		StreamParse:   streamParse,
		ScrapeTimeout: time.Second * 42,
		HonorLabels:   true,
		Labels: promutil.NewLabelsFromMap(map[string]string{
			"job": "override",
		}),
	}, `
		foo{job="orig",bar="baz"} 34.45 123
		bar{job="aa",a="b"} -3e4 123
		up{job="override"} 1 123
		scrape_samples_scraped{job="override"} 2 123
		scrape_response_size_bytes{job="override"} 185 123
		scrape_duration_seconds{job="override"} 0 123
		scrape_samples_post_metric_relabeling{job="override"} 2 123
		scrape_series_added{job="override"} 2 123
		scrape_timeout_seconds{job="override"} 42 123
	`, []prompb.MetricMetadata{
		{
			Type:             prompb.MetricTypeCounter,
			MetricFamilyName: "foo",
			Help:             "This is test metric.",
		},
		{
			Type:             prompb.MetricTypeGauge,
			MetricFamilyName: "bar",
			Help:             "This is another test metric.",
		},
	})
	f(`
		foo{bar="baz"} 34.44
		bar{a="b",c="d"} -3e4
	`, &ScrapeWork{
		StreamParse:   streamParse,
		ScrapeTimeout: time.Second * 42,
		HonorLabels:   true,
		Labels: promutil.NewLabelsFromMap(map[string]string{
			"job":         "xx",
			"__address__": "foo.com",
		}),
		MetricRelabelConfigs: mustParseRelabelConfigs(`
- action: replace
  source_labels: ["__address__", "job"]
  separator: "/"
  target_label: "instance"
- action: labeldrop
  regex: c
`),
	}, `
		foo{bar="baz",job="xx",instance="foo.com/xx"} 34.44 123
		bar{a="b",job="xx",instance="foo.com/xx"} -3e4 123
		up{job="xx"} 1 123
		scrape_samples_scraped{job="xx"} 2 123
		scrape_response_size_bytes{job="xx"} 49 123
		scrape_duration_seconds{job="xx"} 0 123
		scrape_samples_post_metric_relabeling{job="xx"} 2 123
		scrape_series_added{job="xx"} 2 123
		scrape_timeout_seconds{job="xx"} 42 123
	`, []prompb.MetricMetadata{})
	f(`
		foo{bar="baz"} 34.44
		bar{a="b",c="d",} -3e4
		dropme{foo="bar"} 334
		dropme{xxx="yy",ss="dsf"} 843
	`, &ScrapeWork{
		StreamParse:   streamParse,
		ScrapeTimeout: time.Second * 42,
		HonorLabels:   true,
		Labels: promutil.NewLabelsFromMap(map[string]string{
			"job":      "xx",
			"instance": "foo.com",
		}),
		MetricRelabelConfigs: mustParseRelabelConfigs(`
- action: drop
  separator: ""
  source_labels: [a, c]
  regex: "^bd$"
- action: drop
  source_labels: [__name__]
  regex: "dropme|up"
`),
	}, `
		foo{bar="baz",job="xx",instance="foo.com"} 34.44 123
		up{job="xx",instance="foo.com"} 1 123
		scrape_samples_scraped{job="xx",instance="foo.com"} 4 123
		scrape_response_size_bytes{job="xx",instance="foo.com"} 106 123
		scrape_duration_seconds{job="xx",instance="foo.com"} 0 123
		scrape_samples_post_metric_relabeling{job="xx",instance="foo.com"} 1 123
		scrape_series_added{job="xx",instance="foo.com"} 4 123
		scrape_timeout_seconds{job="xx",instance="foo.com"} 42 123
	`, []prompb.MetricMetadata{})
	// Scrape metrics with names clashing with auto metrics
	// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/3406
	f(`
		up{bar="baz"} 34.44
		bar{a="b",c="d"} -3e4
		scrape_series_added 3.435
	`, &ScrapeWork{
		StreamParse:   streamParse,
		ScrapeTimeout: time.Second * 42,
	}, `
		up{bar="baz"} 34.44 123
		bar{a="b",c="d"} -3e4 123
		exported_scrape_series_added 3.435 123
		up 1 123
		scrape_duration_seconds 0 123
		scrape_response_size_bytes 76 123
		scrape_samples_scraped 3 123
		scrape_samples_post_metric_relabeling 3 123
		scrape_timeout_seconds 42 123
		scrape_series_added 3 123
	`, []prompb.MetricMetadata{})
	f(`
		up{bar="baz"} 34.44
		bar{a="b",c="d"} -3e4
		scrape_series_added 3.435
	`, &ScrapeWork{
		StreamParse:   streamParse,
		ScrapeTimeout: time.Second * 42,
		HonorLabels:   true,
	}, `
		up{bar="baz"} 34.44 123
		bar{a="b",c="d"} -3e4 123
		scrape_series_added 3.435 123
		up 1 123
		scrape_samples_scraped 3 123
		scrape_response_size_bytes 76 123
		scrape_duration_seconds 0 123
		scrape_samples_post_metric_relabeling 3 123
		scrape_series_added 3 123
		scrape_timeout_seconds 42 123
	`, []prompb.MetricMetadata{})
	// Scrape success with the given SampleLimit.
	f(`
		foo{bar="baz"} 34.44
		bar{a="b",c="d"} -3e4
	`, &ScrapeWork{
		StreamParse:   streamParse,
		ScrapeTimeout: time.Second * 42,
		SampleLimit:   2,
	}, `
		foo{bar="baz"} 34.44 123
		bar{a="b",c="d"} -3e4 123
		up 1 123
		scrape_samples_limit 2 123
		scrape_response_size_bytes 49 123
		scrape_samples_scraped 2 123
		scrape_duration_seconds 0 123
		scrape_samples_post_metric_relabeling 2 123
		scrape_series_added 2 123
		scrape_timeout_seconds 42 123
	`, []prompb.MetricMetadata{})
	// Scrape failure because of the exceeded SampleLimit
	f(`
		foo{bar="baz"} 34.44
		bar{a="b",c="d"} -3e4
	`, &ScrapeWork{
		StreamParse:   streamParse,
		ScrapeTimeout: time.Second * 42,
		HonorLabels:   true,
		SampleLimit:   1,
		SeriesLimit:   123,
	}, `
		up 0 123
		scrape_samples_scraped 2 123
		scrape_response_size_bytes 0 123
		scrape_duration_seconds 0 123
		scrape_samples_post_metric_relabeling 2 123
		scrape_samples_limit 1 123
		scrape_series_added 0 123
		scrape_series_current 0 123
		scrape_series_limit 123 123
		scrape_series_limit_samples_dropped 0 123
		scrape_timeout_seconds 42 123
	`, []prompb.MetricMetadata{})
	// Scrape failure because of the exceeded LabelLimit
	f(`
		foo{bar="baz"} 34.44
		bar{a="b",c="d",e="f"} -3e4
	`, &ScrapeWork{
		StreamParse:   streamParse,
		ScrapeTimeout: time.Second * 42,
		HonorLabels:   true,
		LabelLimit:    2,
	}, `
		up 0 123
		scrape_samples_scraped 2 123
		scrape_response_size_bytes 0 123
		scrape_duration_seconds 0 123
		scrape_samples_post_metric_relabeling 0 123
		scrape_series_added 0 123
		scrape_timeout_seconds 42 123
		scrape_labels_limit 2 123
	`, []prompb.MetricMetadata{})
	// Scrape success with the given SeriesLimit.
	f(`
		foo{bar="baz"} 34.44
		bar{a="b",c="d"} -3e4
	`, &ScrapeWork{
		StreamParse:   streamParse,
		ScrapeTimeout: time.Second * 42,
		SeriesLimit:   123,
	}, `
		foo{bar="baz"} 34.44 123
		bar{a="b",c="d"} -3e4 123
		up 1 123
		scrape_samples_scraped 2 123
		scrape_response_size_bytes 49 123
		scrape_duration_seconds 0 123
		scrape_samples_post_metric_relabeling 2 123
		scrape_series_added 2 123
		scrape_series_current 2 123
		scrape_series_limit 123 123
		scrape_series_limit_samples_dropped 0 123
		scrape_timeout_seconds 42 123
	`, []prompb.MetricMetadata{})
	// Exceed SeriesLimit.
	f(`
		foo{bar="baz"} 34.44
		bar{a="b",c="d"} -3e4
	`, &ScrapeWork{
		StreamParse:   streamParse,
		ScrapeTimeout: time.Second * 42,
		SeriesLimit:   1,
	}, `
		foo{bar="baz"} 34.44 123
		up 1 123
		scrape_samples_scraped 2 123
		scrape_response_size_bytes 49 123
		scrape_duration_seconds 0 123
		scrape_samples_post_metric_relabeling 2 123
		scrape_series_added 2 123
		scrape_series_current 1 123
		scrape_series_limit 1 123
		scrape_series_limit_samples_dropped 1 123
		scrape_timeout_seconds 42 123
	`, []prompb.MetricMetadata{})
}

// TestScrapeWorkScrapeInternalStreamConcurrency ensures that streaming parsing with concurrency
// functions correctly and is free of race conditions.
//
// The core parsing functionality is validated separately in TestScrapeWorkScrapeInternalSuccess.
func TestScrapeWorkScrapeInternalStreamConcurrency(t *testing.T) {
	oldMetadataEnabled := prommetadata.SetEnabled(true)
	defer func() {
		prommetadata.SetEnabled(oldMetadataEnabled)
	}()
	f := func(data string, cfg *ScrapeWork, pushDataCallsExpected int64, timeseriesExpected, timeseriesExpectedDelta, metadataExpected int64) {
		t.Helper()

		var sw scrapeWork
		cfg.MaxScrapeSize = maxScrapeSize.N
		sw.Config = cfg

		readDataCalls := 0
		sw.ReadData = func(dst *chunkedbuffer.Buffer) (bool, error) {
			readDataCalls++
			dst.MustWrite([]byte(data))
			return false, nil
		}

		var pushDataCalls atomic.Int64
		var pushedTimeseries atomic.Int64
		var pushedMetadata atomic.Int64
		sw.PushData = func(_ *auth.Token, wr *prompb.WriteRequest) {
			pushDataCalls.Add(1)
			pushedTimeseries.Add(int64(len(wr.Timeseries)))
			pushedMetadata.Add(int64(len(wr.Metadata)))
		}

		protoparserutil.StartUnmarshalWorkers()
		defer protoparserutil.StopUnmarshalWorkers()

		timestamp := int64(123000)
		tsmGlobal.Register(&sw)
		if err := sw.scrapeInternal(timestamp, timestamp); err != nil {
			if !strings.Contains(err.Error(), "sample_limit") {
				t.Fatalf("unexpected error: %s", err)
			}
		}
		tsmGlobal.Unregister(&sw)
		if readDataCalls != 1 {
			t.Fatalf("unexpected number of readData calls; got %d; want %d", readDataCalls, 1)
		}
		if pushDataCalls.Load() != pushDataCallsExpected {
			t.Fatalf("unexpected number of pushData calls; got %d; want %d", pushDataCalls.Load(), pushDataCallsExpected)
		}
		// series limiter rely on bloomfilter.Limiter which performs maxLimit checks in a way that may allow slight overflows.
		// This condition verifies whether the actual number of pushed timeseries falls within
		// an expected tolerance range, accounting for potential deviations.
		// see https://github.com/VictoriaMetrics/VictoriaMetrics/pull/8515#issuecomment-2741063155
		lowerExpectedDelta := pushedTimeseries.Load() - timeseriesExpectedDelta
		upperExpectedDelta := pushedTimeseries.Load() + timeseriesExpectedDelta + 1
		if timeseriesExpected < lowerExpectedDelta || timeseriesExpected >= upperExpectedDelta {
			t.Fatalf("unexpected number of pushed timeseries; got %d; want within range [%d, %d)",
				pushedTimeseries.Load(),
				lowerExpectedDelta,
				upperExpectedDelta,
			)
		}
		if pushedMetadata.Load() != metadataExpected {
			t.Fatalf("unexpected number of pushed metadata; got %d; want %d", pushedMetadata.Load(), metadataExpected)
		}
	}

	generateScrape := func(n int) string {
		var w strings.Builder
		for i := range n {
			fmt.Fprintf(&w, "fooooo_%d 1\n", i)
			if i%100 == 0 {
				fmt.Fprintf(&w, "# HELP fooooo_%d This is a test\n", i)
			}
		}
		return w.String()
	}

	// process one series: one batch of data, plus auto metrics pushed
	f(generateScrape(1), &ScrapeWork{
		StreamParse:   true,
		ScrapeTimeout: time.Second * 42,
	}, 2, 8, 0, 1)

	// process 5k series: two batch of data, plus auto metrics pushed
	f(generateScrape(5000), &ScrapeWork{
		StreamParse:   true,
		ScrapeTimeout: time.Second * 42,
	}, 3, 5007, 0, 50)

	// process 1M series: 246 batches of data, plus auto metrics pushed
	f(generateScrape(1e6), &ScrapeWork{
		StreamParse:   true,
		ScrapeTimeout: time.Second * 42,
	}, 272, 1000007, 0, 1e4)

	// process 5k series: two batch of data, plus auto metrics pushed, with series limiters applied
	f(generateScrape(5000), &ScrapeWork{
		StreamParse:   true,
		ScrapeTimeout: time.Second * 42,
		SeriesLimit:   4000,
	}, 3, 4012, 2, 50)
}

func TestScrapeWorkScrapeInternalWithMaxScrapeSize(t *testing.T) {
	originData := `
		up 0 123
		scrape_samples_scraped 0 123
		scrape_response_size_bytes 0 123
		scrape_duration_seconds 0 123
		scrape_samples_post_metric_relabeling 0 123
		scrape_series_added 0 123
		scrape_timeout_seconds 42 123
`
	var compressedData bytes.Buffer
	gz := gzip.NewWriter(&compressedData)

	_, _ = gz.Write([]byte(originData))
	_ = gz.Close()

	var sw scrapeWork
	sw.PushData = func(_ *auth.Token, wr *prompb.WriteRequest) {}
	timestamp := int64(123000)
	sw.Config = &ScrapeWork{}
	tsmGlobal.Register(&sw)

	// case 1: The size of origin data exceeds MaxScrapeSize
	// The MaxScrapeSize check should be applied to the origin data size rather than compressed data size. So this scrape should fail.
	// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/9481 for more details.
	sw.Config.MaxScrapeSize = int64(len(originData) - 1)
	sw.ReadData = func(buf *chunkedbuffer.Buffer) (bool, error) {
		_, _ = buf.Write(compressedData.Bytes())
		return true, nil
	}
	err := sw.scrapeInternal(timestamp, timestamp)
	if err == nil {
		t.Fatalf("expecting unsuccess scrape due to exceed MaxScrapeSize")
	}
	if !strings.Contains(err.Error(), "exceeds -promscrape.maxScrapeSize") {
		t.Fatalf("expecting exceed MaxScrapeSize error, but got: %s", err)
	}

	// case 2: The size of origin data doesn't exceed MaxScrapeSize
	sw.Config.MaxScrapeSize = int64(len(originData) + 1)
	if err := sw.scrapeInternal(timestamp, timestamp); err != nil {
		t.Fatalf("expecting success scrape; got %s", err)
	}
	tsmGlobal.Unregister(&sw)
}

func TestWriteRequestCtx_AddRowNoRelabeling(t *testing.T) {
	f := func(row string, cfg *ScrapeWork, dataExpected string) {
		t.Helper()
		r := parsePromRow(row)
		var wc writeRequestCtx
		err := wc.addRow(cfg, r, r.Timestamp, false)
		if err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		tss := wc.writeRequest.Timeseries
		tssExpected := parseData(dataExpected)
		if err := expectEqualTimeseries(tss, tssExpected); err != nil {
			t.Fatalf("%s\ngot\n%v\nwant\n%v", err, tss, tssExpected)
		}
	}

	// HonorLabels=false, empty Labels and ExternalLabels
	f(`metric 0 123`,
		&ScrapeWork{
			HonorLabels: false,
		},
		`metric 0 123`)
	f(`metric{a="f"} 0 123`,
		&ScrapeWork{
			HonorLabels: false,
		},
		`metric{a="f"} 0 123`)
	// HonorLabels=true, empty Labels and ExternalLabels
	f(`metric 0 123`,
		&ScrapeWork{
			HonorLabels: true,
		},
		`metric 0 123`)
	f(`metric{a="f"} 0 123`,
		&ScrapeWork{
			HonorLabels: true,
		},
		`metric{a="f"} 0 123`)
	// HonorLabels=false, non-empty Labels
	f(`metric 0 123`,
		&ScrapeWork{
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"a": "f",
			}),
			HonorLabels: false,
		},
		`metric{a="f"} 0 123`)
	f(`metric{foo="bar"} 0 123`,
		&ScrapeWork{
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"a": "f",
			}),
			HonorLabels: false,
		},
		`metric{a="f",foo="bar"} 0 123`)
	// HonorLabels=true, non-empty Labels
	f(`metric 0 123`,
		&ScrapeWork{
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"a": "f",
			}),
			HonorLabels: true,
		},
		`metric{a="f"} 0 123`)
	f(`metric{foo="bar"} 0 123`,
		&ScrapeWork{
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"a": "f",
			}),
			HonorLabels: true,
		},
		`metric{a="f",foo="bar"} 0 123`)
	// HonorLabels=false, non-empty ExternalLabels
	f(`metric 0 123`,
		&ScrapeWork{
			ExternalLabels: promutil.NewLabelsFromMap(map[string]string{
				"a": "f",
			}),
			HonorLabels: false,
		},
		`metric{a="f"} 0 123`)
	f(`metric{foo="bar"} 0 123`,
		&ScrapeWork{
			ExternalLabels: promutil.NewLabelsFromMap(map[string]string{
				"a": "f",
			}),
			HonorLabels: false,
		},
		`metric{a="f",foo="bar"} 0 123`)
	// HonorLabels=true, non-empty ExternalLabels
	f(`metric 0 123`,
		&ScrapeWork{
			ExternalLabels: promutil.NewLabelsFromMap(map[string]string{
				"a": "f",
			}),
			HonorLabels: true,
		},
		`metric{a="f"} 0 123`)
	f(`metric{foo="bar"} 0 123`,
		&ScrapeWork{
			ExternalLabels: promutil.NewLabelsFromMap(map[string]string{
				"a": "f",
			}),
			HonorLabels: true,
		},
		`metric{a="f",foo="bar"} 0 123`)
	// HonorLabels=false, non-empty Labels and ExternalLabels
	f(`metric 0 123`,
		&ScrapeWork{
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"x": "y",
			}),
			ExternalLabels: promutil.NewLabelsFromMap(map[string]string{
				"a": "f",
			}),
			HonorLabels: false,
		},
		`metric{a="f",x="y"} 0 123`)
	f(`metric{foo="bar"} 0 123`,
		&ScrapeWork{
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"x": "y",
			}),
			ExternalLabels: promutil.NewLabelsFromMap(map[string]string{
				"a": "f",
			}),
			HonorLabels: false,
		},
		`metric{a="f",foo="bar",x="y"} 0 123`)
	// HonorLabels=true, non-empty Labels and ExternalLabels
	f(`metric 0 123`,
		&ScrapeWork{
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"x": "y",
			}),
			ExternalLabels: promutil.NewLabelsFromMap(map[string]string{
				"a": "f",
			}),
			HonorLabels: true,
		},
		`metric{a="f",x="y"} 0 123`)
	f(`metric{foo="bar"} 0 123`,
		&ScrapeWork{
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"x": "y",
			}),
			ExternalLabels: promutil.NewLabelsFromMap(map[string]string{
				"a": "f",
			}),
			HonorLabels: true,
		},
		`metric{a="f",foo="bar",x="y"} 0 123`)
	// HonorLabels=false, clashing Labels and metric label
	f(`metric{a="b"} 0 123`,
		&ScrapeWork{
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"a": "f",
			}),
			HonorLabels: false,
		},
		`metric{a="f",exported_a="b"} 0 123`)
	// HonorLabels=true, clashing Labels and metric label
	f(`metric{a="b"} 0 123`,
		&ScrapeWork{
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"a": "f",
			}),
			HonorLabels: true,
		},
		`metric{a="b"} 0 123`)
	// HonorLabels=false, clashing ExternalLabels and metric label
	f(`metric{a="b"} 0 123`,
		&ScrapeWork{
			ExternalLabels: promutil.NewLabelsFromMap(map[string]string{
				"a": "f",
			}),
			HonorLabels: false,
		},
		`metric{a="f",exported_a="b"} 0 123`)
	// HonorLabels=true, clashing ExternalLabels and metric label
	f(`metric{a="b"} 0 123`,
		&ScrapeWork{
			ExternalLabels: promutil.NewLabelsFromMap(map[string]string{
				"a": "f",
			}),
			HonorLabels: true,
		},
		`metric{a="b"} 0 123`)
	// HonorLabels=false, clashing Labels and ExternalLAbels
	f(`metric 0 123`,
		&ScrapeWork{
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"a": "e",
			}),
			ExternalLabels: promutil.NewLabelsFromMap(map[string]string{
				"a": "f",
			}),
			HonorLabels: false,
		},
		`metric{a="f",exported_a="e"} 0 123`)
	f(`metric{foo="bar"} 0 123`,
		&ScrapeWork{
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"a": "e",
			}),
			ExternalLabels: promutil.NewLabelsFromMap(map[string]string{
				"a": "f",
			}),
			HonorLabels: false,
		},
		`metric{a="f",foo="bar",exported_a="e"} 0 123`)
	// HonorLabels=true, clashing Labels and ExternalLAbels
	f(`metric 0 123`,
		&ScrapeWork{
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"a": "e",
			}),
			ExternalLabels: promutil.NewLabelsFromMap(map[string]string{
				"a": "f",
			}),
			HonorLabels: true,
		},
		`metric{a="e"} 0 123`)
	f(`metric{foo="bar"} 0 123`,
		&ScrapeWork{
			Labels: promutil.NewLabelsFromMap(map[string]string{
				"a": "e",
			}),
			ExternalLabels: promutil.NewLabelsFromMap(map[string]string{
				"a": "f",
			}),
			HonorLabels: true,
		},
		`metric{a="e",foo="bar"} 0 123`)
}

func TestSendStaleSeries(t *testing.T) {
	f := func(lastScrape, currScrape string, staleMarksExpected int64) {
		t.Helper()
		var sw scrapeWork
		sw.Config = &ScrapeWork{
			NoStaleMarkers: false,
		}
		protoparserutil.StartUnmarshalWorkers()
		defer protoparserutil.StopUnmarshalWorkers()

		var staleMarks atomic.Int64
		sw.PushData = func(_ *auth.Token, wr *prompb.WriteRequest) {
			staleMarks.Add(int64(len(wr.Timeseries)))
		}
		sw.sendStaleSeries(lastScrape, currScrape, 0, false)
		if staleMarks.Load() != staleMarksExpected {
			t.Fatalf("unexpected number of stale marks; got %d; want %d", staleMarks.Load(), staleMarksExpected)
		}
	}
	generateScrape := func(n int) string {
		var w strings.Builder
		for i := range n {
			fmt.Fprintf(&w, "foo_%d 1\n", i)
		}
		return w.String()
	}

	f("", "", 0)
	f(generateScrape(10), generateScrape(10), 0)
	f(generateScrape(10), "", 10)
	f("", generateScrape(10), 0)
	f(generateScrape(10), generateScrape(3), 7)
	f(generateScrape(3), generateScrape(10), 0)
	f(generateScrape(20000), generateScrape(10), 19990)
}

func parsePromRow(data string) *prometheus.Row {
	var rows prometheus.Rows
	errLogger := func(s string) {
		panic(fmt.Errorf("unexpected error when unmarshaling Prometheus rows: %s", s))
	}
	rows.UnmarshalWithErrLogger(data, errLogger)
	if len(rows.Rows) != 1 {
		panic(fmt.Errorf("unexpected number of rows parsed from %q; got %d; want %d", data, len(rows.Rows), 1))
	}
	return &rows.Rows[0]
}

func parseData(data string) []prompb.TimeSeries {
	return prometheus.MustParsePromMetrics(data, 0)
}

func expectEqualTimeseries(tss, tssExpected []prompb.TimeSeries) error {
	m, err := timeseriesToMap(tss)
	if err != nil {
		return fmt.Errorf("invalid generated timeseries: %w", err)
	}
	mExpected, err := timeseriesToMap(tssExpected)
	if err != nil {
		return fmt.Errorf("invalid expected timeseries: %w", err)
	}
	if len(m) != len(mExpected) {
		return fmt.Errorf("unexpected time series len; got %d; want %d", len(m), len(mExpected))
	}
	for k, tsExpected := range mExpected {
		ts := m[k]
		if ts != tsExpected {
			return fmt.Errorf("unexpected timeseries %q;\ngot\n%s\nwant\n%s", k, ts, tsExpected)
		}
	}
	return nil
}

func expectEqualMetadata(mms, mmsExpected []prompb.MetricMetadata) error {
	if len(mms) != len(mmsExpected) {
		return fmt.Errorf("unexpected metadata len; got %d; want %d", len(mms), len(mmsExpected))
	}
	sort.Slice(mms, func(i, j int) bool {
		return mms[i].MetricFamilyName < mms[j].MetricFamilyName
	})
	sort.Slice(mmsExpected, func(i, j int) bool {
		return mmsExpected[i].MetricFamilyName < mmsExpected[j].MetricFamilyName
	})
	for i := range mms {
		if mms[i].MetricFamilyName != mmsExpected[i].MetricFamilyName {
			return fmt.Errorf("unexpected metadata name at index %d; got %q; want %q", i, mms[i].MetricFamilyName, mmsExpected[i].MetricFamilyName)
		}
		if mms[i].Help != mmsExpected[i].Help {
			return fmt.Errorf("unexpected metadata help at index %d; got %q; want %q", i, mms[i].Help, mmsExpected[i].Help)
		}
		if mms[i].Type != mmsExpected[i].Type {
			return fmt.Errorf("unexpected metadata type at index %d; got %q; want %q", i, mms[i].Type, mmsExpected[i].Type)
		}
		if len(mms[i].Unit) != len(mmsExpected[i].Unit) {
			return fmt.Errorf("unexpected metadata unit len at index %d; got %d; want %d", i, len(mms[i].Unit), len(mmsExpected[i].Unit))
		}
	}
	return nil
}

func timeseriesToMap(tss []prompb.TimeSeries) (map[string]string, error) {
	m := make(map[string]string, len(tss))
	for i := range tss {
		ts := &tss[i]
		if len(ts.Labels) == 0 {
			return nil, fmt.Errorf("unexpected empty labels for timeseries #%d; timeseries: %#v", i, ts)
		}
		if len(ts.Samples) != 1 {
			return nil, fmt.Errorf("unexpected number of samples for timeseries #%d; got %d; want %d", i, len(ts.Samples), 1)
		}
		if ts.Labels[0].Name != "__name__" {
			return nil, fmt.Errorf("unexpected first name for timeseries #%d; got %q; want %q", i, ts.Labels[0].Name, "__name__")
		}
		if ts.Labels[0].Value == "scrape_duration_seconds" {
			// Reset scrape_duration_seconds value to 0, since it is non-deterministic
			ts.Samples[0].Value = 0
		}
		m[ts.Labels[0].Value] = timeseriesToString(ts)
	}
	return m, nil
}

func timeseriesToString(ts *prompb.TimeSeries) string {
	promrelabel.SortLabels(ts.Labels)
	var sb strings.Builder
	fmt.Fprintf(&sb, "{")
	for i, label := range ts.Labels {
		fmt.Fprintf(&sb, "%s=%q", label.Name, label.Value)
		if i+1 < len(ts.Labels) {
			fmt.Fprintf(&sb, ",")
		}
	}
	fmt.Fprintf(&sb, "} ")
	if len(ts.Samples) != 1 {
		panic(fmt.Errorf("expecting a single sample; got %d samples", len(ts.Samples)))
	}
	s := ts.Samples[0]
	fmt.Fprintf(&sb, "%g %d", s.Value, s.Timestamp)
	return sb.String()
}

func mustParseRelabelConfigs(config string) *promrelabel.ParsedConfigs {
	pcs, err := promrelabel.ParseRelabelConfigsData([]byte(config))
	if err != nil {
		panic(fmt.Errorf("cannot parse %q: %w", config, err))
	}
	return pcs
}

func TestFloatLabelValueNormalizer(t *testing.T) {
	f := func(v, resultExpected string) {
		t.Helper()
		result := floatLabelValueNormalizer.Transform(v)
		if result != resultExpected {
			t.Fatalf("unexpected result for %q; got %q; want %q", v, result, resultExpected)
		}
	}

	f("0", "0.0")
	f("1", "1.0")
	f("-1", "-1.0")
	f("100000", "100000.0")
	f("1000000", "1e+06")
	f("1e6", "1e+06")
	f("1E6", "1e+06")
	f("1.00", "1.0")
	f("0.5", "0.5")
	f("0.00001", "1e-05")
	f("+Inf", "+Inf")
	f("Inf", "+Inf")
	f("-Inf", "-Inf")
	f("NaN", "NaN")
	f("", "")
	f("foo", "foo")
}

func TestGetAlignedScrapeSleep(t *testing.T) {
	f := func(nowNano uint64, scrapeInterval, scrapeAlignInterval, scrapeOffset time.Duration, sleepExpected uint64, timestampExpected int64) {
		t.Helper()
		sleep, timestamp := getAlignedScrapeSleep(nowNano, scrapeInterval, scrapeAlignInterval, scrapeOffset)
		if sleep != sleepExpected {
			t.Fatalf("unexpected sleep; got %d; want %d", sleep, sleepExpected)
		}
		if timestamp != timestampExpected {
			t.Fatalf("unexpected timestamp; got %d; want %d", timestamp, timestampExpected)
		}
	}

	// scrape_align_interval
	f(1700000003_123456789, 10*time.Second, 10*time.Second, 0, 6_876543211, 1700000010_000)

	// vmagent replicas, which wake up 1.5ms apart, get the same timestamp
	f(1700000003_124956789, 10*time.Second, 10*time.Second, 0, 6_875043211, 1700000010_000)

	// scrape_offset
	f(1700000003_123456789, 10*time.Second, 10*time.Second, 2*time.Second, 8_876543211, 1700000012_000)
	f(1700000011_000000000, 10*time.Second, 10*time.Second, 2*time.Second, 1_000000000, 1700000012_000)

	// scrape_offset bigger than scrape_interval
	f(1700000003_123456789, 10*time.Second, 10*time.Second, 12*time.Second, 8_876543211, 1700000012_000)

	// scrape_align_interval bigger than scrape_interval
	f(1700000003_123456789, 10*time.Second, 60*time.Second, 0, 6_876543211, 1700000010_000)

	// the scrape is due right now
	f(1700000010_000000000, 10*time.Second, 10*time.Second, 0, 0, 1700000010_000)
}

func TestScrapeWorkStaleMarkersTimestamp(t *testing.T) {
	f := func(cfg *ScrapeWork, readErr error, timestampsExpected []int64) {
		t.Helper()

		protoparserutil.StartUnmarshalWorkers()
		defer protoparserutil.StopUnmarshalWorkers()

		cfg.ScrapeTimeout = time.Second
		cfg.MaxScrapeSize = maxScrapeSize.N
		var sw scrapeWork
		sw.Config = cfg
		sw.lastScrapeSuccess = true
		sw.storeLastScrape("foo 1\nbar 1\n")
		sw.ReadData = func(dst *chunkedbuffer.Buffer) (bool, error) {
			if readErr != nil {
				return false, readErr
			}
			dst.MustWrite([]byte("foo 1\n"))
			return false, nil
		}
		var timestamps []int64
		sw.PushData = func(_ *auth.Token, wr *prompb.WriteRequest) {
			for _, ts := range wr.Timeseries {
				for _, s := range ts.Samples {
					if decimal.IsStaleNaN(s.Value) {
						timestamps = append(timestamps, s.Timestamp)
					}
				}
			}
		}

		tsmGlobal.Register(&sw)
		defer tsmGlobal.Unregister(&sw)
		if err := sw.scrapeInternal(123000, 123004); (err != nil) != (readErr != nil) {
			t.Fatalf("unexpected error: %v", err)
		}
		if !slices.Equal(timestamps, timestampsExpected) {
			t.Fatalf("unexpected staleness marker timestamps; got %v; want %v", timestamps, timestampsExpected)
		}
	}

	// a failed scrape marks all the series from the last scrape as stale
	readErr := fmt.Errorf("error when reading data")
	f(&ScrapeWork{}, readErr, []int64{123004, 123004})
	f(&ScrapeWork{ScrapeAlignInterval: time.Second}, readErr, []int64{123000, 123000})
	f(&ScrapeWork{ScrapeOffset: time.Second}, readErr, []int64{123000, 123000})

	// a successful scrape marks the disappeared series as stale
	for _, streamParse := range []bool{false, true} {
		f(&ScrapeWork{StreamParse: streamParse}, nil, []int64{123004})
		f(&ScrapeWork{StreamParse: streamParse, ScrapeAlignInterval: time.Second}, nil, []int64{123000})
		f(&ScrapeWork{StreamParse: streamParse, ScrapeOffset: time.Second}, nil, []int64{123000})
	}
}

func TestGetNearestAlignedTimestamp(t *testing.T) {
	f := func(ts, alignedTimestamp, intervalMsecs, resultExpected int64) {
		t.Helper()
		result := getNearestAlignedTimestamp(ts, alignedTimestamp, intervalMsecs)
		if result != resultExpected {
			t.Fatalf("unexpected result for getNearestAlignedTimestamp(%d, %d, %d); got %d; want %d", ts, alignedTimestamp, intervalMsecs, result, resultExpected)
		}
	}

	// a late tick
	f(1700000032_002, 1700000010_000, 10_000, 1700000030_000)

	// a tick after missed scrapes
	f(1700000059_998, 1700000010_000, 10_000, 1700000060_000)

	// a tick before the first aligned scrape after a clock step back
	f(1699999990_003, 1700000010_000, 10_000, 1699999990_000)
}
