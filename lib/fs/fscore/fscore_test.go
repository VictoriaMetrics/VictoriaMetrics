package fscore

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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

func TestReadFromHTTPMaxSize(t *testing.T) {
	f := func(read func(path string) (int, error), size int, isOK bool) {
		t.Helper()
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(strings.Repeat("x", size)))
		}))
		defer s.Close()

		n, err := read(s.URL)
		if !isOK {
			if err == nil {
				t.Fatalf("expecting non-nil error for response with %d bytes", size)
			}
			return
		}
		if err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		if n != size {
			t.Fatalf("unexpected number of bytes read; got %d; want %d", n, size)
		}
	}

	readPassword := func(path string) (int, error) {
		s, err := ReadPasswordFromFileOrHTTP(path)
		return len(s), err
	}
	readFile := func(path string) (int, error) {
		data, err := ReadFileOrHTTP(path)
		return len(data), err
	}

	f(readPassword, 16*1024, true)
	f(readPassword, 16*1024+1, false)
	f(readFile, 16*1024+1, true)
	f(readFile, 16*1024*1024, true)
	f(readFile, 16*1024*1024+1, false)
}
