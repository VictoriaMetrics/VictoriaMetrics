package fsurl

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFSRead(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.Error(w, "missing", http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte("rule content"))
	}))
	defer server.Close()

	fs := &FS{Path: server.URL}
	files, err := fs.List()
	if err != nil || len(files) != 1 || files[0] != server.URL {
		t.Fatalf("unexpected List result: %q, %v", files, err)
	}
	data, err := fs.Read([]string{server.URL + "/rules"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(data[server.URL+"/rules"]) != "rule content" {
		t.Fatalf("unexpected content %q", data[server.URL+"/rules"])
	}
	if _, err := fs.Read([]string{server.URL + "/missing"}); err == nil {
		t.Fatalf("expecting an error for non-200 response")
	}
}
