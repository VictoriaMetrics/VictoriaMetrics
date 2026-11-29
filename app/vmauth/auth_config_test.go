package main

import (
	"bytes"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/VictoriaMetrics/metrics"
	"gopkg.in/yaml.v2"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/netutil"
)

func TestParseAuthConfigFailure(t *testing.T) {
	f := func(s string) {
		t.Helper()
		ac, err := parseAuthConfig([]byte(s))
		if err != nil {
			return
		}
		users, err := parseAuthConfigUsers(ac)
		if err == nil {
			t.Fatalf("expecting non-nil error; got %v", users)
		}
	}

	// Invalid entry
	f(`foobar`)
	f(`foobar: baz`)

	// Missing url_prefix
	f(`
users:
- username: foo
`)

	// Invalid url_prefix
	f(`
users:
- username: foo
  url_prefix: bar
`)
	f(`
users:
- username: foo
  url_prefix: ftp://bar
`)
	f(`
users:
- username: foo
  url_prefix: //bar
`)
	f(`
users:
- username: foo
  url_prefix: http:///bar
`)
	f(`
users:
- username: foo
  url_prefix:
    bar: baz
`)
	f(`
users:
- username: foo
  url_prefix:
  - [foo]
`)

	// Invalid headers
	f(`
users:
- username: foo
  url_prefix: http://foo.bar
  headers: foobar
`)

	// Invalid keep_original_host value
	f(`
users:
- username: foo
  url_prefix: http://foo.bar
  keep_original_host: foobar
`)

	// empty url_prefix
	f(`
users:
- username: foo
  url_prefix: []
`)

	// auth_token and username in a single config
	f(`
users:
- auth_token: foo
  username: bbb
  url_prefix: http://foo.bar
`)

	// auth_token and bearer_token in a single config
	f(`
users:
- auth_token: foo
  bearer_token: bbb
  url_prefix: http://foo.bar
`)

	// Username and bearer_token in a single config
	f(`
users:
- username: foo
  bearer_token: bbb
  url_prefix: http://foo.bar
`)

	// Bearer_token and password in a single config
	f(`
users:
- password: foo
  bearer_token: bbb
  url_prefix: http://foo.bar
`)

	// Duplicate users
	f(`
users:
- username: foo
  url_prefix: http://foo.bar
- username: bar
  url_prefix: http://xxx.yyy
- username: foo
  url_prefix: https://sss.sss
`)
	// Duplicate users
	f(`
users:
- username: foo
  password: bar
  url_prefix: http://foo.bar
- username: bar
  url_prefix: http://xxx.yyy
- username: foo
  password: bar
  url_prefix: https://sss.sss
`)

	// Duplicate bearer_tokens
	f(`
users:
- bearer_token: foo
  url_prefix: http://foo.bar
- username: bar
  url_prefix: http://xxx.yyy
- bearer_token: foo
  url_prefix: https://sss.sss
`)

	// Missing url_prefix in url_map
	f(`
users:
- username: a
  url_map:
  - src_paths: ["/foo/bar"]
`)
	f(`
users:
- username: a
  url_map:
  - src_hosts: ["foobar"]
`)

	// Invalid url_prefix in url_map
	f(`
users:
- username: a
  url_map:
  - src_paths: ["/foo/bar"]
    url_prefix: foo.bar
`)
	f(`
users:
- username: a
  url_map:
  - src_hosts: ["foobar"]
    url_prefix: foo.bar
`)

	// empty url_prefix in url_map
	f(`
users:
- username: a
  url_map:
  - src_paths: ['/foo/bar']
    url_prefix: []
`)
	f(`
users:
- username: a
  url_map:
  - src_phosts: ['foobar']
    url_prefix: []
`)

	// Missing src_paths and src_hosts in url_map
	f(`
users:
- username: a
  url_map:
  - url_prefix: http://foobar
`)

	// deny_paths without src_paths, src_hosts, src_query_args or src_headers
	f(`
users:
- username: a
  url_map:
  - deny_paths: ['/admin']
    url_prefix: http://foobar
`)

	// Invalid regexp in src_paths
	f(`
users:
- username: a
  url_map:
  - src_paths: ['fo[obar']
    url_prefix: http://foobar
`)

	// Invalid regexp in src_hosts
	f(`
users:
- username: a
  url_map:
  - src_hosts: ['fo[obar']
    url_prefix: http://foobar
`)

	// Invalid regexp in deny_paths
	f(`
users:
- username: a
  url_map:
  - src_paths: ['/foo']
    deny_paths: ['fo[obar']
    url_prefix: http://foobar
`)

	// Invalid src_query_args
	f(`
users:
- username: a
  url_map:
  - src_query_args: abc
    url_prefix: http://foobar
`)

	// Invalid src_headers
	f(`
users:
- username: a
  url_map:
  - src_headers: abc
    url_prefix: http://foobar
`)

	// src_query_args_match_all without src_query_args
	f(`
users:
- username: a
  url_map:
  - src_paths: ['/foobar']
    src_query_args_match_all: true
    url_prefix: http://foobar
`)

	// src_headers_match_all without src_headers
	f(`
users:
- username: a
  url_map:
  - src_paths: ['/foobar']
    src_headers_match_all: true
    url_prefix: http://foobar
`)

	// Invalid headers in url_map (missing ':')
	f(`
users:
- username: a
  url_map:
  - src_paths: ['/foobar']
    url_prefix: http://foobar
    headers:
    - foobar
`)
	// Invalid headers in url_map (dictionary instead of array)
	f(`
users:
- username: a
  url_map:
  - src_paths: ['/foobar']
    url_prefix: http://foobar
    headers:
      aaa: bbb
`)
	// Invalid metric label name
	f(`
users:
- username: foo
  url_prefix: http://foo.bar
  metric_labels:
    not-prometheus-compatible: value
`)
	// placeholder in url_prefix
	f(`
users:
- username: foo
  password: bar
  url_prefix: 'http://ahost/{{a_placeholder}}/foobar'
`)
	// placeholder in a header
	f(`
users:
- username: foo
  password: bar
  headers:
  - 'X-Foo: {{a_placeholder}}'
  url_prefix: 'http://ahost'
`)
	// placeholder in url_prefix
	f(`
users:
- username: foo
  password: bar
  url_prefix: 'http://ahost/{{a_placeholder}}/foobar'
`)
	// placeholder in a header in url_map
	f(`
users:
- username: foo
  password: bar
  url_map:
    - src_paths: ["/select/.*"]
      headers:
        - 'X-Foo: {{a_placeholder}}'
      url_prefix: 'http://ahost'
`)

	// placeholder in a header in url_map
	f(`
users:
- username: foo
  password: bar
  url_map:
    - src_paths: ["/select/.*"]
      url_prefix: 'http://ahost/{{a_placeholder}}/foobar'
`)
}

func TestParseAuthConfigSuccess(t *testing.T) {
	f := func(s string, expectedAuthConfig map[string]*UserInfo, expectedUnauthorizedUserConfig *UserInfo) {
		t.Helper()
		ac, err := parseAuthConfig([]byte(s))
		if err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		m, err := parseAuthConfigUsers(ac)
		if err != nil {
			t.Fatalf("unexpected error: %s", err)
		}

		if err := areEqualConfigs(m, expectedAuthConfig); err != nil {
			t.Fatal(err)
		}

		if err := areEqualConfigs(ac.UnauthorizedUser, expectedUnauthorizedUserConfig); err != nil {
			t.Fatal(err)
		}
	}

	insecureSkipVerifyTrue := true

	// Empty config
	f(``, map[string]*UserInfo{}, nil)

	// Empty users
	f(`users: []`, map[string]*UserInfo{}, nil)

	// Single user
	f(`
users:
- username: foo
  password: bar
  url_prefix: http://aaa:343/bbb
  max_concurrent_requests: 5
  tls_insecure_skip_verify: true
`, map[string]*UserInfo{
		getHTTPAuthBasicToken("foo", "bar"): {
			Username:              "foo",
			Password:              "bar",
			URLPrefix:             mustParseURL("http://aaa:343/bbb"),
			MaxConcurrentRequests: 5,
			TLSInsecureSkipVerify: &insecureSkipVerifyTrue,
		},
	}, nil)

	// Single user with auth_token
	f(`
users:
- auth_token: foo
  url_prefix: https://aaa:343/bbb
  max_concurrent_requests: 5
  tls_insecure_skip_verify: true
  tls_server_name: "foo.bar"
  tls_ca_file: "foo/bar"
  tls_cert_file: "foo/baz"
  tls_key_file: "foo/foo"
`, map[string]*UserInfo{
		getHTTPAuthToken("foo"): {
			AuthToken:             "foo",
			URLPrefix:             mustParseURL("https://aaa:343/bbb"),
			MaxConcurrentRequests: 5,
			TLSInsecureSkipVerify: &insecureSkipVerifyTrue,
			TLSServerName:         "foo.bar",
			TLSCAFile:             "foo/bar",
			TLSCertFile:           "foo/baz",
			TLSKeyFile:            "foo/foo",
		},
	}, nil)

	// Multiple url_prefix entries
	insecureSkipVerifyFalse := false
	discoverBackendIPsTrue := true
	f(`
users:
- username: foo
  password: bar
  url_prefix:
  - http://node1:343/bbb
  - http://srv+node2:343/bbb
  tls_insecure_skip_verify: false
  retry_status_codes: [500, 501]
  load_balancing_policy: first_available
  merge_query_args: [foo, bar]
  drop_src_path_prefix_parts: 1
  discover_backend_ips: true
`, map[string]*UserInfo{
		getHTTPAuthBasicToken("foo", "bar"): {
			Username: "foo",
			Password: "bar",
			URLPrefix: mustParseURLs([]string{
				"http://node1:343/bbb",
				"http://srv+node2:343/bbb",
			}),
			TLSInsecureSkipVerify:  &insecureSkipVerifyFalse,
			RetryStatusCodes:       []int{500, 501},
			LoadBalancingPolicy:    "first_available",
			MergeQueryArgs:         []string{"foo", "bar"},
			DropSrcPathPrefixParts: new(1),
			DiscoverBackendIPs:     &discoverBackendIPsTrue,
		},
	}, nil)

	// Multiple users
	f(`
users:
- username: foo
  url_prefix: http://foo
- username: bar
  url_prefix: https://bar/x/
`, map[string]*UserInfo{
		getHTTPAuthBasicToken("foo", ""): {
			Username:  "foo",
			URLPrefix: mustParseURL("http://foo"),
		},
		getHTTPAuthBasicToken("bar", ""): {
			Username:  "bar",
			URLPrefix: mustParseURL("https://bar/x/"),
		},
	}, nil)

	// non-empty URLMap
	sharedUserInfo := &UserInfo{
		BearerToken: "foo",
		URLMaps: []URLMap{
			{
				SrcPaths:  getRegexs([]string{"/api/v1/query", "/api/v1/query_range", "/api/v1/label/[^./]+/.+"}),
				DenyPaths: getRegexs([]string{"/api/v1/query_range"}),
				URLPrefix: mustParseURL("http://vmselect/select/0/prometheus"),
			},
			{
				SrcHosts: getRegexs([]string{"foo\\.bar", "baz:1234"}),
				SrcPaths: getRegexs([]string{"/api/v1/write"}),
				SrcQueryArgs: []*QueryArg{
					mustNewQueryArg("foo=b.+ar"),
					mustNewQueryArg("baz=~.*x=y.+"),
				},
				SrcHeaders: []*Header{
					mustNewHeader("'TenantID: 345'"),
				},
				URLPrefix: mustParseURLs([]string{
					"http://vminsert1/insert/0/prometheus",
					"http://vminsert2/insert/0/prometheus",
				}),
				HeadersConf: HeadersConf{
					RequestHeaders: []*Header{
						mustNewHeader("'foo: bar'"),
						mustNewHeader("'xxx:'"),
					},
				},
			},
		},
	}
	f(`
users:
- bearer_token: foo
  url_map:
  - src_paths: ["/api/v1/query","/api/v1/query_range","/api/v1/label/[^./]+/.+"]
    deny_paths: ["/api/v1/query_range"]
    url_prefix: http://vmselect/select/0/prometheus
  - src_paths: ["/api/v1/write"]
    src_hosts: ["foo\\.bar", "baz:1234"]
    src_query_args: ['foo=b.+ar', 'baz=~.*x=y.+']
    src_headers: ['TenantID: 345']
    url_prefix: ["http://vminsert1/insert/0/prometheus","http://vminsert2/insert/0/prometheus"]
    headers:
    - "foo: bar"
    - "xxx:"
`, map[string]*UserInfo{
		getHTTPAuthBearerToken("foo"):    sharedUserInfo,
		getHTTPAuthBasicToken("foo", ""): sharedUserInfo,
	}, nil)

	// Multiple users with the same name - this should work, since these users have different passwords
	f(`
users:
- username: foo-same
  password: baz
  url_prefix: http://foo
- username: foo-same
  password: bar
  url_prefix: https://bar/x
`, map[string]*UserInfo{
		getHTTPAuthBasicToken("foo-same", "baz"): {
			Username:  "foo-same",
			Password:  "baz",
			URLPrefix: mustParseURL("http://foo"),
		},
		getHTTPAuthBasicToken("foo-same", "bar"): {
			Username:  "foo-same",
			Password:  "bar",
			URLPrefix: mustParseURL("https://bar/x"),
		},
	}, nil)

	// with default url
	keepOriginalHost := true
	f(`
users:
- bearer_token: foo
  url_map:
  - src_paths: ["/api/v1/query","/api/v1/query_range","/api/v1/label/[^./]+/.+"]
    url_prefix: http://vmselect/select/0/prometheus
  - src_paths: ["/api/v1/write"]
    url_prefix: ["http://vminsert1/insert/0/prometheus","http://vminsert2/insert/0/prometheus"]
    headers:
    - "foo: bar"
    - "xxx: y"
    keep_original_host: true
    load_balancing_policy: first_available
    merge_query_args: [foo, bar]
  default_url:
  - http://default1/select/0/prometheus
  - http://default2/select/0/prometheus
`, map[string]*UserInfo{
		getHTTPAuthBearerToken("foo"): {
			BearerToken: "foo",
			URLMaps: []URLMap{
				{
					SrcPaths:  getRegexs([]string{"/api/v1/query", "/api/v1/query_range", "/api/v1/label/[^./]+/.+"}),
					URLPrefix: mustParseURL("http://vmselect/select/0/prometheus"),
				},
				{
					SrcPaths: getRegexs([]string{"/api/v1/write"}),
					URLPrefix: mustParseURLs([]string{
						"http://vminsert1/insert/0/prometheus",
						"http://vminsert2/insert/0/prometheus",
					}),
					HeadersConf: HeadersConf{
						RequestHeaders: []*Header{
							mustNewHeader("'foo: bar'"),
							mustNewHeader("'xxx: y'"),
						},
						KeepOriginalHost: &keepOriginalHost,
					},
					LoadBalancingPolicy: "first_available",
					MergeQueryArgs:      []string{"foo", "bar"},
				},
			},
			DefaultURL: mustParseURLs([]string{
				"http://default1/select/0/prometheus",
				"http://default2/select/0/prometheus",
			}),
		},
		getHTTPAuthBasicToken("foo", ""): {
			BearerToken: "foo",
			URLMaps: []URLMap{
				{
					SrcPaths:  getRegexs([]string{"/api/v1/query", "/api/v1/query_range", "/api/v1/label/[^./]+/.+"}),
					URLPrefix: mustParseURL("http://vmselect/select/0/prometheus"),
				},
				{
					SrcPaths: getRegexs([]string{"/api/v1/write"}),
					URLPrefix: mustParseURLs([]string{
						"http://vminsert1/insert/0/prometheus",
						"http://vminsert2/insert/0/prometheus",
					}),
					HeadersConf: HeadersConf{
						RequestHeaders: []*Header{
							mustNewHeader("'foo: bar'"),
							mustNewHeader("'xxx: y'"),
						},
						KeepOriginalHost: &keepOriginalHost,
					},
					LoadBalancingPolicy: "first_available",
					MergeQueryArgs:      []string{"foo", "bar"},
				},
			},
			DefaultURL: mustParseURLs([]string{
				"http://default1/select/0/prometheus",
				"http://default2/select/0/prometheus",
			}),
		},
	}, nil)

	// With metric_labels
	f(`
users:
- username: foo-same
  password: baz
  url_prefix: http://foo
  metric_labels:
    dc: eu
    team: dev
  keep_original_host: true
- username: foo-same
  password: bar
  url_prefix: https://bar/x
  metric_labels:
    backend_env: test
    team: accounting
  headers:
  - "foo: bar"
  response_headers:
  - "Abc: def"
`, map[string]*UserInfo{
		getHTTPAuthBasicToken("foo-same", "baz"): {
			Username:  "foo-same",
			Password:  "baz",
			URLPrefix: mustParseURL("http://foo"),
			MetricLabels: map[string]string{
				"dc":   "eu",
				"team": "dev",
			},
			HeadersConf: HeadersConf{
				KeepOriginalHost: &keepOriginalHost,
			},
		},
		getHTTPAuthBasicToken("foo-same", "bar"): {
			Username:  "foo-same",
			Password:  "bar",
			URLPrefix: mustParseURL("https://bar/x"),
			MetricLabels: map[string]string{
				"backend_env": "test",
				"team":        "accounting",
			},
			HeadersConf: HeadersConf{
				RequestHeaders: []*Header{
					mustNewHeader("'foo: bar'"),
				},
				ResponseHeaders: []*Header{
					mustNewHeader("'Abc: def'"),
				},
			},
		},
	}, nil)

	// unauthorized_user
	f(`
unauthorized_user:
  merge_query_args: [extra_filters]
  url_map:
  - src_paths: ["/select/.+"]
    url_prefix: 'http://victoria-logs:9428/?extra_filters={env="prod"}'
`, nil, &UserInfo{
		MergeQueryArgs: []string{"extra_filters"},
		URLMaps: []URLMap{
			{
				SrcPaths:  getRegexs([]string{"/select/.+"}),
				URLPrefix: mustParseURL(`http://victoria-logs:9428/?extra_filters={env="prod"}`),
			},
		},
	})

	// skip user info with jwt, it is parsed by parseJWTUsers
	f(`
users:
- username: foo
  password: bar
  url_prefix: http://aaa:343/bbb
- jwt: {skip_verify: true}
  url_prefix: http://aaa:343/bbb
`, map[string]*UserInfo{
		getHTTPAuthBasicToken("foo", "bar"): {
			Username:  "foo",
			Password:  "bar",
			URLPrefix: mustParseURL("http://aaa:343/bbb"),
		},
	}, nil)

	// Multiple users with access logs enabled
	f(`
users:
- username: foo
  url_prefix: http://foo
  access_log: {}
- username: bar
  url_prefix: https://bar/x/
  access_log:
    headers:
      - "Accept-Encoding"
    filters:
      skip_status_codes: [404]
`, map[string]*UserInfo{
		getHTTPAuthBasicToken("foo", ""): {
			Username:  "foo",
			URLPrefix: mustParseURL("http://foo"),
			AccessLog: &AccessLog{},
		},
		getHTTPAuthBasicToken("bar", ""): {
			Username:  "bar",
			URLPrefix: mustParseURL("https://bar/x/"),
			AccessLog: &AccessLog{Headers: []string{"Accept-Encoding"}, Filters: &AccessLogFilters{SkipStatusCodes: []int{404}}},
		},
	}, nil)

}

func TestParseAuthConfigPassesTLSVerificationConfig(t *testing.T) {
	c := `
users:
- username: foo
  password: bar
  url_prefix: https://aaa/bbb
  max_concurrent_requests: 5
  tls_insecure_skip_verify: true

unauthorized_user:
  url_prefix: http://aaa:343/bbb
  max_concurrent_requests: 5
  tls_insecure_skip_verify: false
`

	ac, err := parseAuthConfig([]byte(c))
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	m, err := parseAuthConfigUsers(ac)
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	ui := m[getHTTPAuthBasicToken("foo", "bar")]
	if !isSetBool(ui.TLSInsecureSkipVerify, true) {
		t.Fatalf("unexpected TLSInsecureSkipVerify value for user foo")
	}

	if !isSetBool(ac.UnauthorizedUser.TLSInsecureSkipVerify, false) {
		t.Fatalf("unexpected TLSInsecureSkipVerify value for unauthorized_user")
	}
}

func scrapeAuthMetrics() string {
	var b strings.Builder
	metrics.WritePrometheus(&b, false)
	return b.String()
}

func checkMetricLine(t *testing.T, scrape, line string) {
	t.Helper()
	n := 0
	for s := range strings.SplitSeq(scrape, "\n") {
		if s == line {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("got %d copies of metric line %q; want one", n, line)
	}
}

func TestReloadAuthConfigMetrics(t *testing.T) {
	const configTemplate = `
unauthorized_user:
  metric_labels: {group: public}
  max_concurrent_requests: %d
users:
- username: unchanged
  url_prefix: http://first
- username: changed
  url_prefix: http://%s
`
	cfg := fmt.Sprintf(configTemplate, 2, "first") + `- username: removed
  url_prefix: http://first
`
	defer setAuthConfig(t, cfg)()
	old := authConfig.Load()
	for _, ui := range []*UserInfo{&old.Users[0], &old.Users[1], &old.Users[2], old.UnauthorizedUser} {
		ui.requests.Add(3)
		ui.requestErrors.Inc()
		ui.backendRequests.Add(4)
		ui.backendErrors.Add(2)
		ui.concurrencyLimitReached.Inc()
		ui.requestsDuration.Update(7)
	}
	old.UnauthorizedUser.concurrencyLimitCh <- struct{}{}
	newCfg := fmt.Sprintf(configTemplate, 5, "second")
	if ok, err := reloadAuthConfigData([]byte(newCfg)); !ok || err != nil {
		t.Fatalf("reload: updated=%t, err=%v", ok, err)
	}
	s := scrapeAuthMetrics()
	checkGroup := func(prefix, labels string) {
		t.Helper()
		for suffix, value := range map[string]string{
			"requests_total": "3", "request_errors_total": "1", "request_backend_requests_total": "4",
			"request_backend_errors_total": "2", "concurrent_requests_limit_reached_total": "1",
			"request_duration_seconds_sum": "7", "request_duration_seconds_count": "1",
		} {
			checkMetricLine(t, s, prefix+suffix+labels+" "+value)
		}
	}
	checkGroup("vmauth_user_", `{username="unchanged"}`)
	checkGroup("vmauth_user_", `{username="changed"}`)
	checkGroup("vmauth_unauthorized_user_", `{group="public"}`)
	checkMetricLine(t, s, `vmauth_user_request_duration_seconds{username="changed",quantile="0.5"} 7`)
	checkMetricLine(t, s, `vmauth_unauthorized_user_concurrent_requests_capacity{group="public"} 5`)
	checkMetricLine(t, s, `vmauth_unauthorized_user_concurrent_requests_current{group="public"} 0`)
	if strings.Contains(s, `username="removed"`) {
		t.Fatal("removed user's series still exported")
	}
	active := authConfig.Load()
	active.UnauthorizedUser.concurrencyLimitCh <- struct{}{}
	active.UnauthorizedUser.concurrencyLimitCh <- struct{}{}
	// First fail during YAML decoding, then after several valid entries were prepared.
	for _, bad := range []string{"users: [", cfg + "- username: removed\n  url_prefix: http://duplicate"} {
		if ok, err := reloadAuthConfigData([]byte(bad)); ok || err == nil || authConfig.Load() != active {
			t.Fatalf("bad reload: updated=%t, err=%v", ok, err)
		}
		s = scrapeAuthMetrics()
		checkGroup("vmauth_user_", `{username="changed"}`)
		checkGroup("vmauth_unauthorized_user_", `{group="public"}`)
		checkMetricLine(t, s, `vmauth_unauthorized_user_concurrent_requests_capacity{group="public"} 5`)
		checkMetricLine(t, s, `vmauth_unauthorized_user_concurrent_requests_current{group="public"} 2`)
		if strings.Contains(s, `username="removed"`) {
			t.Fatal("failed config leaked series")
		}
	}
	if _, err := reloadAuthConfigData([]byte(cfg)); err != nil {
		t.Fatal(err)
	}
	// A late completion on the removed object must not resurrect its history.
	old.Users[2].requests.Inc()
	old.Users[2].requestsDuration.Update(99)
	s = scrapeAuthMetrics()
	checkMetricLine(t, s, `vmauth_user_requests_total{username="removed"} 0`)
	if strings.Contains(s, `request_duration_seconds_count{username="removed"}`) {
		t.Fatal("re-added user's summary is not empty")
	}
	authConfig.Load().Users[2].requestsDuration.Update(2)
	checkMetricLine(t, scrapeAuthMetrics(), `vmauth_user_request_duration_seconds_sum{username="removed"} 2`)
}

func TestReloadAuthConfigSharedMetricLabels(t *testing.T) {
	const basic = `- username: first
  name: shared
  metric_labels: {team: ops}
  max_concurrent_requests: 4
  url_prefix: http://first
`
	const jwt = `- jwt: {skip_verify: true}
  name: shared
  metric_labels: {team: ops}
  max_concurrent_requests: 2
  url_prefix: http://second
`
	defer setAuthConfig(t, "users:\n"+basic+jwt)()
	// JWT users are initialized before static users, regardless of YAML order.
	jui := jwtAuthCache.Load().users[0]
	jui.requests.Inc()
	jui.concurrencyLimitCh <- struct{}{}
	authConfig.Load().Users[0].requests.Inc()
	s := scrapeAuthMetrics()
	const labels = `{team="ops",username="shared"}`
	checkMetricLine(t, s, "vmauth_user_requests_total"+labels+" 2")
	checkMetricLine(t, s, "vmauth_user_concurrent_requests_current"+labels+" 1")
	checkMetricLine(t, s, "vmauth_user_concurrent_requests_capacity"+labels+" 2")
	if _, err := reloadAuthConfigData([]byte("users:\n" + basic)); err != nil {
		t.Fatal(err)
	}
	s = scrapeAuthMetrics()
	checkMetricLine(t, s, "vmauth_user_requests_total"+labels+" 2")
	checkMetricLine(t, s, "vmauth_user_concurrent_requests_current"+labels+" 0")
	checkMetricLine(t, s, "vmauth_user_concurrent_requests_capacity"+labels+" 4")
}

func TestAuthMetricsStopStart(t *testing.T) {
	defer setAuthConfig(t, "users: []")()
	path := filepath.Join(t.TempDir(), "auth.yml")
	if err := os.WriteFile(path, []byte("users: [{username: lifecycle, url_prefix: 'http://first'}]"), 0600); err != nil {
		t.Fatal(err)
	}
	oldPath := *authConfigPath
	*authConfigPath = path
	defer func() { *authConfigPath = oldPath }()
	for range 2 {
		func() {
			initAuthConfig()
			defer stopAuthConfig()
			checkMetricLine(t, scrapeAuthMetrics(), `vmauth_user_requests_total{username="lifecycle"} 0`)
			authConfig.Load().Users[0].requests.Inc()
		}()
		if strings.Contains(scrapeAuthMetrics(), `username="lifecycle"`) {
			t.Fatal("stopped config still exports user metrics")
		}
	}
}

func TestUserInfoGetMetricLabels(t *testing.T) {
	t.Run("empty-labels", func(t *testing.T) {
		ui := &UserInfo{
			Username: "user1",
		}
		labels, err := ui.getMetricLabels()
		if err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		labelsExpected := `{username="user1"}`
		if labels != labelsExpected {
			t.Fatalf("unexpected labels; got %s; want %s", labels, labelsExpected)
		}
	})
	t.Run("non-empty-username", func(t *testing.T) {
		ui := &UserInfo{
			Username: "user1",
			MetricLabels: map[string]string{
				"env":        "prod",
				"datacenter": "dc1",
			},
		}
		labels, err := ui.getMetricLabels()
		if err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		labelsExpected := `{datacenter="dc1",env="prod",username="user1"}`
		if labels != labelsExpected {
			t.Fatalf("unexpected labels; got %s; want %s", labels, labelsExpected)
		}
	})
	t.Run("non-empty-name", func(t *testing.T) {
		ui := &UserInfo{
			Name:        "user1",
			BearerToken: "abc",
			MetricLabels: map[string]string{
				"env":        "prod",
				"datacenter": "dc1",
			},
		}
		labels, err := ui.getMetricLabels()
		if err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		labelsExpected := `{datacenter="dc1",env="prod",username="user1"}`
		if labels != labelsExpected {
			t.Fatalf("unexpected labels; got %s; want %s", labels, labelsExpected)
		}
	})
	t.Run("non-empty-bearer-token", func(t *testing.T) {
		ui := &UserInfo{
			BearerToken: "abc",
			MetricLabels: map[string]string{
				"env":        "prod",
				"datacenter": "dc1",
			},
		}
		labels, err := ui.getMetricLabels()
		if err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		labelsExpected := `{datacenter="dc1",env="prod",username="bearer_token:hash:44BC2CF5AD770999"}`
		if labels != labelsExpected {
			t.Fatalf("unexpected labels; got %s; want %s", labels, labelsExpected)
		}
	})
	t.Run("invalid-label", func(t *testing.T) {
		ui := &UserInfo{
			Username: "foo",
			MetricLabels: map[string]string{
				",{": "aaaa",
			},
		}
		_, err := ui.getMetricLabels()
		if err == nil {
			t.Fatalf("expecting non-nil error")
		}
	})
}

func isSetBool(boolP *bool, expectedValue bool) bool {
	if boolP == nil {
		return false
	}
	return *boolP == expectedValue
}

func TestGetLeastLoadedBackendURL(t *testing.T) {
	up := mustParseURLs([]string{
		"http://node1:343",
		"http://node2:343",
		"http://node3:343",
	})
	up.loadBalancingPolicy = "least_loaded"

	pbus := up.bus.Load()
	bus := pbus.bus

	fn := func(ns ...int) {
		t.Helper()

		for i, b := range bus {
			got := int(b.concurrentRequests.Load())
			exp := ns[i]
			if got != exp {
				t.Fatalf("expected %q to have %d concurrent requests; got %d instead", b.url, exp, got)
			}
		}
	}

	up.getBackendURL()
	fn(1, 0, 0)

	up.getBackendURL()
	fn(1, 1, 0)

	up.getBackendURL()
	fn(1, 1, 1)

	bus[1].put()
	bus[2].put()
	fn(1, 0, 0)

	up.getBackendURL()
	fn(1, 1, 0)

	bus[1].put()
	up.getBackendURL()
	fn(1, 0, 1)

	up.getBackendURL()
	up.getBackendURL()
	fn(1, 1, 2)

	bus[0].concurrentRequests.Add(2)
	bus[2].concurrentRequests.Add(2)
	fn(3, 1, 4)

	up.getBackendURL()
	fn(3, 2, 4)

	up.getBackendURL()
	fn(3, 3, 4)

	up.getBackendURL()
	fn(4, 3, 4)

	up.getBackendURL()
	fn(4, 4, 4)

	bus[0].put()
	bus[2].put()

	up.getBackendURL()
	fn(3, 4, 4)

	up.getBackendURL()
	fn(4, 4, 4)
}

func TestBrokenBackend(t *testing.T) {
	up := mustParseURLs([]string{
		"http://node1:343",
		"http://node2:343",
		"http://node3:343",
	})
	up.loadBalancingPolicy = "least_loaded"
	pbus := up.bus.Load()
	bus := pbus.bus

	// explicitly mark one of the backends as broken
	bus[1].setBroken()

	// broken backend should never return while there are healthy backends
	for range int(1e3) {
		b := up.getBackendURL()
		if b.isBroken() {
			t.Fatalf("unexpected broken backend %q", b.url)
		}
	}
}

func TestDiscoverBackendIPsWithEnableTCP6(t *testing.T) {
	setTCP6EnabledForTest(t, true)

	// Discover backendURL with SRV hostnames
	fr := newFakeResolver(
		// SRV records must return hostname
		// not an IP address
		map[string][]*net.SRV{
			"_vmselect._tcp.selectwithport.": {
				{
					Target: "vmselect.local",
					Port:   8481,
				},
			},
			"_vmselect._tcp.selectwoport.": {
				{
					Target: "vmselect.local",
				},
			},
		},
		map[string][]net.IPAddr{
			"vminsert.local": {
				{
					IP: net.ParseIP("10.0.10.13"),
				},
			},
			"ipv6.vminsert.local": {
				{
					IP: net.ParseIP("2607:f8b0:400a:80b::200e"),
				},
			},
		},
	)
	f := testBackendIPDiscovery
	f(t, "http://srv+_vmselect._tcp.selectwithport.:8080", "vmselect.local:8080", fr)
	f(t, "http://srv+_vmselect._tcp.selectwithport.:", "vmselect.local:8481", fr)
	f(t, "http://srv+_vmselect._tcp.selectwoport.:8080", "vmselect.local:8080", fr)
	f(t, "http://srv+_vmselect._tcp.selectwoport.", "vmselect.local:", fr)

	f(t, "http://vminsert.local:8080", "10.0.10.13:8080", fr)
	f(t, "http://vminsert.local", "10.0.10.13:", fr)
	f(t, "http://ipv6.vminsert.local:8080", "[2607:f8b0:400a:80b::200e]:8080", fr)
	f(t, "http://ipv6.vminsert.local", "[2607:f8b0:400a:80b::200e]:", fr)
}

func TestDiscoverBackendIPsWithoutEnableTCP6(t *testing.T) {
	setTCP6EnabledForTest(t, false)

	fr := newFakeResolver(nil,
		map[string][]net.IPAddr{
			"vminsert.local": {
				{
					IP: net.ParseIP("10.0.10.13"),
				},
				{
					IP: net.ParseIP("2607:f8b0:400a:80b::200e"),
				},
			},
		},
	)
	f := testBackendIPDiscovery
	f(t, "http://vminsert.local:8080", "10.0.10.13:8080", fr)
	f(t, "http://vminsert.local", "10.0.10.13:", fr)
}

func newFakeResolver(srvResults map[string][]*net.SRV, ipResults map[string][]net.IPAddr) *fakeResolver {
	return &fakeResolver{
		Resolver:            &net.Resolver{},
		lookupSRVResults:    srvResults,
		lookupIPAddrResults: ipResults,
	}
}

func testBackendIPDiscovery(t *testing.T, actualURL, expectedHost string, fr *fakeResolver) {
	t.Helper()
	origResolver := netutil.Resolver
	defer func() {
		netutil.Resolver = origResolver
	}()
	netutil.Resolver = fr

	up := mustParseURL(actualURL)
	up.discoverBackendIPs = true
	up.loadBalancingPolicy = "least_loaded"

	up.discoverBackendAddrsIfNeeded()
	pbus := up.bus.Load()
	bus := pbus.bus

	if len(bus) != 1 {
		t.Fatalf("expected url list to be of size 1; got %d instead", len(bus))
	}
	if got := bus[0].url.Host; got != expectedHost {
		t.Fatalf(`expected url to be %q; got %q instead`, expectedHost, got)
	}
}

func setTCP6EnabledForTest(t *testing.T, enabled bool) {
	t.Helper()
	originalValue := netutil.TCP6Enabled()
	if err := flag.Set("enableTCP6", strconv.FormatBool(enabled)); err != nil {
		t.Fatalf("cannot set -enableTCP6=%t: %s", enabled, err)
	}
	t.Cleanup(func() {
		if err := flag.Set("enableTCP6", strconv.FormatBool(originalValue)); err != nil {
			t.Fatalf("cannot restore -enableTCP6=%t: %s", originalValue, err)
		}
	})
}

func TestLogRequest(t *testing.T) {
	ui := &UserInfo{AccessLog: &AccessLog{}}

	testOutput := &bytes.Buffer{}
	logger.SetOutputForTests(testOutput)
	defer logger.ResetOutputForTest()

	req, err := http.NewRequest("GET", "http://localhost:8080/select/0/prometheus", nil)
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	req.Header.Set("AccountID", "2")
	req.Header.Add("AccountID", "3") // we log the 1st value only. redundant case to guard against future code changes, which may cause the test to fail.
	req.Header.Set("Empty-Value-Header", "")

	f := func(user string, status int, duration time.Duration, expectedLog string) {
		t.Helper()

		testOutput.Reset()
		ui.logRequest(req, user, status, duration)

		got := testOutput.String()
		if expectedLog == "" && got != "" {
			t.Fatalf("expected empty log, got %q", got)
		}
		if !strings.Contains(got, expectedLog) {
			t.Fatalf("output \n%q \nshould contain \n%q", testOutput.String(), expectedLog)
		}
	}

	f("foo", 200, 10*time.Millisecond, `access_log request_host="localhost:8080" request_uri="" status_code=200 remote_addr="" user_agent="" referer="" duration_ms=10 username="foo"`)
	f("foo", 404, time.Second, `access_log request_host="localhost:8080" request_uri="" status_code=404 remote_addr="" user_agent="" referer="" duration_ms=1000 username="foo"`)

	ui.AccessLog.Filters = &AccessLogFilters{SkipStatusCodes: []int{200}}
	f("foo", 200, 10*time.Millisecond, ``)
	f("foo", 404, 10*time.Millisecond, `access_log request_host="localhost:8080" request_uri="" status_code=404 remote_addr="" user_agent="" referer="" duration_ms=10 username="foo"`)

	ui.AccessLog.Headers = []string{"AccountID", "Non-Existing-Header", "Empty-Value-Header"}
	f("foo", 404, 10*time.Millisecond, `access_log request_host="localhost:8080" request_uri="" status_code=404 remote_addr="" user_agent="" referer="" duration_ms=10 username="foo" headers.AccountID="2"`)
}

func TestGetFirstAvailableBackend(t *testing.T) {
	f := func(broken []bool, expectedIdx int) {
		t.Helper()
		bus := make([]*backendURL, len(broken))
		for i := range broken {
			bus[i] = &backendURL{
				url: &url.URL{Host: fmt.Sprintf("server-%d", i)},
			}
			bus[i].broken.Store(broken[i])
		}
		bu := getFirstAvailableBackendURL(bus)
		if bu == nil {
			t.Fatalf("unexpected nil backend")
		}
		if bu.url.Host != fmt.Sprintf("server-%d", expectedIdx) {
			t.Fatalf("unexpected backend, expected server-%d, got %s", expectedIdx, bu.url.Host)
		}
	}

	f([]bool{false, false, false}, 0)
	f([]bool{true, true, false}, 2)
	// all backend are broken, then return the first one.
	f([]bool{true, true, true}, 0)
	f([]bool{true}, 0)

}

func getRegexs(paths []string) []*Regex {
	var sps []*Regex
	for _, path := range paths {
		sps = append(sps, mustNewRegex(path))
	}
	return sps
}

func areEqualConfigs(a, b any) error {
	aData, err := yaml.Marshal(a)
	if err != nil {
		return fmt.Errorf("cannot marshal a: %w", err)
	}
	bData, err := yaml.Marshal(b)
	if err != nil {
		return fmt.Errorf("cannot marshal b: %w", err)
	}
	if !bytes.Equal(aData, bData) {
		return fmt.Errorf("unexpected configs;\ngot\n%s\nwant\n%s", aData, bData)
	}
	return nil
}

func mustParseURL(u string) *URLPrefix {
	return mustParseURLs([]string{u})
}

func mustParseURLs(us []string) *URLPrefix {
	bus := newBackendURLs()
	urls := make([]*url.URL, len(us))
	for i, u := range us {
		pu, err := url.Parse(u)
		if err != nil {
			panic(fmt.Errorf("BUG: cannot parse %q: %w", u, err))
		}
		bus.add(pu)
		urls[i] = pu
	}
	up := &URLPrefix{}
	if len(us) == 1 {
		up.vOriginal = us[0]
	} else {
		up.vOriginal = us
	}
	up.bus.Store(bus)
	up.busOriginal = urls
	return up
}

func mustNewRegex(s string) *Regex {
	var re Regex
	if err := yaml.Unmarshal([]byte(s), &re); err != nil {
		logger.Panicf("cannot unmarshal regex %q: %s", s, err)
	}
	return &re
}

func mustNewQueryArg(s string) *QueryArg {
	var qa QueryArg
	if err := yaml.Unmarshal([]byte(s), &qa); err != nil {
		logger.Panicf("cannot unmarshal query arg filter %q: %s", s, err)
	}
	return &qa
}

func mustNewHeader(s string) *Header {
	var h Header
	if err := yaml.Unmarshal([]byte(s), &h); err != nil {
		logger.Panicf("cannot unmarshal header filter %q: %s", s, err)
	}
	return &h
}
