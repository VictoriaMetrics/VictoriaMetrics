package httpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/flagutil"
)

func TestGetQuotedRemoteAddr(t *testing.T) {
	f := func(remoteAddr, xForwardedFor, expectedAddr string) {
		t.Helper()

		req := &http.Request{
			RemoteAddr: remoteAddr,
		}
		if xForwardedFor != "" {
			req.Header = map[string][]string{
				"X-Forwarded-For": {xForwardedFor},
			}
		}
		addr := GetQuotedRemoteAddr(req)
		if addr != expectedAddr {
			t.Fatalf("unexpected remote addr;\ngot\n%s\nwant\n%s", addr, expectedAddr)
		}

		// Verify that the addr can be unmarshaled as JSON string
		var s string
		if err := json.Unmarshal([]byte(addr), &s); err != nil {
			t.Fatalf("cannot unmarshal addr: %s", err)
		}
	}

	f("1.2.3.4", "", `"1.2.3.4"`)
	f("1.2.3.4", "foo.bar", `"1.2.3.4, X-Forwarded-For: foo.bar"`)
	f("1.2\n\"3.4", "foo\nb\"ar", `"1.2\n\"3.4, X-Forwarded-For: foo\nb\"ar"`)
}

func writeSecretsFile(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "secrets.txt")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatalf("cannot write secrets file: %s", err)
	}
	return path
}

func TestBasicAuthMetrics(t *testing.T) {
	origUsername := *httpAuthUsername
	origPasswd := httpAuthPassword.Get()
	defer func() {
		if err := httpAuthPassword.Set(origPasswd); err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		*httpAuthUsername = origUsername
	}()

	f := func(user, pass string, expCode int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		req.SetBasicAuth(user, pass)

		w := httptest.NewRecorder()
		CheckBasicAuth(w, req)

		res := w.Result()
		_ = res.Body.Close()
		if expCode != res.StatusCode {
			t.Fatalf("wanted status code: %d, got: %d\n", res.StatusCode, expCode)
		}
	}

	*httpAuthUsername = "test"
	if err := httpAuthPassword.Set("pass"); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	f("test", "pass", 200)
	f("test", "wrong", 401)
	f("wrong", "pass", 401)
	f("wrong", "wrong", 401)

	if err := httpAuthPassword.Set(""); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	f("test", "", 200)
	f("test", "pass", 401)

	if err := httpAuthPassword.Set("file://" + writeSecretsFile(t, "old\nnew\n")); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	f("test", "old", 200)
	f("test", "new", 200)
	f("test", "wrong", 401)
	f("test", "old\nnew", 401)

	*httpAuthUsername = ""
	f("test", "pass", 200)
	f("test", "wrong", 200)
	f("wrong", "pass", 200)
	f("wrong", "wrong", 200)
}

func TestAuthKeyMetrics(t *testing.T) {
	origUsername := *httpAuthUsername
	origPasswd := httpAuthPassword.Get()
	defer func() {
		if err := httpAuthPassword.Set(origPasswd); err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		*httpAuthUsername = origUsername
	}()

	tstWithAuthKey := func(expectedKey, key string, expCode int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/metrics", strings.NewReader("authKey="+url.QueryEscape(key)))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded;param=value")
		w := httptest.NewRecorder()

		p := &flagutil.Password{}
		if err := p.Set(expectedKey); err != nil {
			t.Fatalf("cannot set password: %s", err)
		}
		CheckAuthFlag(w, req, p)

		res := w.Result()
		defer res.Body.Close()
		if expCode != res.StatusCode {
			t.Fatalf("Unexpected status code: %d, Expected code is: %d\n", res.StatusCode, expCode)
		}
	}

	tstWithAuthKey("rightKey", "rightKey", 200)
	tstWithAuthKey("rightKey", "wrongKey", 401)

	keysFile := "file://" + writeSecretsFile(t, "old\nnew\n")
	tstWithAuthKey(keysFile, "old", 200)
	tstWithAuthKey(keysFile, "new", 200)
	tstWithAuthKey(keysFile, "wrong", 401)
	tstWithAuthKey(keysFile, "old\nnew", 401)

	tstWithOutAuthKey := func(user, pass string, expCode int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		req.SetBasicAuth(user, pass)

		w := httptest.NewRecorder()
		p := &flagutil.Password{}
		if err := p.Set(""); err != nil {
			t.Fatalf("cannot set password: %s", err)
		}
		CheckAuthFlag(w, req, p)

		res := w.Result()
		_ = res.Body.Close()
		if expCode != res.StatusCode {
			t.Fatalf("wanted status code: %d, got: %d\n", res.StatusCode, expCode)
		}
	}

	*httpAuthUsername = "test"
	if err := httpAuthPassword.Set("pass"); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	tstWithOutAuthKey("test", "pass", 200)
	tstWithOutAuthKey("test", "wrong", 401)
	tstWithOutAuthKey("wrong", "pass", 401)
	tstWithOutAuthKey("wrong", "wrong", 401)
}

func TestHandlerWrapperOptionsRequest(t *testing.T) {
	handlerCalled := false
	rh := func(_ http.ResponseWriter, _ *http.Request) bool {
		handlerCalled = true
		return true
	}
	headersToCheck := []string{"Access-Control-Allow-Origin", "Access-Control-Allow-Headers"}
	f := func(t *testing.T, corsDisabled bool) {
		t.Helper()
		handlerCalled = false

		origDisableCORS := *disableCORS
		*disableCORS = corsDisabled
		defer func() {
			*disableCORS = origDisableCORS
		}()

		wantCORSHeaderValue := "*"
		if corsDisabled {
			wantCORSHeaderValue = ""
		}
		req := httptest.NewRequest(http.MethodOptions, "/api/v1/query_range", nil)
		w := httptest.NewRecorder()

		handlerWrapper(w, req, rh)

		res := w.Result()
		_ = res.Body.Close()

		if res.StatusCode != http.StatusNoContent {
			t.Fatalf("unexpected status code; (-%d;+%d)", http.StatusNoContent, res.StatusCode)
		}
		if handlerCalled {
			t.Fatalf("request handler must not be called for OPTIONS requests")
		}
		for _, h := range headersToCheck {
			got := res.Header.Get(h)
			if wantCORSHeaderValue != got {
				t.Fatalf("unexpected header: %s value: (-%s;+%s)", h, wantCORSHeaderValue, got)
			}
		}
	}

	// CORS disabled
	f(t, false)
	// CORS enabled
	f(t, true)
}

func TestHandlerWrapper(t *testing.T) {
	const hstsHeader = "foo"
	const frameOptionsHeader = "bar"
	const cspHeader = "baz"

	*headerHSTS = hstsHeader
	*headerFrameOptions = frameOptionsHeader
	*headerCSP = cspHeader
	defer func() {
		*headerHSTS = ""
		*headerFrameOptions = ""
		*headerCSP = ""
	}()

	req, _ := http.NewRequest("GET", "/health", nil)

	srv := &server{s: &http.Server{}}
	w := &httptest.ResponseRecorder{}

	handlerWrapper(w, req, func(w http.ResponseWriter, r *http.Request) bool {
		return builtinRoutesHandler(srv, r, w, func(_ http.ResponseWriter, _ *http.Request) bool {
			return true
		})
	})

	h := w.Header()
	if got := h.Get("Strict-Transport-Security"); got != hstsHeader {
		t.Fatalf("unexpected HSTS header; got %q; want %q", got, hstsHeader)
	}
	if got := h.Get("X-Frame-Options"); got != frameOptionsHeader {
		t.Fatalf("unexpected X-Frame-Options header; got %q; want %q", got, frameOptionsHeader)
	}
	if got := h.Get("Content-Security-Policy"); got != cspHeader {
		t.Fatalf("unexpected CSP header; got %q; want %q", got, cspHeader)
	}
	if got := h.Get("X-Server-Hostname"); got != hostname {
		t.Fatalf("unexpected X-Server-Hostname header; got %q; want %q", got, hostname)
	}
}

func TestHandlerWrapperDisableServerHostnameHeader(t *testing.T) {
	origDisableServerHostname := *headerDisableServerHostname
	*headerDisableServerHostname = true
	defer func() {
		*headerDisableServerHostname = origDisableServerHostname
	}()

	req, _ := http.NewRequest("GET", "/health", nil)

	srv := &server{s: &http.Server{}}
	w := &httptest.ResponseRecorder{}

	handlerWrapper(w, req, func(w http.ResponseWriter, r *http.Request) bool {
		return builtinRoutesHandler(srv, r, w, func(_ http.ResponseWriter, _ *http.Request) bool {
			return true
		})
	})

	if got := w.Header().Get("X-Server-Hostname"); got != "" {
		t.Fatalf("unexpected X-Server-Hostname header; got %q; want empty value", got)
	}
}

func TestIsProtectedByAuthFlag(t *testing.T) {
	origFunc := isAuthKeyProtectedPathFunc
	defer func() {
		isAuthKeyProtectedPathFunc = origFunc
	}()

	RegisterAuthKeyProtectedPathsFunc(func(r *http.Request) bool {
		switch r.URL.Path {
		case "/-/reload", "/internal/force_merge":
			return true
		}
		return false
	})

	origUsername := *httpAuthUsername
	origPasswd := httpAuthPassword.Get()
	defer func() {
		if err := httpAuthPassword.Set(origPasswd); err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		*httpAuthUsername = origUsername
	}()

	*httpAuthUsername = "test"
	if err := httpAuthPassword.Set("pass"); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	f := func(path string, setBasicAuth, expectedRhCalled bool) {
		t.Helper()

		req := httptest.NewRequest(http.MethodGet, path, nil)
		if setBasicAuth {
			req.SetBasicAuth("test", "pass")
		}
		rhCalled := false
		rh := func(w http.ResponseWriter, _ *http.Request) bool {
			rhCalled = true
			w.WriteHeader(http.StatusOK)
			return true
		}

		w := httptest.NewRecorder()
		builtinRoutesHandler(&server{}, req, w, rh)

		res := w.Result()
		_ = res.Body.Close()
		if rhCalled != expectedRhCalled {
			t.Fatalf("unexpected rh() call for path %q; got %v; want %v", path, rhCalled, expectedRhCalled)
		}
		if !expectedRhCalled && res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unexpected status code for path %q; got %d; want %d", path, res.StatusCode, http.StatusUnauthorized)
		}
	}

	f("/-/reload", false, true)
	f("/-/reload/", false, false)
	f("/prometheus/-/reload", false, false)
	f("/internal/force_merge", false, true)

	f("/api/v1/query", false, false)
	f("/api/v1/query", true, true)
}
