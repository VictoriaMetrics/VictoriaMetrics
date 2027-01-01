//go:build synctest

package fscore

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"testing/synctest"
	"time"
)

type roundTripperFunc func(req *http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type stalledBody struct {
	ctx context.Context
}

func (b *stalledBody) Read(_ []byte) (int, error) {
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}

func (b *stalledBody) Close() error {
	return nil
}

func TestReadFromStalledHTTPServer(t *testing.T) {
	defaultTransport := http.DefaultTransport
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	f := func(rt roundTripperFunc, read func(path string) error, timeoutExpected time.Duration) {
		t.Helper()
		synctest.Test(t, func(t *testing.T) {
			t.Helper()
			http.DefaultTransport = rt
			startTime := time.Now()
			err := read("http://stalled/file")
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("unexpected error; got %v; want %v", err, context.DeadlineExceeded)
			}
			if d := time.Since(startTime); d != timeoutExpected {
				t.Fatalf("unexpected timeout; got %s; want %s", d, timeoutExpected)
			}
		})
	}

	stalledHeaders := func(req *http.Request) (*http.Response, error) {
		<-req.Context().Done()
		return nil, req.Context().Err()
	}
	stalledResponseBody := func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(&stalledBody{ctx: req.Context()}),
		}, nil
	}
	readPassword := func(path string) error {
		_, err := ReadPasswordFromFileOrHTTP(path)
		return err
	}
	readFile := func(path string) error {
		_, err := ReadFileOrHTTP(path)
		return err
	}

	f(stalledHeaders, readPassword, 5*time.Second)
	f(stalledResponseBody, readPassword, 5*time.Second)
	f(stalledHeaders, readFile, 30*time.Second)
	f(stalledResponseBody, readFile, 30*time.Second)
}
