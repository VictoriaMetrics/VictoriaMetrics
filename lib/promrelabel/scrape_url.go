package promrelabel

import (
	"net/url"
	"strings"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/bytesutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/promutil"
)

// GetScrapeURL makes scrape url and __address_ labels for the given labels and extraParams.
//
// The returned userInfo contains optional `user[:pass]` credentials extracted from __address__,
// which are stripped from scrapeURL and address, so they do not leak into the `instance` label,
// into the `/targets` page and into scrape error messages.
// The caller is responsible for converting userInfo into the Authorization header.
// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/9733
func GetScrapeURL(labels *promutil.Labels, extraParams map[string][]string) (string, string, string) {
	// See https://www.robustperception.io/life-of-a-label
	scheme := labels.Get("__scheme__")
	if len(scheme) == 0 {
		scheme = "http"
	}
	metricsPath := labels.Get("__metrics_path__")
	if len(metricsPath) == 0 {
		metricsPath = "/metrics"
	}
	address := labels.Get("__address__")
	if len(address) == 0 {
		return "", "", ""
	}
	// Usability extension to Prometheus behavior: extract optional scheme and metricsPath from __address__.
	// Prometheus silently drops targets with __address__ containing scheme or metricsPath
	// according to https://www.robustperception.io/life-of-a-label/ .
	if strings.HasPrefix(address, "http://") {
		scheme = "http"
		address = address[len("http://"):]
	} else if strings.HasPrefix(address, "https://") {
		scheme = "https"
		address = address[len("https://"):]
	}
	if n := strings.IndexByte(address, '/'); n >= 0 {
		metricsPath = address[n:]
		address = address[:n]
	}

	// Extract optional `user[:pass]@` credentials from __address__ instead of passing them
	// through to the scrape URL, so credentials do not leak into the `instance` label and
	// into error messages. The caller converts the returned userInfo into
	// an Authorization header. See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/9733
	var userInfo string
	if n := strings.LastIndexByte(address, '@'); n > 0 {
		userInfo = parseUserInfoString(address[:n])
		address = address[n+1:]
	}

	// If port is missing, typically it should be 80/443. This WAS written in a label and used as scrapeURL.
	// However, adding the port by default can cause some issues, see: https://github.com/prometheus/prometheus/pull/9523#issuecomment-2059314966
	// After https://github.com/VictoriaMetrics/VictoriaMetrics/issues/6792:
	// - don't add the default port to scrapeURL.
	// - continue adding the default port to the label value for backward compatibility and avoid generating new time series.
	addressMustWithPort := addMissingPort(address, scheme == "https")

	if !strings.HasPrefix(metricsPath, "/") {
		metricsPath = "/" + metricsPath
	}
	params := getParamsFromLabels(labels, extraParams)
	optionalQuestion := ""
	if len(params) > 0 {
		optionalQuestion = "?"
		if strings.Contains(metricsPath, "?") {
			optionalQuestion = "&"
		}
	}
	paramsStr := url.Values(params).Encode()
	scrapeURL := buildScrapeURL(scheme, address, metricsPath, optionalQuestion, paramsStr)
	return scrapeURL, addressMustWithPort, userInfo
}

// parseUserInfoString parses `user[:pass]` credentials extracted from __address__
// and returns them in the decoded `user:pass` form, which is ready for
// HTTP basic auth. It applies the same percent-decoding as net/url applies to URL userinfo,
// so `+` is preserved as is (unlike url.QueryUnescape, which converts it to a space).
// If decoding fails, the raw value is used.
func parseUserInfoString(s string) string {
	if n := strings.IndexByte(s, ':'); n >= 0 {
		username, err := url.PathUnescape(s[:n])
		if err != nil {
			username = s[:n]
		}
		password, err := url.PathUnescape(s[n+1:])
		if err != nil {
			password = s[n+1:]
		}
		return username + ":" + password
	}
	username, err := url.PathUnescape(s)
	if err != nil {
		username = s
	}
	return username
}

func getParamsFromLabels(labels *promutil.Labels, extraParams map[string][]string) map[string][]string {
	// See https://www.robustperception.io/life-of-a-label
	var m map[string][]string
	for _, label := range labels.GetLabels() {
		if !strings.HasPrefix(label.Name, "__param_") {
			continue
		}
		name := label.Name[len("__param_"):]
		values := []string{label.Value}
		if p := extraParams[name]; len(p) > 1 {
			values = append(values, p[1:]...)
		}
		if m == nil {
			m = make(map[string][]string)
		}
		m[name] = values
	}
	return m
}

func buildScrapeURL(scheme, address, metricsPath, optionalQuestion, paramsStr string) string {
	bb := bbPool.Get()
	b := bb.B[:0]
	b = append(b, scheme...)
	b = append(b, "://"...)
	b = append(b, address...)
	b = append(b, metricsPath...)
	b = append(b, optionalQuestion...)
	b = append(b, paramsStr...)
	s := bytesutil.InternBytes(b)
	bb.B = b
	bbPool.Put(bb)
	return s
}

func addMissingPort(addr string, isTLS bool) string {
	if strings.Contains(addr, ":") {
		return addr
	}
	if isTLS {
		return concatTwoStrings(addr, ":443")
	}
	return concatTwoStrings(addr, ":80")
}

func concatTwoStrings(x, y string) string {
	bb := bbPool.Get()
	b := bb.B[:0]
	b = append(b, x...)
	b = append(b, y...)
	s := bytesutil.InternBytes(b)
	bb.B = b
	bbPool.Put(bb)
	return s
}

var bbPool bytesutil.ByteBufferPool
