package vmselect

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
)

func TestHandleStaticAndSimpleRequestsVMUICacheControl(t *testing.T) {
	f := func(path string, statusCodeExpected int, cacheControlExpected string) {
		t.Helper()

		r := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		if !handleStaticAndSimpleRequests(w, r, path) {
			t.Fatalf("request to %q isn't handled", path)
		}
		if w.Code != statusCodeExpected {
			t.Fatalf("unexpected status code for %q; got %d; want %d", path, w.Code, statusCodeExpected)
		}
		if got := w.Header().Get("Cache-Control"); got != cacheControlExpected {
			t.Fatalf("unexpected Cache-Control header for %q; got %q; want %q", path, got, cacheControlExpected)
		}
	}

	entries, err := vmuiFiles.ReadDir("vmui/assets")
	if err != nil {
		t.Fatalf("cannot read embedded vmui assets: %s", err)
	}
	hashedNameRe := regexp.MustCompile(`^.+-[A-Za-z0-9_-]{8}\.[a-z0-9]+$`)
	hashedAssets := 0
	for _, e := range entries {
		name := e.Name()
		if name == "favicon.svg" {
			f("/vmui/assets/"+name, http.StatusOK, "")
			continue
		}
		if !hashedNameRe.MatchString(name) {
			t.Fatalf("embedded vmui asset %q has no content hash in its name, so it must not be cached as immutable", name)
		}
		f("/vmui/assets/"+name, http.StatusOK, "max-age=31536000, immutable")
		hashedAssets++
	}
	if hashedAssets == 0 {
		t.Fatalf("no hashed files found in embedded vmui assets")
	}

	f("/vmui/assets/index-00000000.js", http.StatusNotFound, "")
	f("/vmui/", http.StatusOK, "")
	f("/vmui/manifest.json", http.StatusOK, "")
	f("/vmui/dashboards/index.js", http.StatusOK, "")
}
