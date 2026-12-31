package promscrape

import (
	"fmt"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/VictoriaMetrics/metrics"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/auth"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/prompb"
)

func TestConsulServerForLog(t *testing.T) {
	f := func(server, want string) {
		t.Helper()
		if got := consulServerForLog(server); got != want {
			t.Fatalf("unexpected server for %q; got %q; want %q", server, got, want)
		}
	}
	f("", "localhost:8500")
	f("consul-a:8500", "consul-a:8500")
	f("https://user:password@consul-b:8501/private?token=secret#fragment", "consul-b:8501")
	f("user:password@consul-a:8500/path?token=secret", "consul-a:8500")
	f("http://[::1]:8500/path", "[::1]:8500")
	f("https://user:password@/private", "<invalid>")
	f("http://user:password@bad host/private", "<invalid>")
	f("http://consul-a:bad/private", "<invalid>")
	f("http://%zz:secret@consul-a", "<invalid>")
	f("ftp://user:password@consul-a/private", "<invalid>")
}

func TestConsulTargetChanges(t *testing.T) {
	// Discover a different target on each server, even within the same scrape job.
	server := func(name string) *httptest.Server {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Consul-Index", "1")
			switch r.URL.Path {
			case "/v1/catalog/services":
				fmt.Fprintf(w, `{"service":[%q]}`, name)
			case "/v1/health/service/service":
				host, port, err := net.SplitHostPort(r.Host)
				if err != nil {
					t.Error(err)
					return
				}
				fmt.Fprintf(w, `[{"Node":{"Address":%q},"Service":{"Service":"service","Port":%s,"Tags":[%q]}}]`, host, port, name)
			case "/metrics":
				fmt.Fprintln(w, "test_metric 1")
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(s.Close)
		return s
	}
	a := server("a")
	b := server("b")
	data := fmt.Sprintf(`scrape_configs:
- job_name: test
  consul_sd_configs:
  - server: %s
    datacenter: dc
    token: test
    tags: [a]
  - server: %s
    datacenter: dc
    token: test
    tags: [b]
`, a.URL, b.URL)
	var cfg Config
	if err := cfg.parseData([]byte(data), "test.yml"); err != nil {
		t.Fatal(err)
	}
	sws := cfg.getConsulSDScrapeWork(nil)
	cfg.mustStop()
	if len(sws) != 2 {
		t.Fatalf("unexpected number of targets; got %d; want 2", len(sws))
	}
	output, err := os.CreateTemp(t.TempDir(), "scraper.log")
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	logger.SetOutputForTests(output)
	defer logger.ResetOutputForTest()
	sg := &scraperGroup{
		name:            "consul_sd_configs",
		m:               make(map[string]*scraper),
		pushData:        func(_ *auth.Token, _ *prompb.WriteRequest) {},
		changesCount:    &metrics.Counter{},
		activeScrapers:  &metrics.Counter{},
		scrapersStarted: &metrics.Counter{},
		scrapersStopped: &metrics.Counter{},
	}
	defer sg.stop()
	offset := 0
	update := func(targets []*ScrapeWork, wantChanges int) string {
		t.Helper()
		sg.update(targets)
		data, err := os.ReadFile(output.Name())
		if err != nil {
			t.Fatal(err)
		}
		logs := string(data[offset:])
		offset = len(data)
		if got := strings.Count(logs, "added targets:"); got != wantChanges {
			t.Fatalf("unexpected number of target change logs; got %d; want %d; logs: %s", got, wantChanges, logs)
		}
		return logs
	}
	check := func(logs string, s *httptest.Server, added, removed, total int) {
		t.Helper()
		want := fmt.Sprintf("consul_sd_configs: server: %s, added targets: %d, removed targets: %d; total targets: %d", s.Listener.Addr(), added, removed, total)
		if !strings.Contains(logs, want) {
			t.Fatalf("missing %q in logs: %s", want, logs)
		}
	}
	logs := update(sws, 2)
	check(logs, a, 1, 0, 1)
	check(logs, b, 1, 0, 1)

	// The first server keeps ownership while both discover the same target.
	moved := *sws[0]
	moved.consulServer = sws[1].consulServer
	update(append(sws, &moved), 0)
	update(sws, 0)

	// Only ownership changes when the first server drops the target.
	targets := []*ScrapeWork{&moved, sws[1]}
	logs = update(targets, 2)
	check(logs, a, 0, 1, 0)
	check(logs, b, 1, 0, 2)
	update(targets, 0)
	if sg.changesCount.Get() != 2 || sg.activeScrapers.Get() != 2 || sg.scrapersStarted.Get() != 2 || sg.scrapersStopped.Get() != 0 {
		t.Fatalf("unexpected scraper counters; changes=%d, active=%d, started=%d, stopped=%d",
			sg.changesCount.Get(), sg.activeScrapers.Get(), sg.scrapersStarted.Get(), sg.scrapersStopped.Get())
	}

	check(update(sws[1:], 1), b, 0, 1, 1)
	check(update(nil, 1), b, 0, 1, 0)
}

func TestScraperReload(t *testing.T) {
	f := func(oldCfgData, newCfgData string, reloadExpected bool) {
		pushData := func(_ *auth.Token, _ *prompb.WriteRequest) {}
		globalStopChan = make(chan struct{})
		defer close(globalStopChan)

		randName := rand.Int()
		sg := newScraperGroup(fmt.Sprintf("static_configs_%d", randName), pushData, globalStopChan)
		defer sg.stop()

		scrapeConfigPath := "test-scrape.yaml"
		var oldCfg, newCfg Config
		if err := oldCfg.parseData([]byte(oldCfgData), scrapeConfigPath); err != nil {
			t.Fatalf("cannot create old config: %s", err)
		}
		oldSws := oldCfg.getStaticScrapeWork()
		sg.update(oldSws)
		oldChangesCount := sg.changesCount.Get()

		if err := newCfg.parseData([]byte(newCfgData), scrapeConfigPath); err != nil {
			t.Fatalf("cannot create new config: %s", err)
		}
		doReload := (&newCfg).mustRestart(&oldCfg)
		if doReload != reloadExpected {
			t.Errorf("unexpected reload behaviour:\nexpected: %t\nactual: %t\n", reloadExpected, doReload)
		}
		newSws := newCfg.getStaticScrapeWork()
		sg.update(newSws)
		newChangesCount := sg.changesCount.Get()
		if (newChangesCount != oldChangesCount) != reloadExpected {
			t.Errorf("expected reload behaviour:\nexpected reload happen: %t\nactual reload happen: %t", reloadExpected, newChangesCount != oldChangesCount)
		}
	}
	f(`
scrape_configs:
- job_name: node-exporter
  static_configs:
    - targets:
        - localhost:8429`, `
scrape_configs:
- job_name: node-exporter
  static_configs:
    - targets:
        - localhost:8429`, false)
	f(`
scrape_configs:
- job_name: node-exporter
  static_configs:
    - targets:
        - localhost:8429`, `
scrape_configs:
- job_name: node-exporter
  static_configs:
    - targets:
        - localhost:8429
        - localhost:8428`, true)
	f(`
scrape_configs:
- job_name: node-exporter
  max_scrape_size: 1KiB
  static_configs:
    - targets:
        - localhost:8429`, `
scrape_configs:
- job_name: node-exporter
  max_scrape_size: 2KiB
  static_configs:
    - targets:
        - localhost:8429`, true)
}
