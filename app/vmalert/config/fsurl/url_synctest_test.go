//go:build synctest

package fsurl

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"testing/synctest"
)

type stalledRoundTripper struct{}

func (stalledRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	<-req.Context().Done()
	return nil, req.Context().Err()
}

func TestReadFromStalledServer(t *testing.T) {
	defaultTransport := http.DefaultTransport
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	synctest.Test(t, func(t *testing.T) {
		http.DefaultTransport = stalledRoundTripper{}
		fs := &FS{Path: "http://stalled/rules.yml"}
		_, err := fs.Read([]string{fs.Path})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("unexpected error; got %v; want %v", err, context.DeadlineExceeded)
		}
	})
}
