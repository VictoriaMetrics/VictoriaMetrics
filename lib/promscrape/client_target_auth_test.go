package promscrape

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/chunkedbuffer"
)

// TestScrapePerTargetAuthEndToEnd verifies the full pipeline for per-target credentials:
// a static config with __basic_auth_* labels is converted to ScrapeWork,
// which scrapes an HTTP server requiring basic auth.
// It also verifies that URL-embedded credentials keep working
// while no longer leaking into the `instance` label and into the scrape URL.
// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/9733
func TestScrapePerTargetAuthEndToEnd(t *testing.T) {
	const expectedResponse = `metric_name{key="value"} 123` + "\n"

	// The server accepts requests authorized with any of the two configured
	// user:pass pairs and rejects everything else with 401.
	validCredentials := map[string]bool{
		"user1:passw0rd-XyZ1": true,
		"user2:passw0rd-XyZ2": true,
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ah := r.Header.Get("Authorization")
		const prefix = "Basic "
		if !strings.HasPrefix(ah, prefix) {
			w.Header().Set("WWW-Authenticate", `Basic realm="metrics"`)
			http.Error(w, "missing basic auth", http.StatusUnauthorized)
			return
		}
		token, err := base64.StdEncoding.DecodeString(ah[len(prefix):])
		if err != nil || !validCredentials[string(token)] {
			http.Error(w, "invalid basic auth", http.StatusUnauthorized)
			return
		}
		fmt.Fprintf(w, "%s", expectedResponse)
	}))
	defer s.Close()

	// Run the full pipeline: labels -> getScrapeWork -> newClient -> ReadData.
	scrapeAndCheck := func(t *testing.T, target, labelsStr string) {
		t.Helper()
		data := fmt.Sprintf(`
scrape_configs:
- job_name: e2e
  scrape_interval: 1m
  static_configs:
  - targets: [%q]
    labels:
%s
`, target, labelsStr)
		sws := getStaticScrapeWorkForTest(t, data)

		if len(sws) != 1 {
			t.Fatalf("unexpected number of scrape works; got %d; want 1", len(sws))
		}
		sw := sws[0]

		// The scrape URL must not contain credentials.
		if strings.Contains(sw.ScrapeURL, "@") {
			t.Fatalf("scrape URL %q must not contain credentials", sw.ScrapeURL)
		}
		// The instance label must not contain credentials.
		if instance := sw.Labels.Get("instance"); strings.Contains(instance, "@") {
			t.Fatalf("instance label %q must not contain credentials", instance)
		}
		// The auth header must authenticate successfully.
		ah, err := sw.AuthConfig.GetAuthHeader()
		if err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		if !strings.HasPrefix(ah, "Basic ") {
			t.Fatalf("unexpected auth header %q", ah)
		}

		ctx := context.Background()
		c, err := newClient(ctx, sw)
		if err != nil {
			t.Fatalf("cannot create client: %s", err)
		}
		var cb chunkedbuffer.Buffer
		_, err = c.ReadData(&cb)
		if err != nil {
			t.Fatalf("unexpected error when scraping the target with per-target credentials: %s", err)
		}
		got := cb.NewReader()
		buf := make([]byte, len(expectedResponse))
		n, _ := got.Read(buf)
		if string(buf[:n]) != expectedResponse {
			t.Fatalf("unexpected scraped response; got %q; want %q", string(buf[:n]), expectedResponse)
		}
	}

	scrapeAndCheck(t, s.URL, `
      __basic_auth_username__: user1
      __basic_auth_password__: passw0rd-XyZ1`)
	scrapeAndCheck(t, s.URL, `
      __basic_auth_username__: user2
      __basic_auth_password__: passw0rd-XyZ2`)

	// URL-embedded credentials keep working after stripping userinfo from the scrape URL.
	scrapeAndCheck(t, "http://user1:passw0rd-XyZ1@"+strings.TrimPrefix(s.URL, "http://"), "")
	scrapeAndCheck(t, "http://user2:passw0rd-XyZ2@"+strings.TrimPrefix(s.URL, "http://"), "")

	// Wrong credentials must fail with 401.
	data := fmt.Sprintf(`
scrape_configs:
- job_name: e2e
  scrape_interval: 1m
  static_configs:
  - targets: [%q]
    labels:
      __basic_auth_username__: user1
      __basic_auth_password__: wrong-password
`, s.URL)
	sws := getStaticScrapeWorkForTest(t, data)
	if len(sws) != 1 {
		t.Fatalf("unexpected number of scrape works; got %d; want 1", len(sws))
	}
	ctx := context.Background()
	c, err := newClient(ctx, sws[0])
	if err != nil {
		t.Fatalf("cannot create client: %s", err)
	}
	var cb chunkedbuffer.Buffer
	if _, err := c.ReadData(&cb); err == nil {
		t.Fatalf("expecting error when scraping with wrong credentials")
	} else if !strings.Contains(err.Error(), "401") {
		t.Fatalf("unexpected error %q; want 401", err)
	}
}

// TestScrapePerTargetAuthKeepsTLSAndHeaders verifies that tls_config and headers from scrape_config
// are still applied when the target uses per-target credentials.
// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/9733
func TestScrapePerTargetAuthKeepsTLSAndHeaders(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if v := r.Header.Get("X-Custom"); v != "foo" {
			http.Error(w, "missing custom header", http.StatusBadRequest)
			return
		}
		user, pass, ok := r.BasicAuth()
		if !ok || user != "user1" || pass != "p+ss" {
			http.Error(w, "invalid basic auth", http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, "metric_name 1\n")
	}))
	defer s.Close()
	hostPort := strings.TrimPrefix(s.URL, "https://")

	f := func(target, labelsStr string) {
		t.Helper()
		data := fmt.Sprintf(`
scrape_configs:
- job_name: e2e
  scrape_interval: 1m
  scheme: https
  tls_config:
    insecure_skip_verify: true
  headers: ["X-Custom: foo"]
  static_configs:
  - targets: [%q]
    labels:
%s
`, target, labelsStr)
		sws := getStaticScrapeWorkForTest(t, data)
		if len(sws) != 1 {
			t.Fatalf("unexpected number of scrape works; got %d; want 1", len(sws))
		}
		c, err := newClient(context.Background(), sws[0])
		if err != nil {
			t.Fatalf("cannot create client: %s", err)
		}
		var cb chunkedbuffer.Buffer
		if _, err := c.ReadData(&cb); err != nil {
			t.Fatalf("unexpected error when scraping %q: %s", target, err)
		}
	}

	f(hostPort, `
      __basic_auth_username__: user1
      __basic_auth_password__: p+ss`)
	f("user1:p+ss@"+hostPort, "      a: b")
}

// getStaticScrapeWorkForTest parses the given scrape config and returns the scrape works.
func getStaticScrapeWorkForTest(t *testing.T, data string) []*ScrapeWork {
	t.Helper()
	var cfg Config
	if err := cfg.parseData([]byte(data), "test-config"); err != nil {
		t.Fatalf("cannot parse data: %s", err)
	}
	return cfg.getStaticScrapeWork()
}
