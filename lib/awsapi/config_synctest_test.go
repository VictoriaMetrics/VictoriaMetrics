//go:build synctest

package awsapi

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"testing/synctest"
	"time"
)

type stalledRoundTripper struct{}

func (stalledRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	<-req.Context().Done()
	return nil, req.Context().Err()
}

func TestGetEC2APIResponseFromStalledServer(t *testing.T) {
	defaultTransport := http.DefaultTransport
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	for _, name := range []string{
		"AWS_ACCESS_KEY_ID",
		"AWS_SECRET_ACCESS_KEY",
		"AWS_ROLE_ARN",
		"AWS_WEB_IDENTITY_TOKEN_FILE",
		"AWS_CONTAINER_AUTHORIZATION_TOKEN",
		"AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE",
		"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI",
	} {
		t.Setenv(name, "")
	}

	f := func(credentialsURI, roleARN, accessKey, secretKey string, timeoutExpected time.Duration) {
		t.Helper()
		t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", credentialsURI)
		synctest.Test(t, func(t *testing.T) {
			t.Helper()
			http.DefaultTransport = stalledRoundTripper{}
			cfg, err := NewConfig("", "", "us-east-1", roleARN, accessKey, secretKey, "", "")
			if err != nil {
				t.Fatalf("unexpected error: %s", err)
			}
			startTime := time.Now()
			_, err = cfg.GetEC2APIResponse("DescribeAvailabilityZones", "", "")
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("unexpected error; got %v; want %v", err, context.DeadlineExceeded)
			}
			if d := time.Since(startTime); d != timeoutExpected {
				t.Fatalf("unexpected timeout; got %s; want %s", d, timeoutExpected)
			}
		})
	}

	f("http://stalled/credentials", "", "", "", 5*time.Second)
	f("", "", "", "", 5*time.Second)
	f("", "arn:aws:iam::123456789012:role/test", "key", "secret", 30*time.Second)
	f("", "", "key", "secret", 30*time.Second)
}
