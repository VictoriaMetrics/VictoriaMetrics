package httpserver

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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

	*httpAuthUsername = ""
	if err := httpAuthPassword.Set(""); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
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

	tstWithAuthKey := func(key string, expCode int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/metrics", strings.NewReader("authKey="+key))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded;param=value")
		w := httptest.NewRecorder()

		p := &flagutil.Password{}
		if err := p.Set("rightKey"); err != nil {
			t.Fatalf("cannot set password: %s", err)
		}
		CheckAuthFlag(w, req, p)

		res := w.Result()
		defer res.Body.Close()
		if expCode != res.StatusCode {
			t.Fatalf("Unexpected status code: %d, Expected code is: %d\n", res.StatusCode, expCode)
		}
	}

	tstWithAuthKey("rightKey", 200)
	tstWithAuthKey("wrongKey", 401)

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

func TestUnwrapResponseWriterWithAbort(t *testing.T) {
	rw := &responseWriterWithAbort{ResponseWriter: httptest.NewRecorder()}
	type plainWrapper struct {
		http.ResponseWriter
	}
	f := func(w http.ResponseWriter, want *responseWriterWithAbort) {
		t.Helper()
		if got := unwrapResponseWriterWithAbort(w); got != want {
			t.Fatalf("unexpected responseWriterWithAbort; got %p; want %p", got, want)
		}
	}
	f(nil, nil)
	f(httptest.NewRecorder(), nil)
	f(rw, rw)
	f(&unwrappingWrapper{ResponseWriter: rw}, rw)
	f(&unwrappingWrapper{ResponseWriter: &unwrappingWrapper{ResponseWriter: rw}}, rw)
	f(&plainWrapper{ResponseWriter: rw}, nil)
}

type unwrappingWrapper struct {
	http.ResponseWriter
}

func (w *unwrappingWrapper) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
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

func TestSendErrorAbortsWrappedResponseWriterWithAbort(t *testing.T) {
	conn := &stubConn{}
	rw := &responseWriterWithAbort{ResponseWriter: &fakeHijackWriter{conn: conn}}
	rw.WriteHeader(http.StatusOK)
	SendError(&unwrappingWrapper{ResponseWriter: rw}, &ErrorWithStatusCode{
		Err:        fmt.Errorf("response is already started"),
		StatusCode: http.StatusServiceUnavailable,
	})
	if !rw.aborted {
		t.Fatalf("the response connection must be aborted when SendError receives a wrapped responseWriterWithAbort")
	}
}

type stubConn struct {
	net.Conn
}

func (c *stubConn) Write(p []byte) (int, error) { return len(p), nil }
func (c *stubConn) Close() error                { return nil }
func (c *stubConn) LocalAddr() net.Addr         { return stubAddr{} }
func (c *stubConn) RemoteAddr() net.Addr        { return stubAddr{} }

type stubAddr struct{}

func (stubAddr) Network() string { return "tcp" }
func (stubAddr) String() string  { return "127.0.0.1:0" }

type fakeHijackWriter struct {
	http.ResponseWriter
	conn net.Conn
}

func (w *fakeHijackWriter) Header() http.Header {
	return http.Header{}
}

func (w *fakeHijackWriter) Write(p []byte) (int, error) {
	return len(p), nil
}

func (w *fakeHijackWriter) WriteHeader(int) {}

func (w *fakeHijackWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.conn, bufio.NewReadWriter(bufio.NewReader(w.conn), bufio.NewWriter(w.conn)), nil
}

func TestStopCancelsInflightRequestWithServerShutdownCause(t *testing.T) {
	origMaxGracefulShutdownDuration := *maxGracefulShutdownDuration
	origShutdownDelay := *shutdownDelay
	// Leave the full 2s post-cancel window so net/http's Shutdown polling loop
	// and slow/race-enabled CI runners have ample time to observe the handler exit.
	*maxGracefulShutdownDuration = 10 * time.Second
	*shutdownDelay = 0
	defer func() {
		*maxGracefulShutdownDuration = origMaxGracefulShutdownDuration
		*shutdownDelay = origShutdownDelay
	}()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("cannot listen: %s", err)
	}
	addr := ln.Addr().String()

	handlerStarted := make(chan struct{})
	handlerDone := make(chan bool, 1)
	rh := func(_ http.ResponseWriter, r *http.Request) bool {
		close(handlerStarted)
		<-r.Context().Done()
		handlerDone <- IsServerShutdown(r.Context())
		return true
	}
	go serveWithListener(addr, ln, rh, true)

	deadline := time.Now().Add(5 * time.Second)
	for {
		serversLock.Lock()
		_, ok := servers[addr]
		serversLock.Unlock()
		if ok {
			break
		}
		if time.Now().After(deadline) {
			_ = ln.Close()
			t.Fatalf("timeout waiting for the server registration")
		}
		time.Sleep(10 * time.Millisecond)
	}

	stopped := false
	defer func() {
		if !stopped {
			serversLock.Lock()
			_, ok := servers[addr]
			serversLock.Unlock()
			if ok {
				_ = Stop([]string{addr})
			}
		}
	}()

	responseReady := make(chan struct{})
	go func() {
		resp, err := http.Get("http://" + addr + "/blocked")
		if err == nil {
			_ = resp.Body.Close()
		}
		close(responseReady)
	}()

	select {
	case <-handlerStarted:
	case <-time.After(5 * time.Second):
		t.Fatalf("timeout waiting for the handler to start")
	}
	err = Stop([]string{addr})
	stopped = true
	if err != nil {
		t.Fatalf("unexpected error when stopping the server: %s", err)
	}

	select {
	case ok := <-handlerDone:
		if !ok {
			t.Fatalf("expected IsServerShutdown to return true for the canceled request")
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timeout waiting for the handler to finish")
	}
	select {
	case <-responseReady:
	case <-time.After(5 * time.Second):
		t.Fatalf("timeout waiting for the client response")
	}
}
