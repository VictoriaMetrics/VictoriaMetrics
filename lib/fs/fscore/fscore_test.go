package fscore

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestIsHTTPURL(t *testing.T) {
	f := func(s string, expected bool) {
		t.Helper()
		res := isHTTPURL(s)
		if res != expected {
			t.Fatalf("expecting %t, got %t", expected, res)
		}
	}
	f("http://isvalid:8000/filepath", true)  // test http
	f("https://isvalid:8000/filepath", true) // test https
	f("tcp://notvalid:8000/filepath", false) // test tcp
	f("0/filepath", false)                   // something invalid
	f("filepath.extension", false)           // something invalid
}

func TestReadFileOrHTTPTimeoutAndMaxBodySize(t *testing.T) {
	if passwordHTTPClient.Timeout <= 0 || configHTTPClient.Timeout <= 0 {
		t.Fatalf("HTTP clients must have timeouts set")
	}
	for name, client := range map[string]*http.Client{"password": passwordHTTPClient, "config": configHTTPClient} {
		tr, ok := client.Transport.(*http.Transport)
		if !ok {
			t.Fatalf("%s: unexpected transport type %T", name, client.Transport)
		}
		if tr.ResponseHeaderTimeout <= 0 || tr.TLSHandshakeTimeout <= 0 {
			t.Fatalf("%s: transport timeouts must be set", name)
		}
	}

	blockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer blockServer.Close()
	client := &http.Client{Timeout: 50 * time.Millisecond}
	if _, err := readFileOrHTTP(blockServer.URL, client, 1024); err == nil {
		t.Fatalf("expecting timeout error")
	}

	bodyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("1234567890"))
	}))
	defer bodyServer.Close()
	if _, err := readFileOrHTTP(bodyServer.URL, client, 5); err == nil {
		t.Fatalf("expecting response body size error")
	}
	data, err := readFileOrHTTP(bodyServer.URL, client, 10)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(data) != "1234567890" {
		t.Fatalf("unexpected body %q", data)
	}
}
