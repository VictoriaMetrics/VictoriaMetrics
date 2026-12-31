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
	for _, tc := range []struct {
		server string
		want   string
	}{
		{"", "localhost:8500"},
		{"consul-a:8500", "consul-a:8500"},
		{"https://user:password@consul-b:8501/private?token=secret#fragment", "consul-b:8501"},
		{"user:password@consul-a:8500/path?token=secret", "consul-a:8500"},
		{"http://[::1]:8500/path", "[::1]:8500"},
		{"https://user:password@/private", "<invalid>"},
		{"http://user:password@bad host/private", "<invalid>"},
		{"http://consul-a:bad/private", "<invalid>"},
		{"http://%zz:secret@consul-a", "<invalid>"},
		{"ftp://user:password@consul-a/private", "<invalid>"},
	} {
		if got := consulServerForLog(tc.server); got != tc.want {
			t.Errorf("unexpected server for %q; got %q; want %q", tc.server, got, tc.want)
		}
	}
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
	// Both servers now discover the first target. When the first server drops
	// it, the scraper should stay running, with its new owner used on removal.
	moved := *sws[0]
	moved.consulServer = sws[1].consulServer
	sg.update(append(sws, &moved))
	sg.update([]*ScrapeWork{&moved, sws[1]})
	if sg.changesCount.Get() != 2 {
		t.Fatalf("unexpected number of scraper changes: %d", sg.changesCount.Get())
	}
	sg.update(sws[1:])
	sg.update(nil)

	logs, err := os.ReadFile(output.Name())
	if err != nil {
		t.Fatal(err)
	}
	check := func(s *httptest.Server, added, removed, total int) {
		t.Helper()
		want := fmt.Sprintf("consul_sd_configs: server: %s, added targets: %d, removed targets: %d; total targets: %d", s.Listener.Addr(), added, removed, total)
		if !strings.Contains(string(logs), want) {
			t.Fatalf("missing %q in logs: %s", want, logs)
		}
	}
	check(a, 1, 0, 1)
	check(b, 1, 0, 1)
	check(b, 0, 1, 1)
	check(b, 0, 1, 0)
	if strings.Count(string(logs), "added targets:") != 4 {
		t.Fatalf("unexpected target changes in logs: %s", logs)
	}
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
